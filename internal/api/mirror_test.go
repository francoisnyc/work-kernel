// API tests for Items mirrored from a workflow (Phase B): the token
// exchange, MirrorItem, the mirror on reads, ListChanges.
//
// These run on a server of their own over the same kernel, with their own
// dev tokens and grants (mirrorTokens, mirrorGrants), so that the shared
// ones of main_test.go stay as they are.
//
//   - The exchange: StartAgentSession called with a user's token and
//     `agent` starts a session for that agent acting for the caller,
//     within the grant the caller gave it, and answers its token once.
//     The token is then the bearer, alone: no Pli-Agent-Session header.
//   - MirrorItem: APPLIED, then SUPERSEDED for a source_seq not newer,
//     a replay answered as first; the refusals and their fields; anyone
//     but the Type's mirror, PERMISSION_DENIED / NOT_ALLOWED, and the
//     other doors the same on a mirrored Item.
//   - Item.mirror on every read, Type.mirror on GetType, the history's
//     MIRRORED events with their source_seq, a search by external_id.
//   - ListChanges: a cursor from now, nothing when nothing changed, the
//     changes when something did; a bad cursor; a customer refused.
package api_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

const (
	orderCase   = "namespaces/acme/types/order_case/versions/1"
	theAgent    = "agent:assistant"
	mirrorPrefx = "tok-m-"
)

var mirrorTokens = []devtoken.Token{
	{Name: "m-sam", Token: mirrorPrefx + "sam", Principal: "user:msam", Namespace: "acme"},
	{Name: "m-ana", Token: mirrorPrefx + "ana", Principal: "user:mana", Namespace: "acme"},
	// mbob granted the assistant nothing.
	{Name: "m-bob", Token: mirrorPrefx + "bob", Principal: "user:mbob", Namespace: "acme"},
	{Name: "m-kim", Token: mirrorPrefx + "kim", Principal: "customer:mkim", Namespace: "acme"},
	// The assistant's own token, as an agent that runs as a server would
	// hold: a session it starts is not the user's (acceptance 9).
	{Name: "m-assistant", Token: mirrorPrefx + "assistant", Principal: theAgent, Namespace: "acme"},
}

var mirrorPowerList = []string{"read", "create", "edit_fields", "transition:*"}

var mirrorGrants = []devtoken.Grant{
	{Agent: theAgent, User: "user:msam", Namespace: "acme", Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList},
	{Agent: theAgent, User: "user:mana", Namespace: "acme", Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList},
}

var (
	mirrorSrvOnce sync.Once
	mirrorSrv     *httptest.Server
)

// mirrorServer is the API over the shared kernel, with the mirror tests'
// tokens and grants.
func mirrorServer(t *testing.T) *httptest.Server {
	t.Helper()
	mirrorSrvOnce.Do(func() {
		path, handler := api.NewHandler(k, api.Options{Tokens: mirrorTokens, Grants: mirrorGrants, SearchWait: searchWait})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		mirrorSrv = httptest.NewUnstartedServer(mux)
		mirrorSrv.EnableHTTP2 = true
		mirrorSrv.StartTLS()
	})
	return mirrorSrv
}

// mAs is a client calling with a bearer token (a dev token, or an
// exchanged session's), and the session header when session is not empty.
func mAs(t *testing.T, token, session string) kernelv1connect.ItemServiceClient {
	t.Helper()
	s := mirrorServer(t)
	return kernelv1connect.NewItemServiceClient(s.Client(), s.URL, connect.WithProtoJSON(), bearer(token), sessionHeader(session))
}

func mUser(t *testing.T, name string) kernelv1connect.ItemServiceClient {
	t.Helper()
	return mAs(t, mirrorPrefx+name, "")
}

// exchanged starts the assistant's session with the user's own token and
// returns a client that calls with the session's token, and the session.
func exchanged(t *testing.T, user string) (kernelv1connect.ItemServiceClient, *kernelv1.AgentSession) {
	t.Helper()
	res, err := mUser(t, user).StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", Agent: theAgent, Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList,
	}))
	if err != nil {
		t.Fatalf("the exchange, as %s: %v", user, err)
	}
	s := res.Msg.Session
	if s.GetToken() == "" {
		t.Fatalf("the exchange answered no token: %v", s)
	}
	return mAs(t, s.Token, ""), s
}

func mirrorReq(ext string, seq int64, state string, f map[string]any, t *testing.T) *kernelv1.MirrorItemRequest {
	return &kernelv1.MirrorItemRequest{Parent: "namespaces/acme", RequestId: newID(), Type: orderCase,
		ExternalId: ext, SourceSeq: seq, State: state, Fields: fields(t, f)}
}

