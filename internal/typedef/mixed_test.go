// Tests for a mixed mirrored Type (Items mirrored from a workflow, Phase
// M): the workflow owns some fields, people the rest; the state is either
// the source's (state: true) or the Type's (state: false), which the
// workflow moves only by the moves whose allowed is mirror. Acceptance 1,
// the load checks, negative first, failing closed with existing codes:
//
//   - owns: a non-empty list (REQUIRED), of declared fields
//     (UNKNOWN_FIELD), each once (DUPLICATE).
//   - One owner per field (CONFLICT): an owned field is not writable_by
//     anyone else, frozen, a claim, requester_only, consented to another
//     Type's reaction, nor written by a move (clears, required, sets) or an
//     acting timer.
//   - No invariant reads an owned field (READ_NOT_ALLOWED), whoever owns
//     the state; invariants over the other fields are allowed. (An
//     invariant cannot read the state at all: EXPRESSION_INVALID today.)
//   - allowed: mirror only on a mirrored Type whose state is its own
//     (INVALID_VALUE), and alone (CONFLICT).
//   - With state: false, still no hooks and no migrate block (CONFLICT:
//     later). Timers are allowed: they are the kernel's own moves.
//
// Then the forms that load: owns as a list, state: false, the stored
// form, and the repository's order_review@1.
package typedef_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// tmReview is a sound mixed Type: the mirror owns f_ref and f_total; an
// approver decides; f_reason and f_who are people's. Each case changes
// one thing.
const tmReview = `id: tmreview
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
  - {id: f_total, type: int}
  - {id: f_reason, type: string, writable_by: [people]}
  - {id: f_who, type: principal}
states:
  - {id: received, category: waiting}
  - {id: review, category: waiting}
  - {id: picking, category: active}
  - {id: rejected, category: canceled}
transitions:
  - {from: received, to: review, allowed: [mirror]}
  - {from: review, to: picking, allowed: ['role:approver'], except: [creator]}
  - {from: review, to: rejected, allowed: ['role:approver'], except: [creator]}
mirror: {by: agent:assistant, state: false, owns: [f_ref, f_total]}
`

