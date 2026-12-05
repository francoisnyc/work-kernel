// Tests for incidents: what the relay tells the workflow about a retry.
// An incident_retried event names the action hook and the event it is
// bound to (Event.Hook, Event.CauseSeq): opaque IDs only, from the event's
// payload. It starts the workflow, since the run that gave up has
// completed. A hook_skipped event starts nothing and names no hook to run.
package relay_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const relayIncOrderSrc = `
id: relay_incident_order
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
  - {from: placed, to: closed}
hooks:
  - {id: place, on: enter, state: placed, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_order]}
`

func TestRelay_ARetryNamesItsHookAndCause_AndStartsTheWorkflow(t *testing.T) {
	r, fake, _ := newRelay(t)
	k := itemservice.New(pool)
	ctx := testCtx(t)
	ty, err := typedef.Parse([]byte(relayIncOrderSrc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := k.RegisterType(ctx, ty); err != nil {
		t.Fatalf("register: %v", err)
	}
	ops := item.Principal{Actor: "user:olga-" + uuid.NewString()[:8]}
	if _, err := pool.Exec(ctx,
		`insert into principal_roles (namespace_id, principal, role) values ('default', $1, 'ops')`, ops.Actor); err != nil {
		t.Fatalf("grant ops: %v", err)
	}
	res, err := k.Create(ctx, itemservice.CreateRequest{ // 1
		IdempotencyKey: newKey(), Principal: ops, TypeID: "relay_incident_order", TypeVersion: 1,
		Fields: map[string]any{"f_customer": "c-1", "f_amount": 100},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := res.ItemID
	if _, err := k.Transition(ctx, itemservice.TransitionRequest{ // 2: enters placed
		IdempotencyKey: newKey(), Principal: ops, ItemID: id, ToState: "placed",
	}); err != nil {
		t.Fatalf("to placed: %v", err)
	}
	hook := item.Principal{Actor: "hook:relay_incident_order:place"}
	cause := item.Attribution{OriginatingHook: "hook:relay_incident_order@v1:place", CausationID: fmt.Sprintf("%s:2", id), Hop: 1}
	if _, err := k.Internal().HookFailed(ctx, itemservice.HookFailedRequest{ // 3: opens an incident
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:2:place", id), Principal: hook, ItemID: id,
		Reason: "budget_exhausted", Attribution: cause,
	}); err != nil {
		t.Fatalf("HookFailed: %v", err)
	}
	it, err := k.Get(ctx, ops, id)
	if err != nil || len(it.Incidents) != 1 {
		t.Fatalf("Get = %+v, %v; want one incident", it.Incidents, err)
	}
	inc := it.Incidents[0].ID
	if _, err := k.RetryIncident(ctx, itemservice.RetryIncidentRequest{ // 4
		IdempotencyKey: newKey(), Principal: ops, ItemID: id, IncidentID: inc,
	}); err != nil {
		t.Fatalf("RetryIncident: %v", err)
	}
	if _, err := k.Internal().HookFailed(ctx, itemservice.HookFailedRequest{ // 5: the retry gave up
		IdempotencyKey: lifecycle.RetryFailedKey(id.String(), 2, "place", 4), Principal: hook, ItemID: id,
		Reason: "budget_exhausted", Attribution: cause, RetrySeq: 4,
	}); err != nil {
		t.Fatalf("the retry's HookFailed: %v", err)
	}
	if _, err := k.SkipIncident(ctx, itemservice.SkipIncidentRequest{ // 6
		IdempotencyKey: newKey(), Principal: ops, ItemID: id, IncidentID: inc, Reason: lifecycle.SkipNotNeeded,
	}); err != nil {
		t.Fatalf("SkipIncident: %v", err)
	}
	runOnce(t, r)

	calls := fake.callsFor(id)
	if len(calls) != 6 {
		t.Fatalf("%d deliveries, want 6", len(calls))
	}
	retry := calls[3]
	if retry.Event.Op != lifecycle.OpIncidentRetried || retry.Event.Hook != "place" || retry.Event.CauseSeq != 2 ||
		retry.Event.To != "" || !retry.Start {
		t.Errorf("delivery 4 = %+v, start %v; want incident_retried naming place and cause 2, entering nothing, starting the run",
			retry.Event, retry.Start)
	}
	for i, c := range calls {
		if i == 3 {
			continue
		}
		if c.Event.Hook != "" || c.Event.CauseSeq != 0 {
			t.Errorf("delivery %d (%s) names hook %q, cause %d; want neither", i+1, c.Event.Op, c.Event.Hook, c.Event.CauseSeq)
		}
	}
	if skip := calls[5]; skip.Event.Op != lifecycle.OpHookSkipped || skip.Start {
		t.Errorf("delivery 6 = %s, start %v; want hook_skipped, no start", skip.Event.Op, skip.Start)
	}
	if left := pending(t, id); len(left) != 0 {
		t.Errorf("undelivered rows = %v, want none", left)
	}
}
