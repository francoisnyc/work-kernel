package lifecycle

import (
	"errors"
	"slices"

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

// ErrMirrorStateIsTheTypes (Phase M): a mirror write sends a state where
// the Type owns the state; it moves the Item by its mirror moves instead.
var ErrMirrorStateIsTheTypes = errors.New("lifecycle: a mirror write sends a state, but the state is the Type's")

// NotOwnedError (Phase M): a mirror write sends a field the mirror does
// not own. Field is the first such, by ID.
type NotOwnedError struct{ Field string }

func (e *NotOwnedError) Error() string {
	return "lifecycle: a mirror write sends " + e.Field + ", which the mirror does not own"
}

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
// record holds only fields the mirror owns (NotOwnedError). Then the
// state: where the source sets it (mirror.state: true), one the Type
// declares (ErrMirrorState); where it is the Type's (Phase M), none may be
// sent (ErrMirrorStateIsTheTypes), and the Item keeps its state, or, on a
// create, lands in the initial one.
func Mirror(t *typedef.Type, in MirrorInput) (MirrorDecision, error) {
	if !t.Mirrored() {
		return MirrorDecision{}, ErrNotMirrored
	}
	if in.SourceSeq < 1 {
		return MirrorDecision{}, ErrSourceSeq
	}
	if !in.Creating && in.SourceSeq <= in.LastSourceSeq {
		return MirrorDecision{Outcome: MirrorSuperseded}, nil
	}
	sent := slices.Sorted(slices.Values(in.Sent))
	for _, f := range sent {
		if !t.Owned(f) {
			return MirrorDecision{}, &NotOwnedError{Field: f}
		}
	}
	state := in.State
	switch {
	case t.MirrorOwnsState():
		if state == "" {
			return MirrorDecision{}, ErrMirrorState
		}
	case state != "":
		return MirrorDecision{}, ErrMirrorStateIsTheTypes
	case in.Creating:
		state = t.InitialState
	default:
		state = in.Current
	}
	st, ok := t.State(state)
	if !ok {
		return MirrorDecision{}, ErrMirrorState
	}
	d := MirrorDecision{Outcome: MirrorApplied, State: st.ID, Category: st.Category}
	switch {
	case in.Creating:
		d.Entered = true
	case state != in.Current:
		d.Entered, d.From = true, in.Current
	}
	// The record replaces the owned fields: what the Item holds of them
	// and the record leaves out is cleared. The others are people's.
	for _, f := range in.Have {
		if t.Owned(f) && !slices.Contains(in.Sent, f) {
			d.Clears = append(d.Clears, f)
		}
	}
	slices.Sort(d.Clears)
	return d, nil
}

// EntersState reports whether an event puts its Item in a state, and
// which: a create (its first state), a transition (the state it moved
// to), or a mirrored event that changed the state (its payload's to).
// Every reader of "the event that entered the state" asks it, so a
// mirrored state counts wherever a transition does.
func EntersState(op string, payload map[string]any) (state string, ok bool) {
	key := ""
	switch op {
	case "create":
		key = "state"
	case "transition", OpMirrored:
		key = "to"
	default:
		return "", false
	}
	s, ok := payload[key].(string)
	if !ok || s == "" {
		return "", false
	}
	return s, true
}

// EntrySQL is the SQL condition "this event (alias e) entered its Item's
// state", the same rule as EntersState: a create, a transition, or a
// mirrored event whose payload has to. The queries that look for an
// Item's latest entry use it, in place of op in ('create', 'transition').
func EntrySQL(e string) string {
	return "(" + e + ".op in ('create', 'transition') or (" + e + ".op = '" + OpMirrored + "' and " + e + ".payload ? 'to'))"
}
