package mirror

// Items mirrored from a workflow, Phase M (mixed): the sample's other
// half. The order is an order_review: the workflow owns its record and
// moves it by its mirror moves; an approver decides the review in the
// kernel. The kernel cannot reach the workflow (it runs on the user's own
// machine), so the workflow's side asks:
//
//   - FollowWorkflow, one per user, polls ListChanges for the assistant's
//     own Items that someone else changed (mine, skip_own, a 25 s wait),
//     from the cursor it keeps in its state, and signals the workflow
//     that follows each Item (WorkflowID, by convention from the external
//     ID). It moves the cursor on only once the signals are sent, and
//     carries it across Continue-As-New: delivery is at least once.
//   - ReviewWorkflow mirrors the order, moves it to review when it is over
//     the limit, waits for a signal that says the review is decided, and
//     ships an approved order. A signal whose commit_seq is not newer
//     than the last one heard is a duplicate, and ignored.

import (
	"context"
	"errors"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/structpb"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// ReviewKernel is the calls the review's activities and the follower make.
// A kernelv1connect.ItemServiceClient satisfies it.
type ReviewKernel interface {
	MirrorItem(context.Context, *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error)
	TransitionItem(context.Context, *connect.Request[kernelv1.TransitionItemRequest]) (*connect.Response[kernelv1.TransitionItemResponse], error)
	ListChanges(context.Context, *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error)
}

// SignalChanged is the signal the follower sends a review workflow.
const SignalChanged = "kernel-changed"

// PollWait is how long one ListChanges call waits for a change, in
// seconds (the kernel's most is 30).
const PollWait = 25

// WorkflowID is the ID of the workflow that follows the Item with this
// external ID: the convention both sides keep (the kernel stores no
// subscriber).
func WorkflowID(externalID string) string { return "order:" + externalID }

// Heard is what a signal carries: the Item, the commit_seq of its latest
// change, and its state. Opaque IDs and a state name only, never a field
// value: the workflow's history is outside the kernel. For one Item,
// commit_seq grows with every write (the row lock orders them), so a
// signal with a commit_seq not above the last one heard is old news.
type Heard struct {
	Item      string // namespaces/{ns}/items/{id}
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

// FollowActivities holds the follower's kernel client and namespace.
type FollowActivities struct {
	Kernel ReviewKernel
	Parent string
}

// Poll asks for the assistant's own Items that someone else changed after
// the cursor (empty: from now), waiting up to PollWait seconds.
func (a *FollowActivities) Poll(ctx context.Context, after string) (Poll, error) {
	res, err := a.Kernel.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{
		Parent: a.Parent, After: after, Mine: true, SkipOwn: true, WaitSeconds: PollWait,
	}))
	if err != nil {
		return Poll{}, kernelError(err)
	}
	out := Poll{Next: res.Msg.Next}
	for _, c := range res.Msg.Changes {
		// Only a mirrored Item has a workflow that follows it by this
		// convention (a question the assistant asked has none).
		ext := c.GetItem().GetMirror().GetExternalId()
		if ext == "" {
			continue
		}
		out.Signals = append(out.Signals, Signal{WorkflowID: WorkflowID(ext),
			Heard: Heard{Item: c.Item.Name, CommitSeq: c.CommitSeq, State: c.Item.State}})
	}
	return out, nil
}

// kernelError makes a kernel refusal final (a bug to see, not to retry)
// and leaves anything else (the network, a timeout) to the retry policy.
func kernelError(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) && refusal(ce.Code()) {
		return temporal.NewNonRetryableApplicationError("the kernel refused the call", ce.Code().String(), err)
	}
	return err
}

// FollowInput is the follower's input, and what Continue-As-New carries.
type FollowInput struct {
	// After is the cursor to ask from.
	After string
	// MaxPolls: after this many polls the run continues as new, carrying
	// the cursor. Zero: never.
	MaxPolls int
}

// FollowWorkflow polls and signals, forever (or until MaxPolls).
// Deterministic: the cursor lives in the workflow's state, and the only
// I/O is the activity and the signals, both through the SDK.
func FollowWorkflow(ctx workflow.Context, in FollowInput) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: (PollWait + 15) * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: time.Minute},
	})
	var a *FollowActivities // only its method's name is used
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
				// The workflow has finished: nobody is waiting to hear.
			case err != nil:
				// The cursor stays where it was: the next run asks again.
				return err
			}
		}
		// Only now, every signal sent: at least once.
		after = p.Next
	}
	return workflow.NewContinueAsNewError(ctx, FollowWorkflow, FollowInput{After: after, MaxPolls: in.MaxPolls})
}

