// Package askperson is a Go client for "Ask a person": an agent asks a
// person a question, or for an approval of a step it would take, and reads
// the answer. The kernel holds the rules (question@1, action_approval@1);
// this package only creates, reads and withdraws those Items.
//
// It imports only the kernel's generated API (gen/kernel/v1) and connect,
// never internal/, so it can move out of this repository.
//
// # Replay-safe keys
//
// Every write takes a request_id. A caller derives it from its run and its
// pause (RequestID), never from a clock or a random number, so a retry, a
// replay or a redeploy that pauses again finds the same Item. The same key
// with a different question is refused (IDEMPOTENCY_KEY_REUSED), as a
// final error.
//
// The kernel scopes a key to the agent, the user it acts for and the agent
// session: a worker must reuse one session ID across restarts (its config),
// or a replayed ask is refused instead of finding its Item (docs/journal.md,
// Later: leave the session out of the key).
//
// # Known gaps (the spike)
//
//   - A workflow ID reused for a new run (after the first run finished)
//     derives the same keys, so it finds the first run's Items and their
//     answers. Put something run-specific in the pause name when a workflow
//     ID is reused.
//   - ListChanges' mine matches the agent and the user it acts for, not the
//     run: a follower also hears the Items other runs of the same agent
//     asked. Their signals go to workflows that are not waiting, and are
//     dropped.
package askperson

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
)

// errNotBuilt is what every stub returns until the step is built.
var errNotBuilt = errors.New("askperson: not built yet")

// AgentSessionHeader carries the agent session's ID on every call (the
// kernel's api.AgentSessionHeader, spelled out: this package does not
// import internal/).
const AgentSessionHeader = "Pli-Agent-Session"

// Kernel is the calls the client makes. A kernelv1connect.ItemServiceClient
// satisfies it.
type Kernel interface {
	CreateItem(context.Context, *connect.Request[kernelv1.CreateItemRequest]) (*connect.Response[kernelv1.CreateItemResponse], error)
	GetItem(context.Context, *connect.Request[kernelv1.GetItemRequest]) (*connect.Response[kernelv1.GetItemResponse], error)
	TransitionItem(context.Context, *connect.Request[kernelv1.TransitionItemRequest]) (*connect.Response[kernelv1.TransitionItemResponse], error)
	ListChanges(context.Context, *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error)
}

// Dial returns a kernel client that calls as an agent: its own token, and
// the session's ID in the AgentSessionHeader.
func Dial(hc connect.HTTPClient, baseURL, token, session string, opts ...connect.ClientOption) kernelv1connect.ItemServiceClient {
	return nil
}

// Question is what an agent asks. To is whom it asks (user:<id>); question@1
// requires it.
type Question struct {
	Text        string
	Context     string
	Choices     []string
	Recommended string
	To          string
}

// Approval is the step an agent proposes. Amount is 0 when there is none
// (action_approval@1 requires it).
type Approval struct {
	Action string
	Target string
	Amount int64
	Why    string
}

// Outcome is where a question or an approval stands.
type Outcome string

const (
	Waiting   Outcome = "waiting"   // nobody has decided yet
	Answered  Outcome = "answered"  // a question's answer
	Approved  Outcome = "approved"  // approved, with the approver's values
	Refused   Outcome = "refused"   // refused, with a reason
	NotYet    Outcome = "not_yet"   // the approver said "Not yet", with a note (askworkflow only)
	Expired   Outcome = "expired"   // nobody decided in time: no
	Withdrawn Outcome = "withdrawn" // the agent, or the person it works for, withdrew it
	TimedOut  Outcome = "timed_out" // the workflow's own timeout withdrew it (askworkflow only)
)

// Answer is a question's outcome; Text is set when it was answered.
type Answer struct {
	Item    string
	Outcome Outcome
	Text    string
}

// Decision is an approval's outcome. Target and Amount are the approver's
// values, never the proposal's; Note is "Not yet"'s, Reason a refusal's.
type Decision struct {
	Item    string
	Outcome Outcome
	Target  string
	Amount  int64
	Note    string
	Reason  string
}

// Approved says whether the step may go ahead: only an approval does.
// Expired, refused and withdrawn are all no.
func (d Decision) Approved() bool { return false }

// RefusedError is a kernel refusal: the request is wrong, and asking again
// will not help. Code is the API's reason (IDEMPOTENCY_KEY_REUSED, ...).
type RefusedError struct {
	Code string
	Err  error
}

func (e *RefusedError) Error() string { return "the kernel refused the call: " + e.Code }
func (e *RefusedError) Unwrap() error { return e.Err }

// ErrAlreadyDecided is Withdraw's answer when a person decided first (or it
// expired, or was withdrawn): nothing was written.
var ErrAlreadyDecided = errors.New("askperson: already decided")

// RequestID is the key of one pause of one run: "<run>:<pause>".
func RequestID(run, pause string) string { return "" }

// Client asks, reads and withdraws, as one agent session.
type Client struct {
	Kernel       Kernel
	Parent       string // namespaces/{ns}
	QuestionType string // namespaces/{ns}/types/question/versions/1
	ApprovalType string // namespaces/{ns}/types/action_approval/versions/1
}

// New returns a client for the namespace, asking with question@1 and
// action_approval@1.
func New(k Kernel, namespace string) *Client { return &Client{Kernel: k} }

// AskQuestion creates the question (or finds the one this key created) and
// returns its name.
func (c *Client) AskQuestion(ctx context.Context, requestID string, q Question) (string, error) {
	return "", errNotBuilt
}

// AskApproval creates the approval (or finds the one this key created) and
// returns its name.
func (c *Client) AskApproval(ctx context.Context, requestID string, a Approval) (string, error) {
	return "", errNotBuilt
}

// ReadAnswer reads a question as the agent may see it (GetItem, projected).
func (c *Client) ReadAnswer(ctx context.Context, item string) (Answer, error) {
	return Answer{}, errNotBuilt
}

// ReadDecision reads an approval as the agent may see it.
func (c *Client) ReadDecision(ctx context.Context, item string) (Decision, error) {
	return Decision{}, errNotBuilt
}

// Withdraw withdraws a question or an approval that still waits. A decided
// one is ErrAlreadyDecided.
func (c *Client) Withdraw(ctx context.Context, requestID, item string) error {
	return errNotBuilt
}
