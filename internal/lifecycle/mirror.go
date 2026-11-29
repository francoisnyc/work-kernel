package lifecycle

import (
	"errors"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Items mirrored from a workflow, Phase B. Setting a mirrored Item's state
// is a lifecycle decision like a transition, so it is made here, in one
// pure function used by the item service and the workflow alike.

// OpMirrored is the event kind of a MirrorItem write that replaced an
// existing mirrored Item's record. The write that creates the Item is a
// create, marked mirror in its payload.
const OpMirrored = "mirrored"

// A mirror write's outcome (WriteResult.Outcome, the API's MirrorOutcome).
const (
	MirrorApplied    = "applied"
	MirrorSuperseded = "superseded"
)

// ErrNotMirrored: the Type declares no mirror, so Mirror decides nothing.
var ErrNotMirrored = errors.New("lifecycle: the Type is not mirrored")

// ErrMirrorState: the state sent is not one of the Type's states.
var ErrMirrorState = errors.New("lifecycle: a mirror write names a state the Type does not declare")

// ErrSourceSeq: a mirror write's source_seq is not positive.
var ErrSourceSeq = errors.New("lifecycle: a mirror write's source_seq must be positive")

// MirrorInput is what Mirror decides from: the Item as it stands (nothing
// when the write creates it) and the record sent.
type MirrorInput struct {
	// Creating: no Item has this external ID yet. Current, LastSourceSeq
	// and Have are then empty.
	Creating bool
	// Current is the Item's state; LastSourceSeq the last source_seq
	// applied to it.
	Current       string
	LastSourceSeq int64
	// Have are the field IDs the Item holds a value for now.
	Have []string
	// The record sent: its source_seq, its state, and the field IDs it
	// holds a value for.
	SourceSeq int64
	State     string
	Sent      []string
}

// MirrorDecision is what a mirror write does.
type MirrorDecision struct {
	// Outcome is MirrorApplied or MirrorSuperseded. A superseded write
	// writes nothing, and the rest of the decision is empty.
	Outcome string
	// State and Category: the state the Item is in after the write.
	State, Category string
	// Entered: the write puts the Item in a state (it creates the Item,
	// or the state differs from Current). From is the state left, empty
	// on a create.
	Entered bool
	From    string
	// Clears are the owned fields the Item holds that the record leaves
	// out, sorted: the write clears them.
	Clears []string
}

// Mirror decides a mirror write on an Item of Type t. It is pure: no I/O,
// no clock, no randomness, and it does not modify its arguments.
//
// The order comes first: a source_seq not greater than the last one
// applied is MirrorSuperseded, whatever else the record says. Then the
// state must be one the Type declares (ErrMirrorState).
func Mirror(t *typedef.Type, in MirrorInput) (MirrorDecision, error) {
	return MirrorDecision{}, errors.New("lifecycle: Mirror is not built yet (Phase B: tests first)")
}

// EntersState reports whether an event puts its Item in a state, and
// which: a create (its first state), a transition (the state it moved
// to), or a mirrored event that changed the state (its payload's to).
// Every reader of "the event that entered the state" asks it, so a
// mirrored state counts wherever a transition does.
func EntersState(op string, payload map[string]any) (state string, ok bool) {
	return "", false
}
