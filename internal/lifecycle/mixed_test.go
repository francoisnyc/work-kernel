// Tests for lifecycle.Mirror on a mixed Type (Items mirrored from a
// workflow, Phase M), negative first:
//
//   - A record with a field the mirror does not own is refused
//     (NotOwnedError naming it), not ignored.
//   - Where the Type owns the state, a record that sends one is
//     ErrMirrorStateIsTheTypes: the mirror moves the Item by its moves.
//   - The order still comes first: a late write is superseded, whatever
//     else it says.
//   - Clears only the owned fields the record leaves out; a people's
//     field the Item holds is left alone (acceptance 9).
//   - The Type's own state: a create lands in the initial state; a later
//     write keeps the state the Item is in and enters nothing.
//   - The source's state with a list: set as sent, as in Phase B.
package lifecycle_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const mixedReview = `
id: lmreview
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
  - {id: f_total, type: int}
  - {id: f_reason, type: string, writable_by: [people]}
states:
  - {id: received, category: waiting}
  - {id: review, category: waiting}
  - {id: picking, category: active}
transitions:
  - {from: received, to: review, allowed: [mirror]}
  - {from: review, to: picking, allowed: ['role:approver'], except: [creator]}
mirror: {by: agent:assistant, state: false, owns: [f_ref, f_total]}
`

const mixedSource = `
id: lmsource
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
  - {id: f_total, type: int}
  - {id: f_reason, type: string, writable_by: [people]}
states:
  - {id: received, category: waiting}
  - {id: decided, category: done}
mirror: {by: agent:assistant, state: true, owns: [f_ref, f_total]}
`

func mixedType(t *testing.T, src string) *typedef.Type {
	t.Helper()
	ty, err := typedef.Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return ty
}

func TestMixed_AFieldTheMirrorDoesNotOwn_IsRefused(t *testing.T) {
	for _, src := range []string{mixedReview, mixedSource} {
		ty := mixedType(t, src)
		state := ""
		if ty.MirrorOwnsState() {
			state = "received"
		}
		for _, creating := range []bool{true, false} {
			in := lifecycle.MirrorInput{Creating: creating, SourceSeq: 2, State: state, Sent: []string{"f_reason", "f_ref"}}
			if !creating {
				in.Current, in.LastSourceSeq = "received", 1
			}
			_, err := lifecycle.Mirror(ty, in)
			var no *lifecycle.NotOwnedError
			if !errors.As(err, &no) || no.Field != "f_reason" {
				t.Errorf("%s, creating %v: err = %v, want NotOwnedError for f_reason", ty.ID, creating, err)
			}
		}
	}
}

func TestMixed_AStateSent_WhereTheTypeOwnsIt_IsRefused(t *testing.T) {
	ty := mixedType(t, mixedReview)
	for _, creating := range []bool{true, false} {
		in := lifecycle.MirrorInput{Creating: creating, SourceSeq: 2, State: "picking", Sent: []string{"f_ref"}}
		if !creating {
			in.Current, in.LastSourceSeq = "review", 1
		}
		if _, err := lifecycle.Mirror(ty, in); !errors.Is(err, lifecycle.ErrMirrorStateIsTheTypes) {
			t.Errorf("creating %v: err = %v, want ErrMirrorStateIsTheTypes", creating, err)
		}
	}
}

func TestMixed_ALateWrite_IsStillSupersededFirst(t *testing.T) {
	// Even with a state it may not send and a field it does not own.
	d, err := lifecycle.Mirror(mixedType(t, mixedReview), lifecycle.MirrorInput{
		Current: "review", LastSourceSeq: 5, SourceSeq: 5, State: "picking", Sent: []string{"f_reason"},
	})
	if err != nil || d.Outcome != lifecycle.MirrorSuperseded {
		t.Errorf("decision = %+v, %v; want superseded", d, err)
	}
}

func TestMixed_AReplace_ClearsOnlyTheOwnedFields(t *testing.T) {
	// Acceptance 9: the approver's f_reason stays.
	for _, src := range []string{mixedReview, mixedSource} {
		ty := mixedType(t, src)
		in := lifecycle.MirrorInput{Current: "received", LastSourceSeq: 1, SourceSeq: 2,
			Have: []string{"f_reason", "f_ref", "f_total"}, Sent: []string{"f_ref"}}
		if ty.MirrorOwnsState() {
			in.State = "received"
		}
		d, err := lifecycle.Mirror(ty, in)
		if err != nil {
			t.Fatalf("%s: %v", ty.ID, err)
		}
		if !slices.Equal(d.Clears, []string{"f_total"}) {
			t.Errorf("%s: clears = %v, want [f_total] (f_reason is the approver's)", ty.ID, d.Clears)
		}
	}
}

func TestMixed_TheTypesState_ACreate_LandsInTheInitialState(t *testing.T) {
	d, err := lifecycle.Mirror(mixedType(t, mixedReview), lifecycle.MirrorInput{
		Creating: true, SourceSeq: 1, Sent: []string{"f_ref"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if d.Outcome != lifecycle.MirrorApplied || d.State != "received" || d.Category != "waiting" || !d.Entered || d.From != "" {
		t.Errorf("decision = %+v, want applied, entering received", d)
	}
}

func TestMixed_TheTypesState_AReplace_KeepsTheState(t *testing.T) {
	d, err := lifecycle.Mirror(mixedType(t, mixedReview), lifecycle.MirrorInput{
		Current: "review", LastSourceSeq: 1, SourceSeq: 2, Have: []string{"f_ref"}, Sent: []string{"f_ref", "f_total"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if d.Outcome != lifecycle.MirrorApplied || d.State != "review" || d.Entered || d.From != "" || len(d.Clears) != 0 {
		t.Errorf("decision = %+v, want applied, still in review, nothing entered or cleared", d)
	}
}

func TestMixed_TheSourcesState_WithAList_SetsTheStateSent(t *testing.T) {
	d, err := lifecycle.Mirror(mixedType(t, mixedSource), lifecycle.MirrorInput{
		Current: "received", LastSourceSeq: 1, SourceSeq: 2, State: "decided", Sent: []string{"f_ref"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if d.State != "decided" || !d.Entered || d.From != "received" {
		t.Errorf("decision = %+v, want decided, entered from received", d)
	}
}