func mirrorOK(t *testing.T, c kernelv1connect.ItemServiceClient, r *kernelv1.MirrorItemRequest) *kernelv1.MirrorItemResponse {
	t.Helper()
	res, err := c.MirrorItem(testCtx(t), connect.NewRequest(r))
	if err != nil {
		t.Fatalf("MirrorItem %s seq %d: %v", r.ExternalId, r.SourceSeq, err)
	}
	return res.Msg
}

func mExt() string { return "ord-" + uuid.NewString()[:8] }

// --- The exchange ---

func TestMirrorAPI_Exchange_AUserStartsTheAgentsSession(t *testing.T) {
	c, s := exchanged(t, "sam")
	if s.Agent != theAgent || s.ActingFor != "user:msam" || s.Id == "" || !strings.HasPrefix(s.Name, "namespaces/acme/agentSessions/") {
		t.Errorf("session = %v, want the assistant acting for msam", s)
	}
	if strings.Contains(s.Token, s.Id) {
		t.Errorf("the token %q holds the session ID: it must be a secret of its own", s.Token)
	}
	me, err := c.WhoAmI(testCtx(t), connect.NewRequest(&kernelv1.WhoAmIRequest{}))
	if err != nil {
		t.Fatalf("WhoAmI with the session's token: %v", err)
	}
	if me.Msg.Principal != theAgent || me.Msg.OnBehalfOf != "user:msam" || me.Msg.Session.GetId() != s.Id {
		t.Errorf("WhoAmI = %v, want the assistant for msam in session %s", me.Msg, s.Id)
	}
	// The token answers once: the session read back carries none.
	if me.Msg.Session.GetToken() != "" {
		t.Errorf("WhoAmI's session carries the token")
	}
}

func TestMirrorAPI_Exchange_Refusals(t *testing.T) {
	ctx := testCtx(t)
	start := func(c kernelv1connect.ItemServiceClient, r *kernelv1.StartAgentSessionRequest) error {
		_, err := c.StartAgentSession(ctx, connect.NewRequest(r))
		return err
	}
	req := func(agent, actingFor string) *kernelv1.StartAgentSessionRequest {
		return &kernelv1.StartAgentSessionRequest{Parent: "namespaces/acme", Agent: agent, ActingFor: actingFor,
			Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList}
	}
	invalid(t, "agent and acting_for both", start(mUser(t, "sam"), req(theAgent, "user:msam")), "acting_for")
	invalid(t, "agent that is no agent", start(mUser(t, "sam"), req("user:mana", "")), "agent")
	invalid(t, "agent with the agent's own token", start(mAs(t, mirrorPrefx+"assistant", ""), req(theAgent, "")), "agent")
	invalid(t, "a customer's exchange", start(mUser(t, "kim"), req(theAgent, "")), "agent")
	apiError(t, "no grant from mbob", start(mUser(t, "bob"), req(theAgent, "")), connect.CodePermissionDenied, "NOT_ALLOWED")

	// The session's token is the credential alone: with the header too it
	// is malformed; a token never minted is a bad credential.
	_, s := exchanged(t, "sam")
	_, err := mAs(t, s.Token, s.Id).WhoAmI(ctx, connect.NewRequest(&kernelv1.WhoAmIRequest{}))
	invalid(t, "the session token with the header", err, api.AgentSessionHeader)
	_, err = mAs(t, "pst_"+uuid.NewString(), "").WhoAmI(ctx, connect.NewRequest(&kernelv1.WhoAmIRequest{}))
	apiError(t, "a token never minted", err, connect.CodeUnauthenticated, "UNAUTHENTICATED")
}

// --- MirrorItem ---