// tmSource is a mixed Type whose state is the source's: no transitions;
// the mirror owns f_ref and f_total, and people write f_reason.
const tmSource = `id: tmsource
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

// rv replaces old with new in tmReview, once; the case fails if old is
// not there (a typo would test nothing).
func rv(t *testing.T, src, old, new string) string {
	t.Helper()
	if !strings.Contains(src, old) {
		t.Fatalf("the base Type has no %q", old)
	}
	return strings.Replace(src, old, new, 1)
}

func TestMixed_LoadChecks_FailClosed(t *testing.T) {
	cases := []struct {
		name string
		src  func(t *testing.T) string
		code typedef.Code
		path string
	}{
		// owns, the list itself.
		{"owns an empty list", func(t *testing.T) string { return rv(t, tmReview, "owns: [f_ref, f_total]", "owns: []") },
			typedef.CodeRequired, "mirror.owns"},
		{"owns an undeclared field", func(t *testing.T) string { return rv(t, tmReview, "owns: [f_ref, f_total]", "owns: [f_ref, f_nope]") },
			typedef.CodeUnknownField, "mirror.owns[1]"},
		{"owns a field twice", func(t *testing.T) string { return rv(t, tmReview, "owns: [f_ref, f_total]", "owns: [f_ref, f_ref]") },
			typedef.CodeDuplicate, "mirror.owns[1]"},

		// One owner per field.
		{"an owned field writable_by people", func(t *testing.T) string {
			return rv(t, tmReview, "{id: f_ref, type: string}", "{id: f_ref, type: string, writable_by: [people]}")
		}, typedef.CodeConflict, "fields[0].writable_by"},
		{"an owned field writable_by a role", func(t *testing.T) string {
			return rv(t, tmReview, "{id: f_total, type: int}", "{id: f_total, type: int, writable_by: ['role:approver']}")
		}, typedef.CodeConflict, "fields[1].writable_by"},
		{"an owned field writable_by the kernel", func(t *testing.T) string {
			return rv(t, tmReview, "{id: f_total, type: int}", "{id: f_total, type: int, writable_by: kernel}")
		}, typedef.CodeConflict, "fields[1].writable_by"},
		{"an owned field frozen", func(t *testing.T) string {
			return rv(t, tmReview, "{id: review, category: waiting}", "{id: review, category: waiting, frozen: [f_total]}")
		}, typedef.CodeConflict, "states[1].frozen"},
		{"an owned field as a claim", func(t *testing.T) string {
			src := rv(t, tmReview, "owns: [f_ref, f_total]", "owns: [f_ref, f_total, f_who]")
			return rv(t, src, "{id: review, category: waiting}", "{id: review, category: waiting, claim: f_who}")
		}, typedef.CodeConflict, "states[1].claim"},
		{"an owned field requester_only", func(t *testing.T) string {
			return rv(t, tmReview, "{id: received, category: waiting}", "{id: received, category: waiting, requester_only: [f_ref]}")
		}, typedef.CodeConflict, "states[0].requester_only"},
		{"an owned field cleared by a move", func(t *testing.T) string {
			return rv(t, tmReview, "{from: review, to: rejected, allowed: ['role:approver'], except: [creator]}",
				"{from: review, to: rejected, allowed: ['role:approver'], except: [creator], clears: [f_total]}")
		}, typedef.CodeConflict, "transitions[2].clears"},
		{"an owned field required by a people's move", func(t *testing.T) string {
			return rv(t, tmReview, "{from: review, to: picking, allowed: ['role:approver'], except: [creator]}",
				"{from: review, to: picking, allowed: ['role:approver'], except: [creator], required: [f_total], given: [f_total]}")
		}, typedef.CodeConflict, "transitions[1].required"},
		{"an owned field set by a move", func(t *testing.T) string {
			return rv(t, tmReview, "{from: review, to: picking, allowed: ['role:approver'], except: [creator]}",
				"{from: review, to: picking, allowed: ['role:approver'], except: [creator], sets: {f_total: '0'}}")
		}, typedef.CodeConflict, "transitions[1].sets"},
		{"an owned field set by an acting timer", func(t *testing.T) string {
			src := rv(t, tmReview, "  - {id: f_who, type: principal}\n", "  - {id: f_who, type: principal}\n  - {id: f_due, type: datetime}\n")
			return rv(t, src, "{id: review, category: waiting}",
				"{id: review, category: waiting, acting: [{id: nag, at: f_due, sets: {f_total: '0'}}]}")
		}, typedef.CodeConflict, "states[1].acting[0]"},
		{"an owned field consented to another Type's reaction", func(t *testing.T) string {
			return tmReview + "accepts_reactions:\n  'tmcase:tell': {sets: [f_total]}\n"
		}, typedef.CodeConflict, "accepts_reactions"},

		// Invariants.
		{"an invariant over an owned field", func(t *testing.T) string {
			return tmReview + "invariants:\n  - {id: some, rule: 'f_total == null || f_total > 0'}\n"
		}, typedef.CodeReadNotAllowed, "invariants[0]"},
		{"an invariant over an owned field, the state the source's", func(t *testing.T) string {
			return tmSource + "invariants:\n  - {id: some, rule: 'f_total == null || f_total > 0'}\n"
		}, typedef.CodeReadNotAllowed, "invariants[0]"},

		// allowed: mirror.
		{"mirror on a Type that is not mirrored", func(t *testing.T) string {
			return rv(t, tmReview, "mirror: {by: agent:assistant, state: false, owns: [f_ref, f_total]}\n", "")
		}, typedef.CodeInvalidValue, "transitions[0].allowed[0]"},
		{"mirror where the state is the source's", func(t *testing.T) string {
			return tmSource + "transitions:\n  - {from: received, to: decided, allowed: [mirror]}\n"
		}, typedef.CodeInvalidValue, "transitions[0].allowed[0]"},
		{"mirror beside another entry", func(t *testing.T) string {
			return rv(t, tmReview, "{from: received, to: review, allowed: [mirror]}",
				"{from: received, to: review, allowed: [mirror, 'role:approver']}")
		}, typedef.CodeConflict, "transitions[0].allowed[0]"},

		// Later, still refused with the Type's own state.
		{"a hook", func(t *testing.T) string {
			return tmReview + "hooks:\n  - {id: plan, on: enter, state: review, kind: enrich, action: crm.get_plan, reads: [f_ref], writes: [f_reason]}\n"
		}, typedef.CodeConflict, "hooks[0]"},
		{"a migrate block", func(t *testing.T) string { return tmReview + "migrate: {allowed: ['role:admin']}\n" },
			typedef.CodeConflict, "migrate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src(t)))
			ps := problemsOf(t, err)
			for _, p := range ps {
				if p.Code == c.code && p.Path == c.path {
					return
				}
			}
			t.Errorf("want %s at %s; got %v", c.code, c.path, ps)
		})
	}
}

func TestMixed_TheTypesOwnState_Loads(t *testing.T) {
	ty, err := typedef.Parse([]byte(tmReview))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Mirrored() || ty.Mirror.State || ty.Mirror.OwnsAll() || ty.MirrorOwnsState() {
		t.Errorf("Mirror = %+v, want mirrored, the state the Type's, owns a list", ty.Mirror)
	}
	for f, want := range map[string]bool{"f_ref": true, "f_total": true, "f_reason": false, "f_who": false} {
		if got := ty.Owned(f); got != want {
			t.Errorf("Owned(%s) = %v, want %v", f, got, want)
		}
	}
	if len(ty.Transitions) != 3 {
		t.Errorf("transitions = %d, want 3", len(ty.Transitions))
	}
}

func TestMixed_TheSourcesState_WithAList_Loads(t *testing.T) {
	// The people's field may be frozen once the source says decided: it
	// is not the mirror's.
	src := rv(t, tmSource, "{id: decided, category: done}", "{id: decided, category: done, frozen: [f_reason]}")
	ty, err := typedef.Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.MirrorOwnsState() || ty.Owned("f_reason") || !ty.Owned("f_ref") {
		t.Errorf("Mirror = %+v, want the source's state, owning f_ref and not f_reason", ty.Mirror)
	}
}

func TestMixed_OwnsAll_WithTheTypesState_Loads(t *testing.T) {
	// The mirror owns every field; people decide by moves alone.
	src := `id: tmall
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
states:
  - {id: received, category: waiting}
  - {id: review, category: waiting}
  - {id: picking, category: active}
