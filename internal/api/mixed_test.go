// API tests for a mixed mirrored Item (Items mirrored from a workflow,
// Phase M), on order_review@1 of types/: the assistant owns the order's
// record and moves it by its mirror moves; an approver decides.
//
// They run on a server of their own (mixedTokens, mixedGrants), so that
// the shared tokens and the Phase B mirror tests' stay as they are.
//
// Negative first:
//
//   - MirrorItem: a field the mirror does not own is INVALID_ARGUMENT at
//     fields.<id>; a state where the Type owns it, at state.
//   - UpdateItem of an owned field by a person: FIELD_NOT_WRITABLE.
//   - TransitionItem: the assistant's people's move, a person's mirror
//     move, the requester approving: NOT_ALLOWED. A move on an etag read
//     before a mirror write: STALE.
//   - ListChanges: wait_seconds above 30 is INVALID_ARGUMENT.
//
// Then: Type.mirror shows the list and whose the state is; the review
// end to end; ListChanges with mine and skip_own gives the approver's
// decision, and only it.
package api_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

const (
	orderReview = "namespaces/acme/types/order_review/versions/1"
	mixedPrefx  = "tok-x-"
)

var mixedTokens = []devtoken.Token{
	// xsam is an approver too: except: [creator] is what refuses him.
	{Name: "x-sam", Token: mixedPrefx + "sam", Principal: "user:xsam", Namespace: "acme", Roles: []string{"approver"}},
	{Name: "x-bob", Token: mixedPrefx + "bob", Principal: "user:xbob", Namespace: "acme", Roles: []string{"approver"}},
	{Name: "x-ana", Token: mixedPrefx + "ana", Principal: "user:xana", Namespace: "acme"},
}

var mixedGrants = []devtoken.Grant{
	{Agent: theAgent, User: "user:xsam", Namespace: "acme", Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList},
	{Agent: theAgent, User: "user:xana", Namespace: "acme", Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList},
}

var (
	mixedSrvOnce sync.Once
	mixedSrv     *httptest.Server
)

func mixedServer(t *testing.T) *httptest.Server {
	t.Helper()
	mixedSrvOnce.Do(func() {
		path, handler := api.NewHandler(k, api.Options{Tokens: mixedTokens, Grants: mixedGrants, SearchWait: searchWait})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		mixedSrv = httptest.NewUnstartedServer(mux)
		mixedSrv.EnableHTTP2 = true
		mixedSrv.StartTLS()
	})
	// The roles the tokens name, as the server's start gives them.
	for _, tk := range mixedTokens {
		for _, r := range tk.Roles {
			if _, err := pool.Exec(testCtx(t), `insert into principal_roles (namespace_id, principal, role)
				values ('acme', $1, $2) on conflict do nothing`, tk.Principal, r); err != nil {
				t.Fatalf("grant %s to %s: %v", r, tk.Principal, err)
			}
		}
	}
	return mixedSrv
}

func xAs(t *testing.T, token string) kernelv1connect.ItemServiceClient {
	t.Helper()
	s := mixedServer(t)
	return kernelv1connect.NewItemServiceClient(s.Client(), s.URL, connect.WithProtoJSON(), bearer(token))
}

func xUser(t *testing.T, name string) kernelv1connect.ItemServiceClient {
	t.Helper()
	return xAs(t, mixedPrefx+name)
}

// xAssistant is the assistant acting for the user, by the token exchange.
func xAssistant(t *testing.T, user string) kernelv1connect.ItemServiceClient {
	t.Helper()
	res, err := xUser(t, user).StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", Agent: theAgent, Scopes: []string{"namespaces/acme"}, Powers: mirrorPowerList,
	}))
	if err != nil {
		t.Fatalf("the exchange, as %s: %v", user, err)
	}
	return xAs(t, res.Msg.Session.GetToken())
}

func reviewReq(ext string, seq int64, f map[string]any, t *testing.T) *kernelv1.MirrorItemRequest {
	return &kernelv1.MirrorItemRequest{Parent: "namespaces/acme", RequestId: newID(), Type: orderReview,
		ExternalId: ext, SourceSeq: seq, Fields: fields(t, f)}
}

// xOrder mirrors a new order for xsam and returns the Item.
func xOrder(t *testing.T, c kernelv1connect.ItemServiceClient) *kernelv1.Item {
	t.Helper()
	return mirrorOK(t, c, reviewReq(mExt(), 1, map[string]any{"f_reference": "PO-1", "f_total": "900", "f_carrier": "post"}, t)).Item
}

