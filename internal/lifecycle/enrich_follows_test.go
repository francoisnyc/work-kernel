// Tests for "an enrich hook follows its input": while an Item is in an
// enrich hook's state, an update by a person, an agent, a service or a
// customer that sets or clears one of the hook's `reads` runs the hook again
// for that entry. The inputs are the hook's own `reads`: a Type author
// declares nothing new.
//
// These are the pure rules the relay, the item service and the workflow
// all ask (EnrichInputs, RerunsEnrich, StartsWorkflow); none of them
// decides on its own which change reruns which hook.
package lifecycle_test

import (
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// followType has two enrich hooks in `new` on f_customer, a third in `open`
// on f_region, a check reading f_customer and f_amount, and an action in
// `approved` reading f_customer: only the enrich hooks follow their inputs.
const followType = `
id: follow
version: 1
initial_state: new
fields:
  - {id: f_customer, type: string}
  - {id: f_region,   type: string}
  - {id: f_plan,     type: enum, options: [free, pro, enterprise, unknown]}
  - {id: f_on_hold,  type: bool}
  - {id: f_zone,     type: bool}
  - {id: f_amount,   type: int}
  - {id: f_ref,      type: string}
  - {id: f_invoice,  type: string}
  - {id: f_note,     type: string}
states:
  - {id: new,      category: triage}
  - {id: open,     category: todo}
  - {id: approved, category: active}
transitions:
  - {from: new, to: open}
  - {from: open, to: approved}
hooks:
  - {id: get_plan, on: enter, state: new, kind: enrich, action: crm.get_plan,
     reads: [f_customer], writes: [f_plan], fallback: {f_plan: unknown}}
  - {id: get_status, on: enter, state: new, kind: enrich, action: erp.get_credit_status,
     reads: [f_customer], writes: [f_on_hold]}
  - {id: get_zone, on: enter, state: open, kind: enrich, action: erp.get_credit_status,
     reads: [f_region], writes: [f_zone]}
  - {id: check, on: transition, from: open, to: approved, kind: check, action: erp.check_credit,
     reads: [f_customer, f_amount], writes: [f_ref]}
  - {id: invoice, on: enter, state: approved, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_invoice]}
`

func parseFollow(t *testing.T) *typedef.Type {
	t.Helper()
	ty, err := typedef.Parse([]byte(followType))
	if err != nil {
		t.Fatalf("parse follow Type: %v", err)
	}
	return ty
}

func change(actor string, fields ...string) lifecycle.InputChange {
	return lifecycle.InputChange{Op: "update", Actor: actor, FieldIDs: fields}
}

// RerunsEnrich names the enrich hooks of the state whose reads the change
// names, in the Type's order. A field that no enrich hook of that state
// reads, or another state's input, reruns nothing.
func TestRerunsEnrich_TheStatesHooksThatReadAChangedField(t *testing.T) {
	ty := parseFollow(t)
	for _, c := range []struct {
		name   string
		state  string
		change lifecycle.InputChange
		want   []string
	}{
		{"the customer, in new", "new", change("user:ana", "f_customer"), []string{"get_plan", "get_status"}},
		{"the customer and a note, in new", "new", change("user:ana", "f_note", "f_customer"), []string{"get_plan", "get_status"}},
		{"a note, in new", "new", change("user:ana", "f_note"), nil},
		{"the region, in new: another state's input", "new", change("user:ana", "f_region"), nil},
		{"the region, in open", "open", change("user:ana", "f_region"), []string{"get_zone"}},
		{"the customer, in open: only new's hooks read it", "open", change("user:ana", "f_customer"), nil},
		// A check and an action read f_customer too; neither follows it.
		{"the customer, in approved", "approved", change("user:ana", "f_customer"), nil},
		{"nothing changed", "new", change("user:ana"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lifecycle.RerunsEnrich(ty, c.state, c.change); !slices.Equal(got, c.want) {
				t.Errorf("RerunsEnrich(%s, %v) = %v, want %v", c.state, c.change, got, c.want)
			}
		})
	}
}

// The loop guard: only a change by a person, an agent, a service or a
// customer reruns a hook. A hook's own write (an enrich hook writing what
// another reads, a check's correction), a reaction's and the timer's do
// not, so hooks can never set each other off.
func TestRerunsEnrich_OnlyPeopleAgentsServicesAndCustomers(t *testing.T) {
	ty := parseFollow(t)
	want := []string{"get_plan", "get_status"}
	for _, actor := range []string{"user:ana", "agent:triage-bot", "service:intake", "customer:carla"} {
		if got := lifecycle.RerunsEnrich(ty, "new", change(actor, "f_customer")); !slices.Equal(got, want) {
			t.Errorf("a change by %s: RerunsEnrich = %v, want %v", actor, got, want)
		}
	}
	for _, actor := range []string{"hook:follow:get_plan", "hook:follow:check", "reaction:follow:r1", "system:timer", ""} {
		if got := lifecycle.RerunsEnrich(ty, "new", change(actor, "f_customer")); got != nil {
			t.Errorf("a change by %q: RerunsEnrich = %v, want nil", actor, got)
		}
	}
}

// Only an update is a change of input. An event that enters a state runs
// the state's hooks as an entry; a mirrored event is not read as a change
// (mirrored Items are left out, Later); no other event sets fields a person
// chose.
func TestRerunsEnrich_OnlyAnUpdate(t *testing.T) {
	ty := parseFollow(t)
	for _, op := range []string{"create", "transition", lifecycle.OpMirrored, lifecycle.OpMigrated,
		lifecycle.OpHookFailed, lifecycle.OpTransitionRequested, "transition_allowed"} {
		c := lifecycle.InputChange{Op: op, Actor: "user:ana", FieldIDs: []string{"f_customer"}}
		if got := lifecycle.RerunsEnrich(ty, "new", c); got != nil {
			t.Errorf("op %s: RerunsEnrich = %v, want nil", op, got)
		}
	}
}

// EnrichInputs is the relay's half, which knows the Type but not the
// Item's state: the fields among those changed that any enrich hook of the
// Type reads, sorted, under the same guard. nil when there are none.
func TestEnrichInputs_TheFieldsAnyEnrichHookReads(t *testing.T) {
	ty := parseFollow(t)
	for _, c := range []struct {
		name   string
		change lifecycle.InputChange
		want   []string
	}{
		{"the customer", change("user:ana", "f_customer"), []string{"f_customer"}},
		{"both inputs and a note", change("user:ana", "f_region", "f_note", "f_customer"), []string{"f_customer", "f_region"}},
		{"a note", change("user:ana", "f_note"), nil},
		// f_amount is read by the check and the action only.
		{"the amount", change("user:ana", "f_amount"), nil},
		{"by a hook", change("hook:follow:get_plan", "f_customer"), nil},
		{"by the timer", change("system:timer", "f_customer"), nil},
		{"a create", lifecycle.InputChange{Op: "create", Actor: "user:ana", FieldIDs: []string{"f_customer"}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lifecycle.EnrichInputs(ty, c.change); !slices.Equal(got, c.want) {
				t.Errorf("EnrichInputs(%v) = %v, want %v", c.change, got, c.want)
			}
		})
	}
}

// A mirrored Type's changes are never inputs (Later: mirrored entries are
// not read as entries yet).
func TestEnrichInputs_NotForAMirroredType(t *testing.T) {
	ty := parseFollow(t)
	ty.Mirror = &typedef.Mirror{By: "service:sync"}
	if got := lifecycle.EnrichInputs(ty, change("user:ana", "f_customer")); got != nil {
		t.Errorf("EnrichInputs on a mirrored Type = %v, want nil", got)
	}
	if got := lifecycle.RerunsEnrich(ty, "new", change("user:ana", "f_customer")); got != nil {
		t.Errorf("RerunsEnrich on a mirrored Type = %v, want nil", got)
	}
}

// A change of an enrich hook's input starts the workflow: the run that ran
// the hooks for the entry has usually completed (a triage state has no
// timer). Any other update starts none, as before.
func TestStartsWorkflow_AChangedInput(t *testing.T) {
	ty := parseFollow(t)
	if !lifecycle.StartsWorkflow(ty, lifecycle.Event{Op: "update", EnrichInputs: []string{"f_customer"}}) {
		t.Error("StartsWorkflow(an update naming an enrich input) = false, want true")
	}
	if lifecycle.StartsWorkflow(ty, lifecycle.Event{Op: "update"}) {
		t.Error("StartsWorkflow(an update naming none) = true, want false")
	}
}
