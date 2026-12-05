package itemservice

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// ErrNeedsApproval means an agent's write would put content into a scope
// wider than what it read in its session. It is not a refusal on the rules
// (ErrRejected) or on who may act (ErrForbidden): the session's user can
// approve the target scope with ApproveWiden, and the same request then
// succeeds. The error is a *NeedsApprovalError naming that scope.
var ErrNeedsApproval = errors.New("itemservice: needs approval")

// ErrApprovalUnavailable means an agent acting for a customer made a write
// that would need an approval (ErrNeedsApproval), which nobody can give: a
// customer never approves. The write is refused at once, never left
// pending (Jira part 2, step 4a review). Distinct from ErrNeedsApproval
// and ErrForbidden.
var ErrApprovalUnavailable = errors.New("itemservice: an agent acting for a customer cannot be approved")

// NeedsApprovalError carries the scope the agent's write would land in.
type NeedsApprovalError struct {
	Scope uuid.UUID
	// ScopeItem is the Item the write lands at (the Item written, the
	// container created in, a move's destination); nil for the top level.
	// The API names the scope by it; approving it approves Scope.
	ScopeItem *uuid.UUID
	// Open: Scope is open, read by everyone in the namespace, so approving
	// it shows the session's content to all of them. Else it is narrowed,
	// read by its readers only.
	Open bool
}

// ErrSessionInvalid means an agent's session does not exist, belongs to
// another agent or user, or to another namespace. It is an ErrInvalid in the
// kernel; the API answers it as a bad credential (UNAUTHENTICATED).
var ErrSessionInvalid = fmt.Errorf("%w: unknown agent session, or not this agent's", ErrInvalid)

// StartAgentSessionRequest asks for a session in capability mode.
type StartAgentSessionRequest struct {
	// The agent, with OnBehalfOf the user it acts for (or empty), in a
	// namespace. The session ID is minted here, never chosen.
	Principal item.Principal
	// Scopes the session may read and write: container Items (each with
	// everything below it, checked at each request) or uuid.Nil for the
	// whole namespace. Required; each must be visible to the agent and its
	// user, else ErrNotFound.
	Scopes []uuid.UUID
	// Powers, from the item.Power* vocabulary; read is implied. Required;
	// an unknown power is ErrInvalid.
	Powers []string
	// Grant is what the agent's user granted it (dev config for now); the
	// session's scopes and powers must fit inside it, else ErrForbidden. A
	// nil Grant grants nothing.
	Grant *Grant
	// TokenHash is set by the token exchange only (Phase B): the session is
	// started with the user's own credential (Principal.OnBehalfOf, a
	// user:), not the agent's token, and its bearer token is the one whose
	// SHA-256 this is. The API mints the token and returns it once; the
	// kernel stores only the hash, and records the session as started by
	// the user. nil: the agent's own token started it.
	TokenHash []byte `json:",omitempty"`
}

// Grant is what a user let an agent do: scopes (as in a session) and powers.
type Grant struct {
	Scopes []uuid.UUID
	Powers []string
}

// AgentSession is a stored session.
type AgentSession struct {
	ID         string
	Agent      string
	OnBehalfOf string
	Namespace  string
	Scopes     []uuid.UUID
	Powers     []string
	// StartedBy says what started the session: SessionByAgent (the
	// agent's own token) or SessionByUser (the token exchange, Phase B).
	StartedBy string
}

// What started an agent session (agent_sessions.started_by).
const (
	SessionByAgent = "agent"
	SessionByUser  = "user"
)

func (e *NeedsApprovalError) Error() string {
	return fmt.Sprintf("%v: the write lands in scope %s, wider than what this agent session read", ErrNeedsApproval, e.Scope)
}

// Unwrap lets errors.Is(err, ErrNeedsApproval) match, the way an exception
// subclass matches a catch of its parent.
func (e *NeedsApprovalError) Unwrap() error { return ErrNeedsApproval }

// checkSession refuses an agent principal whose session does not exist, or
// belongs to another agent, another user or another namespace
// (ErrSessionInvalid). Non-agents have no session.
func checkSession(ctx context.Context, q policy.Querier, p item.Principal) error {
	_, err := loadCaps(ctx, q, p)
	return err
}

