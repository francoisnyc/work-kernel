// Tests for a mirrored Type (Items mirrored from a workflow, Phase B): the
// mirror block, and the load checks that keep anything but its source from
// moving or writing its Items, failing closed. They reuse existing codes:
//
//   - mirror.by: an agent:<id> or a service:<id> (INVALID_VALUE), required
//     (REQUIRED).
//   - mirror.state: true (the source sets the state) or, from Phase M,
//     false (the Type's); the key is required (INVALID_VALUE without it).
//     mirror.owns: the word all or, from Phase M, a list of field IDs;
//     another word is INVALID_VALUE; owns is required (REQUIRED). The
//     Phase M forms and their checks: mixed_test.go.
//   - With state: true, nothing moves it but its source (CONFLICT): no
//     transitions, no timer, no at, no acting timers, no frozen fields,
//     no claim, no requester_only. With either state: no hooks, no
//     migrate block.
//   - With owns: all, no one else writes it (CONFLICT): no field
//     writable_by anyone, no accepts_reactions; and no invariant at all
//     (READ_NOT_ALLOWED): the source is the truth, and refusing its write
//     would only make the copy drift.
//   - Its own reactions may move or set other Items (its container, an
//     Item one link away): the case that waits on it is nudged. A held,
//     after or create reaction is CONFLICT.
//   - Across Types: another Type's move reaction aimed at it is refused
//     (it has no transition to enter by, and may not consent). A set
//     reaction aimed at a container is judged when it runs, not at load
//     (the container's Type is not known then): the item service's tests
//     hold that door.
package typedef_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// tmOrder is a sound mirrored Type; each case adds one thing to it.
const tmOrder = `id: tmorder
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
  - {id: f_lines, type: int}
states:
  - {id: received, category: waiting}
  - {id: picking, category: active}
  - {id: shipped, category: done}
`

const tmMirror = "mirror: {by: agent:assistant, state: true, owns: all}\n"

func TestMirror_ParsesTheBlock(t *testing.T) {
	ty, err := typedef.Parse([]byte(tmOrder + tmMirror))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Mirrored() || ty.Mirror.By != "agent:assistant" || !ty.Mirror.State || !ty.Mirror.OwnsAll() {
		t.Errorf("Mirror = %+v, want by agent:assistant, state true, owns all", ty.Mirror)
	}
	plain, err := typedef.Parse([]byte(tmOrder))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if plain.Mirrored() {
		t.Errorf("a Type without a mirror block reads as mirrored: %+v", plain.Mirror)
	}
}

func TestMirror_AServiceWriter_IsAccepted(t *testing.T) {
	src := tmOrder + "mirror: {by: 'service:orders', state: true, owns: all}\n"
	if _, err := typedef.Parse([]byte(src)); err != nil {
		t.Errorf("a service writer: %v", err)
	}
}

