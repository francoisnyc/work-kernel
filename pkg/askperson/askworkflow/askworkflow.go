// Package askworkflow lets a Temporal workflow ask a person and get the
// answer back: askworkflow.Question and askworkflow.Approval.
//
// How the answer comes back. An ask creates its Item in an activity (its
// request_id is RequestID(workflow ID, pause)), then runs a child workflow
// whose ID is ChildID(item): WaitWorkflow reads the Item once (an answer
// given before it started is not lost) and then waits for SignalChanged.
// One FollowWorkflow per (agent, user) long-polls ListChanges (mine,
// skip_own) and signals ChildID(item) for every question or approval that
// changed. The kernel sees one long poll per follower, however many
// workflows wait.
//
// Determinism: the workflow side does no I/O; the kernel is reached only by
// activities, and the child's ID comes from an activity's recorded result.
//
// The answer (a question's text, an approval's values and note) is read by
// an activity, through the kernel's projection, and so lands in the
// workflow's history, outside the kernel. Accepted for the spike; a payload
// codec is Later.
//
// The package docs of askperson list the spike's known gaps (a reused
// workflow ID; mine across runs).
package askworkflow

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

// SignalChanged is the signal the follower sends a waiting ask.
const SignalChanged = "askperson-changed"

// PollWait is how long one ListChanges call waits for a change, in seconds
// (the kernel's most is 30).
const PollWait = 25

// ChildID is the ID of the child workflow that waits on this Item.
func ChildID(item string) string { return "ask:" + item }

// Options shape one ask.
type Options struct {
	// Timeout, when not zero, withdraws the ask after this long and returns
	// TimedOut. Zero: only the Type's own expiry (72 h for a question, 24 h
	// for an approval, restarted by "Not yet").
	Timeout time.Duration
	// ReturnOnNotYet returns NotYet (with the note) when the approver says
	// "Not yet". Otherwise the ask keeps waiting. Calling Approval again
	// with the same pause resumes the wait on the same Item.
	ReturnOnNotYet bool
}

// Question asks a person and waits. pause names this pause in the workflow:
// the same pause finds the same Item, on a retry, a replay or a redeploy.
// Expired and withdrawn come back as an Outcome, with a nil error. A
// canceled workflow withdraws the question and returns a canceled error.
func Question(ctx workflow.Context, pause string, q askperson.Question, o Options) (askperson.Answer, error) {
	r, err := ask(ctx, pause, AskInput{Question: &q}, o)
	return r.Answer, err
}

// Approval asks for an approval and waits. Decision.Approved() is the only
// yes: expired, refused, withdrawn and timed out are no.
func Approval(ctx workflow.Context, pause string, a askperson.Approval, o Options) (askperson.Decision, error) {
	r, err := ask(ctx, pause, AskInput{Approval: &a}, o)
	return r.Decision, err
}

// activityOptions are every kernel call's: a refusal is final (the
// activities make it non-retryable), anything else is retried.
func activityOptions(ctx workflow.Context, timeout time.Duration) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: timeout,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: time.Minute},
	})
}

// ask creates the Item, runs the child that waits on it, and withdraws the
// Item when the workflow is canceled or its own timeout fires.
func ask(ctx workflow.Context, pause string, in AskInput, o Options) (WaitResult, error) {
	var a *Activities // only its methods' names are used
	approval := in.Approval != nil
	in.RequestID = askperson.RequestID(workflow.GetInfo(ctx).WorkflowExecution.ID, pause)
	var item string
	if err := workflow.ExecuteActivity(activityOptions(ctx, 10*time.Second), a.Ask, in).Get(ctx, &item); err != nil {
		return WaitResult{}, err
	}

	childCtx, cancelChild := workflow.WithCancel(ctx)
	childCtx = workflow.WithChildOptions(childCtx, workflow.ChildWorkflowOptions{WorkflowID: ChildID(item)})
	child := workflow.ExecuteChildWorkflow(childCtx, WaitWorkflow,
		WaitInput{Item: item, Approval: approval, ReturnOnNotYet: o.ReturnOnNotYet})

	var res WaitResult
	var err error
	timedOut := false
	if o.Timeout > 0 {
		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		sel := workflow.NewSelector(ctx)
		sel.AddFuture(child, func(f workflow.Future) { err = f.Get(ctx, &res) })
		sel.AddFuture(workflow.NewTimer(timerCtx, o.Timeout), func(workflow.Future) { timedOut = true })
		sel.Select(ctx)
		cancelTimer()
	} else {
		err = child.Get(ctx, &res)
	}
	if !timedOut && ctx.Err() == nil {
		return res, err
	}

	// Canceled, or timed out: stop waiting and withdraw, even though ctx
	// may be canceled (a disconnected context still runs activities).
	cancelChild()
	dctx, _ := workflow.NewDisconnectedContext(ctx)
	_ = child.Get(dctx, nil) // let the child end before the withdrawal
	withdraw := WithdrawInput{RequestID: in.RequestID + ":withdraw", Item: item}
	if werr := workflow.ExecuteActivity(activityOptions(dctx, 10*time.Second), a.Withdraw, withdraw).Get(dctx, nil); werr != nil {
		return WaitResult{}, werr
	}
	if !timedOut {
		return WaitResult{}, ctx.Err()
	}
	// Timed out. A person may have decided just before the withdrawal: read
	// what is there, and report TimedOut only for an ask this withdrew.
	res, err = read(activityOptions(ctx, 10*time.Second), item, approval)
	if err != nil {
		return WaitResult{}, err
	}
	if res.Answer.Outcome == askperson.Withdrawn {
		res.Answer.Outcome = askperson.TimedOut
	}
	if res.Decision.Outcome == askperson.Withdrawn {
		res.Decision.Outcome = askperson.TimedOut
	}
	return res, nil
}