// recordReads notes what an agent read, for the write rule: the narrowing
// scopes (open ones, a nil pointer, restrict nothing and are not recorded),
// and the Items whose Type declares readers (private). A private Item is
// recorded only when it holds a write by another actor or session (an
// answer, a decision, a timer's expiry, a person's edit): an Item that
// holds only what this session wrote taught it nothing, as when the API
// reads an ask back right after the agent created it. One statement for
// both, so a read pays no extra round trip.
func recordReads(ctx context.Context, q execer, p item.Principal, scopes []*uuid.UUID, private []uuid.UUID) error {
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil
	}
	ids := []uuid.UUID{}
	for _, s := range scopes {
		if s != nil && !slices.Contains(ids, *s) {
			ids = append(ids, *s)
		}
	}
	if len(ids) == 0 && len(private) == 0 {
		return nil
	}
	// A data-modifying CTE: both inserts run in the one statement.
	_, err := q.Exec(ctx,
		`with scopes as (
		     insert into agent_session_reads (session, scope_id) select $1, unnest($2::uuid[])
		     on conflict do nothing
		 )
		 insert into agent_session_private_reads (session, item_id)
		 select $1, id from unnest($3::uuid[]) id
		 where exists (select 1 from item_events e
		               where e.item_id = id and e.agent_session is distinct from $1)
		 on conflict do nothing`, p.AgentSession, ids, private)
	if err != nil {
		return fmt.Errorf("record agent read: %w", err)
	}
	return nil
}

// privateRead is the Item, as a read to record, when its Type declares
// readers; nothing otherwise.
func privateRead(it item.Item, ty *typedef.Type) []uuid.UUID {
	if ty.Private() {
		return []uuid.UUID{it.ID}
	}
	return nil
}

// execer is satisfied by a pool and a transaction.
type execer interface {
	policy.Querier
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// checkAgentWrite applies the agent write rule to a write that lands in the
// target scope: it must be at or below every narrowing scope the session
// read, and at the only private Item it read if it read any, unless the
// session's user approved that target.
//
// at is the Item the write lands at, as the caller named it: the Item
// written, the container created in, the destination of a move; nil for the
// top level. A refusal names it, and approving it approves target. A write
// to a private Item the session read lands where only that Item's readers
// read it; any other target would show what it read to others.
func checkAgentWrite(ctx context.Context, tx pgx.Tx, p item.Principal, target uuid.UUID, at *uuid.UUID) error {
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil
	}
	// The read scopes that are not the target or one of its ancestors, and
	// the private Items read that are not the Item written.
	var outside int
	err := tx.QueryRow(ctx,
		`with recursive up (id, parent_id) as (
		     select id, parent_id from scopes where id = $2
		     union all
		     select s.id, s.parent_id from scopes s join up on s.id = up.parent_id
		 )
		 select (select count(*) from agent_session_reads r
		         where r.session = $1 and r.scope_id not in (select id from up))
		      + (select count(*) from agent_session_private_reads r
		         where r.session = $1 and r.item_id is distinct from $3)`,
		p.AgentSession, target, at).Scan(&outside)
	if err != nil {
		return fmt.Errorf("check agent write: %w", err)
	}
	if outside == 0 {
		return nil
	}
	return needsApproval(ctx, tx, p, target, at)
}

// checkAgentWiden applies the rule to a policy change that widens readers:
// what it exposes may be what the session read, so any recorded read (a
// narrowing scope or a private Item) makes it need approval.
func checkAgentWiden(ctx context.Context, tx pgx.Tx, p item.Principal, target uuid.UUID, at *uuid.UUID) error {
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil
	}
	var read bool
	err := tx.QueryRow(ctx, `select exists (select 1 from agent_session_reads where session = $1)
		     or exists (select 1 from agent_session_private_reads where session = $1)`,
		p.AgentSession).Scan(&read)
	if err != nil {
		return fmt.Errorf("check agent widening: %w", err)
	}
	if !read {
		return nil
	}
	return needsApproval(ctx, tx, p, target, at)
}

