package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// Agents in capability mode (docs/design.md, "Who is calling"). The API
// resolves the user's grant from the dev config; the kernel checks the
// session fits inside it and enforces the session on every call.

// scopeIn reads a scope's name: namespaces/{ns} is the whole namespace
// (uuid.Nil), a container's name is that Item. A name in another namespace
// is NOT_FOUND; anything else is INVALID_ARGUMENT on field.
func (s *server) scopeIn(ctx context.Context, p item.Principal, name, field string) (uuid.UUID, *connect.Error) {
	if ns, ok := parseNamespace(name); ok {
		if ns != p.Namespace {
			return uuid.Nil, notFound()
		}
		return uuid.Nil, nil
	}
	id, cerr := s.inNamespace(ctx, p, name, field)
	if cerr != nil {
		return uuid.Nil, badFieldOr(cerr, field, "want namespaces/{ns} or namespaces/{ns}/items/{item}")
	}
	return id, nil
}

// grantFor is what user granted agent in the namespace (dev config), with
// its scope names read; nil when there is no such grant.
func (s *server) grantFor(agent, user, ns string) *itemservice.Grant {
	i := slices.IndexFunc(s.grants, func(g devtoken.Grant) bool {
		return g.Agent == agent && g.User == user && g.Namespace == ns
	})
	if i < 0 {
		return nil
	}
	g := s.grants[i]
	out := &itemservice.Grant{Powers: g.Powers}
	for _, name := range g.Scopes {
		// The dev-token file is checked when it loads: every scope is the
		// grant's namespace or an Item name in it.
		if _, ok := parseNamespace(name); ok {
			out.Scopes = append(out.Scopes, uuid.Nil)
		} else if _, id, ok := parseItemName(name); ok {
			out.Scopes = append(out.Scopes, id)
		}
	}
	return out
}

func (s *server) StartAgentSession(ctx context.Context, req *connect.Request[kernelv1.StartAgentSessionRequest]) (*connect.Response[kernelv1.StartAgentSessionResponse], error) {
	p, m := caller(ctx), req.Msg
	// The token exchange: a user's own token, and the agent it starts a
	// session for.
	if m.Agent != "" {
		return s.exchange(ctx, p, m)
	}
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil, apiError(connect.CodeInvalidArgument, "INVALID_REQUEST", nil)
	}
	if cerr := parentNamespace(p, m.Parent); cerr != nil {
		return nil, cerr
	}
	if m.ActingFor != "" && !item.IsKind(m.ActingFor, item.KindUser, item.KindCustomer) {
		return nil, badField("acting_for", "want a user or a customer, or empty for the agent itself")
	}
	if len(m.Scopes) == 0 {
		return nil, badField("scopes", "required: at least one")
	}
	scopes := make([]uuid.UUID, 0, len(m.Scopes))
	for _, name := range m.Scopes {
		id, cerr := s.scopeIn(ctx, p, name, "scopes")
		if cerr != nil {
			return nil, cerr
		}
		scopes = append(scopes, id)
	}
	if len(m.Powers) == 0 {
		return nil, badField("powers", "required: at least one")
	}
	p.OnBehalfOf = m.ActingFor
	id, err := s.k.StartAgentSession(ctx, itemservice.StartAgentSessionRequest{
		Principal: p, Scopes: scopes, Powers: m.Powers, Grant: s.grantFor(p.Actor, m.ActingFor, p.Namespace),
	})
	if err != nil {
		return nil, errorIn(err, p.Namespace, "")
	}
	return connect.NewResponse(&kernelv1.StartAgentSessionResponse{Session: &kernelv1.AgentSession{
		Name: namespaceName(p.Namespace) + "/agentSessions/" + id, Id: id,
		Agent: p.Actor, ActingFor: m.ActingFor, Scopes: m.Scopes, Powers: m.Powers,
	}}), nil
}

