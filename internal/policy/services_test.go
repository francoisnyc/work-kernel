// Tests for "Ask a person", step 4 (the owner's answers at Phase A,
// 2026-12-03): a service, service:<id>, is closed by default. It is
// neither people nor agents: it writes a field only where writable_by
// names it, and makes a move only where allowed lets it in by name
// (principal:service:<id>), as creator, or by a field: that holds it;
// never by an empty allowed, and never by a role, whatever the role table
// says. except: [creator] excludes it from what it created. Its readings
// of who decides go through the same functions as everyone's.
package policy_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const (
	worker = "service:ask-worker"
	other  = "service:other-worker"
)

func TestMayWriteField_Service(t *testing.T) {
	var (
		closed  = typedef.Field{ID: "f_shut"}
		open    = typedef.Field{ID: "f_open", WritableByPeople: true, WritableByAgents: true}
		bots    = typedef.Field{ID: "f_bots", WritableByAgents: true}
		named   = typedef.Field{ID: "f_named", WritableByPeople: true, WritableByAgents: true, WritableByServices: []string{worker}}
		alone   = typedef.Field{ID: "f_alone", WritableByServices: []string{worker}}
		theirs  = typedef.Field{ID: "f_theirs", WritableByPeople: true, WritableByServices: []string{other}}
		role    = typedef.Field{ID: "f_role", WritableByRoles: []string{"writer"}}
		kernel  = typedef.Field{ID: "f_kernel", WritableBy: typedef.WritableByKernel}
		service = policy.Who{Actor: worker}
		// A role the table says it holds counts for nothing.
		withRole = policy.Who{Actor: worker, ActorRoles: []string{"writer"}}
		ana      = policy.Who{Actor: "user:ana"}
		bot      = policy.Who{Actor: "agent:bot"}
	)
	cases := []struct {
		name string
		f    typedef.Field
		who  policy.Who
		want bool
	}{
		// Negative first: closed by default.
		{"closed (people only): the service", closed, service, false},
		{"[people, agents]: the service (it is neither)", open, service, false},
		{"[agents]: the service", bots, service, false},
		{"[people, service:other-worker]: the service", theirs, service, false},
		{"[role:writer]: the service, the table giving it the role", role, withRole, false},
		{"kernel: the service", kernel, service, false},
		// Named, it writes.
		{"[people, agents, service:ask-worker]: the service", named, service, true},
		{"[service:ask-worker]: the service", alone, service, true},
		// Naming a service takes nothing from others, and gives them nothing.
		{"[people, agents, service:ask-worker]: a person", named, ana, true},
		{"[people, agents, service:ask-worker]: an agent", named, bot, true},
		{"[service:ask-worker]: a person", alone, ana, false},
		{"[service:ask-worker]: an agent", alone, bot, false},
	}
	for _, c := range cases {
		if got := policy.MayWriteField(c.f, c.who); got != c.want {
			t.Errorf("%s: MayWriteField = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMayTransition_Service(t *testing.T) {
	service := policy.Who{Actor: worker}
	withRole := policy.Who{Actor: worker, ActorRoles: []string{"lead"}}
	mine := policy.ItemFacts{CreatedBy: worker, Fields: map[string]any{"f_owner": worker}}
	anas := policy.ItemFacts{CreatedBy: "user:ana", Fields: map[string]any{"f_owner": "user:ana"}}
	tr := func(allowed []string, except ...string) typedef.Transition {
		return typedef.Transition{From: "open", To: "done", Allowed: allowed, Except: except}
	}
	cases := []struct {
		name string
		tr   typedef.Transition
		who  policy.Who
		it   policy.ItemFacts
		want bool
	}{
		// Negative first.
		{"an empty allowed (anyone who may see it): never a service", tr(nil), service, mine, false},
		{"role:lead, the table giving the service lead", tr([]string{"role:lead"}), withRole, mine, false},
		{"principal:service:other-worker", tr([]string{"principal:" + other}), service, mine, false},
		{"principal:user:ana", tr([]string{"principal:user:ana"}), service, mine, false},
		{"creator, of an Item ana created", tr([]string{"creator"}), service, anas, false},
		{"field:f_owner holding ana", tr([]string{"field:f_owner"}), service, anas, false},
		{"principal:service:ask-worker, except: [creator], on its own Item",
			tr([]string{"principal:" + worker}, "creator"), service, mine, false},
		// Named, it moves.
		{"principal:service:ask-worker", tr([]string{"principal:" + worker}), service, anas, true},
		{"creator, of what it created", tr([]string{"creator"}), service, mine, true},
		{"field:f_owner holding the service", tr([]string{"field:f_owner"}), service, mine, true},
	}
	for _, c := range cases {
		if got := policy.MayTransition(c.tr, c.who, c.it); got != c.want {
			t.Errorf("%s: MayTransition = %v, want %v", c.name, got, c.want)
		}
	}
}

// The requester of what a service created is the service: no person took
// part in creating it, so except: [creator] withholds nothing from people.
func TestCreator_OfAServicesItem(t *testing.T) {
	if !policy.IsRequester(worker, "", worker, "") {
		t.Error("the service is not the requester of what it created")
	}
	if policy.IsRequester("user:ana", "", worker, "") {
		t.Error("ana is the requester of what the service created")
	}
	if policy.IsRequester(other, "", worker, "") {
		t.Error("another service is the requester of what the service created")
	}
	if policy.TookPartInCreation("user:ana", "", worker, "") {
		t.Error("ana took part in creating what the service created")
	}
}
