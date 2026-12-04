// "Ask a person", step 4, through the client (the owner's answers at Phase
// A, 2026-12-03): a worker runs as a service, service:ask-worker, with its
// token alone. Dial takes an empty session and sends no session header;
// New takes WithVersions(3, 3), since question@3 and action_approval@3
// are the versions that name the service (existing callers stay on @1).
// One worker serves many people, and its follower hears every person who
// decides (ListChanges, mine: the Items the service created).
//
// The service's token lives in a server of its own (svcServer), on this
// package's kernel, so main_test.go's tokens stay as they are.
package askperson_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
	"github.com/francoisnyc/work-kernel/pkg/askperson/askworkflow"
)

const askWorker = "service:ask-worker"

var svcTokens = []devtoken.Token{
	{Name: "ask-worker", Token: "tok-ask-worker", Principal: askWorker, Namespace: ns, DisplayName: "Ask worker"},
	{Name: "ana", Token: "tok-ana", Principal: "user:ana", Namespace: ns},
	{Name: "bob", Token: "tok-bob", Principal: "user:bob", Namespace: ns},
}

var (
	svcOnce sync.Once
	svcSrv  *httptest.Server
)

// svcServer is the API with the service's token, on this package's kernel.
func svcServer() *httptest.Server {
	svcOnce.Do(func() {
		path, handler := api.NewHandler(k, api.Options{Tokens: svcTokens})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		svcSrv = httptest.NewUnstartedServer(mux)
		svcSrv.EnableHTTP2 = true
		svcSrv.StartTLS()
	})
	return svcSrv
}

// workerClient is the package's client as a service's worker builds it:
// Dial with the service's token and no session, asking with @5.
func workerClient(t *testing.T) *askperson.Client {
	t.Helper()
	s := svcServer()
	return askperson.New(askperson.Dial(s.Client(), s.URL, "tok-ask-worker", "", connect.WithProtoJSON()), ns,
		askperson.WithVersions(5, 5))
}

// svcUser is a person on svcServer.
func svcUser(token string) kernelv1connect.ItemServiceClient {
	s := svcServer()
	return askperson.Dial(s.Client(), s.URL, token, "", connect.WithProtoJSON())
}

func svcItem(t *testing.T, name string) *kernelv1.Item {
	t.Helper()
	res, err := svcUser("tok-ask-worker").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	if err != nil {
		t.Fatalf("GetItem %s as the service that asked: %v", name, err)
	}
	return res.Msg.Item
}

// --- Dial and New, without a kernel ---

// Dial with an empty session sends no session header at all (a service's
// token is the credential alone), and still sends the token.
func TestDial_AnEmptySessionSendsNoSessionHeader(t *testing.T) {
	var got http.Header
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		http.Error(w, "no", http.StatusNotFound)
	}))
	defer s.Close()
	c := askperson.Dial(s.Client(), s.URL, "tok-ask-worker", "")
	_, _ = c.GetItem(context.Background(), connect.NewRequest(&kernelv1.GetItemRequest{Name: "namespaces/acme/items/x"}))
	if got == nil {
		t.Fatal("the server heard nothing")
	}
	if _, sent := got[http.CanonicalHeaderKey(askperson.AgentSessionHeader)]; sent {
		t.Errorf("headers %v: an empty session sent %s", got, askperson.AgentSessionHeader)
	}
	if a := got.Get("Authorization"); a != "Bearer tok-ask-worker" {
		t.Errorf("Authorization = %q, want the service's token", a)
	}
}

// recorder is a Kernel that records what CreateItem was asked.
type recorder struct {
	askperson.Kernel
	types []string
}

func (r *recorder) CreateItem(_ context.Context, req *connect.Request[kernelv1.CreateItemRequest]) (*connect.Response[kernelv1.CreateItemResponse], error) {
	r.types = append(r.types, req.Msg.Type)
	return connect.NewResponse(&kernelv1.CreateItemResponse{Item: &kernelv1.Item{Name: "namespaces/acme/items/x"}}), nil
}