func TestMirror_StoredAsWritten(t *testing.T) {
	ty, err := typedef.Parse([]byte(tmOrder + tmMirror))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"mirror":{"by":"agent:assistant","state":true,"owns":"all"}`) {
		t.Errorf("stored definition = %s, want the mirror block as written", data)
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if !back.Mirrored() || !back.Mirror.OwnsAll() || back.Mirror.By != "agent:assistant" {
		t.Errorf("read back: Mirror = %+v", back.Mirror)
	}
}

func TestMirror_TheRepositorysOrderCase(t *testing.T) {
	data, err := os.ReadFile("../../types/order_case.v1.yaml")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	ty, err := typedef.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Mirrored() || ty.Mirror.By != "agent:assistant" || !ty.Mirror.State || !ty.Mirror.OwnsAll() {
		t.Errorf("order_case@1: Mirror = %+v", ty.Mirror)
	}
	if len(ty.Transitions) != 0 {
		t.Errorf("order_case@1 has %d transitions, want none", len(ty.Transitions))
	}
}

// mirrorRefusals: each source must be refused with a problem of this code
// at this path (other problems the addition causes may come with it).
var mirrorRefusals = []struct {
	name, src string
	code      typedef.Code
	path      string
}{
	{"a user writer", tmOrder + "mirror: {by: 'user:ana', state: true, owns: all}\n", typedef.CodeInvalidValue, "mirror.by"},
	{"a customer writer", tmOrder + "mirror: {by: 'customer:kim', state: true, owns: all}\n", typedef.CodeInvalidValue, "mirror.by"},
	{"a writer with no ID", tmOrder + "mirror: {by: 'agent:', state: true, owns: all}\n", typedef.CodeInvalidValue, "mirror.by"},
	{"a writer that is no principal", tmOrder + "mirror: {by: assistant, state: true, owns: all}\n", typedef.CodeInvalidValue, "mirror.by"},
	{"no writer", tmOrder + "mirror: {state: true, owns: all}\n", typedef.CodeRequired, "mirror.by"},
	{"no state key", tmOrder + "mirror: {by: agent:assistant, owns: all}\n", typedef.CodeInvalidValue, "mirror.state"},
	{"owns another word", tmOrder + "mirror: {by: agent:assistant, state: true, owns: everything}\n", typedef.CodeInvalidValue, "mirror.owns"},
	{"owns nothing said", tmOrder + "mirror: {by: agent:assistant, state: true}\n", typedef.CodeRequired, "mirror.owns"},

	{"a transition", tmOrder + tmMirror + "transitions:\n  - {from: received, to: picking}\n", typedef.CodeConflict, "transitions[0]"},
	{"a timer", strings.Replace(tmOrder, "{id: received, category: waiting}", "{id: received, category: waiting, timer: {after: 1h, to: picking}}", 1) + tmMirror,
		typedef.CodeConflict, "states[0].timer"},
	{"an at timer", tmWith("  - {id: f_due, type: datetime}\n", "{id: picking, category: active}", "{id: picking, category: active, at: {field: f_due, to: shipped}}") + tmMirror,
		typedef.CodeConflict, "states[1].at"},
	{"an acting timer", strings.Replace(tmOrder, "{id: picking, category: active}",
		"{id: picking, category: active, acting: [{id: nag, after: 1h, sets: {f_lines: '1'}}]}", 1) + tmMirror,
		typedef.CodeConflict, "states[1].acting[0]"},
	{"a hook", tmOrder + tmMirror + "hooks:\n  - {id: plan, on: enter, state: picking, kind: enrich, action: crm.get_plan, reads: [f_ref], writes: [f_lines]}\n",
		typedef.CodeConflict, "hooks[0]"},
	{"a frozen field", strings.Replace(tmOrder, "{id: shipped, category: done}", "{id: shipped, category: done, frozen: [f_ref]}", 1) + tmMirror,
		typedef.CodeConflict, "states[2].frozen"},
	{"a claim", tmWith("  - {id: f_who, type: principal}\n", "{id: picking, category: active}", "{id: picking, category: active, claim: f_who}") + tmMirror,
		typedef.CodeConflict, "states[1].claim"},
	{"requester_only", strings.Replace(tmOrder, "{id: received, category: waiting}", "{id: received, category: waiting, requester_only: [f_ref]}", 1) + tmMirror,
		typedef.CodeConflict, "states[0].requester_only"},
	{"a migrate block", tmOrder + tmMirror + "migrate: {allowed: ['role:admin']}\n", typedef.CodeConflict, "migrate"},

	{"a field writable_by people", strings.Replace(tmOrder, "{id: f_ref, type: string}", "{id: f_ref, type: string, writable_by: [people]}", 1) + tmMirror,
		typedef.CodeConflict, "fields[0].writable_by"},
	{"a field writable_by the kernel", strings.Replace(tmOrder, "{id: f_lines, type: int}", "{id: f_lines, type: int, writable_by: kernel}", 1) + tmMirror,
		typedef.CodeConflict, "fields[1].writable_by"},
	{"consent to other Types' reactions", tmOrder + tmMirror + "accepts_reactions:\n  'tmcase:poke': {moves: [shipped]}\n",
		typedef.CodeConflict, "accepts_reactions"},
	{"an invariant", tmOrder + tmMirror + "invariants:\n  - {id: some_lines, rule: 'f_lines == null || f_lines > 0'}\n",
		typedef.CodeReadNotAllowed, "invariants[0]"},
	{"an invariant over no mirrored field", tmOrder + tmMirror + "invariants:\n  - {id: always, rule: 'true'}\n",
		typedef.CodeReadNotAllowed, "invariants[0]"},
	{"a create reaction", tmOrder + tmMirror + "reactions:\n  - {id: spawn, kind: create, on: enter, state: picking, type: tmcase, version: 1}\n",
		typedef.CodeConflict, "reactions[0]"},
}

// tmWith is tmOrder with one more field, and one state replaced.
func tmWith(field, state, with string) string {
	src := strings.Replace(tmOrder, "  - {id: f_lines, type: int}\n", "  - {id: f_lines, type: int}\n"+field, 1)
	return strings.Replace(src, state, with, 1)
}

func TestMirror_LoadChecks_FailClosed(t *testing.T) {
	for _, c := range mirrorRefusals {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src))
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

// mirrorLoads: forms Phase B refused that Phase M opens; each loads.
var mirrorLoads = []struct{ name, src string }{
	{"the state not the source's", tmOrder + "mirror: {by: agent:assistant, state: false, owns: all}\n"},
	{"owns a list (Phase M)", tmOrder + "mirror: {by: agent:assistant, state: true, owns: [f_ref]}\n"},
}

func TestMirror_PhaseMForms_Load(t *testing.T) {
	for _, c := range mirrorLoads {
		t.Run(c.name, func(t *testing.T) {
			if _, err := typedef.Parse([]byte(c.src)); err != nil {
				t.Errorf("want it to load; got %v", err)
			}
		})
	}
}

// The case a mirrored order nudges, and an order that nudges it: the
// mirror's own reactions move or set other Items, which judge them by
// their own rules (consent, guards).
const tmCase = `id: tmcase
version: 1
initial_state: waiting
states:
  - {id: waiting, category: waiting}
  - {id: ready, category: active}
transitions:
  - {from: waiting, to: ready, guard: 'children.tmorder.all(c, c.state == "shipped")'}
accepts_reactions:
  'tmorder:nudge': {moves: [ready]}
`

const tmNudge = "reactions:\n  - {id: nudge, kind: move, on: enter, state: shipped, to: ready, on_guard: skip, target: container, target_from: [waiting]}\n"

func TestMirror_ItsOwnMoveReaction_IsAccepted(t *testing.T) {
	_, err := typedef.Check([]typedef.Source{
		{Name: "tmorder.v1.yaml", Content: []byte(tmOrder + tmMirror + tmNudge)},
		{Name: "tmcase.v1.yaml", Content: []byte(tmCase)},
	}, nil)
	if err != nil {
		t.Errorf("a mirrored order that nudges its case: %v", err)
	}
}

func TestMirror_ItsOwnSetReaction_IsAccepted(t *testing.T) {
	src := tmOrder + tmMirror + "reactions:\n  - {id: tell, kind: set, on: enter, state: shipped, target: container, set: {f_shipped: 'true'}}\n"
	host := `id: tmhost
version: 1
fields:
  - {id: f_shipped, type: bool, writable_by: kernel}
accepts_reactions:
  'tmorder:tell': {sets: [f_shipped]}
`
	_, err := typedef.Check([]typedef.Source{
		{Name: "tmorder.v1.yaml", Content: []byte(src)},
		{Name: "tmhost.v1.yaml", Content: []byte(host)},
	}, nil)
	if err != nil {
		t.Errorf("a mirrored order that sets a field of its container: %v", err)
	}
}

func TestMirror_AnotherTypesReaction_IsRefused(t *testing.T) {
	// A case that moves its orders when it is dropped: no transition of
	// the order enters the state (UNKNOWN_TRANSITION), and the order may
	// not consent (CONSENT_MISSING). Either refusal holds the line; a
	// guard of what is already true.
	cancels := `id: tmcase
version: 1
initial_state: waiting
states:
  - {id: waiting, category: waiting}
  - {id: dropped, category: canceled}
transitions:
  - {from: waiting, to: dropped}
reactions:
  - {id: drop, kind: move, on: enter, state: dropped, to: shipped, children: {of: [tmorder]}}
`
	refusedAcross(t, cancels, "tmcase", typedef.CodeUnknownTransition, typedef.CodeConsentMissing)
}

// refusedAcross checks the mirrored order with other, and wants a problem
// on other's Type of one of the codes.
func refusedAcross(t *testing.T, other, otherID string, codes ...typedef.Code) {
	t.Helper()
	_, err := typedef.Check([]typedef.Source{
		{Name: "tmorder.v1.yaml", Content: []byte(tmOrder + tmMirror)},
		{Name: otherID + ".v1.yaml", Content: []byte(other)},
	}, nil)
	ps := problemsOf(t, err)
	for _, p := range ps {
		if p.TypeID == otherID && slices.Contains(codes, p.Code) {
			return
		}
	}
	t.Errorf("want one of %v on %s; got %v", codes, otherID, ps)
}
