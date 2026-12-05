// Tests for "an enrich hook follows its input": what the relay tells the
// workflow about an update that changed an enrich hook's input. Still a
// shape, never a value: the IDs of the inputs the update set or cleared
// (Event.EnrichInputs), judged by lifecycle.EnrichInputs on the event's op
// and actor kind. Such an update starts the workflow, since the run that
// ran the hooks for the entry has usually completed. FieldIDs stays the
// at-fields only.
package relay_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

func TestRelay_NamesTheEnrichInputsAnUpdateChanged(t *testing.T) {
	r, fake, _ := newRelay(t)
	k := itemservice.New(pool)
	registerTicketV3(t, k)
	ctx := testCtx(t)

	res, err := k.Create(ctx, itemservice.CreateRequest{ // 1: triage, no customer
		IdempotencyKey: newKey(), Principal: alice, TypeID: "ticket", TypeVersion: 3,
		Fields: map[string]any{"f_title": "No customer"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := res.ItemID
	// 2: get_plan's fallback, by the hook, caused by the create.
	if _, err := k.Internal().Update(ctx, itemservice.UpdateRequest{
		IdempotencyKey: fmt.Sprintf("hook:%s:1:get_plan", id), Principal: item.Principal{Actor: "hook:ticket:get_plan"},
		ItemID: id, Fields: map[string]any{"f_plan": "unknown"},
		Attribution: item.Attribution{OriginatingHook: "hook:ticket@v3:get_plan", CausationID: id.String() + ":1", Hop: 1},
	}); err != nil {
		t.Fatalf("get_plan's fallback: %v", err)
	}
	update := func(fields map[string]any) {
		t.Helper()
		if _, err := k.Update(ctx, itemservice.UpdateRequest{
			IdempotencyKey: newKey(), Principal: alice, ItemID: id, Fields: fields,
		}); err != nil {
			t.Fatalf("update %v: %v", fields, err)
		}
	}
	update(map[string]any{"f_customer_id": "cust-1", "f_title": "Customer 1"}) // 3: the input, and another field
	update(map[string]any{"f_customer_id": nil})                               // 4: clears it
	update(map[string]any{"f_title": "Renamed"})                               // 5: not an input
	if _, err := k.Transition(ctx, itemservice.TransitionRequest{              // 6: leaves triage
		IdempotencyKey: newKey(), Principal: alice, ItemID: id, ToState: "open",
	}); err != nil {
		t.Fatalf("to open: %v", err)
	}
	update(map[string]any{"f_customer_id": "cust-2"}) // 7: the relay does not know the state
	runOnce(t, r)

	in := []string{"f_customer_id"}
	want := []struct {
		inputs []string
		start  bool
	}{
		{nil, true},  // the create enters triage: its hooks run as an entry
		{nil, false}, // a hook's write is never an input change
		{in, true},
		{in, true},
		{nil, false},
		{nil, false}, // open has no behavior
		{in, true},   // the run finds nothing to do in open and completes
	}
	calls := fake.callsFor(id)
	if len(calls) != len(want) {
		t.Fatalf("%d deliveries, want %d", len(calls), len(want))
	}
	for i, w := range want {
		c := calls[i]
		if !slices.Equal(c.Event.EnrichInputs, w.inputs) || c.Start != w.start {
			t.Errorf("delivery %d (%s): EnrichInputs %v, start %v; want %v, %v",
				i+1, c.Event.Op, c.Event.EnrichInputs, c.Start, w.inputs, w.start)
		}
		if c.Event.FieldIDs != nil {
			t.Errorf("delivery %d: FieldIDs %v, want nil: a ticket has no at-field", i+1, c.Event.FieldIDs)
		}
	}
	if left := pending(t, id); len(left) != 0 {
		t.Errorf("undelivered rows = %v, want none", left)
	}
}