func (s *server) ApproveWiden(ctx context.Context, req *connect.Request[kernelv1.ApproveWidenRequest]) (*connect.Response[kernelv1.ApproveWidenResponse], error) {
	// The approver is the caller: the token says who, never the request.
	p, m := caller(ctx), req.Msg
	if cerr := parentNamespace(p, m.Parent); cerr != nil {
		return nil, cerr
	}
	if m.RequestId == "" && !m.ValidateOnly {
		return nil, badField("request_id", "required")
	}
	if m.Session == "" {
		return nil, badField("session", "required")
	}
	scope, cerr := s.scopeIn(ctx, p, m.Scope, "scope")
	if cerr != nil {
		return nil, cerr
	}
	var scopeItem *uuid.UUID
	if scope != uuid.Nil {
		scopeItem = &scope
	}
	kreq := itemservice.ApproveWidenRequest{
		IdempotencyKey: m.RequestId, Principal: p, Session: m.Session, ScopeItem: scopeItem,
	}
	// Approving an Item approves its audience. validate_only asks who that
	// is, and records nothing.
	if m.ValidateOnly {
		aud, err := s.k.ApprovalAudience(ctx, kreq)
		if err != nil {
			return nil, errorIn(err, p.Namespace, "")
		}
		return connect.NewResponse(&kernelv1.ApproveWidenResponse{Audience: audience(aud.Open)}), nil
	}
	// A real approval names the audience its approver was shown, and the
	// kernel commits it only for that audience, in one transaction. Its
	// answer is that audience: on success, and on a replay, which answers
	// for the request first committed.
	switch m.ExpectedAudience {
	case "namespace", "restricted":
	case "":
		return nil, badField("expected_audience", "required: the audience the approver was shown")
	default:
		return nil, badField("expected_audience", "want namespace or restricted")
	}
	kreq.ExpectedAudience = &itemservice.Audience{Open: m.ExpectedAudience == "namespace"}
	if err := s.k.ApproveWiden(ctx, kreq); err != nil {
		return nil, errorIn(err, p.Namespace, "")
	}
	return connect.NewResponse(&kernelv1.ApproveWidenResponse{Audience: m.ExpectedAudience}), nil
}

// exchange starts a session for m.Agent acting for the calling user, with
// the user's own token (Items mirrored from a workflow): nothing on the
// user's machine then holds a credential that acts for anyone else. The
// session's scopes and powers fit inside the grant the user gave the
// agent. Its bearer token is minted here and answered once; the kernel
// keeps only its SHA-256.
func (s *server) exchange(ctx context.Context, p item.Principal, m *kernelv1.StartAgentSessionRequest) (*connect.Response[kernelv1.StartAgentSessionResponse], error) {
	if !item.IsKind(p.Actor, item.KindUser) {
		return nil, badField("agent", "only a user's own token exchanges for an agent's session")
	}
	if cerr := parentNamespace(p, m.Parent); cerr != nil {
		return nil, cerr
	}
	if !item.IsKind(m.Agent, item.KindAgent) {
		return nil, badField("agent", "want agent:<id>")
	}
	if m.ActingFor != "" {
		return nil, badField("acting_for", "the session acts for the caller: leave it empty with agent")
	}
	if len(m.Scopes) == 0 {
		return nil, badField("scopes", "required: at least one")
	}
	scopes := make([]uuid.UUID, 0, len(m.Scopes))
	for _, name := range m.Scopes {
		id, cerr := s.scopeIn(ctx, p, name, "scopes")
		if cerr != nil {
			return nil, cerr
		}
		scopes = append(scopes, id)
	}
	if len(m.Powers) == 0 {
		return nil, badField("powers", "required: at least one")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, errorFor(fmt.Errorf("mint a session token: %w", err), "")
	}
	token := SessionTokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	sum := sha256.Sum256([]byte(token))
	agent := item.Principal{Actor: m.Agent, OnBehalfOf: p.Actor, Namespace: p.Namespace}
	id, err := s.k.StartAgentSession(ctx, itemservice.StartAgentSessionRequest{
		Principal: agent, Scopes: scopes, Powers: m.Powers, Grant: s.grantFor(m.Agent, p.Actor, p.Namespace), TokenHash: sum[:],
	})
	if err != nil {
		return nil, errorIn(err, p.Namespace, "")
	}
	return connect.NewResponse(&kernelv1.StartAgentSessionResponse{Session: &kernelv1.AgentSession{
		Name: namespaceName(p.Namespace) + "/agentSessions/" + id, Id: id,
		Agent: m.Agent, ActingFor: p.Actor, Scopes: m.Scopes, Powers: m.Powers, Token: token,
	}}), nil
}
