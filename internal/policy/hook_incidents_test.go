// Tests for incidents (docs/design.md, "Next step: incidents"): who may
// retry and who may skip an incident (an action hook that gave up), and
// what Project shows of it.
//
//   - Retry: a person who may make a move out of the Item's state (Moves:
//     allowed, except and the claim, as for any move), or who holds ops.
//   - Skip: a person who holds ops, acting for themselves.
//   - Never an agent (whoever it acts for), a service or a customer: closed
//     by default, like the fields closed to agents.
//   - Project shows staff an Item's incidents and a customer none.
package policy_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// An order placed by its action hook: placed -> closed is for clerks only,
// closed has no move out, and new -> placed is anyone's.
const incidentOrderSrc = `
id: hook_incident_order
version: 1
initial_state: new
fields:
  - {id: f_customer, type: string}
  - {id: f_amount,   type: int}
  - {id: f_order,    type: string}
states:
  - {id: new,    category: todo}
  - {id: placed, category: active}
  - {id: closed, category: done}
transitions:
  - {from: new, to: placed}
  - {from: placed, to: closed, allowed: ['role:clerk']}
hooks:
  - {id: place, on: enter, state: placed, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_order]}
`

func incidentOrder(t *testing.T) *typedef.Type {
	t.Helper()
	ty, err := typedef.Parse([]byte(incidentOrderSrc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return ty
}

func TestMayRetryIncident(t *testing.T) {
	ty := incidentOrder(t)
	facts := policy.ItemFacts{CreatedBy: "user:ana"}
	cases := []struct {
		name  string
		state string
		who   policy.Who
		want  bool
	}{
		{"a clerk, who may close it", "placed", policy.Who{Actor: "user:cleo", ActorRoles: []string{"clerk"}}, true},
		{"staff with no move out of placed", "placed", policy.Who{Actor: "user:ana"}, false},
		{"ops, with no move", "placed", policy.Who{Actor: "user:olga", ActorRoles: []string{"ops"}}, true},
		{"anyone who may move it out of new", "new", policy.Who{Actor: "user:ana"}, true},
		{"a clerk where nothing moves out", "closed", policy.Who{Actor: "user:cleo", ActorRoles: []string{"clerk"}}, false},
		{"ops where nothing moves out", "closed", policy.Who{Actor: "user:olga", ActorRoles: []string{"ops"}}, true},
		{"an agent for a clerk", "placed",
			policy.Who{Actor: "agent:bot", OnBehalfOf: "user:cleo", OnBehalfOfRoles: []string{"clerk"}}, false},
		{"an agent for ops", "placed",
			policy.Who{Actor: "agent:bot", OnBehalfOf: "user:olga", OnBehalfOfRoles: []string{"ops"}}, false},
		{"an agent holding ops itself", "new", policy.Who{Actor: "agent:bot", ActorRoles: []string{"ops"}}, false},
		{"a service", "new", policy.Who{Actor: "service:intake"}, false},
		{"a customer", "new", policy.Who{Actor: "customer:kim"}, false},
		{"the timer", "new", policy.Who{Actor: "system:timer"}, false},
		{"a hook", "new", policy.Who{Actor: "hook:hook_incident_order:place"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := policy.MayRetryIncident(ty, c.state, c.who, facts); got != c.want {
				t.Errorf("MayRetryIncident(%s in %s) = %v, want %v", c.who.Actor, c.state, got, c.want)
			}
		})
	}
}

// A move withheld from the person (except: [creator]) does not count: the
// retry follows Moves, not `allowed` alone.
func TestMayRetryIncident_AWithheldMoveDoesNotCount(t *testing.T) {
	ty := incidentOrder(t)
	for i, tr := range ty.Transitions {
		if tr.From == "new" {
			ty.Transitions[i].Except = []string{typedef.AllowedCreator}
		}
	}
	if policy.MayRetryIncident(ty, "new", policy.Who{Actor: "user:ana"}, policy.ItemFacts{CreatedBy: "user:ana"}) {
		t.Error("the requester, whose only move is withheld, may retry; want not")
	}
	if !policy.MayRetryIncident(ty, "new", policy.Who{Actor: "user:bob"}, policy.ItemFacts{CreatedBy: "user:ana"}) {
		t.Error("someone else may not retry; want may")
	}
}

func TestMaySkipIncident(t *testing.T) {
	for _, c := range []struct {
		who  policy.Who
		want bool
	}{
		{policy.Who{Actor: "user:olga", ActorRoles: []string{"ops"}}, true},
		{policy.Who{Actor: "user:olga", ActorRoles: []string{"clerk", "ops"}}, true},
		{policy.Who{Actor: "user:cleo", ActorRoles: []string{"clerk"}}, false},
		{policy.Who{Actor: "user:ana"}, false},
		{policy.Who{Actor: "agent:bot", OnBehalfOf: "user:olga", OnBehalfOfRoles: []string{"ops"}}, false},
		{policy.Who{Actor: "agent:bot", ActorRoles: []string{"ops"}}, false},
		{policy.Who{Actor: "service:intake", ActorRoles: []string{"ops"}}, false},
		{policy.Who{Actor: "customer:kim"}, false},
	} {
		if got := policy.MaySkipIncident(c.who); got != c.want {
			t.Errorf("MaySkipIncident(%s, roles %v, for %q) = %v, want %v",
				c.who.Actor, c.who.ActorRoles, c.who.OnBehalfOf, got, c.want)
		}
	}
	if policy.RoleOps != "ops" {
		t.Errorf("RoleOps = %q, want ops", policy.RoleOps)
	}
}

// Project shows staff the Item's incidents, unchanged, and a customer (or
// an agent acting for one) none.
func TestProject_Incidents_StaffSeeThem_ACustomerDoesNot(t *testing.T) {
	it, ty, scope := customerTestItem()
	it.Incidents = []item.Incident{{ID: uuid.New(), Hook: "notify", CauseSeq: 3, Status: item.IncidentOpen,
		Reason: "budget_exhausted", OpenedSeq: 4}}
	for _, p := range []item.Principal{{Actor: "user:sam"}, {Actor: "agent:bot", OnBehalfOf: "user:sam", AgentSession: "s"}} {
		got, ok := policy.Project(p, []uuid.UUID{scope}, it, ty)
		if !ok || !reflect.DeepEqual(got.Incidents, it.Incidents) {
			t.Errorf("Project(%s).Incidents = %+v, %v; want %+v", p.Actor, got.Incidents, ok, it.Incidents)
		}
	}
	for _, p := range []item.Principal{{Actor: "customer:kim"}, {Actor: "agent:bot", OnBehalfOf: "customer:kim", AgentSession: "s"}} {
		got, ok := policy.Project(p, []uuid.UUID{scope}, it, ty)
		if !ok || got.Incidents != nil {
			t.Errorf("Project(%s).Incidents = %+v, %v; want none", p.Actor, got.Incidents, ok)
		}
	}
}
