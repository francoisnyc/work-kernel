// Tests for the sample workflow under Temporal's testsuite, against a fake
// kernel that keeps MirrorItem's rules: a request_id answers as first, a
// source_seq not greater than the last applied is SUPERSEDED.
//
//   - Each update is one write, numbered 1, 2, 3, with request_id
//     <workflow ID>:<n>.
//   - A write that lands after a newer one (an early attempt, an older
//     run) is SUPERSEDED, and the workflow counts it a success: the kernel
//     keeps the newer record.
//   - Any other refusal fails the activity for good, with no retry.
//   - Continue-As-New carries the counter: the next run goes on from it.
package mirror_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/examples/mirror"
	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// fakeKernel keeps, per external ID, the last source_seq applied and the
// state, and each request_id's first answer.
type fakeKernel struct {
	mu      sync.Mutex
	last    map[string]int64
	state   map[string]string
	answers map[string]*kernelv1.MirrorItemResponse
	calls   []string // request IDs, in the order they came
	refuse  error    // when set, every call fails with it
}

func newFake() *fakeKernel {
	return &fakeKernel{last: map[string]int64{}, state: map[string]string{}, answers: map[string]*kernelv1.MirrorItemResponse{}}
}

func (f *fakeKernel) MirrorItem(_ context.Context, req *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := req.Msg
	f.calls = append(f.calls, m.RequestId)
	if f.refuse != nil {
		return nil, f.refuse
	}
	if a, ok := f.answers[m.RequestId]; ok {
		return connect.NewResponse(a), nil
	}
	out := &kernelv1.MirrorItemResponse{Outcome: kernelv1.MirrorOutcome_MIRROR_OUTCOME_SUPERSEDED}
	if m.SourceSeq > f.last[m.ExternalId] {
		f.last[m.ExternalId], f.state[m.ExternalId] = m.SourceSeq, m.State
		out.Outcome = kernelv1.MirrorOutcome_MIRROR_OUTCOME_APPLIED
	}
	f.answers[m.RequestId] = out
	return connect.NewResponse(out), nil
}

// workflowID is every test run's workflow ID.
const workflowID = "order-o1"

func env(t *testing.T, f *fakeKernel) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	e.RegisterWorkflow(mirror.OrderWorkflow)
	e.RegisterActivity(&mirror.Activities{Kernel: f, Parent: "namespaces/acme", Type: "namespaces/acme/types/order_case/versions/1"})
	e.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: workflowID})
	return e
}

func updates(id string, states ...string) []mirror.Order {
	var out []mirror.Order
	for _, s := range states {
		out = append(out, mirror.Order{ID: id, Reference: "PO-1", State: s})
	}
	return out
}

func TestRequestID_IsTheWorkflowAndTheNumber(t *testing.T) {
	if got := mirror.RequestID("order-42", 7); got != "order-42:7" {
		t.Errorf("RequestID = %q, want order-42:7", got)
	}
}

func TestOrderWorkflow_MirrorsEachUpdateInOrder(t *testing.T) {
	f := newFake()
	e := env(t, f)
	e.ExecuteWorkflow(mirror.OrderWorkflow, mirror.OrderInput{Updates: updates("o1", "received", "picking", "shipped")})
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var seq int64
	if err := e.GetWorkflowResult(&seq); err != nil || seq != 3 {
		t.Errorf("result = %d, %v; want the last source_seq, 3", seq, err)
	}
	if f.last["o1"] != 3 || f.state["o1"] != "shipped" {
		t.Errorf("kernel holds seq %d in %s, want 3 in shipped", f.last["o1"], f.state["o1"])
	}
	id := workflowID
	want := []string{id + ":1", id + ":2", id + ":3"}
	if !slices.Equal(f.calls, want) {
		t.Errorf("request IDs = %v, want %v", f.calls, want)
	}
}

func TestOrderWorkflow_AWriteLandingAfterANewerOne_IsSuccess(t *testing.T) {
	// A newer write already landed (seq 5, from a later run): this run's
	// early writes are superseded, and that is success.
	f := newFake()
	f.last["o1"], f.state["o1"] = 5, "shipped"
	e := env(t, f)
	e.ExecuteWorkflow(mirror.OrderWorkflow, mirror.OrderInput{Updates: updates("o1", "received", "picking")})
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v; SUPERSEDED must be success", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	if f.last["o1"] != 5 || f.state["o1"] != "shipped" {
		t.Errorf("kernel holds seq %d in %s, want the newer record kept (5, shipped)", f.last["o1"], f.state["o1"])
	}
	if len(f.calls) != 2 {
		t.Errorf("calls = %v, want one per update, none retried", f.calls)
	}
}

func TestMirrorOrder_ARetriedAttempt_IsOneWrite(t *testing.T) {
	f := newFake()
	a := &mirror.Activities{Kernel: f, Parent: "namespaces/acme", Type: "namespaces/acme/types/order_case/versions/1"}
	in := mirror.MirrorInput{WorkflowID: "wf-1", SourceSeq: 1, Order: mirror.Order{ID: "o1", State: "received"}}
	first, err := a.MirrorOrder(context.Background(), in)
	if err != nil {
		t.Fatalf("first attempt: %v", err)
	}
	f.last["o1"] = 9 // a newer write landed meanwhile
	again, err := a.MirrorOrder(context.Background(), in)
	if err != nil || again != first || first != mirror.Applied {
		t.Errorf("retry = %q, %v; want the first answer %q", again, err, mirror.Applied)
	}
}

func TestOrderWorkflow_ARefusal_IsNotRetried(t *testing.T) {
	f := newFake()
	f.refuse = connect.NewError(connect.CodePermissionDenied, errors.New("not allowed"))
	e := env(t, f)
	e.ExecuteWorkflow(mirror.OrderWorkflow, mirror.OrderInput{Updates: updates("o1", "received")})
	err := e.GetWorkflowError()
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || !app.NonRetryable() {
		t.Errorf("workflow error = %v, want a non-retryable application error", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("calls = %d, want 1: a refusal is a bug to see, not to retry", len(f.calls))
	}
}

func TestOrderWorkflow_ContinueAsNew_CarriesTheCounter(t *testing.T) {
	f := newFake()
	e := env(t, f)
	e.ExecuteWorkflow(mirror.OrderWorkflow, mirror.OrderInput{Seq: 4, MaxPerRun: 2, Updates: updates("o1", "received", "picking", "shipped")})
	err := e.GetWorkflowError()
	var can *workflow.ContinueAsNewError
	if !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want Continue-As-New after 2 writes", err)
	}
	id := workflowID
	if want := []string{id + ":5", id + ":6"}; !slices.Equal(f.calls, want) {
		t.Errorf("request IDs = %v, want %v: the run goes on from the carried counter", f.calls, want)
	}
	var next mirror.OrderInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatalf("decode the next run's input: %v", err)
	}
	if next.Seq != 6 || len(next.Updates) != 1 || next.Updates[0].State != "shipped" {
		t.Errorf("next run = seq %d with %v, want seq 6 and the update left (shipped)", next.Seq, next.Updates)
	}
}
