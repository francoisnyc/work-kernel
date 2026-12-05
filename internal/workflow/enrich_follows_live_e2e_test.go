// "An enrich hook follows its input", the live-run path: the customer ID
// changes while the run that entered triage is still alive (the ERP is
// down, so get_credit_status is still retrying). The update reaches that
// run with its EnrichInputs, which queues the reruns through the
// workflow.GetVersion branch ("enrich-follows-input"). The other recorded
// history (enrichFollowsHistory) takes the loader's path, which records no
// marker; this one proves the branch replays.
package workflow_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"

	"github.com/francoisnyc/work-kernel/internal/connstub"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// enrichFollowsLiveHistory is recorded by TestRecordHistory_EnrichFollowsLive
// on this step's workflow code.
const enrichFollowsLiveHistory = "ticket_v3_enrich_follows_live_run.json"

// The live-run rerun replays, and the history is what its name says: the
// branch's version marker, and RunEnrich scheduled for the entry and again
// for the change.
func TestReplay_EnrichFollowsInALiveRun(t *testing.T) {
	h := openHistory(t, enrichFollowsLiveHistory)
	var marker bool
	for _, e := range h.history.Events {
		m := e.GetMarkerRecordedEventAttributes()
		if m == nil || m.MarkerName != "Version" {
			continue
		}
		for _, p := range m.Details {
			for _, d := range p.Payloads {
				marker = marker || strings.Contains(string(d.Data), "enrich-follows-input")
			}
		}
	}
	if !marker {
		t.Fatalf("%s has no enrich-follows-input version marker: it did not take the live-run branch", enrichFollowsLiveHistory)
	}
	if h.updates < 2 || h.enrich < 4 {
		t.Fatalf("the history has %d accepted updates and %d RunEnrich; want the change delivered, and both hooks run twice",
			h.updates, h.enrich)
	}
	h.replay(t)
}

// TestRecordHistory_EnrichFollowsLive records enrichFollowsLiveHistory. It
// runs only with RECORD_HISTORIES=enrich-follows-live, on this step's
// workflow code.
func TestRecordHistory_EnrichFollowsLive(t *testing.T) {
	if os.Getenv("RECORD_HISTORIES") != "enrich-follows-live" {
		t.Skip("records replay testdata; set RECORD_HISTORIES=enrich-follows-live (on this step's workflow code)")
	}
	f := newFollowStack(t)
	f.crm.SetCustomer("cust-live", connstub.Customer{Plan: "pro"})
	f.erp.SetCustomer("cust-live", connstub.Customer{CreditLimit: 10})
	f.erp.SetOutage(true) // the entry's get_credit_status keeps retrying: the run stays alive
	res, err := f.k.Create(serverCtx(t), itemservice.CreateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: f.ana, TypeID: "ticket", TypeVersion: 3,
		Fields:      map[string]any{"f_title": "ERP down", "f_customer_id": f.customer},
		Attribution: item.Attribution{CorrelationID: "corr-" + uuid.NewString()[:8]},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := res.ItemID
	eventually(t, 10*time.Second, "the run is alive", func() bool {
		status, _, _, found := runStatus(t, id)
		return found && status == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING
	})
	seq := f.setCustomer(id, "cust-live")
	f.erp.SetOutage(false)
	eventually(t, 20*time.Second, "both hooks wrote for the change", func() bool {
		return len(causedBy(t, id, ticketPlanHook, seq)) == 1 && len(causedBy(t, id, ticketCreditHook, seq)) == 1
	})
	f.waitDelivered(id)
	f.waitCompleted(id)
	if fields := f.fields(f.ana, id); fields["f_plan"] != "pro" {
		t.Fatalf("f_plan = %v, want pro", fields["f_plan"])
	}
	saveHistory(t, id, enrichFollowsLiveHistory)
}
