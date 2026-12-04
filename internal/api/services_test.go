// Tests for "Ask a person", step 4 through the API (the owner's answers at
// Phase A, 2026-12-03): a service, service:<id>, signs in with its token
// alone: no session, no grant, no powers. A session header with its token
// is INVALID_ARGUMENT; it never starts or exchanges a session. Closed by
// default: it creates only Types that name it, reads only what it created,
// and never decides. Its writes show in the history as actor =
// service:<id>, for nobody.
//
// The service's token lives in a server of its own (svcServer), on the
// same kernel, so the token lists of main_test.go stay as they are.
package api_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

const (
	svcQuestionV2 = "namespaces/acme/types/question/versions/2"
	svcQuestionV3 = "namespaces/acme/types/question/versions/5"
	svcApprovalV3 = "namespaces/acme/types/action_approval/versions/5"
)

var svcTokens = []devtoken.Token{
	{Name: "ask-worker", Token: "tok-ask-worker", Principal: "service:ask-worker", Namespace: "acme", DisplayName: "Ask worker"},
	{Name: "ana", Token: "tok-ana", Principal: "user:ana", Namespace: "acme"},
	{Name: "bob", Token: "tok-bob", Principal: "user:bob", Namespace: "acme"},
}

var (
	svcOnce sync.Once
	svcSrv  *httptest.Server
)

// svcServer is the API with the service's token, on the tests' kernel.
// It is closed with the process.
func svcServer() *httptest.Server {
	svcOnce.Do(func() {
		path, handler := api.NewHandler(watched, api.Options{Tokens: svcTokens, SearchWait: searchWait})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		svcSrv = httptest.NewUnstartedServer(mux)
		svcSrv.EnableHTTP2 = true
		svcSrv.StartTLS()
	})
	return svcSrv
}

// svcAs calls svcServer with a token, sending session in the
// Pli-Agent-Session header when it is not empty.
func svcAs(token, session string) kernelv1connect.ItemServiceClient {
	s := svcServer()
	return kernelv1connect.NewItemServiceClient(s.Client(), s.URL, connect.WithProtoJSON(), bearer(token), sessionHeader(session))
}

func svcCreate(t *testing.T, c kernelv1connect.ItemServiceClient, typ string, f map[string]any) (*kernelv1.CreateItemResponse, error) {
	t.Helper()
	res, err := c.CreateItem(testCtx(t), connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: typ, Fields: fields(t, f)}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func svcMove(t *testing.T, c kernelv1connect.ItemServiceClient, name, to string, f map[string]any) error {
	t.Helper()
	r := &kernelv1.TransitionItemRequest{Name: name, RequestId: newID(), ToState: to}
	if f != nil {
		r.Fields = fields(t, f)
	}
	_, err := c.TransitionItem(testCtx(t), connect.NewRequest(r))
	return err
}

func svcAsk(to string) map[string]any {
	return map[string]any{"f_question": "Ship the hotfix tonight?", "f_choices": []any{"yes", "no"}, "f_to": to}
}

// --- Negative first ---

func TestServiceAPI_ASessionHeaderIsRefused(t *testing.T) {
	_, err := svcAs("tok-ask-worker", "s-1").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: svcQuestionV3}))
	ce := apiError(t, "a service's token with a session header", err, connect.CodeInvalidArgument, "INVALID_REQUEST")
	if info := errorInfo(t, ce); info == nil || info.Metadata["header"] != api.AgentSessionHeader {
		t.Errorf("metadata %v, want header = %s", info.GetMetadata(), api.AgentSessionHeader)
	}
}

func TestServiceAPI_NeverStartsOrExchangesASession(t *testing.T) {
	c := svcAs("tok-ask-worker", "")
	_, err := c.StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", Scopes: []string{"namespaces/acme"}, Powers: []string{"read"}}))
	malformed(t, "a service starts a session", err)
	_, err = c.StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", Agent: "agent:assistant", Scopes: []string{"namespaces/acme"}, Powers: []string{"read"}}))
	invalid(t, "a service exchanges its token for an agent's session", err, "agent")
}