// read reads the Item through an activity, as an answer or a decision.
func read(ctx workflow.Context, item string, approval bool) (WaitResult, error) {
	var a *Activities
	var r WaitResult
	if approval {
		err := workflow.ExecuteActivity(ctx, a.ReadDecision, item).Get(ctx, &r.Decision)
		return r, err
	}
	err := workflow.ExecuteActivity(ctx, a.ReadAnswer, item).Get(ctx, &r.Answer)
	return r, err
}

// Registry is where Register puts the workflows and activities: a
// worker.Worker, or a test environment.
type Registry interface {
	RegisterWorkflow(w interface{})
	RegisterActivity(a interface{})
}

// Register registers WaitWorkflow, FollowWorkflow and the activities, which
// call the kernel through c. (They register under their Go names: a worker
// that also runs examples/mirror's FollowWorkflow needs its own task queue.)
func Register(r Registry, c *askperson.Client) {
	r.RegisterWorkflow(WaitWorkflow)
	r.RegisterWorkflow(FollowWorkflow)
	r.RegisterActivity(&Activities{Client: c})
}

// Heard is what a signal carries: the Item, the commit_seq of its latest
// change, and its state. No field value: the waiting ask reads those.
type Heard struct {
	Item      string
	CommitSeq int64
	State     string
}

// Signal is one signal to send: to whom, and what.
type Signal struct {
	WorkflowID string
	Heard      Heard
}

// Poll is one ListChanges answer, as the follower uses it.
type Poll struct {
	Next    string
	Signals []Signal
}

// AskInput is one ask: a question or an approval, and its key.
type AskInput struct {
	RequestID string
	Question  *askperson.Question
	Approval  *askperson.Approval
}

// WithdrawInput is one withdrawal and its key.
type WithdrawInput struct {
	RequestID string
	Item      string
}

// Activities call the kernel; the workflows reach it only through them. A
// kernel refusal is final (non-retryable); anything else is retried.
type Activities struct {
	Client *askperson.Client
}

// activityError makes a kernel refusal final: a bug to see, not to retry.
func activityError(err error) error {
	var refused *askperson.RefusedError
	if errors.As(err, &refused) {
		return temporal.NewNonRetryableApplicationError(refused.Error(), refused.Code, err)
	}
	return err
}

// Ask creates the Item (or finds the one this key created).
func (a *Activities) Ask(ctx context.Context, in AskInput) (string, error) {
	var item string
	var err error
	switch {
	case in.Question != nil:
		item, err = a.Client.AskQuestion(ctx, in.RequestID, *in.Question)
	case in.Approval != nil:
		item, err = a.Client.AskApproval(ctx, in.RequestID, *in.Approval)
	default:
		return "", temporal.NewNonRetryableApplicationError("nothing to ask", "Malformed", nil)
	}
	return item, activityError(err)
}

// ReadAnswer reads a question.
func (a *Activities) ReadAnswer(ctx context.Context, item string) (askperson.Answer, error) {
	ans, err := a.Client.ReadAnswer(ctx, item)
	return ans, activityError(err)
}

// ReadDecision reads an approval.
func (a *Activities) ReadDecision(ctx context.Context, item string) (askperson.Decision, error) {
	d, err := a.Client.ReadDecision(ctx, item)
	return d, activityError(err)
}

