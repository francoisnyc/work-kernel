// End-to-end tests for "an enrich hook follows its input", with the real
// item service on Postgres, the real relay, the workflow on a Temporal dev
// server, a worker in this process and stub CRM and ERP servers. The Type
// is ticket@3, as shipped (its triage runs get_plan, with a fallback, and
// get_credit_status, with none, on the customer ID): no Type changes.
//
// What was seen (ticket triage, #140): a ticket created in triage with no
// customer ID gets f_plan "unknown" and a hook_failed record for the credit
// status; setting the customer ID later, still in triage, then did nothing,
// since the update enters no state and the run had completed. Now the
// update starts a run, which runs both hooks again for it.
package workflow_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/internal/connstub"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

const (
	ticketPlanHook   = "hook:ticket:get_plan"
	ticketCreditHook = "hook:ticket:get_credit_status"
)

// followStack is a hookStack whose customer's credit is on hold, so the
// credit status, once read, is true (not the unset of a hook that gave up).
type followStack struct {
	*hookStack
	ana item.Principal
}

func newFollowStack(t *testing.T) *followStack {
	t.Helper()
	f := &followStack{hookStack: newHookStack(t), ana: approver(t)}
	f.erp.SetCustomer(f.customer, connstub.Customer{CreditLimit: 1000, OnHold: true})
	return f
}

// newTriageTicket creates a ticket@3 in triage as ana, with no customer ID.
func (f *followStack) newTriageTicket() uuid.UUID {
	f.t.Helper()
	res, err := f.k.Create(serverCtx(f.t), itemservice.CreateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: f.ana, TypeID: "ticket", TypeVersion: 3,
		Fields:      map[string]any{"f_title": "No customer yet"},
		Attribution: item.Attribution{CorrelationID: "corr-" + uuid.NewString()[:8]},
	})
	if err != nil {
		f.t.Fatalf("create ticket@3: %v", err)
	}
	return res.ItemID
}

// settled waits until the entry's hooks have settled (f_plan unknown,
// get_credit_status's hook_failed) and the run has completed.
func (f *followStack) settled(id uuid.UUID) {
	f.t.Helper()
	eventually(f.t, 20*time.Second, "the entry settles: f_plan unknown and get_credit_status's hook_failed", func() bool {
		return f.fields(f.ana, id)["f_plan"] == "unknown" && len(byHook(f.t, id, ticketCreditHook)) == 1
	})
	f.waitDelivered(id)
	f.waitCompleted(id)
}

func (f *followStack) setCustomer(id uuid.UUID, customer any) int64 {
	f.t.Helper()
	res, err := f.k.Update(serverCtx(f.t), itemservice.UpdateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: f.ana, ItemID: id,
		Fields: map[string]any{"f_customer_id": customer},
	})
	if err != nil {
		f.t.Fatalf("set f_customer_id: %v", err)
	}
	return res.ItemSeq
}

// causedBy returns the Item's events by actor caused by its event seq.
func causedBy(t *testing.T, id uuid.UUID, actor string, seq int64) []eventRow {
	t.Helper()
	var out []eventRow
	for _, e := range byHook(t, id, actor) {
		if e.CausationID == fmt.Sprintf("%s:%d", id, seq) {
			out = append(out, e)
		}
	}
	return out
}

