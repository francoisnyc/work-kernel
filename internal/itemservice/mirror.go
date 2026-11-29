package itemservice

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// Items mirrored from a workflow, Phase B (docs/plans/mirror-from-a-workflow.md).

// MirrorRequest is a MirrorItem write: an upsert by external ID, with a
// full replace of the fields the mirror owns.
type MirrorRequest struct {
	IdempotencyKey string
	Principal      item.Principal
	// The Type version: a Type that declares mirror; the latest version
	// when the write creates the Item, the Item's own afterwards.
	TypeID      string
	TypeVersion int
	// ExternalID is the source's own ID, opaque, at most MaxExternalID
	// bytes. With the Type, the writer and the user it acts for, it names
	// the Item.
	ExternalID string
	// SourceSeq is the source's order, positive.
	SourceSeq int64
	// State is one of the Type's states.
	State string
	// Fields is the whole record, keyed by field ID: an owned field it
	// leaves out is cleared.
	Fields map[string]any
	// Only when the write creates the Item, ignored afterwards.
	ContainerID *uuid.UUID `json:",omitempty"`
	Narrow      *Narrow    `json:",omitempty"`
}

// MaxExternalID is the longest external ID accepted, in bytes.
const MaxExternalID = 200

// errNotBuilt marks the Phase B stubs: the tests come first.
var errNotBuilt = errors.New("itemservice: not built yet (Phase B: tests first)")

// Mirror writes a mirrored Item's record (MirrorItem). One transaction like
// every write: the key claimed, the Item found or created under a lock on
// its mirror key, its row locked, then lifecycle.Mirror decides. A
// source_seq not greater than the last applied writes nothing but the key's
// answer: Outcome MirrorSuperseded, with the Item's latest item_seq and
// commit_seq. Only the Type's mirror.by may call it, acting for the
// Item's user in a session the user's own credential started.
func (k *Service) Mirror(ctx context.Context, req MirrorRequest) (WriteResult, error) {
	return WriteResult{}, errNotBuilt
}