// Withdraw withdraws the Item; a decided one is not an error.
func (a *Activities) Withdraw(ctx context.Context, in WithdrawInput) error {
	err := a.Client.Withdraw(ctx, in.RequestID, in.Item)
	if errors.Is(err, askperson.ErrAlreadyDecided) {
		return nil
	}
	return activityError(err)
}

// typeOf is a Type version's name without its version:
// namespaces/{ns}/types/{type}.
func typeOf(version string) string {
	if i := strings.Index(version, "/versions/"); i >= 0 {
		return version[:i]
	}
	return version
}

// Poll asks for the agent's own Items that someone else changed after the
// cursor (empty: from now), and returns a signal for each question or
// approval among them.
func (a *Activities) Poll(ctx context.Context, after string) (Poll, error) {
	res, err := a.Client.Changes(ctx, after, PollWait)
	if err != nil {
		return Poll{}, activityError(err)
	}
	asks := map[string]bool{typeOf(a.Client.QuestionType): true, typeOf(a.Client.ApprovalType): true}
	out := Poll{Next: res.Next}
	for _, c := range res.Changes {
		it := c.GetItem()
		if !asks[typeOf(it.GetType())] {
			continue // a mirrored order, or anything else the agent made
		}
		out.Signals = append(out.Signals, Signal{WorkflowID: ChildID(it.GetName()),
			Heard: Heard{Item: it.GetName(), CommitSeq: c.CommitSeq, State: it.GetState()}})
	}
	return out, nil
}

// WaitInput is what the child waits on.
type WaitInput struct {
	Item           string
	Approval       bool // an approval; else a question
	ReturnOnNotYet bool
}

// WaitResult is the child's result: Answer for a question, Decision for an
// approval.
type WaitResult struct {
	Answer   askperson.Answer
	Decision askperson.Decision
}

func (r WaitResult) decided(approval bool) bool {
	if approval {
		return r.Decision.Outcome != askperson.Waiting
	}
	return r.Answer.Outcome != askperson.Waiting
}

// WaitWorkflow is the child: it reads the Item once, then waits for signals
// until the Item is decided (or "Not yet", with ReturnOnNotYet). A signal
// whose commit_seq is not above the last one heard is ignored; on a newer
// one it reads the Item again, and goes by what it reads.
func WaitWorkflow(ctx workflow.Context, in WaitInput) (WaitResult, error) {
	actx := activityOptions(ctx, 10*time.Second)
	r, err := read(actx, in.Item, in.Approval)
	if err != nil || r.decided(in.Approval) {
		return r, err
	}
	ch := workflow.GetSignalChannel(ctx, SignalChanged)
	var last int64
	for {
		var h Heard
		canceled := false
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(ch, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &h) })
		sel.AddReceive(ctx.Done(), func(workflow.ReceiveChannel, bool) { canceled = true })
		sel.Select(ctx)
		if canceled {
			return WaitResult{}, ctx.Err()
		}
		if h.CommitSeq <= last {
			continue // old news: delivery is at least once, in any order
		}
		last = h.CommitSeq
		if r, err = read(actx, in.Item, in.Approval); err != nil || r.decided(in.Approval) {
			return r, err
		}
		if in.Approval && in.ReturnOnNotYet && r.Decision.Note != "" {
			r.Decision.Outcome = askperson.NotYet
			return r, nil
		}
	}
}

// FollowInput is the follower's input, and what Continue-As-New carries.
type FollowInput struct {
	After    string // the cursor to ask from
	MaxPolls int    // continue as new after this many polls; zero: never
}

// FollowWorkflow polls and signals, forever (or until MaxPolls). It moves
// the cursor on only once every signal is sent (at least once); a signal to
// a workflow that is not running is dropped.
func FollowWorkflow(ctx workflow.Context, in FollowInput) error {
	ctx = activityOptions(ctx, (PollWait+15)*time.Second)
	var a *Activities // only its method's name is used
	after := in.After
	for i := 0; in.MaxPolls == 0 || i < in.MaxPolls; i++ {
		var p Poll
		if err := workflow.ExecuteActivity(ctx, a.Poll, after).Get(ctx, &p); err != nil {
			return err
		}
		for _, s := range p.Signals {
			err := workflow.SignalExternalWorkflow(ctx, s.WorkflowID, "", SignalChanged, s.Heard).Get(ctx, nil)
			var gone *temporal.UnknownExternalWorkflowExecutionError
			switch {
			case errors.As(err, &gone):
				// Nobody waits on it (finished, or another run's ask).
			case err != nil:
				return err // the cursor stays: the next run asks again
			}
		}
		after = p.Next // only now, every signal sent: at least once
	}
	return workflow.NewContinueAsNewError(ctx, FollowWorkflow, FollowInput{After: after, MaxPolls: in.MaxPolls})
}
