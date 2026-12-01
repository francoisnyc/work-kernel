// The adapter's acceptance, workflow side (tests 8 to 16 of step 2's
// Phase A), under Temporal's testsuite against a fake kernel. Negative
// tests first:
//
//  8. A retry, a replay or a redeploy creates no second Item: one key per
//     workflow and pause.
//  9. A canceled workflow withdraws its ask and returns canceled.
//  10. An expiry reaches the workflow as an Outcome, with no error, and an
//     expired approval is no.
//  11. The workflow's own timeout withdraws the ask and returns TimedOut.
//  12. An older or repeated signal is ignored.
//  13. An answer given before the wait started is seen.
//  14. "Not yet" keeps waiting, or returns NotYet when asked to; asking
//     again with the same pause resumes on the same Item.
//  15. A refusal returns its reason; an approval the approver's values.
//  16. The follower signals only asks, drops a signal to a workflow that is
//     not running, and keeps its cursor when a signal fails.
package askworkflow_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
	"github.com/francoisnyc/work-kernel/pkg/askperson/askworkflow"
)

// anything is testify's mock.Anything, which the testsuite's mocks take.
const anything = "mock.Anything"

const wfID = "refunds:42"

// --- The workflows under test: an author's code ---

type askIn struct {
	Pause   string
	Options askworkflow.Options
}

func question() askperson.Question {
	return askperson.Question{Text: "Refund order 42 in full?", Choices: []string{"yes", "no"}, Recommended: "yes", To: "user:ana"}
}

func approval() askperson.Approval {
	return askperson.Approval{Action: "refund", Target: "order 42", Amount: 5000, Why: "damaged"}
}

func askQuestion(ctx workflow.Context, in askIn) (askperson.Answer, error) {
	return askworkflow.Question(ctx, in.Pause, question(), in.Options)
}

func askApproval(ctx workflow.Context, in askIn) (askperson.Decision, error) {
	return askworkflow.Approval(ctx, in.Pause, approval(), in.Options)
}

// askApprovalTwice asks with ReturnOnNotYet, and on "Not yet" asks again
// with the same pause.
func askApprovalTwice(ctx workflow.Context, in askIn) ([]askperson.Decision, error) {
	var out []askperson.Decision
	for i := 0; i < 2; i++ {
		d, err := askworkflow.Approval(ctx, in.Pause, approval(), askworkflow.Options{ReturnOnNotYet: true})
		if err != nil {
			return out, err
		}
		out = append(out, d)
		if d.Outcome != askperson.NotYet {
			break
		}
	}
	return out, nil
}

func newEnv(t *testing.T, f *fakeKernel) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	askworkflow.Register(e, askperson.New(f, "acme"))
	e.RegisterWorkflow(askQuestion)
	e.RegisterWorkflow(askApproval)
	e.RegisterWorkflow(askApprovalTwice)
	e.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: wfID})
	return e
}

// after makes a person's move in the fake at d, then signals the waiting
// ask, as the follower would.
func after(e *testsuite.TestWorkflowEnvironment, f *fakeKernel, d time.Duration, item string, seq int64, state string, fields map[string]any) {
	e.RegisterDelayedCallback(func() {
		if state != "" {
			f.decide(item, state, fields)
		}
		signal(e, f, item, seq)
	}, d)
}

// signal sends the waiting ask a Heard with the Item's current state. The
// error is not checked: a signal to nobody is the stubs' failure, and the
// result says so.
func signal(e *testsuite.TestWorkflowEnvironment, f *fakeKernel, item string, seq int64) {
	_ = e.SignalWorkflowByID(askworkflow.ChildID(item), askworkflow.SignalChanged,
		askworkflow.Heard{Item: item, CommitSeq: seq, State: f.state(item)})
}

func answer(t *testing.T, e *testsuite.TestWorkflowEnvironment) askperson.Answer {
	t.Helper()
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var a askperson.Answer
	if err := e.GetWorkflowResult(&a); err != nil {
		t.Fatalf("result: %v", err)
	}
	return a
}

