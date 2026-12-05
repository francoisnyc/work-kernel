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
)

// pliKernel and pliPool are the test server's item service and database,
// for the hook's own write (giving up), which no pli command makes.
// TestMain sets them (a one-line change to main_test.go, to be approved).
var (
	pliKernel *itemservice.Service
	pliPool   *pgxpool.Pool
)

var pliIncOnce sync.Once

// pliGaveUp walks a ticket v4 to approved as ana (event 5; the check is
// allowed through the internal door) and records that create_invoice gave
// up (event 6). ana holds approver and ops; bob, on staff, may move an
// approved ticket on and so may retry, but holds no ops. It returns the
// ticket's name and its incident's.
func pliGaveUp(t *testing.T) (string, string) {
	t.Helper()
	if pliKernel == nil || pliPool == nil {
		t.Fatal("TestMain does not hand the test its kernel (pliKernel, pliPool)")
	}
	ctx := context.Background()
	pliIncOnce.Do(func() {
		if _, err := pliPool.Exec(ctx, `insert into principal_roles (namespace_id, principal, role)
			values ('acme', 'user:ana', 'ops') on conflict do nothing`); err != nil {
			t.Fatalf("grant ops: %v", err)
		}
	})
	name := create(t, "ana", "--type", "ticket@4", "--set", "f_title=Onboarding", "--set", "f_customer_id=c-1",
		"--set", "f_amount=100", "--set", "f_assignee=user-bob")
	ok(t, "ana", "item", "transition", name, "--to", "open")
	ok(t, "ana", "item", "transition", name, "--to", "in_progress")
	held := ok(t, "ana", "item", "transition", name, "--to", "approved")
	id, holdID := uuid.MustParse(bareID(name)), uuid.MustParse(bareID(held["hold"].(string)))
	if _, err := pliKernel.Internal().ResolveHold(ctx, itemservice.ResolveHoldRequest{
		IdempotencyKey: "hold:" + holdID.String(), Principal: item.Principal{Actor: "hook:ticket:erp_check"},
		ItemID: id, HoldID: holdID, Verdict: itemservice.VerdictAllow,
		Attribution: item.Attribution{OriginatingHook: "hook:ticket@v4:erp_check", CausationID: fmt.Sprintf("%s:4", id), Hop: 1},
	}); err != nil {
		t.Fatalf("allow the approval: %v", err)
	}
	if _, err := pliKernel.Internal().HookFailed(ctx, itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:5:create_invoice", id),
		Principal:      item.Principal{Actor: "hook:ticket:create_invoice"}, ItemID: id, Reason: "action_failed",
		Attribution: item.Attribution{OriginatingHook: "hook:ticket@v4:create_invoice", CausationID: fmt.Sprintf("%s:5", id), Hop: 2},
	}); err != nil {
		t.Fatalf("HookFailed: %v", err)
	}
	incs, _ := itemOf(t, ok(t, "bob", "item", "get", name))["incidents"].([]any)
	if len(incs) != 1 {
		t.Fatalf("item get: incidents %v, want one", incs)
	}
	inc := incs[0].(map[string]any)
	if inc["hook"] != "create_invoice" || inc["status"] != "INCIDENT_STATUS_OPEN" || inc["reason"] != "ACTION_FAILED" {
		t.Errorf("incident = %v, want create_invoice, OPEN, ACTION_FAILED", inc)
	}
	return name, inc["name"].(string)
}

// Retry by the incident's name, or by the Item and the incident's bare ID;
// the answer is the Item with the incident RETRYING.
func TestPli_IncidentRetry(t *testing.T) {
	name, inc := pliGaveUp(t)
	ok(t, "bot", "agent", "start", "--for", "user:ana", "--scopes", "namespace", "--powers", "read")
	fails(t, "bot", "PERMISSION_DENIED NOT_ALLOWED", "incident", "retry", inc)
	out := ok(t, "bob", "incident", "retry", bareID(name), bareID(inc))
	incs, _ := itemOf(t, out)["incidents"].([]any)
	if out["item_seq"] != "7" || len(incs) != 1 || incs[0].(map[string]any)["status"] != "INCIDENT_STATUS_RETRYING" {
		t.Errorf("incident retry = %v, want item_seq 7 and the incident RETRYING", out)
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

// Skip needs a reason; ops only (bob may retry, not skip). The history
// shows it.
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
