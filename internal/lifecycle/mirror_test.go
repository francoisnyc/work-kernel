// Tests for lifecycle.Mirror (Items mirrored from a workflow, Phase B): the
// one pure function that decides a MirrorItem write, used by the item
// service and the workflow alike.
//
//   - The order comes first: a source_seq not greater than the last one
//     applied is superseded, whatever else the record says (even a state
//     the Type does not declare): nothing to write, nothing else decided.
//   - The state is set as sent, outside any transition: any declared state
//     from any other, without a path between them. One the Type does not
//     declare is ErrMirrorState.
//   - Entered: a create, or a state that differs from the one the Item is
//     in; From is the state left. The same state again enters nothing.
//   - Clears: the fields the Item holds that the record leaves out (the
//     mirror owns them all), sorted.
//   - A Type without mirror is ErrNotMirrored; a source_seq below 1 is
//     ErrSourceSeq.
//
// And lifecycle.EntersState, which every reader of "the event that entered
// the state" asks: a create, a transition, and a mirrored event that
// changed the state.
package lifecycle_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const mirroredOrder = `
id: lmorder
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
  - {id: f_lines, type: int}
  - {id: f_carrier, type: string}
states:
  - {id: received, category: waiting}
  - {id: picking, category: active}
  - {id: shipped, category: done}
mirror: {by: agent:assistant, state: true, owns: all}
`

func mirrorType(t *testing.T) *typedef.Type {
	t.Helper()
	ty, err := typedef.Parse([]byte(mirroredOrder))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return ty
}

func TestMirror_ACreate_EntersTheStateSent(t *testing.T) {
	d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Creating: true, SourceSeq: 1, State: "picking", Sent: []string{"f_ref"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	want := lifecycle.MirrorDecision{Outcome: lifecycle.MirrorApplied, State: "picking", Category: "active", Entered: true}
	if !equalDecision(d, want) {
		t.Errorf("decision = %+v, want %+v", d, want)
	}
}

func TestMirror_ANewerWrite_SetsAnyState_WithNoPathBetween(t *testing.T) {
	// received -> shipped: the Type has no transitions at all.
	d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Current: "received", LastSourceSeq: 3, Have: []string{"f_ref"},
		SourceSeq: 4, State: "shipped", Sent: []string{"f_ref"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	want := lifecycle.MirrorDecision{Outcome: lifecycle.MirrorApplied, State: "shipped", Category: "done",
		Entered: true, From: "received"}
	if !equalDecision(d, want) {
		t.Errorf("decision = %+v, want %+v", d, want)
	}
}

func TestMirror_TheSameState_EntersNothing(t *testing.T) {
	d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Current: "picking", LastSourceSeq: 1, Have: []string{"f_ref"},
		SourceSeq: 2, State: "picking", Sent: []string{"f_ref", "f_lines"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	want := lifecycle.MirrorDecision{Outcome: lifecycle.MirrorApplied, State: "picking", Category: "active"}
	if !equalDecision(d, want) {
		t.Errorf("decision = %+v, want %+v", d, want)
	}
}

func TestMirror_AnOlderOrEqualSourceSeq_IsSuperseded(t *testing.T) {
	for _, seq := range []int64{1, 4, 5} {
		d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
			Current: "picking", LastSourceSeq: 5, Have: []string{"f_ref", "f_lines"},
			SourceSeq: seq, State: "shipped", Sent: nil,
		})
		if err != nil {
			t.Fatalf("Mirror(seq %d): %v", seq, err)
		}
		if !equalDecision(d, lifecycle.MirrorDecision{Outcome: lifecycle.MirrorSuperseded}) {
			t.Errorf("seq %d after 5: decision = %+v, want superseded and nothing else", seq, d)
		}
	}
}

func TestMirror_TheOrderComesBeforeTheState(t *testing.T) {
	// A late write is superseded even if its state is no longer declared:
	// it is not looked at.
	d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Current: "picking", LastSourceSeq: 5, SourceSeq: 2, State: "no_such_state",
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if d.Outcome != lifecycle.MirrorSuperseded {
		t.Errorf("outcome = %q, want superseded", d.Outcome)
	}
}

func TestMirror_AStateTheTypeDoesNotDeclare_IsRefused(t *testing.T) {
	for _, in := range []lifecycle.MirrorInput{
		{Creating: true, SourceSeq: 1, State: "lost"},
		{Current: "received", LastSourceSeq: 1, SourceSeq: 2, State: "lost"},
		{Creating: true, SourceSeq: 1, State: ""},
	} {
		if _, err := lifecycle.Mirror(mirrorType(t), in); !errors.Is(err, lifecycle.ErrMirrorState) {
			t.Errorf("state %q: err = %v, want ErrMirrorState", in.State, err)
		}
	}
}

func TestMirror_ClearsTheOwnedFieldsTheRecordLeavesOut(t *testing.T) {
	d, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Current: "picking", LastSourceSeq: 1, Have: []string{"f_ref", "f_lines", "f_carrier"},
		SourceSeq: 2, State: "picking", Sent: []string{"f_lines"},
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if want := []string{"f_carrier", "f_ref"}; !slices.Equal(d.Clears, want) {
		t.Errorf("clears = %v, want %v (sorted)", d.Clears, want)
	}
}

func TestMirror_DoesNotModifyItsInput(t *testing.T) {
	have := []string{"f_ref", "f_lines"}
	sent := []string{"f_lines"}
	_, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{
		Current: "picking", LastSourceSeq: 1, Have: have, SourceSeq: 2, State: "picking", Sent: sent,
	})
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if !slices.Equal(have, []string{"f_ref", "f_lines"}) || !slices.Equal(sent, []string{"f_lines"}) {
		t.Errorf("input changed: have %v, sent %v", have, sent)
	}
}