func decision(t *testing.T, e *testsuite.TestWorkflowEnvironment) askperson.Decision {
	t.Helper()
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var d askperson.Decision
	if err := e.GetWorkflowResult(&d); err != nil {
		t.Fatalf("result: %v", err)
	}
	return d
}

func TestChildID_IsAskAndTheItem(t *testing.T) {
	if got := askworkflow.ChildID(itemN(1)); got != "ask:"+itemN(1) {
		t.Errorf("ChildID = %q, want ask:%s", got, itemN(1))
	}
}

// --- 8. One key per workflow and pause ---

func TestQuestion_ARetriedAsk_IsOneItem(t *testing.T) {
	f := newFake()
	f.failNext = true // the create applies, its answer is lost, the activity retries
	f.decided = map[string]any{"state": "answered", "f_answer": "yes"}
	e := newEnv(t, f)
	e.ExecuteWorkflow(askQuestion, askIn{Pause: "refund-ok"})
	if a := answer(t, e); a.Outcome != askperson.Answered || a.Text != "yes" {
		t.Errorf("answer = %+v, want Answered yes", a)
	}
	creates, _, _ := f.counts()
	if creates != 1 || f.creates[0] != wfID+":refund-ok" {
		t.Errorf("creates = %v, want one, keyed %s:refund-ok", f.creates, wfID)
	}
}

func TestQuestion_ASecondRunOfTheWorkflow_FindsTheSameItem(t *testing.T) {
	// A redeploy, or a replay from the start: the same workflow ID and
	// pause ask again, and find the Item the first run asked.
	f := newFake()
	f.decided = map[string]any{"state": "answered", "f_answer": "no"}
	for run := 1; run <= 2; run++ {
		e := newEnv(t, f)
		e.ExecuteWorkflow(askQuestion, askIn{Pause: "refund-ok"})
		if a := answer(t, e); a.Item != itemN(1) || a.Text != "no" {
			t.Errorf("run %d: answer = %+v, want item 1's answer", run, a)
		}
	}
	if creates, _, _ := f.counts(); creates != 1 {
		t.Errorf("creates = %d, want 1", creates)
	}
}

// --- 9. Cancel withdraws ---

func TestQuestion_Canceled_WithdrawsAndReturnsCanceled(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	e.RegisterDelayedCallback(e.CancelWorkflow, time.Hour)
	e.ExecuteWorkflow(askQuestion, askIn{Pause: "refund-ok"})
	if err := e.GetWorkflowError(); !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want canceled", err)
	}
	_, _, moves := f.counts()
	want := []move{{wfID + ":refund-ok:withdraw", itemN(1), "withdrawn"}}
	if !slices.Equal(moves, want) {
		t.Errorf("moves = %+v, want %+v", moves, want)
	}
}

func TestApproval_CanceledAfterADecision_StillReturnsCanceled(t *testing.T) {
	// The approver decided just before the cancel: the withdraw is refused,
	// nothing is written, and the workflow is still canceled.
	f := newFake()
	e := newEnv(t, f)
	e.RegisterDelayedCallback(func() {
		f.decide(itemN(1), "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
		e.CancelWorkflow()
	}, time.Hour)
	e.ExecuteWorkflow(askApproval, askIn{Pause: "refund-ok"})
	if err := e.GetWorkflowError(); !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want canceled", err)
	}
	if _, _, moves := f.counts(); len(moves) != 0 || f.state(itemN(1)) != "approved" {
		t.Errorf("moves = %+v, state %s, want none and approved", moves, f.state(itemN(1)))
	}
}

// --- 10. Expired is no ---

func TestQuestion_Expired_IsAnOutcome(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, 72*time.Hour, itemN(1), 2, "expired", nil)
	e.ExecuteWorkflow(askQuestion, askIn{Pause: "p"})
	if a := answer(t, e); a.Outcome != askperson.Expired || a.Text != "" {
		t.Errorf("answer = %+v, want Expired", a)
	}
}

