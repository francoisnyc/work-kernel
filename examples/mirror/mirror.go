// Package mirror is a sample for the other system (Items mirrored from a
// workflow, Phase B, §5): a Temporal workflow that owns an order and
// mirrors it into the kernel with MirrorItem. It is not kernel code.
//
// What the workflow keeps, so that replay and retries are safe:
//
//   - source_seq: a counter in the workflow's state, increased before each
//     write and carried across Continue-As-New, so replay gives the same
//     numbers;
//   - request_id: the workflow ID and that number, so a retried activity
//     is one write;
//   - SUPERSEDED is success (a newer write already landed); any other
//     refusal is a bug to see, not to retry: a non-retryable error.
package mirror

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

// Kernel is the one call the activity makes. A kernelv1connect
// ItemServiceClient satisfies it: in Go, a type satisfies an interface by
// having its methods, with no "implements" clause.
type Kernel interface {
	MirrorItem(context.Context, *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error)
}

// Order is the record the workflow owns.
type Order struct {
	ID        string // the source's own ID: the kernel's external_id
	Reference string
	Lines     int
	Carrier   string
	State     string // received, picking, shipped, canceled
}

// MirrorInput is one write: the order as it is now, and its number.
type MirrorInput struct {
	WorkflowID string
	SourceSeq  int64
	Order      Order
}

// Activities holds what the activity needs: the kernel client, and where
// the order lives (namespaces/{ns}, and the Type version's name).
type Activities struct {
	Kernel Kernel
	Parent string
	Type   string
}

// Outcomes the activity reports.
const (
	Applied    = "applied"
	Superseded = "superseded"
)

// MirrorOrder sends the whole order with MirrorItem: every field, so the
// kernel holds exactly this record. SUPERSEDED is success: a newer write
// already landed. Any refusal is final: retrying cannot fix it.
func (a *Activities) MirrorOrder(ctx context.Context, in MirrorInput) (string, error) {
	fields := map[string]any{"f_reference": in.Order.Reference}
	if in.Order.Lines != 0 {
		fields["f_lines"] = strconv.Itoa(in.Order.Lines) // an int travels as a string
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
		ExternalId: in.Order.ID, SourceSeq: in.SourceSeq, State: in.Order.State, Fields: record,
	}))
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) && refusal(ce.Code()) {
			return "", temporal.NewNonRetryableApplicationError("the kernel refused the mirror", ce.Code().String(), err)
		}
		return "", err // the network, a timeout, an unavailable kernel: retry
	}
	if res.Msg.Outcome == kernelv1.MirrorOutcome_MIRROR_OUTCOME_SUPERSEDED {
		return Superseded, nil
	}
	return Applied, nil
}

// refusal reports whether a code says the kernel judged the request: a
// bug to see, never to retry.
func refusal(c connect.Code) bool {
	switch c {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodePermissionDenied,
		connect.CodeFailedPrecondition, connect.CodeAlreadyExists, connect.CodeUnauthenticated:
		return true
	}
	return false
}

// RequestID is the write's idempotency key: the workflow ID and its number.
func RequestID(workflowID string, seq int64) string {
	return workflowID + ":" + strconv.FormatInt(seq, 10)
}

// OrderInput is the workflow's input, and what Continue-As-New carries.
type OrderInput struct {
	// Seq is the last source_seq used, carried across Continue-As-New.
	Seq int64
	// Updates are the order's states to mirror, in order (a stand-in for
	// the signals a real workflow would receive).
	Updates []Order
	// MaxPerRun: after this many writes the run continues as new,
	// carrying Seq. Zero: never.
	MaxPerRun int
}

// OrderWorkflow mirrors each update in turn and returns the last
// source_seq used. Deterministic: the counter lives in the workflow's
// state, so replay numbers every write the same way.
func OrderWorkflow(ctx workflow.Context, in OrderInput) (int64, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2},
	})
	id := workflow.GetInfo(ctx).WorkflowExecution.ID
	var a *Activities // only its method's name is used: Temporal looks the activity up by it
	seq := in.Seq
	for i, o := range in.Updates {
		if in.MaxPerRun > 0 && i == in.MaxPerRun {
			return seq, workflow.NewContinueAsNewError(ctx, OrderWorkflow,
				OrderInput{Seq: seq, Updates: in.Updates[i:], MaxPerRun: in.MaxPerRun})
		}
		seq++ // before the write, so a retry and a replay reuse the number
		var outcome string
		if err := workflow.ExecuteActivity(ctx, a.MirrorOrder, MirrorInput{WorkflowID: id, SourceSeq: seq, Order: o}).
			Get(ctx, &outcome); err != nil {
			return seq, err
		}
	}
	return seq, nil
}