func TestMirror_ATypeWithoutMirror_IsRefused(t *testing.T) {
	ty, err := typedef.Parse([]byte(`
id: lmplain
version: 1
initial_state: open
states: [{id: open, category: active}]
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := lifecycle.Mirror(ty, lifecycle.MirrorInput{Creating: true, SourceSeq: 1, State: "open"}); !errors.Is(err, lifecycle.ErrNotMirrored) {
		t.Errorf("err = %v, want ErrNotMirrored", err)
	}
}

func TestMirror_ASourceSeqBelowOne_IsRefused(t *testing.T) {
	for _, seq := range []int64{0, -1} {
		_, err := lifecycle.Mirror(mirrorType(t), lifecycle.MirrorInput{Creating: true, SourceSeq: seq, State: "received"})
		if !errors.Is(err, lifecycle.ErrSourceSeq) {
			t.Errorf("seq %d: err = %v, want ErrSourceSeq", seq, err)
		}
	}
}

func TestEntersState(t *testing.T) {
	cases := []struct {
		op      string
		payload map[string]any
		state   string
		ok      bool
	}{
		{"create", map[string]any{"state": "received"}, "received", true},
		{"transition", map[string]any{"from": "a", "to": "b"}, "b", true},
		{lifecycle.OpMirrored, map[string]any{"state": "shipped", "from": "picking", "to": "shipped", "source_seq": 4}, "shipped", true},
		// A mirrored write that kept the state enters nothing.
		{lifecycle.OpMirrored, map[string]any{"state": "picking", "source_seq": 3}, "", false},
		{"update", map[string]any{"field_ids": []any{"f_x"}, "to": "b"}, "", false},
		{lifecycle.OpMigrated, map[string]any{"from_version": 1, "to_version": 2}, "", false},
		{lifecycle.OpReactionApplied, map[string]any{"reaction": "x:y"}, "", false},
	}
	for _, c := range cases {
		state, ok := lifecycle.EntersState(c.op, c.payload)
		if state != c.state || ok != c.ok {
			t.Errorf("EntersState(%s, %v) = %q, %v; want %q, %v", c.op, c.payload, state, ok, c.state, c.ok)
		}
	}
}

func equalDecision(a, b lifecycle.MirrorDecision) bool {
	return a.Outcome == b.Outcome && a.State == b.State && a.Category == b.Category &&
		a.Entered == b.Entered && a.From == b.From && slices.Equal(a.Clears, b.Clears)
}