func TestApproval_Expired_IsNo(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, 24*time.Hour, itemN(1), 2, "expired", nil)
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p"})
	if d := decision(t, e); d.Outcome != askperson.Expired || d.Approved() {
		t.Errorf("decision = %+v (approved %v), want Expired, no", d, d.Approved())
	}
}

// --- 11. The workflow's own timeout ---

func TestApproval_ItsOwnTimeout_WithdrawsAndTimesOut(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p", Options: askworkflow.Options{Timeout: 2 * time.Hour}})
	if d := decision(t, e); d.Outcome != askperson.TimedOut || d.Approved() {
		t.Errorf("decision = %+v, want TimedOut, no", d)
	}
	_, _, moves := f.counts()
	want := []move{{wfID + ":p:withdraw", itemN(1), "withdrawn"}}
	if !slices.Equal(moves, want) {
		t.Errorf("moves = %+v, want %+v", moves, want)
	}
}

// --- 12. Old news ---

func TestApproval_AnOlderOrRepeatedSignal_IsIgnored(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	e.RegisterDelayedCallback(func() {
		signal(e, f, itemN(1), 5)
		signal(e, f, itemN(1), 5) // repeated
		signal(e, f, itemN(1), 3) // older
	}, time.Hour)
	after(e, f, 2*time.Hour, itemN(1), 6, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "5000"})
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p"})
	if d := decision(t, e); d.Outcome != askperson.Approved {
		t.Errorf("decision = %+v, want Approved", d)
	}
	// One read at the start, one for 5, one for 6: none for the old news.
	if _, reads, _ := f.counts(); reads != 3 {
		t.Errorf("reads = %d, want 3", reads)
	}
}

// --- 13. An answer before the wait ---

func TestQuestion_AnAnswerBeforeTheWait_IsSeen(t *testing.T) {
	// Answered before the child started: its signal reached nobody (no
	// signal here at all); the child's first read finds it.
	f := newFake()
	f.decided = map[string]any{"state": "answered", "f_answer": "yes"}
	e := newEnv(t, f)
	e.ExecuteWorkflow(askQuestion, askIn{Pause: "p"})
	if a := answer(t, e); a.Outcome != askperson.Answered || a.Text != "yes" || a.Item != itemN(1) {
		t.Errorf("answer = %+v, want Answered yes", a)
	}
}

// --- 14. "Not yet" ---

func TestApproval_NotYet_KeepsWaiting(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, time.Hour, itemN(1), 2, "pending", map[string]any{"f_note": "after the audit"})
	after(e, f, 30*time.Hour, itemN(1), 3, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p"})
	want := askperson.Decision{Item: itemN(1), Outcome: askperson.Approved, Target: "order 42", Amount: 500, Note: "after the audit"}
	if d := decision(t, e); d != want {
		t.Errorf("decision = %+v, want %+v", d, want)
	}
}

func TestApproval_NotYet_ReturnsWhenAsked_AndAskingAgainResumes(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, time.Hour, itemN(1), 2, "pending", map[string]any{"f_note": "after the audit"})
	after(e, f, 30*time.Hour, itemN(1), 3, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	e.ExecuteWorkflow(askApprovalTwice, askIn{Pause: "p"})
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var ds []askperson.Decision
	if err := e.GetWorkflowResult(&ds); err != nil {
		t.Fatalf("result: %v", err)
	}
	if len(ds) != 2 || ds[0].Outcome != askperson.NotYet || ds[0].Note != "after the audit" ||
		ds[1].Outcome != askperson.Approved || ds[1].Amount != 500 {
		t.Errorf("decisions = %+v, want NotYet with the note, then Approved 500", ds)
	}
	if creates, _, _ := f.counts(); creates != 1 {
		t.Errorf("creates = %d, want 1: the second ask resumed on the same Item", creates)
	}
}