func TestNew_WithVersions_AsksWithThoseVersions(t *testing.T) {
	r := &recorder{}
	c := askperson.New(r, "acme", askperson.WithVersions(3, 3))
	if _, err := c.AskQuestion(context.Background(), "k1", question()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AskApproval(context.Background(), "k2", approval()); err != nil {
		t.Fatal(err)
	}
	want := []string{"namespaces/acme/types/question/versions/3", "namespaces/acme/types/action_approval/versions/3"}
	if len(r.types) != 2 || r.types[0] != want[0] || r.types[1] != want[1] {
		t.Errorf("asked with %v, want %v", r.types, want)
	}
}

func TestNew_WithoutOptions_AsksWithVersion5(t *testing.T) {
	r := &recorder{}
	c := askperson.New(r, "acme")
	_, _ = c.AskQuestion(context.Background(), "k1", question())
	_, _ = c.AskApproval(context.Background(), "k2", approval())
	want := []string{"namespaces/acme/types/question/versions/5", "namespaces/acme/types/action_approval/versions/5"}
	if len(r.types) != 2 || r.types[0] != want[0] || r.types[1] != want[1] {
		t.Errorf("asked with %v, want %v", r.types, want)
	}
}

// --- Against the kernel ---

func TestService_AsksAsItself_AndReadsTheAnswer(t *testing.T) {
	w := workerClient(t)
	q, err := w.AskQuestion(testCtx(t), askperson.RequestID(key(), "ship"), question())
	if err != nil {
		t.Fatalf("the service asks ana: %v", err)
	}
	if it := svcItem(t, q); it.Creator != askWorker || it.CreatorOnBehalfOf != "" || it.Type != "namespaces/acme/types/question/versions/5" {
		t.Errorf("the question: creator %q for %q, type %s; want %s for nobody, question@5", it.Creator, it.CreatorOnBehalfOf, it.Type, askWorker)
	}
	if err := move(t, svcUser("tok-ana"), q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	a, err := w.ReadAnswer(testCtx(t), q)
	if err != nil || a.Outcome != askperson.Answered || a.Text != "yes" {
		t.Errorf("ReadAnswer = %+v, %v; want Answered yes", a, err)
	}
}

func TestService_OneWorkerServesManyPeople(t *testing.T) {
	w := workerClient(t)
	from, err := w.Changes(testCtx(t), "", 0)
	if err != nil {
		t.Fatalf("Changes from now: %v", err)
	}
	toAna := question()
	toBob := question()
	toBob.To = "user:bob"
	qa, err := w.AskQuestion(testCtx(t), askperson.RequestID(key(), "ana"), toAna)
	if err != nil {
		t.Fatalf("ask ana: %v", err)
	}
	qb, err := w.AskQuestion(testCtx(t), askperson.RequestID(key(), "bob"), toBob)
	if err != nil {
		t.Fatalf("ask bob: %v", err)
	}
	ap, err := w.AskApproval(testCtx(t), askperson.RequestID(key(), "refund"), approval())
	if err != nil {
		t.Fatalf("ask for an approval: %v", err)
	}
	if err := move(t, svcUser("tok-ana"), qa, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	if err := move(t, svcUser("tok-bob"), qb, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	if err := move(t, svcUser("tok-bob"), ap, "approved",
		map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"}); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	res, err := w.Changes(testCtx(t), from.Next, 0)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	got := map[string]string{}
	for _, c := range res.Changes {
		got[c.Item.GetName()] = c.Item.GetState()
	}
	if got[qa] != "answered" || got[qb] != "answered" || got[ap] != "approved" || len(got) != 3 {
		t.Errorf("changes = %v, want ana's and bob's answers and bob's approval, and nothing of its own", got)
	}
	d, err := w.ReadDecision(testCtx(t), ap)
	if err != nil || !d.Approved() || d.Amount != 500 {
		t.Errorf("ReadDecision = %+v, %v; want approved, 500", d, err)
	}
}

func TestService_WithdrawsItsOwn_AndAReplayFindsTheSameItem(t *testing.T) {
	w := workerClient(t)
	rid := askperson.RequestID(key(), "ship")
	q, err := w.AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	again, err := workerClient(t).AskQuestion(testCtx(t), rid, question())
	if err != nil || again != q {
		t.Errorf("a restarted worker asks again: %q, %v; want %q", again, err, q)
	}
	if err := w.Withdraw(testCtx(t), rid+":withdraw", q); err != nil {
		t.Fatalf("the service withdraws its question: %v", err)
	}
	if a, err := w.ReadAnswer(testCtx(t), q); err != nil || a.Outcome != askperson.Withdrawn {
		t.Errorf("after the withdrawal: %+v, %v; want Withdrawn", a, err)
	}
}

// --- End to end: a workflow asks as the service ---

func svcE2EQuestion(ctx workflow.Context, pause string, to string) (askperson.Answer, error) {
	q := question()
	q.To = to
	return askworkflow.Question(ctx, pause, q, askworkflow.Options{})
}

func TestEndToEnd_AWorkflowAsksAsAService_AnaAnswers(t *testing.T) {
	wfID := key()
	c := workerClient(t)
	acts := &askworkflow.Activities{Client: c}
	start, err := acts.Poll(testCtx(t), "")
	if err != nil {
		t.Fatalf("the follower's first poll: %v", err)
	}
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	e.SetTestTimeout(time.Minute)
	askworkflow.Register(e, c)
	e.RegisterWorkflow(svcE2EQuestion)
	e.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: wfID})
	e.RegisterDelayedCallback(func() {
		q, err := c.AskQuestion(testCtx(t), askperson.RequestID(wfID, "ship"), func() askperson.Question {
			q := question()
			q.To = "user:ana"
			return q
		}())
		if err != nil {
			t.Errorf("find the question: %v", err)
			return
		}
		if it := svcItem(t, q); it.Creator != askWorker {
			t.Errorf("the workflow's question was created by %q, want %s", it.Creator, askWorker)
		}
		if err := move(t, svcUser("tok-ana"), q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
			t.Errorf("ana answers: %v", err)
			return
		}
		follow(t, e, acts, start.Next)
	}, time.Hour)
	e.ExecuteWorkflow(svcE2EQuestion, "ship", "user:ana")
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var a askperson.Answer
	if err := e.GetWorkflowResult(&a); err != nil {
		t.Fatalf("result: %v", err)
	}
	if a.Outcome != askperson.Answered || a.Text != "yes" {
		t.Errorf("answer = %+v, want Answered yes", a)
	}
}