func xMove(t *testing.T, c kernelv1connect.ItemServiceClient, it *kernelv1.Item, to, etag string, f map[string]any) (*kernelv1.TransitionItemResponse, error) {
	t.Helper()
	r := &kernelv1.TransitionItemRequest{Name: it.Name, RequestId: newID(), ToState: to, Etag: etag}
	if f != nil {
		r.Fields = fields(t, f)
	}
	res, err := c.TransitionItem(testCtx(t), connect.NewRequest(r))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// --- Negative ---

func TestMixedAPI_MirrorItem_Refusals(t *testing.T) {
	c := xAssistant(t, "sam")
	_, err := c.MirrorItem(testCtx(t), connect.NewRequest(reviewReq(mExt(), 1,
		map[string]any{"f_reference": "PO-1", "f_reason": "mine to decide"}, t)))
	invalid(t, "the approver's field in the record", err, "fields.f_reason")
	r := reviewReq(mExt(), 1, map[string]any{"f_reference": "PO-1"}, t)
	r.State = "picking"
	_, err = c.MirrorItem(testCtx(t), connect.NewRequest(r))
	invalid(t, "a state where the Type owns it", err, "state")
}

func TestMixedAPI_UpdateItem_APersonNamingAnOwnedField(t *testing.T) {
	it := xOrder(t, xAssistant(t, "sam"))
	_, err := xUser(t, "bob").UpdateItem(testCtx(t), connect.NewRequest(&kernelv1.UpdateItemRequest{Name: it.Name, RequestId: newID(),
		Fields: fields(t, map[string]any{"f_total": "1"})}))
	apiError(t, "bob writes f_total", err, connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")
}

func TestMixedAPI_TransitionItem_Refusals(t *testing.T) {
	c := xAssistant(t, "sam")
	it := xOrder(t, c)
	_, err := xMove(t, xUser(t, "bob"), it, "review", "", nil)
	apiError(t, "bob makes the mirror's move", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	if _, err := xMove(t, c, it, "review", "", nil); err != nil {
		t.Fatalf("the assistant's move to review: %v", err)
	}
	_, err = xMove(t, c, it, "picking", "", nil)
	apiError(t, "the assistant approves", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	_, err = xMove(t, xUser(t, "sam"), it, "picking", "", nil)
	apiError(t, "sam approves his own order", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	_, err = xMove(t, xAssistant(t, "ana"), it, "canceled", "", nil)
	if err == nil {
		t.Errorf("the assistant for ana moves xsam's order: applied, want refused")
	}
}

func TestMixedAPI_AnApprovalReadBeforeAMirrorWrite_IsStale(t *testing.T) {
	c := xAssistant(t, "sam")
	it := xOrder(t, c)
	moved, err := xMove(t, c, it, "review", "", nil)
	if err != nil {
		t.Fatalf("the assistant's move to review: %v", err)
	}
	read := moved.Item.Etag
	mirrorOK(t, c, reviewReq(it.Mirror.ExternalId, 2, map[string]any{"f_reference": "PO-1", "f_total": "5000", "f_carrier": "post"}, t))
	_, err = xMove(t, xUser(t, "bob"), it, "picking", read, nil)
	apiError(t, "bob approves on the old etag", err, connect.CodeAborted, "STALE")
}

func TestMixedAPI_ListChanges_AWaitAbove30_IsRefused(t *testing.T) {
	_, err := xAssistant(t, "sam").ListChanges(testCtx(t), connect.NewRequest(&kernelv1.ListChangesRequest{
		Parent: "namespaces/acme", Mine: true, SkipOwn: true, WaitSeconds: 31}))
	invalid(t, "wait_seconds 31", err, "wait_seconds")
}

// --- What works ---

func TestMixedAPI_GetType_ShowsTheList_AndWhoseTheStateIs(t *testing.T) {
	res, err := xUser(t, "bob").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: orderReview}))
	if err != nil {
		t.Fatalf("GetType: %v", err)
	}
	m := res.Msg.Type.GetMirror()
	if m.GetBy() != theAgent || m.GetState() || m.GetOwnsAll() ||
		!slices.Equal(m.GetOwns(), []string{"f_reference", "f_total", "f_carrier"}) {
		t.Errorf("Type.mirror = %v, want the assistant's, the Type's state, owns [f_reference f_total f_carrier]", m)
	}
}

func TestMixedAPI_TheReview_AndTheFollowerHearsTheDecision(t *testing.T) {
	ctx := testCtx(t)
	c := xAssistant(t, "sam")
	it := xOrder(t, c)
	if _, err := xMove(t, c, it, "review", "", nil); err != nil {
		t.Fatalf("the assistant's move to review: %v", err)
	}
	from, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", Mine: true, SkipOwn: true}))
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	// The assistant's own write gives nothing.
	mirrorOK(t, c, reviewReq(it.Mirror.ExternalId, 2, map[string]any{"f_reference": "PO-1", "f_total": "950", "f_carrier": "post"}, t))
	quiet, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", After: from.Msg.Next,
		Mine: true, SkipOwn: true}))
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	if len(quiet.Msg.Changes) != 0 {
		t.Errorf("after its own write: %v, want nothing", quiet.Msg.Changes)
	}
	if _, err := xMove(t, xUser(t, "bob"), it, "rejected", "", map[string]any{"f_reason": "over budget"}); err != nil {
		t.Fatalf("bob rejects: %v", err)
	}
	heard, err := c.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", After: quiet.Msg.Next,
		Mine: true, SkipOwn: true, WaitSeconds: 5}))
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	if len(heard.Msg.Changes) != 1 || heard.Msg.Changes[0].Item.Name != it.Name || heard.Msg.Changes[0].Item.State != "rejected" {
		t.Errorf("changes = %v, want the order, rejected", heard.Msg.Changes)
	}
}
