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
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

var errNotBuilt = errors.New("askworkflow: not built yet")

// SignalChanged is the signal the follower sends a waiting ask.
const SignalChanged = "askperson-changed"

// PollWait is how long one ListChanges call waits for a change, in seconds
// (the kernel's most is 30).
const PollWait = 25

// ChildID is the ID of the child workflow that waits on this Item.
func ChildID(item string) string { return "" }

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
	return askperson.Answer{}, errNotBuilt
}

// Approval asks for an approval and waits. Decision.Approved() is the only
// yes: expired, refused, withdrawn and timed out are no.
func Approval(ctx workflow.Context, pause string, a askperson.Approval, o Options) (askperson.Decision, error) {
	return askperson.Decision{}, errNotBuilt
}

// Registry is where Register puts the workflows and activities: a
// worker.Worker, or a test environment.
type Registry interface {
	RegisterWorkflow(w interface{})
	RegisterActivity(a interface{})
}

// Register registers WaitWorkflow, FollowWorkflow and the activities, which
// call the kernel through c.
func Register(r Registry, c *askperson.Client) {}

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

// Ask creates the Item (or finds the one this key created).
func (a *Activities) Ask(ctx context.Context, in AskInput) (string, error) { return "", errNotBuilt }

// ReadAnswer reads a question.
func (a *Activities) ReadAnswer(ctx context.Context, item string) (askperson.Answer, error) {
	return askperson.Answer{}, errNotBuilt
}

// ReadDecision reads an approval.
func (a *Activities) ReadDecision(ctx context.Context, item string) (askperson.Decision, error) {
	return askperson.Decision{}, errNotBuilt
}

// Withdraw withdraws the Item; a decided one is not an error.
func (a *Activities) Withdraw(ctx context.Context, in WithdrawInput) error { return errNotBuilt }

// Poll asks for the agent's own Items that someone else changed after the
// cursor (empty: from now), and returns a signal for each question or
// approval among them.
func (a *Activities) Poll(ctx context.Context, after string) (Poll, error) {
	return Poll{}, errNotBuilt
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

// WaitWorkflow is the child: it reads the Item once, then waits for signals
// until the Item is decided (or "Not yet", with ReturnOnNotYet). A signal
// whose commit_seq is not above the last one heard is ignored.
func WaitWorkflow(ctx workflow.Context, in WaitInput) (WaitResult, error) {
	return WaitResult{}, errNotBuilt
}

// FollowInput is the follower's input, and what Continue-As-New carries.
type FollowInput struct {
	After    string // the cursor to ask from
	MaxPolls int    // continue as new after this many polls; zero: never
}

// FollowWorkflow polls and signals, forever (or until MaxPolls). It moves
// the cursor on only once every signal is sent (at least once); a signal to
// a workflow that is not running is dropped.
func FollowWorkflow(ctx workflow.Context, in FollowInput) error { return errNotBuilt }