// The ticket example. The customer ID set later, still in triage: both
// hooks run again, caused by the update, one hop below it. The fallback is
// overwritten (unknown becomes enterprise), the credit status fills in,
// nothing more is owed, and the run completes.
func TestE2E_EnrichFollows_ACustomerIDSetLaterFillsTheTicket(t *testing.T) {
	f := newFollowStack(t)
	id := f.newTriageTicket()
	f.settled(id)

	seq := f.setCustomer(id, f.customer)
	eventually(t, 20*time.Second, "f_plan enterprise and f_on_hold true", func() bool {
		fields := f.fields(f.ana, id)
		return fields["f_plan"] == "enterprise" && fields["f_on_hold"] == true
	})
	for _, actor := range []string{ticketPlanHook, ticketCreditHook} {
		got := causedBy(t, id, actor, seq)
		if len(got) != 1 || got[0].Op != "update" || got[0].Hop != 1 || got[0].OnBehalfOf != f.ana.Actor {
			t.Errorf("%s's events caused by the change = %+v; want one update, hop 1, on behalf of %s", actor, got, f.ana.Actor)
		}
	}
	f.waitDelivered(id)
	f.waitCompleted(id)
	se, err := f.k.StateEntry(serverCtx(t), id)
	if err != nil {
		t.Fatalf("StateEntry: %v", err)
	}
	if len(se.PendingEnrich) != 0 || len(se.EnrichReruns) != 0 {
		t.Errorf("owed: PendingEnrich %v, EnrichReruns %v; want nothing", se.PendingEnrich, se.EnrichReruns)
	}
	// The hooks' writes are no input changes: nothing runs a third time.
	staysFor(t, 2*time.Second, "two events by get_plan (the fallback, the rerun)", func() bool {
		return len(byHook(t, id, ticketPlanHook)) == 2
	})
}

// A customer ID the CRM and ERP do not know: the rerun gives up as an entry
// does (the fallback again, hook_failed caused by the change).
func TestE2E_EnrichFollows_AnUnknownCustomerGivesUpAgain(t *testing.T) {
	f := newFollowStack(t)
	id := f.newTriageTicket()
	f.settled(id)

	seq := f.setCustomer(id, "cust-nobody")
	eventually(t, 20*time.Second, "get_credit_status records hook_failed for the change", func() bool {
		return len(causedBy(t, id, ticketCreditHook, seq)) == 1
	})
	if ev := causedBy(t, id, ticketCreditHook, seq)[0]; ev.Op != "hook_failed" {
		t.Errorf("get_credit_status's event for the change = %+v, want hook_failed", ev)
	}
	if plan := causedBy(t, id, ticketPlanHook, seq); len(plan) != 1 || plan[0].Payload == nil {
		t.Errorf("get_plan's events for the change = %+v, want its fallback", plan)
	}
	f.waitCompleted(id)
}

// Accepted out of triage first: setting the customer ID runs nothing.
func TestE2E_EnrichFollows_NotOnceTheTicketLeftTriage(t *testing.T) {
	f := newFollowStack(t)
	id := f.newTriageTicket()
	f.settled(id)
	if _, err := f.k.Transition(serverCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: f.ana, ItemID: id, ToState: "open",
	}); err != nil {
		t.Fatalf("accept: %v", err)
	}
	f.setCustomer(id, f.customer)
	f.waitDelivered(id)
	staysFor(t, 3*time.Second, "f_plan still unknown and no new hook event", func() bool {
		return f.fields(f.ana, id)["f_plan"] == "unknown" &&
			len(byHook(t, id, ticketPlanHook)) == 1 && len(byHook(t, id, ticketCreditHook)) == 1
	})
}

// The customer ID set twice in a row: the ticket ends with the second
// customer's values, and the last hook events are caused by the second
// change.
func TestE2E_EnrichFollows_TwoChangesTheLatestWins(t *testing.T) {
	f := newFollowStack(t)
	f.crm.SetCustomer("cust-free", connstub.Customer{Plan: "free"})
	f.erp.SetCustomer("cust-free", connstub.Customer{CreditLimit: 10})
	id := f.newTriageTicket()
	f.settled(id)

	f.setCustomer(id, "cust-free")
	second := f.setCustomer(id, f.customer)
	eventually(t, 20*time.Second, "both hooks wrote for the second change", func() bool {
		return len(causedBy(t, id, ticketPlanHook, second)) == 1 && len(causedBy(t, id, ticketCreditHook, second)) == 1
	})
	f.waitDelivered(id)
	f.waitCompleted(id)
	if fields := f.fields(f.ana, id); fields["f_plan"] != "enterprise" || fields["f_on_hold"] != true {
		t.Errorf("fields = %v, want the second customer's: f_plan enterprise, f_on_hold true", fields)
	}
}

