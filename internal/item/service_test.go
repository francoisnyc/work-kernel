// Tests for "Ask a person", step 4 (the owner's answers at Phase A,
// 2026-12-03): a service, service:<id>, is a principal of its own kind. It
// acts as itself, for nobody: no agent session, no on_behalf_of, and it is
// no one's user. It is not one of the kernel's own actors.
package item_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/item"
)

func TestKindOf_Service(t *testing.T) {
	for _, id := range []string{"service:ask-worker", "service:orders"} {
		if k, ok := item.KindOf(id); !ok || k != item.KindService {
			t.Errorf("KindOf(%q) = %q, %v; want %q, true", id, k, ok, item.KindService)
		}
	}
	if k, ok := item.KindOf("service:"); ok {
		t.Errorf("KindOf(%q) = %q, true; want not a valid principal", "service:", k)
	}
}

func TestPrincipalValid_Service(t *testing.T) {
	if !(item.Principal{Actor: "service:ask-worker"}).Valid() {
		t.Error("a service acting as itself is not valid")
	}
	if (item.Principal{Actor: "service:ask-worker", AgentSession: "s1"}).Valid() {
		t.Error("a service with an agent session is valid")
	}
	for _, behalf := range []string{"user:ana", "customer:kim"} {
		if (item.Principal{Actor: "service:ask-worker", OnBehalfOf: behalf}).Valid() {
			t.Errorf("a service acting for %s is valid", behalf)
		}
	}
	// A service is no one's user: nobody acts for it.
	for _, actor := range []item.Principal{
		{Actor: "agent:triage-bot", OnBehalfOf: "service:ask-worker", AgentSession: "s1"},
		{Actor: "user:ana", OnBehalfOf: "service:ask-worker"},
	} {
		if actor.Valid() {
			t.Errorf("%s acting for a service is valid", actor.Actor)
		}
	}
}

func TestIsKernelActor_NotAService(t *testing.T) {
	if item.IsKernelActor("service:ask-worker") {
		t.Error("a service is one of the kernel's own actors")
	}
}
