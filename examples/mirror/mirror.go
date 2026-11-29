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

	"connectrpc.com/connect"
	"go.temporal.io/sdk/workflow"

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

// MirrorOrder sends the whole order with MirrorItem.
func (a *Activities) MirrorOrder(ctx context.Context, in MirrorInput) (string, error) {
	return "", errors.New("mirror: MirrorOrder is not built yet (Phase B: tests first)")
}

// RequestID is the write's idempotency key: the workflow ID and its number.
func RequestID(workflowID string, seq int64) string {
	return ""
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
// source_seq used.
func OrderWorkflow(ctx workflow.Context, in OrderInput) (int64, error) {
	return 0, errors.New("mirror: OrderWorkflow is not built yet (Phase B: tests first)")
}
