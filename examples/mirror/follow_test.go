// Tests for the sample's Phase M half under Temporal's testsuite
// (acceptance 11), against a fake kernel.
//
// The follower:
//
//   - asks for its own Items that someone else changed (mine, skip_own),
//     waiting PollWait seconds, from the cursor it was given;
//   - signals the workflow that follows each Item, by its external ID;
//   - moves the cursor on only after the signals are sent, and carries it
//     across Continue-As-New;
//   - drops a signal to a workflow that has finished, and goes on.
//
// The review:
//
//   - an order over the limit goes to review and waits; approved
//     (picking), it ships; rejected, it stops; a duplicate or older signal
//     is ignored;
//   - an order under the limit goes straight to picking and ships;
//   - every write, mirror or move, is numbered from one counter, so a
//     retried activity is one write.
package mirror_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/examples/mirror"
	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// anything is testify's mock.Anything, which the testsuite's mocks take;
// spelled out so the sample does not import testify itself.
const anything = "mock.Anything"

const itemName = "namespaces/acme/items/0190a000-0000-7000-8000-000000000001"

// reviewKernel is a fake of the three calls: it keeps the moves and the
// mirror writes, each request_id answered once, and serves ListChanges
// pages by cursor.
type reviewKernel struct {
	mu      sync.Mutex
	writes  []string // request IDs of applied writes, mirror and move, in order
	moves   []string // the states moved to
	seen    map[string]bool
	pages   map[string]*kernelv1.ListChangesResponse // by the cursor asked from
	asked   []*kernelv1.ListChangesRequest
	refuses map[string]error // a move to this state fails with this
}

func newReviewKernel() *reviewKernel {
	return &reviewKernel{seen: map[string]bool{}, pages: map[string]*kernelv1.ListChangesResponse{}, refuses: map[string]error{}}
}

func (f *reviewKernel) MirrorItem(_ context.Context, req *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.seen[req.Msg.RequestId] {
		f.seen[req.Msg.RequestId] = true
		f.writes = append(f.writes, req.Msg.RequestId)
	}
	return connect.NewResponse(&kernelv1.MirrorItemResponse{Item: &kernelv1.Item{Name: itemName, State: "received"},
		Outcome: kernelv1.MirrorOutcome_MIRROR_OUTCOME_APPLIED}), nil
}

func (f *reviewKernel) TransitionItem(_ context.Context, req *connect.Request[kernelv1.TransitionItemRequest]) (*connect.Response[kernelv1.TransitionItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refuses[req.Msg.ToState]; err != nil {
		return nil, err
	}
	if !f.seen[req.Msg.RequestId] {
		f.seen[req.Msg.RequestId] = true
		f.writes = append(f.writes, req.Msg.RequestId)
		f.moves = append(f.moves, req.Msg.ToState)
	}
	return connect.NewResponse(&kernelv1.TransitionItemResponse{Item: &kernelv1.Item{Name: req.Msg.Name, State: req.Msg.ToState}}), nil
}

func (f *reviewKernel) ListChanges(_ context.Context, req *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, req.Msg)
	if p, ok := f.pages[req.Msg.After]; ok {
		return connect.NewResponse(p), nil
	}
	return connect.NewResponse(&kernelv1.ListChangesResponse{Next: req.Msg.After}), nil
}

func change(ext string, seq int64, state string) *kernelv1.Change {
	return &kernelv1.Change{CommitSeq: seq, Item: &kernelv1.Item{Name: itemName, State: state,
		Mirror: &kernelv1.Mirror{Writer: "agent:assistant", ExternalId: ext, SourceSeq: 1}}}
}

// --- The follower ---

func TestPoll_AsksForItsOwnItems_ThatOthersChanged(t *testing.T) {
	f := newReviewKernel()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{change("o1", 4, "picking")}}
	a := &mirror.FollowActivities{Kernel: f, Parent: "namespaces/acme"}
	got, err := a.Poll(context.Background(), "c0")
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(f.asked) != 1 {
		t.Fatalf("ListChanges calls = %d, want 1", len(f.asked))
	}
	q := f.asked[0]
	if q.Parent != "namespaces/acme" || q.After != "c0" || !q.Mine || !q.SkipOwn || q.WaitSeconds != mirror.PollWait {
		t.Errorf("asked %v, want acme after c0, mine, skip_own, wait %d", q, mirror.PollWait)
	}
	want := mirror.Poll{Next: "c1", Signals: []mirror.Signal{{WorkflowID: "order:o1",
		Heard: mirror.Heard{Item: itemName, CommitSeq: 4, State: "picking"}}}}
	if got.Next != want.Next || !slices.Equal(got.Signals, want.Signals) {
		t.Errorf("Poll = %+v, want %+v", got, want)
	}
	if mirror.PollWait > 30 {
		t.Errorf("PollWait = %d, above the kernel's most (30)", mirror.PollWait)
	}
}