func TestMirrorAPI_AppliedThenSuperseded(t *testing.T) {
	c, _ := exchanged(t, "sam")
	ext := mExt()
	first := mirrorReq(ext, 2, "picking", map[string]any{"f_reference": "PO-1", "f_lines": "3", "f_carrier": "post"}, t)
	a := mirrorOK(t, c, first)
	if a.Outcome != kernelv1.MirrorOutcome_MIRROR_OUTCOME_APPLIED || a.ItemSeq != 1 || a.CommitSeq == 0 || a.Item.GetEtag() == "" {
		t.Fatalf("first write = %v, want APPLIED at item_seq 1, a commit_seq and an etag", a)
	}
	m := a.Item.GetMirror()
	if m.GetWriter() != theAgent || m.GetExternalId() != ext || m.GetSourceSeq() != 2 || a.Item.State != "picking" {
		t.Errorf("Item = %v, want the mirror {%s %s 2} in picking", a.Item, theAgent, ext)
	}
	if a.Item.Creator != theAgent || a.Item.CreatorOnBehalfOf != "user:msam" {
		t.Errorf("creator %s for %s, want the assistant for msam", a.Item.Creator, a.Item.CreatorOnBehalfOf)
	}
	late := mirrorOK(t, c, mirrorReq(ext, 1, "received", map[string]any{"f_reference": "PO-0"}, t))
	if late.Outcome != kernelv1.MirrorOutcome_MIRROR_OUTCOME_SUPERSEDED || late.ItemSeq != a.ItemSeq || late.CommitSeq != a.CommitSeq ||
		late.Item.GetState() != "picking" || late.Item.GetName() != a.Item.Name {
		t.Errorf("late write = %v, want SUPERSEDED with the Item as it stands", late)
	}
	if again := mirrorOK(t, c, first); again.Outcome != a.Outcome || again.ItemSeq != a.ItemSeq || again.CommitSeq != a.CommitSeq {
		t.Errorf("replay = %v, want the first answer", again)
	}
	if n := countEvents(t, a.Item.Name); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
}

func TestMirrorAPI_MirrorItem_Refusals(t *testing.T) {
	ctx := testCtx(t)
	c, _ := exchanged(t, "sam")
	try := func(c kernelv1connect.ItemServiceClient, edit func(r *kernelv1.MirrorItemRequest)) error {
		r := mirrorReq(mExt(), 1, "received", map[string]any{"f_reference": "PO-1"}, t)
		edit(r)
		_, err := c.MirrorItem(ctx, connect.NewRequest(r))
		return err
	}
	invalid(t, "no request_id", try(c, func(r *kernelv1.MirrorItemRequest) { r.RequestId = "" }), "request_id")
	invalid(t, "no external_id", try(c, func(r *kernelv1.MirrorItemRequest) { r.ExternalId = "" }), "external_id")
	invalid(t, "an external_id too long", try(c, func(r *kernelv1.MirrorItemRequest) { r.ExternalId = strings.Repeat("x", 201) }), "external_id")
	invalid(t, "source_seq 0", try(c, func(r *kernelv1.MirrorItemRequest) { r.SourceSeq = 0 }), "source_seq")
	invalid(t, "no state", try(c, func(r *kernelv1.MirrorItemRequest) { r.State = "" }), "state")
	invalid(t, "a state the Type lacks", try(c, func(r *kernelv1.MirrorItemRequest) { r.State = "lost" }), "state")
	invalid(t, "a Type that is not mirrored", try(c, func(r *kernelv1.MirrorItemRequest) { r.Type = ticketV1 }), "type")
	invalid(t, "a field the Type lacks", try(c, func(r *kernelv1.MirrorItemRequest) {
		r.Fields = fields(t, map[string]any{"f_colour": "red"})
	}), "fields.f_colour")
	notFound(t, "another namespace", try(c, func(r *kernelv1.MirrorItemRequest) { r.Parent = "namespaces/globex" }))

	own, err := mAs(t, mirrorPrefx+"assistant", "").StartAgentSession(ctx, connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", ActingFor: "user:msam", Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList}))
	if err != nil {
		t.Fatalf("the assistant's own-token session: %v", err)
	}
	for name, who := range map[string]kernelv1connect.ItemServiceClient{
		"the user":                         mUser(t, "sam"),
		"a customer":                       mUser(t, "kim"),
		"the assistant, own-token session": mAs(t, mirrorPrefx+"assistant", own.Msg.Session.Id),
	} {
		apiError(t, name, try(who, func(*kernelv1.MirrorItemRequest) {}), connect.CodePermissionDenied, "NOT_ALLOWED")
	}
}

func TestMirrorAPI_AMirroredItem_NoOtherDoor(t *testing.T) {
	ctx := testCtx(t)
	c, _ := exchanged(t, "sam")
	it := mirrorOK(t, c, mirrorReq(mExt(), 1, "received", map[string]any{"f_reference": "PO-1"}, t)).Item
	for _, who := range []kernelv1connect.ItemServiceClient{mUser(t, "sam"), c} {
		_, err := who.UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{Name: it.Name, RequestId: newID(),
			Fields: fields(t, map[string]any{"f_reference": "PO-9"})}))
		apiError(t, "UpdateItem", err, connect.CodePermissionDenied, "NOT_ALLOWED")
		_, err = who.TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{Name: it.Name, RequestId: newID(), ToState: "shipped"}))
		apiError(t, "TransitionItem", err, connect.CodePermissionDenied, "NOT_ALLOWED")
		_, err = who.CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{Parent: "namespaces/acme", RequestId: newID(), Type: orderCase}))
		apiError(t, "CreateItem of order_case", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	}
}