// --- 15. Decisions ---

func TestApproval_Refused_GivesTheReason(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, time.Hour, itemN(1), 2, "refused", map[string]any{"f_reason": "over budget"})
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p"})
	if d := decision(t, e); d.Outcome != askperson.Refused || d.Reason != "over budget" || d.Approved() {
		t.Errorf("decision = %+v, want Refused, over budget", d)
	}
}

func TestApproval_Approved_GivesTheApproversValues(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, time.Hour, itemN(1), 2, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	e.ExecuteWorkflow(askApproval, askIn{Pause: "p"})
	want := askperson.Decision{Item: itemN(1), Outcome: askperson.Approved, Target: "order 42", Amount: 500}
	if d := decision(t, e); d != want || !d.Approved() {
		t.Errorf("decision = %+v, want %+v", d, want)
	}
}

func TestQuestion_Answered_GivesTheAnswer(t *testing.T) {
	f := newFake()
	e := newEnv(t, f)
	after(e, f, time.Hour, itemN(1), 2, "answered", map[string]any{"f_answer": "no"})
	e.ExecuteWorkflow(askQuestion, askIn{Pause: "p"})
	want := askperson.Answer{Item: itemN(1), Outcome: askperson.Answered, Text: "no"}
	if a := answer(t, e); a != want {
		t.Errorf("answer = %+v, want %+v", a, want)
	}
}

// --- 16. The follower ---

func askChange(n int, seq int64, typ, state string) *kernelv1.Change {
	return &kernelv1.Change{CommitSeq: seq, Item: &kernelv1.Item{Name: itemN(n),
		Type: "namespaces/acme/types/" + typ + "/versions/1", State: state}}
}

func TestPoll_SignalsOnlyAsks(t *testing.T) {
	f := newFake()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		askChange(1, 4, "question", "answered"),
		askChange(2, 5, "order_review", "picking"), // a mirrored order: not an ask
		askChange(3, 6, "action_approval", "approved"),
	}}
	a := &askworkflow.Activities{Client: askperson.New(f, "acme")}
	got, err := a.Poll(t.Context(), "c0")
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(f.asked) != 1 {
		t.Fatalf("ListChanges calls = %d, want 1", len(f.asked))
	}
	q := f.asked[0]
	if q.Parent != "namespaces/acme" || q.After != "c0" || !q.Mine || !q.SkipOwn || q.WaitSeconds != askworkflow.PollWait {
		t.Errorf("asked %v, want acme after c0, mine, skip_own, wait %d", q, askworkflow.PollWait)
	}
	want := []askworkflow.Signal{
		{WorkflowID: "ask:" + itemN(1), Heard: askworkflow.Heard{Item: itemN(1), CommitSeq: 4, State: "answered"}},
		{WorkflowID: "ask:" + itemN(3), Heard: askworkflow.Heard{Item: itemN(3), CommitSeq: 6, State: "approved"}},
	}
	if got.Next != "c1" || !slices.Equal(got.Signals, want) {
		t.Errorf("Poll = %+v, want next c1 and %+v", got, want)
	}
	if askworkflow.PollWait > 30 {
		t.Errorf("PollWait = %d, above the kernel's most (30)", askworkflow.PollWait)
	}
}

type sent struct {
	workflowID string
	heard      askworkflow.Heard
}

func followEnv(t *testing.T, f *fakeKernel, fail func(workflowID string) error) (*testsuite.TestWorkflowEnvironment, *[]sent) {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	askworkflow.Register(e, askperson.New(f, "acme"))
	var mu sync.Mutex
	var out []sent
	e.OnSignalExternalWorkflow(anything, anything, anything, anything, anything).Return(
		func(namespace, workflowID, runID, signalName string, arg any) error {
			mu.Lock()
			defer mu.Unlock()
			h, _ := arg.(askworkflow.Heard)
			if signalName != askworkflow.SignalChanged || runID != "" {
				t.Errorf("signal %q to %s run %q, want %q to the latest run", signalName, workflowID, runID, askworkflow.SignalChanged)
			}
			out = append(out, sent{workflowID, h})
			return fail(workflowID)
		})
	return e, &out
}

