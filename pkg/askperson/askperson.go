// Package askperson is a Go client for "Ask a person": an agent asks a
// person a question, or for an approval of a step it would take, and reads
// the answer. The kernel holds the rules (the question and action_approval
// Types); this package only creates, reads and withdraws those Items.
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
	"fmt"
	"strconv"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/structpb"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
)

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
// the session's ID in the AgentSessionHeader. A service (service:<id>,
// Ask a person, step 4) calls with its token alone: pass an empty session.
func Dial(hc connect.HTTPClient, baseURL, token, session string, opts ...connect.ClientOption) kernelv1connect.ItemServiceClient {
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token)
			// A service's token is the credential alone (Ask a person,
			// step 4): an empty session sends no header at all.
			if session != "" {
				req.Header().Set(AgentSessionHeader, session)
			}
			return next(ctx, req)
		}
	})
	return kernelv1connect.NewItemServiceClient(hc, baseURL, append([]connect.ClientOption{connect.WithInterceptors(auth)}, opts...)...)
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

// outcomes maps the two Types' states to outcomes. Both Types name their
// states this way; a state not here is still waiting.
var outcomes = map[string]Outcome{
	"answered": Answered, "approved": Approved, "refused": Refused,
	"expired": Expired, "withdrawn": Withdrawn,
}

func outcomeOf(state string) Outcome {
	if o, ok := outcomes[state]; ok {
		return o
	}
	return Waiting
}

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
func (d Decision) Approved() bool { return d.Outcome == Approved }

// RefusedError is a kernel refusal: the request is wrong, and asking again
// will not help. Code is the API's reason (IDEMPOTENCY_KEY_REUSED, ...),
// or the connect code when the error carries none.
type RefusedError struct {
	Code string
	Err  error
}

func (e *RefusedError) Error() string { return "the kernel refused the call: " + e.Code }
func (e *RefusedError) Unwrap() error { return e.Err }

// ErrAlreadyDecided is Withdraw's answer when a person decided first (or it
// expired, or was withdrawn): nothing was written.
var ErrAlreadyDecided = errors.New("askperson: already decided")

// kernelError makes a refusal a *RefusedError and leaves anything else (the
// network, a timeout, the server down) as it is, for the caller to retry.
func kernelError(err error) error {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Code() {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodePermissionDenied,
		connect.CodeFailedPrecondition, connect.CodeAlreadyExists, connect.CodeUnauthenticated:
	default:
		return err
	}
	code := ce.Code().String()
	for _, d := range ce.Details() {
		if v, e := d.Value(); e == nil {
			if info, ok := v.(*errdetails.ErrorInfo); ok && info.Reason != "" {
				code = info.Reason
			}
		}
	}
	return &RefusedError{Code: code, Err: err}
}

// RequestID is the key of one pause of one run: "<run>:<pause>".
func RequestID(run, pause string) string { return run + ":" + pause }

// Client asks, reads and withdraws, as one agent session or one service.
type Client struct {
	Kernel       Kernel
	Parent       string // namespaces/{ns}
	QuestionType string // namespaces/{ns}/types/question/versions/5
	ApprovalType string // namespaces/{ns}/types/action_approval/versions/6
}

// Option changes a new client (a function that sets a field: Go's usual
// stand-in for Java's builder).
type Option func(*Client)

// WithVersions asks with question@<question> and
// action_approval@<approval>. Only the latest versions are open to new
// Items (question@5, and action_approval@6, which closes @1 to @5), so
// it is for a kernel that has not registered them yet, or a later one.
func WithVersions(question, approval int) Option {
	return func(c *Client) {
		c.QuestionType = fmt.Sprintf("%s/types/question/versions/%d", c.Parent, question)
		c.ApprovalType = fmt.Sprintf("%s/types/action_approval/versions/%d", c.Parent, approval)
	}
}

// New returns a client for the namespace, asking with question@5 and
// action_approval@6 unless an option says otherwise: the only versions
// open to new Items, and private (read only by whoever asked and the
// person asked, or the approvers and whoever decided).
func New(k Kernel, namespace string, opts ...Option) *Client {
	parent := "namespaces/" + namespace
	c := &Client{Kernel: k, Parent: parent,
		QuestionType: parent + "/types/question/versions/5",
		ApprovalType: parent + "/types/action_approval/versions/6"}
	for _, o := range opts {
		o(c)
	}
	return c
}