func TestServiceAPI_CreatesOnlyWhatATypeNamesItFor(t *testing.T) {
	_, err := svcCreate(t, svcAs("tok-ask-worker", ""), svcQuestionV2, svcAsk("user:ana"))
	apiError(t, "the service asks with question@2", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	_, err = svcCreate(t, svcAs("tok-ask-worker", ""), ticketV1, map[string]any{"f_title": "t"})
	apiError(t, "the service creates a ticket", err, connect.CodePermissionDenied, "NOT_ALLOWED")
}

func TestServiceAPI_OthersItemsDoNotExistForIt(t *testing.T) {
	anas, err := svcCreate(t, svcAs("tok-ana", ""), svcQuestionV3, svcAsk("user:bob"))
	if err != nil {
		t.Fatalf("ana asks: %v", err)
	}
	_, err = svcAs("tok-ask-worker", "").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: anas.Item.Name}))
	notFound(t, "the service reads ana's question", err)
	_, err = svcAs("tok-ask-worker", "").ListItemEvents(testCtx(t), connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: anas.Item.Name}))
	notFound(t, "the service reads ana's question's history", err)
	notFound(t, "the service withdraws ana's question", svcMove(t, svcAs("tok-ask-worker", ""), anas.Item.Name, "withdrawn", nil))
}

func TestServiceAPI_NeverDecides(t *testing.T) {
	q, err := svcCreate(t, svcAs("tok-ask-worker", ""), svcQuestionV3, svcAsk("service:ask-worker"))
	if err != nil {
		t.Fatalf("the service asks itself: %v", err)
	}
	apiError(t, "the service answers its own question", svcMove(t, svcAs("tok-ask-worker", ""), q.Item.Name, "answered",
		map[string]any{"f_answer": "yes"}), connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")
	a, err := svcCreate(t, svcAs("tok-ask-worker", ""), svcApprovalV3,
		map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": "5000"})
	if err != nil {
		t.Fatalf("the service asks for an approval: %v", err)
	}
	if err := svcMove(t, svcAs("tok-ask-worker", ""), a.Item.Name, "approved",
		map[string]any{"f_approved_target": "order 42", "f_approved_amount": "5000"}); err == nil {
		t.Errorf("the service approves its own request: no error")
	}
}

// --- It asks, a person answers, it hears ---

func TestServiceAPI_AsksAsItself_APersonAnswers_ItHears(t *testing.T) {
	svc := svcAs("tok-ask-worker", "")
	ctx := testCtx(t)
	from, err := svc.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", Mine: true, SkipOwn: true}))
	if err != nil {
		t.Fatalf("ListChanges from now, as the service: %v", err)
	}
	q, err := svcCreate(t, svc, svcQuestionV3, svcAsk("user:ana"))
	if err != nil {
		t.Fatalf("the service asks ana: %v", err)
	}
	if q.CommitSeq <= 0 || q.Item.Creator != "service:ask-worker" || q.Item.CreatorOnBehalfOf != "" {
		t.Errorf("created: commit_seq %d, creator %q for %q; want > 0, service:ask-worker for nobody",
			q.CommitSeq, q.Item.Creator, q.Item.CreatorOnBehalfOf)
	}
	ev, err := svcAs("tok-ana", "").ListItemEvents(ctx, connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: q.Item.Name}))
	if err != nil || len(ev.Msg.Events) == 0 {
		t.Fatalf("ana, the person asked, reads the history: %v", err)
	}
	if e := ev.Msg.Events[0]; e.Actor != "service:ask-worker" || e.OnBehalfOf != "" {
		t.Errorf("history: actor %q for %q, want service:ask-worker for nobody", e.Actor, e.OnBehalfOf)
	}
	if err := svcMove(t, svcAs("tok-ana", ""), q.Item.Name, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	ch, err := svc.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme",
		After: from.Msg.Next, Mine: true, SkipOwn: true}))
	if err != nil {
		t.Fatalf("ListChanges as the service: %v", err)
	}
	if len(ch.Msg.Changes) != 1 || ch.Msg.Changes[0].Item.Name != q.Item.Name || ch.Msg.Changes[0].Item.State != "answered" {
		t.Errorf("changes = %v, want the question, answered", ch.Msg.Changes)
	}
	got, err := svc.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: q.Item.Name}))
	if err != nil || got.Msg.Item.Fields.GetFields()["f_answer"].GetStringValue() != "yes" {
		t.Errorf("the service reads the answer: %v, %v", got, err)
	}
	if err := svcMove(t, svc, q.Item.Name, "withdrawn", nil); err == nil {
		t.Errorf("the service withdraws an answered question: no error")
	}
}

func TestServiceAPI_WithdrawsItsOwn(t *testing.T) {
	svc := svcAs("tok-ask-worker", "")
	q, err := svcCreate(t, svc, svcQuestionV3, svcAsk("user:bob"))
	if err != nil {
		t.Fatalf("the service asks bob: %v", err)
	}
	if err := svcMove(t, svcAs("tok-bob", ""), q.Item.Name, "withdrawn", nil); err == nil {
		t.Errorf("bob withdraws the service's question: no error")
	}
	if err := svcMove(t, svc, q.Item.Name, "withdrawn", nil); err != nil {
		t.Errorf("the service withdraws its question: %v", err)
	}
}