// needsApproval returns nil if the session's user approved the target scope,
// and a *NeedsApprovalError otherwise. An approval by anyone else is on
// record but does not count.
func needsApproval(ctx context.Context, tx pgx.Tx, p item.Principal, target uuid.UUID, at *uuid.UUID) error {
	var approved bool
	err := tx.QueryRow(ctx,
		`select exists (select 1 from agent_session_approvals
		                where session = $1 and scope_id = $2 and approved_by = $3)`,
		p.AgentSession, target, p.OnBehalfOf).Scan(&approved)
	if err != nil {
		return fmt.Errorf("read approvals: %w", err)
	}
	if approved {
		return nil
	}
	// Nobody can approve for a customer: refuse at once, never pending.
	if policy.CustomerOf(p) != "" {
		return fmt.Errorf("%w: the write lands wider than what this session read", ErrApprovalUnavailable)
	}
	open, err := scopeOpen(ctx, tx, target)
	if err != nil {
		return err
	}
	return &NeedsApprovalError{Scope: target, ScopeItem: at, Open: open}
}

// ApproveWidenRequest is a user approving one wider scope for one agent
// session.
type ApproveWidenRequest struct {
	// IdempotencyKey is required, as on every write.
	IdempotencyKey string
	Principal      item.Principal // the approving user
	Session        string
	Scope          uuid.UUID
	// ScopeItem names the scope by its Item when Scope is zero (the API
	// passes what NEEDS_APPROVAL named); nil with a zero Scope is the
	// namespace's root scope.
	ScopeItem *uuid.UUID
	// ExpectedAudience is the audience the approver was shown; required on
	// ApproveWiden (ApprovalAudience ignores it). The approval commits only
	// if the audience is still that, checked in the write's own transaction;
	// otherwise it is a RejectedError with code audience_changed, and nothing
	// is recorded.
	ExpectedAudience *Audience
}

// ApproveWiden records a user's approval for an agent session to write into
// one scope. It is a separate act by the human, not a flag the agent could
// set on its own request. It counts only when the approver is the user the
// agent acts for; the approver must be able to see the scope.
//
// It is a write like any other: the idempotency key is required, the same
// key and request again records nothing more, and the key with another
// request is ErrIdempotencyKeyReuse. A session that does not exist, or is in
// another namespace than the approver's, is ErrNotFound.
func (k *Service) ApproveWiden(ctx context.Context, req ApproveWidenRequest) error {
	if req.IdempotencyKey == "" || !item.IsKind(req.Principal.Actor, item.KindUser) ||
		req.Principal.AgentSession != "" || req.Principal.OnBehalfOf != "" || req.Session == "" ||
		req.ExpectedAudience == nil {
		return fmt.Errorf("%w: an approval is given by a user, for an agent session, with an idempotency key "+
			"and the audience the user was shown", ErrInvalid)
	}
	hash, err := requestHashes("approve_widen", req)
	if err != nil {
		return err
	}
	_, err = k.write(ctx, req.Principal, req.IdempotencyKey, hash, func(tx pgx.Tx) (WriteResult, error) {
		scope, err := checkApproval(ctx, tx, req)
		if err != nil {
			return WriteResult{}, err
		}
		// The audience is read in this transaction, so what the user was
		// shown is what the approval opens the content to, or nothing is
		// approved (the review of Step 0, part 2: it used to be read in a
		// transaction of its own, before this one).
		open, err := scopeOpen(ctx, tx, scope)
		if err != nil {
			return WriteResult{}, err
		}
		if want := req.ExpectedAudience.Open; open != want {
			return WriteResult{}, &RejectedError{
				Code:   CodeAudienceChanged,
				Reason: "the scope's audience is not the one the approver was shown",
				Metadata: map[string]string{
					"audience": AudienceName(open), "expected_audience": AudienceName(want),
				},
			}
		}
		_, err = tx.Exec(ctx,
			`insert into agent_session_approvals (session, scope_id, approved_by) values ($1, $2, $3)
			 on conflict do nothing`, req.Session, scope, req.Principal.Actor)
		if err != nil {
			return WriteResult{}, fmt.Errorf("record approval: %w", err)
		}
		return WriteResult{}, nil
	})
	return err
}

// Audience is who an approval would let see an agent session's content.
type Audience struct {
	// Open: everyone in the namespace (the scope is open); else only the
	// readers of the scope's Item.
	Open bool
}

// AudienceName is how the API names an audience: "namespace" (open) or
// "restricted" (the readers of the scope's Item).
func AudienceName(open bool) string {
	if open {
		return "namespace"
	}
	return "restricted"
}