// LoadItem gives a run what it needs: each enrich hook's reads, and the
// reruns owed (a run started by the update loads it as already applied).
// No workflow here: the hooks' writes are made by hand.
func TestLoadItem_ReportsTheReadsAndTheRerunsOwed(t *testing.T) {
	registerV3(t)
	k := itemservice.New(pool)
	a := &wf.Activities{Items: k}
	ana := item.Principal{Actor: "user:ana-" + uuid.NewString()[:8]}
	res, err := k.Create(serverCtx(t), itemservice.CreateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: ana, TypeID: "ticket", TypeVersion: 3,
		Fields: map[string]any{"f_title": "No customer"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := res.ItemID
	attr := func(hook string) item.Attribution {
		return item.Attribution{OriginatingHook: "hook:ticket@v3:" + hook, CausationID: id.String() + ":1", Hop: 1}
	}
	if _, err := k.Internal().Update(serverCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: lifecycle.HookKey(id.String(), 1, "get_plan"), Principal: item.Principal{Actor: ticketPlanHook},
		ItemID: id, Fields: map[string]any{"f_plan": "unknown"}, Attribution: attr("get_plan"),
	}); err != nil {
		t.Fatalf("get_plan's fallback: %v", err)
	}
	if _, err := k.Internal().HookFailed(serverCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: lifecycle.HookKey(id.String(), 1, "get_credit_status"), Principal: item.Principal{Actor: ticketCreditHook},
		ItemID: id, Reason: "action_failed", Attribution: attr("get_credit_status"),
	}); err != nil {
		t.Fatalf("get_credit_status gives up: %v", err)
	}
	upd, err := k.Update(serverCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: ana, ItemID: id,
		Fields:      map[string]any{"f_customer_id": "cust-1"},
		Attribution: item.Attribution{CorrelationID: "corr-change"},
	})
	if err != nil {
		t.Fatalf("set the customer: %v", err)
	}

	snap, err := a.LoadItem(serverCtx(t), id.String())
	if err != nil {
		t.Fatalf("LoadItem: %v", err)
	}
	for _, spec := range snap.Enrich["triage"] {
		if len(spec.Reads) != 1 || spec.Reads[0] != "f_customer_id" {
			t.Errorf("HookSpec %s reads %v, want [f_customer_id]", spec.ID, spec.Reads)
		}
	}
	want := []wf.PendingRerun{
		{HookID: "get_plan", CauseSeq: upd.ItemSeq, CorrelationID: "corr-change"},
		{HookID: "get_credit_status", CauseSeq: upd.ItemSeq, CorrelationID: "corr-change"},
	}
	if len(snap.PendingReruns) != 2 || snap.PendingReruns[0] != want[0] || snap.PendingReruns[1] != want[1] {
		t.Errorf("PendingReruns = %+v, want %+v", snap.PendingReruns, want)
	}
	if len(snap.PendingEnrich) != 0 {
		t.Errorf("PendingEnrich = %v, want none", snap.PendingEnrich)
	}
}

// --- replay ---

// enrichFollowsBeforeHistory was recorded by
// TestRecordHistory_EnrichFollowsBefore on the workflow code as it was
// before this step (main at f90f50e): a ticket@3 whose ERP was down, and
// whose customer ID was changed while get_credit_status was still
// retrying, so the update reached the live run and was applied (with no
// EnrichInputs, which the relay did not send) and ran nothing. Do not
// re-record it after changing the workflow: then it would prove nothing.
const enrichFollowsBeforeHistory = "ticket_v3_input_changed_before_follow.json"

// enrichFollowsHistory is recorded by TestRecordHistory_EnrichFollows on
// the workflow code of this step: a ticket@3 settled with no customer ID,
// then its customer ID set, which starts a run that loads the reruns and
// runs both hooks.
const enrichFollowsHistory = "ticket_v3_enrich_follows_input.json"

