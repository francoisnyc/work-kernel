// Tests for incidents in pli (docs/design.md, "Next step: incidents"):
//
//	incident retry INCIDENT | ITEM ID [--etag E] [--request-id ID]
//	incident skip  INCIDENT | ITEM ID --reason done_by_hand|not_needed [--etag E] [--request-id ID]
//	item get ITEM      (prints the Item with its incidents)
//
// INCIDENT is an incident's name, as item get prints it; or ITEM (a name or
// a bare ID) and the incident's bare ID.
package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// pliKernel and pliPool are the test server's item service and database,
// for the hook's own write (giving up), which no pli command makes.
// TestMain sets them (a one-line change to main_test.go, to be approved).
var (
	pliKernel *itemservice.Service
	pliPool   *pgxpool.Pool
)

const pliIncSrc = `
id: pliinc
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
  - {from: placed, to: closed, allowed: ['role:pliinc_clerk']}
hooks:
  - {id: place, on: enter, state: placed, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_order]}
`

var pliIncOnce sync.Once

// pliGaveUp creates an order as ana (who holds pliinc_clerk and ops; bob
// holds neither), places it, and records that place gave up. It returns
// the order's name and its incident's.
func pliGaveUp(t *testing.T) (string, string) {
	t.Helper()
	if pliKernel == nil || pliPool == nil {
		t.Fatal("TestMain does not hand the test its kernel (pliKernel, pliPool)")
	}
	ctx := context.Background()
	pliIncOnce.Do(func() {
		ty, err := typedef.Parse([]byte(pliIncSrc))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if err := pliKernel.RegisterType(ctx, ty); err != nil {
			t.Fatalf("register: %v", err)
		}
		if _, err := pliPool.Exec(ctx, `insert into principal_roles (namespace_id, principal, role)
			values ('acme', 'user:ana', 'pliinc_clerk'), ('acme', 'user:ana', 'ops') on conflict do nothing`); err != nil {
			t.Fatalf("grant roles: %v", err)
		}
	})
	name := create(t, "ana", "--type", "pliinc@1", "--set", "f_customer=c-1", "--set", "f_amount=100")
	ok(t, "ana", "item", "transition", name, "--to", "placed")
	id := uuid.MustParse(bareID(name))
	if _, err := pliKernel.Internal().HookFailed(ctx, itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:2:place", id), Principal: item.Principal{Actor: "hook:pliinc:place"},
		ItemID: id, Reason: "action_failed",
		Attribution: item.Attribution{OriginatingHook: "hook:pliinc@v1:place", CausationID: fmt.Sprintf("%s:2", id), Hop: 1},
	}); err != nil {
		t.Fatalf("HookFailed: %v", err)
	}
	incs, _ := itemOf(t, ok(t, "bob", "item", "get", name))["incidents"].([]any)
	if len(incs) != 1 {
		t.Fatalf("item get: incidents %v, want one", incs)
	}
	inc := incs[0].(map[string]any)
	if inc["hook"] != "place" || inc["status"] != "INCIDENT_STATUS_OPEN" || inc["reason"] != "ACTION_FAILED" {
		t.Errorf("incident = %v, want place, OPEN, ACTION_FAILED", inc)
	}
	return name, inc["name"].(string)
}

// Retry by the incident's name, or by the Item and the incident's bare ID;
// the answer is the Item with the incident RETRYING.
func TestPli_IncidentRetry(t *testing.T) {
	name, inc := pliGaveUp(t)
	fails(t, "bob", "PERMISSION_DENIED NOT_ALLOWED", "incident", "retry", inc)
	out := ok(t, "ana", "incident", "retry", bareID(name), bareID(inc))
	incs, _ := itemOf(t, out)["incidents"].([]any)
	if out["item_seq"] != "4" || len(incs) != 1 || incs[0].(map[string]any)["status"] != "INCIDENT_STATUS_RETRYING" {
		t.Errorf("incident retry = %v, want item_seq 4 and the incident RETRYING", out)
	}
	fails(t, "ana", "FAILED_PRECONDITION INCIDENT_NOT_OPEN", "incident", "retry", inc)

	// A request ID replays.
	_, oinc := pliGaveUp(t)
	key := "pli-retry-" + word()
	first := ok(t, "ana", "incident", "retry", oinc, "--request-id", key)
	if again := ok(t, "ana", "incident", "retry", oinc, "--request-id", key); again["item_seq"] != first["item_seq"] {
		t.Errorf("a replayed retry = %v, want %v", again["item_seq"], first["item_seq"])
	}
}

// Skip needs a reason; ops only. The history shows it.
func TestPli_IncidentSkip(t *testing.T) {
	name, inc := pliGaveUp(t)
	for _, args := range [][]string{
		{"incident", "skip", inc},
		{"incident", "skip", inc, "--reason", "because"},
		{"incident", "skip"},
		{"incident", "retry"},
		{"incident", "retry", name, bareID(inc), "extra"},
	} {
		if r := pli(t, "ana", args...); r.code != 2 {
			t.Errorf("pli %v: exit %d, stderr %q; want a usage error (2)", args, r.code, r.stderr)
		}
	}
	fails(t, "bob", "PERMISSION_DENIED NOT_ALLOWED", "incident", "skip", inc, "--reason", "not_needed")
	out := ok(t, "ana", "incident", "skip", inc, "--reason", "done_by_hand")
	if incs, _ := itemOf(t, out)["incidents"].([]any); len(incs) != 0 {
		t.Errorf("incident skip = %v, want no incident left", out)
	}
	evs, _ := ok(t, "bob", "item", "history", name)["events"].([]any)
	last := evs[len(evs)-1].(map[string]any)
	if last["kind"] != "ITEM_EVENT_KIND_HOOK_SKIPPED" || last["reason"] != "DONE_BY_HAND" || last["incident"] != inc {
		t.Errorf("last event = %v, want HOOK_SKIPPED, DONE_BY_HAND, %s", last, inc)
	}
	if !strings.HasPrefix(inc, name+"/incidents/") {
		t.Errorf("incident name %s is not under %s", inc, name)
	}
}