func TestPoll_AnItemThatIsNotMirrored_SignalsNoOne(t *testing.T) {
	// A question the assistant asked has no external ID: nothing follows
	// it by this convention.
	f := newReviewKernel()
	f.pages[""] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		{CommitSeq: 2, Item: &kernelv1.Item{Name: itemName, State: "answered"}},
	}}
	got, err := (&mirror.FollowActivities{Kernel: f, Parent: "namespaces/acme"}).Poll(context.Background(), "")
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if got.Next != "c1" || len(got.Signals) != 0 {
		t.Errorf("Poll = %+v, want the cursor and no signal", got)
	}
}

type sent struct {
	workflowID string
	heard      mirror.Heard
}

func followEnv(t *testing.T, f *reviewKernel, signal func(workflowID string) error) (*testsuite.TestWorkflowEnvironment, *[]sent) {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	e.RegisterWorkflow(mirror.FollowWorkflow)
	e.RegisterActivity(&mirror.FollowActivities{Kernel: f, Parent: "namespaces/acme"})
	var mu sync.Mutex
	var out []sent
	e.OnSignalExternalWorkflow(anything, anything, anything, anything, anything).Return(
		func(namespace, workflowID, runID, signalName string, arg any) error {
			mu.Lock()
			defer mu.Unlock()
			h, _ := arg.(mirror.Heard)
			if signalName != mirror.SignalChanged || runID != "" {
				t.Errorf("signal %q to %s run %q, want %q to the workflow's latest run", signalName, workflowID, runID, mirror.SignalChanged)
			}
			out = append(out, sent{workflowID, h})
			return signal(workflowID)
		})
	return e, &out
}

func TestFollowWorkflow_SignalsEachChange_AndCarriesTheCursor(t *testing.T) {
	f := newReviewKernel()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		change("o1", 4, "picking"), change("o2", 7, "rejected"),
	}}
	f.pages["c1"] = &kernelv1.ListChangesResponse{Next: "c2"}
	e, got := followEnv(t, f, func(string) error { return nil })
	e.ExecuteWorkflow(mirror.FollowWorkflow, mirror.FollowInput{After: "c0", MaxPolls: 2})
	var can *workflow.ContinueAsNewError
	if err := e.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want Continue-As-New after 2 polls", err)
	}
	var next mirror.FollowInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatalf("decode the next run's input: %v", err)
	}
	if next.After != "c2" || next.MaxPolls != 2 {
		t.Errorf("next run = %+v, want after c2, 2 polls", next)
	}
	want := []sent{
		{"order:o1", mirror.Heard{Item: itemName, CommitSeq: 4, State: "picking"}},
		{"order:o2", mirror.Heard{Item: itemName, CommitSeq: 7, State: "rejected"}},
	}
	if !slices.Equal(*got, want) {
		t.Errorf("signals = %+v, want %+v", *got, want)
	}
	var cursors []string
	for _, q := range f.asked {
		cursors = append(cursors, q.After)
	}
	if !slices.Equal(cursors, []string{"c0", "c1"}) {
		t.Errorf("cursors asked = %v, want [c0 c1]", cursors)
	}
}

func TestFollowWorkflow_AFinishedWorkflow_IsDropped(t *testing.T) {
	f := newReviewKernel()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		change("gone", 3, "picking"), change("o1", 4, "picking"),
	}}
	e, got := followEnv(t, f, func(id string) error {
		if id == "order:gone" {
			return &temporal.UnknownExternalWorkflowExecutionError{}
		}
		return nil
	})
	e.ExecuteWorkflow(mirror.FollowWorkflow, mirror.FollowInput{After: "c0", MaxPolls: 1})
	var can *workflow.ContinueAsNewError
	if err := e.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want Continue-As-New: a finished workflow's signal is dropped", err)
	}
	if len(*got) != 2 {
		t.Errorf("signals = %+v, want both tried", *got)
	}
}

func TestFollowWorkflow_ASignalThatFails_KeepsTheCursor(t *testing.T) {
	// Any other failure: the run fails before moving the cursor on, so the
	// next run asks the same question again (at least once).
	f := newReviewKernel()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{change("o1", 4, "picking")}}
	e, _ := followEnv(t, f, func(string) error { return errors.New("the server is down") })
	e.ExecuteWorkflow(mirror.FollowWorkflow, mirror.FollowInput{After: "c0", MaxPolls: 3})
	err := e.GetWorkflowError()
	var can *workflow.ContinueAsNewError
	if err == nil || errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want the signal's failure", err)
	}
	if len(f.asked) != 1 {
		t.Errorf("polls = %d, want 1: the cursor did not move past an unsent signal", len(f.asked))
	}
}