transitions:
  - {from: received, to: review, allowed: [mirror]}
  - {from: review, to: picking, allowed: ['role:approver'], except: [creator]}
mirror: {by: agent:assistant, state: false, owns: all}
`
	ty, err := typedef.Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Mirror.OwnsAll() || ty.MirrorOwnsState() {
		t.Errorf("Mirror = %+v, want owns all, the Type's state", ty.Mirror)
	}
}

func TestMixed_AnInvariantOverPeoplesFields_AndATimer_Load(t *testing.T) {
	src := rv(t, tmReview, "{id: review, category: waiting}", "{id: review, category: waiting, timer: {after: 72h, to: rejected}}")
	src = rv(t, src, "{from: review, to: rejected, allowed: ['role:approver'], except: [creator]}",
		"{from: review, to: rejected, allowed: ['role:approver', 'principal:system:timer'], except: [creator]}")
	src += "invariants:\n  - {id: why, rule: 'f_reason == null || size(f_reason) > 0'}\n"
	if _, err := typedef.Parse([]byte(src)); err != nil {
		t.Errorf("an invariant over a people's field, and a timer: %v", err)
	}
}

func TestMixed_StoredAsWritten(t *testing.T) {
	ty, err := typedef.Parse([]byte(tmReview))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"mirror":{"by":"agent:assistant","state":false,"owns":["f_ref","f_total"]}`) {
		t.Errorf("stored definition = %s, want the mirror block as written", data)
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if back.Mirror.State || back.Mirror.OwnsAll() || !back.Owned("f_total") || back.Owned("f_reason") {
		t.Errorf("read back: Mirror = %+v", back.Mirror)
	}
}

func TestMixed_TheRepositorysOrderReview(t *testing.T) {
	data, err := os.ReadFile("../../types/order_review.v1.yaml")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	ty, err := typedef.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Mirrored() || ty.Mirror.By != "agent:assistant" || ty.MirrorOwnsState() || ty.Mirror.OwnsAll() {
		t.Errorf("order_review@1: Mirror = %+v, want the assistant's, the Type's state, a list", ty.Mirror)
	}
	for _, f := range []string{"f_reference", "f_total", "f_carrier"} {
		if !ty.Owned(f) {
			t.Errorf("order_review@1 does not own %s", f)
		}
	}
	if ty.Owned("f_reason") {
		t.Errorf("order_review@1 owns f_reason, the approver's")
	}
	mirrorMoves := 0
	for _, tr := range ty.Transitions {
		for _, a := range tr.Allowed {
			if a == typedef.AllowedMirror {
				mirrorMoves++
			}
		}
	}
	if mirrorMoves != 5 {
		t.Errorf("order_review@1 has %d mirror moves, want 5", mirrorMoves)
	}
}