// AskQuestion creates the question (or finds the one this key created) and
// returns its name.
func (c *Client) AskQuestion(ctx context.Context, requestID string, q Question) (string, error) {
	f := map[string]any{"f_question": q.Text, "f_to": q.To}
	if q.Context != "" {
		f["f_context"] = q.Context
	}
	if len(q.Choices) > 0 {
		choices := make([]any, len(q.Choices))
		for i, ch := range q.Choices {
			choices[i] = ch
		}
		f["f_choices"] = choices
	}
	if q.Recommended != "" {
		f["f_recommended"] = q.Recommended
	}
	return c.create(ctx, requestID, c.QuestionType, f)
}

// AskApproval creates the approval (or finds the one this key created) and
// returns its name.
func (c *Client) AskApproval(ctx context.Context, requestID string, a Approval) (string, error) {
	f := map[string]any{"f_action": a.Action, "f_target": a.Target,
		"f_amount": strconv.FormatInt(a.Amount, 10)} // an int travels as a string
	if a.Why != "" {
		f["f_why"] = a.Why
	}
	return c.create(ctx, requestID, c.ApprovalType, f)
}

func (c *Client) create(ctx context.Context, requestID, typ string, f map[string]any) (string, error) {
	fields, err := structpb.NewStruct(f)
	if err != nil {
		return "", err
	}
	res, err := c.Kernel.CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: c.Parent, RequestId: requestID, Type: typ, Fields: fields}))
	if err != nil {
		return "", kernelError(err)
	}
	return res.Msg.GetItem().GetName(), nil
}

// ReadAnswer reads a question as the agent may see it (GetItem, projected).
func (c *Client) ReadAnswer(ctx context.Context, item string) (Answer, error) {
	it, err := c.get(ctx, item)
	if err != nil {
		return Answer{}, err
	}
	a := Answer{Item: it.Name, Outcome: outcomeOf(it.State)}
	if a.Outcome == Answered {
		a.Text = str(it, "f_answer")
	}
	return a, nil
}

// ReadDecision reads an approval as the agent may see it.
func (c *Client) ReadDecision(ctx context.Context, item string) (Decision, error) {
	it, err := c.get(ctx, item)
	if err != nil {
		return Decision{}, err
	}
	d := Decision{Item: it.Name, Outcome: outcomeOf(it.State), Note: str(it, "f_note")}
	switch d.Outcome {
	case Approved:
		d.Target = str(it, "f_approved_target")
		d.Amount = num(it, "f_approved_amount")
	case Refused:
		d.Reason = str(it, "f_reason")
	}
	return d, nil
}

func (c *Client) get(ctx context.Context, item string) (*kernelv1.Item, error) {
	res, err := c.Kernel.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: item}))
	if err != nil {
		return nil, kernelError(err)
	}
	return res.Msg.GetItem(), nil
}

// str is a string field's value, "" when it is not set.
func str(it *kernelv1.Item, id string) string {
	return it.GetFields().GetFields()[id].GetStringValue()
}

// num is an int field's value: an int travels as a string (int64 does not
// fit a JSON number); a plain number is taken too. 0 when not set.
func num(it *kernelv1.Item, id string) int64 {
	v := it.GetFields().GetFields()[id]
	if s := v.GetStringValue(); s != "" {
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	}
	return int64(v.GetNumberValue())
}

// Withdraw withdraws a question or an approval that still waits. A decided
// one is ErrAlreadyDecided.
func (c *Client) Withdraw(ctx context.Context, requestID, item string) error {
	_, err := c.Kernel.TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{
		Name: item, RequestId: requestID, ToState: "withdrawn"}))
	if err == nil {
		return nil
	}
	err = kernelError(err)
	var refused *RefusedError
	if errors.As(err, &refused) && refused.Code == "NO_TRANSITION" {
		return ErrAlreadyDecided
	}
	return err
}

// Changes is one ListChanges call for the follower: the Items this agent
// created for its user that someone else changed after the cursor (empty:
// from now), waiting up to waitSeconds (at most 30) for one.
func (c *Client) Changes(ctx context.Context, after string, waitSeconds int32) (*kernelv1.ListChangesResponse, error) {
	res, err := c.Kernel.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{
		Parent: c.Parent, After: after, Mine: true, SkipOwn: true, WaitSeconds: waitSeconds}))
	if err != nil {
		return nil, kernelError(err)
	}
	return res.Msg, nil
}