// --- Reads ---

func TestMirrorAPI_History_TheAgentForItsUser_AndEachSourceSeq(t *testing.T) {
	c, _ := exchanged(t, "sam")
	ext := mExt()
	name := mirrorOK(t, c, mirrorReq(ext, 1, "received", map[string]any{"f_reference": "PO-1"}, t)).Item.Name
	mirrorOK(t, c, mirrorReq(ext, 4, "shipped", map[string]any{"f_reference": "PO-1"}, t))
	res, err := mUser(t, "sam").ListItemEvents(testCtx(t), connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: name}))
	if err != nil {
		t.Fatalf("ListItemEvents: %v", err)
	}
	evs := res.Msg.Events
	if len(evs) != 2 {
		t.Fatalf("events = %v, want 2", evs)
	}
	if evs[0].Kind != kernelv1.ItemEventKind_ITEM_EVENT_KIND_CREATED || evs[0].SourceSeq != 1 ||
		evs[1].Kind != kernelv1.ItemEventKind_ITEM_EVENT_KIND_MIRRORED || evs[1].SourceSeq != 4 ||
		evs[1].FromState != "received" || evs[1].ToState != "shipped" {
		t.Errorf("events = %v, want CREATED seq 1, then MIRRORED received -> shipped seq 4", evs)
	}
	for _, e := range evs {
		if e.Actor != theAgent || e.OnBehalfOf != "user:msam" {
			t.Errorf("event %d by %s for %s, want the assistant for msam", e.ItemSeq, e.Actor, e.OnBehalfOf)
		}
	}
}

func TestMirrorAPI_GetType_ShowsTheMirror(t *testing.T) {
	res, err := mUser(t, "sam").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: orderCase}))
	if err != nil {
		t.Fatalf("GetType: %v", err)
	}
	if m := res.Msg.Type.GetMirror(); m.GetBy() != theAgent || !m.GetState() || !m.GetOwnsAll() {
		t.Errorf("Type.mirror = %v, want {%s true true}", m, theAgent)
	}
	plain, err := mUser(t, "sam").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: ticketV1}))
	if err != nil {
		t.Fatalf("GetType ticket: %v", err)
	}
	if plain.Msg.Type.GetMirror() != nil {
		t.Errorf("ticket@1 shows a mirror: %v", plain.Msg.Type.GetMirror())
	}
}

func TestMirrorAPI_SearchByExternalID(t *testing.T) {
	c, _ := exchanged(t, "sam")
	ext := mExt()
	name := mirrorOK(t, c, mirrorReq(ext, 1, "received", map[string]any{"f_reference": "PO-1"}, t)).Item.Name
	res, err := mUser(t, "sam").SearchItems(testCtx(t), connect.NewRequest(&kernelv1.SearchItemsRequest{
		Parent: "namespaces/acme", Filter: &kernelv1.ItemFilter{ExternalId: ext}}))
	if err != nil {
		t.Fatalf("SearchItems: %v", err)
	}
	if len(res.Msg.Items) != 1 || res.Msg.Items[0].Name != name || res.Msg.Items[0].GetMirror().GetExternalId() != ext {
		t.Errorf("search by external_id = %v, want the one Item", res.Msg.Items)
	}
}

func TestMirrorAPI_ListChanges(t *testing.T) {
	ctx := testCtx(t)
	c, _ := exchanged(t, "sam")
	now, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme"}))
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	if len(now.Msg.Changes) != 0 || now.Msg.Next == "" {
		t.Fatalf("from now = %v, want no change and a cursor", now.Msg)
	}
	quiet, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", After: now.Msg.Next}))
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	// Other tests in acme may write meanwhile; nothing of this test's.
	w := mirrorOK(t, c, mirrorReq(mExt(), 1, "received", map[string]any{"f_reference": "PO-1"}, t))
	for _, ch := range quiet.Msg.Changes {
		if ch.Item.GetName() == w.Item.Name {
			t.Errorf("the change came before it was written")
		}
	}
	after, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", After: quiet.Msg.Next}))
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	i := slices.IndexFunc(after.Msg.Changes, func(ch *kernelv1.Change) bool { return ch.Item.GetName() == w.Item.Name })
	if i < 0 || after.Msg.Changes[i].CommitSeq != w.CommitSeq {
		t.Errorf("changes = %v, want the write, with its commit_seq %d", after.Msg.Changes, w.CommitSeq)
	}

	_, err = c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", After: "not-a-cursor"}))
	invalid(t, "a cursor never made", err, "after")
	_, err = mUser(t, "kim").ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme"}))
	apiError(t, "a customer", err, connect.CodePermissionDenied, "NOT_ALLOWED")
}