// --- The review ---

const reviewWF = "order:o1"

func reviewEnv(t *testing.T, f *reviewKernel) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	e.RegisterWorkflow(mirror.ReviewWorkflow)
	e.RegisterActivity(&mirror.ReviewActivities{Kernel: f, Parent: "namespaces/acme",
		Type: "namespaces/acme/types/order_review/versions/1"})
	e.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: reviewWF})
	return e
}

func order(total int) mirror.ReviewInput {
	return mirror.ReviewInput{Order: mirror.Review{ID: "o1", Reference: "PO-1", Total: total, Carrier: "post"}, Limit: 500}
}

// heard sends the review workflow these signals, in order, an hour in.
func heard(e *testsuite.TestWorkflowEnvironment, hs ...mirror.Heard) {
	e.RegisterDelayedCallback(func() {
		for _, h := range hs {
			e.SignalWorkflow(mirror.SignalChanged, h)
		}
	}, time.Hour)
}

func result(t *testing.T, e *testsuite.TestWorkflowEnvironment) string {
	t.Helper()
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var s string
	if err := e.GetWorkflowResult(&s); err != nil {
		t.Fatalf("result: %v", err)
	}
	return s
}

func TestReviewWorkflow_Approved_Ships(t *testing.T) {
	f := newReviewKernel()
	e := reviewEnv(t, f)
	heard(e, mirror.Heard{Item: itemName, CommitSeq: 3, State: "picking"}, mirror.Heard{Item: itemName, CommitSeq: 3, State: "picking"})
	e.ExecuteWorkflow(mirror.ReviewWorkflow, order(900))
	if got := result(t, e); got != "shipped" {
		t.Errorf("result = %q, want shipped", got)
	}
	if !slices.Equal(f.moves, []string{"review", "shipped"}) {
		t.Errorf("moves = %v, want [review shipped]: the duplicate signal moves nothing", f.moves)
	}
	want := []string{mirror.RequestID(reviewWF, 1), mirror.RequestID(reviewWF, 2), mirror.RequestID(reviewWF, 3)}
	if !slices.Equal(f.writes, want) {
		t.Errorf("writes = %v, want %v: one counter for the mirror and the moves", f.writes, want)
	}
}

func TestReviewWorkflow_Rejected_Stops(t *testing.T) {
	f := newReviewKernel()
	e := reviewEnv(t, f)
	heard(e, mirror.Heard{Item: itemName, CommitSeq: 3, State: "rejected"})
	e.ExecuteWorkflow(mirror.ReviewWorkflow, order(900))
	if got := result(t, e); got != "rejected" {
		t.Errorf("result = %q, want rejected", got)
	}
	if !slices.Equal(f.moves, []string{"review"}) {
		t.Errorf("moves = %v, want [review] only", f.moves)
	}
}

func TestReviewWorkflow_AnOlderSignal_IsIgnored(t *testing.T) {
	// A late copy of an earlier change (commit_seq 2, review) after a newer
	// one would undo nothing; one before it decides nothing.
	f := newReviewKernel()
	e := reviewEnv(t, f)
	heard(e,
		mirror.Heard{Item: itemName, CommitSeq: 2, State: "review"},
		mirror.Heard{Item: itemName, CommitSeq: 4, State: "picking"},
		mirror.Heard{Item: itemName, CommitSeq: 3, State: "rejected"})
	e.ExecuteWorkflow(mirror.ReviewWorkflow, order(900))
	if got := result(t, e); got != "shipped" {
		t.Errorf("result = %q, want shipped", got)
	}
}

func TestReviewWorkflow_UnderTheLimit_ShipsWithoutAReview(t *testing.T) {
	f := newReviewKernel()
	e := reviewEnv(t, f)
	e.ExecuteWorkflow(mirror.ReviewWorkflow, order(100))
	if got := result(t, e); got != "shipped" {
		t.Errorf("result = %q, want shipped", got)
	}
	if !slices.Equal(f.moves, []string{"picking", "shipped"}) {
		t.Errorf("moves = %v, want [picking shipped]", f.moves)
	}
}

func TestReviewWorkflow_ARefusedMove_IsNotRetried(t *testing.T) {
	// A person decided first: the kernel refuses the move. A refusal is
	// final (as in Phase B): the activity fails for good.
	f := newReviewKernel()
	f.refuses["review"] = connect.NewError(connect.CodeFailedPrecondition, errors.New("not from this state"))
	e := reviewEnv(t, f)
	e.ExecuteWorkflow(mirror.ReviewWorkflow, order(900))
	var app *temporal.ApplicationError
	if err := e.GetWorkflowError(); !errors.As(err, &app) || !app.NonRetryable() {
		t.Errorf("workflow error = %v, want a non-retryable application error", err)
	}
}