// Review is the order the review workflow owns.
type Review struct {
	ID        string // the kernel's external_id
	Reference string
	Total     int
	Carrier   string
}

// ReviewInput is the review workflow's input: the order, and the total
// above which a person reviews it.
type ReviewInput struct {
	Order Review
	Limit int
}

// ReviewActivities holds what the review's activities need.
type ReviewActivities struct {
	Kernel ReviewKernel
	Parent string
	Type   string // namespaces/{ns}/types/order_review/versions/1
}

// MirrorReviewInput is one MirrorItem write of the order's record.
type MirrorReviewInput struct {
	WorkflowID string
	SourceSeq  int64
	Order      Review
}

// MirrorReview sends the order's record (no state: the Type's) and
// returns the Item's name.
func (a *ReviewActivities) MirrorReview(ctx context.Context, in MirrorReviewInput) (string, error) {
	fields := map[string]any{"f_reference": in.Order.Reference}
	if in.Order.Total != 0 {
		fields["f_total"] = strconv.Itoa(in.Order.Total) // an int travels as a string
	}
	if in.Order.Carrier != "" {
		fields["f_carrier"] = in.Order.Carrier
	}
	record, err := structpb.NewStruct(fields)
	if err != nil {
		return "", temporal.NewNonRetryableApplicationError("the order is not a record", "Malformed", err)
	}
	res, err := a.Kernel.MirrorItem(ctx, connect.NewRequest(&kernelv1.MirrorItemRequest{
		Parent: a.Parent, RequestId: RequestID(in.WorkflowID, in.SourceSeq), Type: a.Type,
		ExternalId: in.Order.ID, SourceSeq: in.SourceSeq, Fields: record,
	}))
	if err != nil {
		return "", kernelError(err)
	}
	return res.Msg.GetItem().GetName(), nil
}

// MoveInput is one of the workflow's mirror moves.
type MoveInput struct {
	Item      string
	To        string
	RequestID string
}

// Move makes a mirror move with TransitionItem.
// A refusal (a person decided first, so the move is not from this state)
// is final, as every refusal is.
func (a *ReviewActivities) Move(ctx context.Context, in MoveInput) error {
	_, err := a.Kernel.TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{
		Name: in.Item, RequestId: in.RequestID, ToState: in.To,
	}))
	if err != nil {
		return kernelError(err)
	}
	return nil
}

// ReviewWorkflow keeps the order and returns the state it ends in:
// shipped, or the review's refusal (rejected, expired).
//
// One counter numbers every write, mirror or move, so a retried activity
// is one write and replay numbers them the same way.
func ReviewWorkflow(ctx workflow.Context, in ReviewInput) (string, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2},
	})
	id := workflow.GetInfo(ctx).WorkflowExecution.ID
	var a *ReviewActivities // only its methods' names are used
	var seq int64
	seq++
	var item string
	if err := workflow.ExecuteActivity(ctx, a.MirrorReview, MirrorReviewInput{WorkflowID: id, SourceSeq: seq, Order: in.Order}).
		Get(ctx, &item); err != nil {
		return "", err
	}
	move := func(to string) error {
		seq++ // before the write, so a retry and a replay reuse the number
		return workflow.ExecuteActivity(ctx, a.Move, MoveInput{Item: item, To: to, RequestID: RequestID(id, seq)}).Get(ctx, nil)
	}
	if in.Order.Total <= in.Limit {
		if err := move("picking"); err != nil {
			return "", err
		}
		return "shipped", move("shipped")
	}
	if err := move("review"); err != nil {
		return "", err
	}
	// Wait for the review's decision. A signal not newer than the last one
	// heard is old news (delivery is at least once, in any order).
	ch := workflow.GetSignalChannel(ctx, SignalChanged)
	var last int64
	for {
		var h Heard
		ch.Receive(ctx, &h)
		if h.CommitSeq <= last {
			continue
		}
		last = h.CommitSeq
		switch h.State {
		case "picking": // approved
			return "shipped", move("shipped")
		case "rejected", "expired", "canceled":
			return h.State, nil
		}
	}
}