func openHistory(t *testing.T, name string) *historyFile {
	t.Helper()
	f, err := os.Open(filepath.Join(historiesDir, name))
	if err != nil {
		t.Fatalf("open recorded history: %v", err)
	}
	defer f.Close()
	history, err := client.HistoryFromJSON(f, client.HistoryJSONOptions{})
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	h := &historyFile{name: name, history: history}
	for _, e := range history.Events {
		if e.GetEventType() == enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ACCEPTED {
			h.updates++
		}
		if a := e.GetActivityTaskScheduledEventAttributes(); a != nil && a.ActivityType.Name == wf.ActivityRunEnrich {
			h.enrich++
		}
	}
	return h
}

type historyFile struct {
	name    string
	history *historypb.History
	// What the history holds: accepted updates (events delivered) and
	// RunEnrich activities scheduled.
	updates, enrich int
}

func (h *historyFile) replay(t *testing.T) {
	t.Helper()
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(wf.ItemWorkflow, workflow.RegisterOptions{Name: wf.Name})
	if err := replayer.ReplayWorkflowHistory(nil, h.history); err != nil {
		t.Fatalf("replay %s: %v", h.name, err)
	}
}

// A run recorded before the change, which applied an update of the
// customer ID, replays on today's workflow code: that update carries no
// EnrichInputs, so the new branch (and its GetVersion) is never reached.
func TestReplay_EnrichFollowsBeforeTheChange(t *testing.T) {
	h := openHistory(t, enrichFollowsBeforeHistory)
	if h.updates < 2 || h.enrich < 2 {
		t.Fatalf("the history has %d accepted updates and %d RunEnrich; want the create and the update, and both hooks",
			h.updates, h.enrich)
	}
	h.replay(t)
}

// A run of this step that reran the hooks replays.
func TestReplay_EnrichFollows(t *testing.T) {
	h := openHistory(t, enrichFollowsHistory)
	if h.enrich < 2 {
		t.Fatalf("the history has %d RunEnrich, want both hooks' reruns", h.enrich)
	}
	h.replay(t)
}

// TestRecordHistory_EnrichFollowsBefore records enrichFollowsBeforeHistory.
// It runs only with RECORD_HISTORIES=enrich-follows-before, on the workflow
// code before this step.
func TestRecordHistory_EnrichFollowsBefore(t *testing.T) {
	if os.Getenv("RECORD_HISTORIES") != "enrich-follows-before" {
		t.Skip("records replay testdata; set RECORD_HISTORIES=enrich-follows-before (on the workflow code before this step only)")
	}
	f := newFollowStack(t)
	f.erp.SetOutage(true) // get_credit_status retries for its 2 s budget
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
	f.setCustomer(id, "cust-other")
	eventually(t, 20*time.Second, "get_credit_status gives up", func() bool {
		return len(byHook(t, id, ticketCreditHook)) == 1
	})
	f.waitDelivered(id)
	f.waitCompleted(id)
	saveHistory(t, id, enrichFollowsBeforeHistory)
}

// TestRecordHistory_EnrichFollows records enrichFollowsHistory. It runs
// only with RECORD_HISTORIES=enrich-follows, on this step's workflow code.
func TestRecordHistory_EnrichFollows(t *testing.T) {
	if os.Getenv("RECORD_HISTORIES") != "enrich-follows" {
		t.Skip("records replay testdata; set RECORD_HISTORIES=enrich-follows (on this step's workflow code)")
	}
	f := newFollowStack(t)
	id := f.newTriageTicket()
	f.settled(id)
	f.setCustomer(id, f.customer)
	eventually(t, 20*time.Second, "f_plan enterprise", func() bool {
		return f.fields(f.ana, id)["f_plan"] == "enterprise"
	})
	f.waitDelivered(id)
	f.waitCompleted(id)
	saveHistory(t, id, enrichFollowsHistory) // the run the update started, the latest
}
