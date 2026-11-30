// Tests for WaitsOnWhom (words everywhere): whom an Item waits on, as a
// list, so that a migrate's dry run can say what changes. It reads the
// same rule as WaitsOn and WaitsOnRole: the moves out of the state that
// name someone (WaitingMoves, NamedEntries), the claim, and waits_on:
// requester. It names roles as "role:<name>" and people by principal ID.
package policy_test

import (
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func TestWaitsOnWhom_WhatTheMovesName(t *testing.T) {
	owned := policy.ItemFacts{CreatedBy: "user:ana", Fields: map[string]any{"f_owner": "user:bob"}}
	cases := []struct {
		name  string
		moves []typedef.Transition
		it    policy.ItemFacts
		want  []string
	}{
		{"a role", []typedef.Transition{names("role:finance")}, owned, []string{"role:finance"}},
		{"a person", []typedef.Transition{names("principal:user:sam")}, owned, []string{"user:sam"}},
		{"an agent", []typedef.Transition{names("principal:agent:triage-bot")}, owned, []string{"agent:triage-bot"}},
		{"a field that holds someone", []typedef.Transition{names("field:f_owner")}, owned, []string{"user:bob"}},
		{"a field that holds nobody", []typedef.Transition{names("field:f_owner")}, policy.ItemFacts{CreatedBy: "user:ana"}, nil},
		{"a field of many people", []typedef.Transition{names("field:f_team")},
			policy.ItemFacts{CreatedBy: "user:ana", Fields: map[string]any{"f_team": []any{"user:lea", "user:bob"}}},
			[]string{"user:bob", "user:lea"}},
		{"sorted and each once", []typedef.Transition{
			names("role:finance", "field:f_owner"), names("principal:user:bob", "role:audit"), names("role:finance")},
			owned, []string{"role:audit", "role:finance", "user:bob"}},
		{"except is a person's matter: the role still queues it",
			[]typedef.Transition{excepting(names("role:finance"), "creator")}, owned, []string{"role:finance"}},
		{"the creator only", []typedef.Transition{names("creator")}, owned, nil},
		{"a role beside creator", []typedef.Transition{names("creator", "role:finance")}, owned, []string{"role:finance"}},
		{"nobody", []typedef.Transition{names("nobody")}, owned, nil},
		{"the timer", []typedef.Transition{names("principal:system:timer")}, owned, nil},
		{"anyone", []typedef.Transition{names()}, owned, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := policy.WaitsOnWhom(waitType(c.moves...), "open", c.it); !slices.Equal(got, c.want) {
				t.Errorf("WaitsOnWhom = %q, want %q", got, c.want)
			}
		})
	}
}

// A state of category done or canceled waits on nobody, whatever its
// moves name (waitType's reopens name a role and a field).
func TestWaitsOnWhom_ClosedWaitsOnNobody(t *testing.T) {
	ty := waitType(names("role:finance"))
	it := policy.ItemFacts{CreatedBy: "user:ana", Fields: map[string]any{"f_owner": "user:bob"}}
	for _, state := range []string{"closed", "dropped", "no_such_state"} {
		if got := policy.WaitsOnWhom(ty, state, it); got != nil {
			t.Errorf("WaitsOnWhom(%s) = %q, want nil", state, got)
		}
	}
}

// deskClaimType: "queue" (no claim) and "in_hand" (claim f_handler), each with
// a move for the desk; in_hand also has a release back to the queue.
func deskClaimType() *typedef.Type {
	return &typedef.Type{ID: "ct", Version: 1, InitialState: "queue",
		States: []typedef.State{
			{ID: "queue", Category: "waiting"},
			{ID: "in_hand", Category: "active", Claim: "f_handler"},
			{ID: "done", Category: "done"},
		},
		Transitions: []typedef.Transition{
			{From: "queue", To: "in_hand", Allowed: []string{"role:desk"}},
			{From: "in_hand", To: "queue", Allowed: []string{"role:desk"}, Release: true},
			{From: "in_hand", To: "done", Allowed: []string{"role:desk", "principal:user:boss"}},
		}}
}

// A claimed Item waits on its claimant, not on the team (WaitsOnRole's
// rule), and not on anyone else its moves name; held by nobody, it waits
// on nobody. A release is not work.
func TestWaitsOnWhom_AClaimWaitsOnItsHolder(t *testing.T) {
	ty := deskClaimType()
	if got, want := policy.WaitsOnWhom(ty, "queue", policy.ItemFacts{CreatedBy: "user:ana"}), []string{"role:desk"}; !slices.Equal(got, want) {
		t.Errorf("in the queue: %q, want %q", got, want)
	}
	held := policy.ItemFacts{CreatedBy: "user:ana", Fields: map[string]any{"f_handler": "user:lea"}}
	if got, want := policy.WaitsOnWhom(ty, "in_hand", held), []string{"user:lea"}; !slices.Equal(got, want) {
		t.Errorf("held by lea: %q, want %q", got, want)
	}
	if got := policy.WaitsOnWhom(ty, "in_hand", policy.ItemFacts{CreatedBy: "user:ana"}); got != nil {
		t.Errorf("held by nobody: %q, want nil", got)
	}
}

// A state with waits_on: requester waits on the requester too: the user
// an agent created it for, else its creator. An Item a reaction made has
// no requester to wait on.
func TestWaitsOnWhom_SentBackToItsRequester(t *testing.T) {
	ty := &typedef.Type{ID: "rt", Version: 1, InitialState: "info",
		States: []typedef.State{
			{ID: "info", Category: "waiting", WaitsOn: typedef.WaitsOnRequester},
			{ID: "done", Category: "done"},
		},
		Transitions: []typedef.Transition{{From: "info", To: "done", Allowed: []string{"role:desk"}}}}
	cases := []struct {
		name string
		it   policy.ItemFacts
		want []string
	}{
		{"its creator", policy.ItemFacts{CreatedBy: "user:ana"}, []string{"role:desk", "user:ana"}},
		{"the user an agent made it for", policy.ItemFacts{CreatedBy: "agent:intake", CreatedOnBehalfOf: "customer:kim"},
			[]string{"customer:kim", "role:desk"}},
		{"a reaction made it", policy.ItemFacts{CreatedBy: "reaction:incident:open_task"}, []string{"role:desk"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := policy.WaitsOnWhom(ty, "info", c.it); !slices.Equal(got, c.want) {
				t.Errorf("WaitsOnWhom = %q, want %q", got, c.want)
			}
		})
	}
}

// The list agrees with WaitsOnRole for every role a Type names, in every
// state: a role is listed exactly when its queue holds the Item.
func TestWaitsOnWhom_AgreesWithWaitsOnRole(t *testing.T) {
	ty := deskClaimType()
	for _, st := range ty.States {
		got := policy.WaitsOnWhom(ty, st.ID, policy.ItemFacts{CreatedBy: "user:ana"})
		for _, role := range []string{"desk", "finance"} {
			if listed, queued := slices.Contains(got, "role:"+role), policy.WaitsOnRole(ty, st.ID, role); listed != queued {
				t.Errorf("%s: role:%s listed %v, WaitsOnRole %v", st.ID, role, listed, queued)
			}
		}
	}
}