func TestFollowWorkflow_SignalsEachAsk_AndCarriesTheCursor(t *testing.T) {
	f := newFake()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		askChange(1, 4, "question", "answered"), askChange(2, 7, "action_approval", "refused"),
	}}
	f.pages["c1"] = &kernelv1.ListChangesResponse{Next: "c2"}
	e, got := followEnv(t, f, func(string) error { return nil })
	e.ExecuteWorkflow(askworkflow.FollowWorkflow, askworkflow.FollowInput{After: "c0", MaxPolls: 2})
	var can *workflow.ContinueAsNewError
	if err := e.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want Continue-As-New after 2 polls", err)
	}
	var next askworkflow.FollowInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatalf("decode the next run's input: %v", err)
	}
	if next.After != "c2" || next.MaxPolls != 2 {
		t.Errorf("next run = %+v, want after c2, 2 polls", next)
	}
	want := []sent{
		{"ask:" + itemN(1), askworkflow.Heard{Item: itemN(1), CommitSeq: 4, State: "answered"}},
		{"ask:" + itemN(2), askworkflow.Heard{Item: itemN(2), CommitSeq: 7, State: "refused"}},
	}
	if !slices.Equal(*got, want) {
		t.Errorf("signals = %+v, want %+v", *got, want)
	}
}

func TestFollowWorkflow_AnAskNobodyWaitsOn_IsDropped(t *testing.T) {
	// Finished, or another run's (mine matches the agent and its user, not
	// the run).
	f := newFake()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{
		askChange(1, 3, "question", "answered"), askChange(2, 4, "question", "answered"),
	}}
	e, got := followEnv(t, f, func(id string) error {
		if id == "ask:"+itemN(1) {
			return &temporal.UnknownExternalWorkflowExecutionError{}
		}
		return nil
	})
	e.ExecuteWorkflow(askworkflow.FollowWorkflow, askworkflow.FollowInput{After: "c0", MaxPolls: 1})
	var can *workflow.ContinueAsNewError
	if err := e.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want Continue-As-New: a signal to nobody is dropped", err)
	}
	if len(f.asked) != 1 || f.asked[0].After != "c0" {
		t.Errorf("polls = %v, want one, from c0", f.asked)
	}
	want := []sent{
		{"ask:" + itemN(1), askworkflow.Heard{Item: itemN(1), CommitSeq: 3, State: "answered"}},
		{"ask:" + itemN(2), askworkflow.Heard{Item: itemN(2), CommitSeq: 4, State: "answered"}},
	}
	if !slices.Equal(*got, want) {
		t.Errorf("signals = %+v, want both tried: %+v", *got, want)
	}
	// The dropped signal does not hold the cursor back.
	var next askworkflow.FollowInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatalf("decode the next run's input: %v", err)
	}
	if next.After != "c1" {
		t.Errorf("next run's cursor = %q, want c1: past the dropped signal", next.After)
	}
}

func TestFollowWorkflow_ASignalThatFails_KeepsTheCursor(t *testing.T) {
	f := newFake()
	f.pages["c0"] = &kernelv1.ListChangesResponse{Next: "c1", Changes: []*kernelv1.Change{askChange(1, 4, "question", "answered")}}
	e, _ := followEnv(t, f, func(string) error { return errors.New("the server is down") })
	e.ExecuteWorkflow(askworkflow.FollowWorkflow, askworkflow.FollowInput{After: "c0", MaxPolls: 3})
	err := e.GetWorkflowError()
	var can *workflow.ContinueAsNewError
	if err == nil || errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want the signal's failure", err)
	}
	if len(f.asked) != 1 {
		t.Errorf("polls = %d, want 1: the cursor did not move past an unsent signal", len(f.asked))
	}
}