// ApprovalAudience checks an approval as ApproveWiden would (a user, a
// session of the approver's namespace, a scope the approver sees) and says
// who it would let see the session's content. It records nothing, so it
// needs no idempotency key: the API's validate_only, and what pli shows
// before it approves.
func (k *Service) ApprovalAudience(ctx context.Context, req ApproveWidenRequest) (Audience, error) {
	if !item.IsKind(req.Principal.Actor, item.KindUser) || req.Principal.AgentSession != "" ||
		req.Principal.OnBehalfOf != "" || req.Session == "" {
		return Audience{}, fmt.Errorf("%w: an approval is given by a user, for an agent session", ErrInvalid)
	}
	var a Audience
	err := pgx.BeginFunc(ctx, k.pool, func(tx pgx.Tx) error {
		scope, err := checkApproval(ctx, tx, req)
		if err != nil {
			return err
		}
		a.Open, err = scopeOpen(ctx, tx, scope)
		return err
	})
	return a, err
}

// checkApproval is what an approval needs: the session in the approver's
// namespace (else ErrNotFound), and the scope it names, visible to the
// approver. It returns that scope.
func checkApproval(ctx context.Context, tx pgx.Tx, req ApproveWidenRequest) (uuid.UUID, error) {
	ns := nsOf(req.Principal)
	var exists bool
	if err := tx.QueryRow(ctx,
		`select exists (select 1 from agent_sessions where session = $1 and namespace_id = $2)`,
		req.Session, ns).Scan(&exists); err != nil {
		return uuid.Nil, fmt.Errorf("read agent session: %w", err)
	}
	if !exists {
		return uuid.Nil, ErrNotFound
	}
	scope, err := approvedScope(ctx, tx, ns, req)
	if err != nil {
		return uuid.Nil, err
	}
	return scope, checkVisible(ctx, tx, req.Principal, scope)
}

// scopeOpen reports whether everyone in the namespace reads the scope: no
// narrowing scope at or above it.
func scopeOpen(ctx context.Context, tx pgx.Tx, scope uuid.UUID) (bool, error) {
	var open bool
	err := tx.QueryRow(ctx, `select policy_scope_id is null from scopes where id = $1`, scope).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("read scope: %w", err)
	}
	return open, nil
}

// approvedScope is the scope an approval names: Scope itself; else the scope
// content written at ScopeItem lands in (its own node if it has one, else
// the scope it inherits; ErrNotFound if it is not an Item of the
// namespace), which is the target a NEEDS_APPROVAL naming that Item was
// refused for; else the namespace's root scope.
func approvedScope(ctx context.Context, tx pgx.Tx, ns string, req ApproveWidenRequest) (uuid.UUID, error) {
	if req.Scope != uuid.Nil {
		return req.Scope, nil
	}
	if req.ScopeItem == nil {
		return rootScope(ctx, tx, ns)
	}
	return landingScope(ctx, tx, ns, req.ScopeItem)
}

// sessionAttribution puts the principal's agent session on the event's
// attribution. A different session already on the attribution is ErrInvalid.
func sessionAttribution(p item.Principal, a item.Attribution) (item.Attribution, error) {
	if p.AgentSession == "" {
		return a, nil
	}
	if a.AgentSession != "" && a.AgentSession != p.AgentSession {
		return a, fmt.Errorf("%w: the principal's agent session and the attribution's differ", ErrInvalid)
	}
	a.AgentSession = p.AgentSession
	return a, nil
}

// effective is who can read a scope: everyone (open), or a set of principals.
type effective struct {
	open    bool
	readers map[string]bool
}

func effectiveReaders(ctx context.Context, tx pgx.Tx, scope uuid.UUID) (effective, error) {
	var (
		ptr     *uuid.UUID
		readers []string
	)
	err := tx.QueryRow(ctx,
		`select s.policy_scope_id,
		        coalesce(array(select principal from scope_access where scope_id = s.policy_scope_id), '{}')
		 from scopes s where s.id = $1`, scope).Scan(&ptr, &readers)
	if err != nil {
		return effective{}, fmt.Errorf("read effective readers: %w", err)
	}
	e := effective{open: ptr == nil, readers: map[string]bool{}}
	for _, r := range readers {
		e.readers[r] = true
	}
	return e, nil
}

// widens reports whether after lets someone read who could not before.
func widens(before, after effective) bool {
	if before.open {
		return false
	}
	if after.open {
		return true
	}
	for r := range after.readers {
		if !before.readers[r] {
			return true
		}
	}
	return false
}
