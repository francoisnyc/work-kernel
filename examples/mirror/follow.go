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
//
// Phase B stub: the types and names are the tests'; nothing is built yet.

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/workflow"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// errNotBuilt: the sample's Phase M half is a stub until Phase C.
var errNotBuilt = errors.New("mirror: not built yet (Phase M)")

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
	return Poll{}, errNotBuilt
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
func FollowWorkflow(ctx workflow.Context, in FollowInput) error {
	return errNotBuilt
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
	return "", errNotBuilt
}

// MoveInput is one of the workflow's mirror moves.
type MoveInput struct {
	Item      string
	To        string
	RequestID string
}

// Move makes a mirror move with TransitionItem.
func (a *ReviewActivities) Move(ctx context.Context, in MoveInput) error {
	return errNotBuilt
}

// ReviewWorkflow keeps the order and returns the state it ends in:
// shipped, or the review's refusal (rejected, expired).
func ReviewWorkflow(ctx workflow.Context, in ReviewInput) (string, error) {
	return "", errNotBuilt
}
