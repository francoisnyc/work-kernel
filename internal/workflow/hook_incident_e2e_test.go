// End-to-end tests for incidents (docs/design.md, "Next step: incidents"),
// on ticket v4's create_invoice with the real kernel, relay, workflow and
// stub ERP. The ERP is down for the hook's whole budget: hook_failed, and
// an incident on the ticket. Then:
//
//   - the ERP is back and someone retries: the relay starts a run (the one
//     that gave up has completed), which loads the retry (PendingRetries)
//     and runs the hook under the entry's key; one invoice, the incident
//     resolved by the write-back;
//   - the ERP is still down: the retry gives up too, under its own key, and
//     the incident is open again; a second retry once it is back makes the
//     one invoice;
//   - ops skips: nothing is sent, ever;
//   - a run still alive (the ticket reopened into a state with a timer)
//     hears the retry live, through the "incident-retry" GetVersion branch.
//
// And at the activities: LoadItem reports the retry; HookFailed keys a
// retry's record by the retry; RunAction confirms a retry before sending.
// And replays: a history recorded on main before this step, of an action
// that gave up, and the histories of this step's two paths.
package workflow_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"

	"github.com/francoisnyc/work-kernel/internal/hooks"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

// The recorded histories. incidentBeforeHistory was recorded on main's
// workflow code (before this step); the other two on this step's.
const (
	incidentBeforeHistory    = "ticket_v4_action_gave_up_before_incidents.json"
	incidentRetryHistory     = "ticket_v4_incident_retry.json"
	incidentRetryLiveHistory = "ticket_v4_incident_retry_live_run.json"
)

// opsUser is a person holding ops.
func opsUser(t *testing.T) item.Principal {
	t.Helper()
	p := item.Principal{Actor: "user:olga-" + uuid.NewString()[:8]}
	if _, err := pool.Exec(serverCtx(t),
		`insert into principal_roles (namespace_id, principal, role) values ('default', $1, 'ops')`, p.Actor); err != nil {
		t.Fatalf("grant ops: %v", err)
	}
	return p
}

// gaveUp approves a ticket by hand with the ERP down and waits for
// create_invoice to give up and its incident to open. It returns the
// ticket, its customer, the approval's item_seq and the incident.
func (s *invoiceStack) gaveUp(ana item.Principal) (uuid.UUID, string, int64, item.Incident) {
	s.t.Helper()
	s.stopWorker()
	id, customer := s.ticket(ana)
	approval := s.approveByHand(ana, id)
	s.erp.SetOutage(true)
	s.startInvoiceWorker()
	eventually(s.t, 30*time.Second, "hook_failed recorded", func() bool { return len(hookFailedEvents(s.t, id)) == 1 })
	incs := s.incidents(ana, id)
	if len(incs) != 1 || incs[0].Hook != "create_invoice" || incs[0].CauseSeq != approval || incs[0].Status != item.IncidentOpen {
		s.t.Fatalf("incidents = %+v, want create_invoice open for the approval (event %d)", incs, approval)
	}
	return id, customer, approval, incs[0]
}

func (s *invoiceStack) incidents(p item.Principal, id uuid.UUID) []item.Incident {
	s.t.Helper()
	it, err := s.k.Get(serverCtx(s.t), p, id)
	if err != nil {
		s.t.Fatalf("Get: %v", err)
	}
	return it.Incidents
}

func (s *invoiceStack) retry(p item.Principal, id uuid.UUID, inc uuid.UUID) itemservice.WriteResult {
	s.t.Helper()
	res, err := s.k.RetryIncident(serverCtx(s.t), itemservice.RetryIncidentRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: p, ItemID: id, IncidentID: inc,
	})
	if err != nil {
		s.t.Fatalf("RetryIncident: %v", err)
	}
	return res
}

// The fix-the-connector case: the ERP is back, the approver retries, and
// the ticket gets its one invoice, written back by the hook under the
// entry's key and caused by the approval; the incident is resolved.
func TestE2E_Incident_ERPDownThenUp_ARetryMakesOneInvoice(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, customer, approval, inc := s.gaveUp(ana)
	if s.erp.InvoiceCount() != 0 {
		t.Fatalf("ERP invoices %d before the retry, want none", s.erp.InvoiceCount())
	}
	s.erp.SetOutage(false)
	s.retry(ana, id, inc.ID)

	eventually(t, 30*time.Second, "the invoice written back", func() bool { return s.invoiced(ana, id) })
	s.assertInvoicedOnce(ana, id, customer)
	if incs := s.incidents(ana, id); len(incs) != 0 {
		t.Errorf("incidents = %+v, want none: resolved", incs)
	}
	var wrote bool
	for _, e := range events(t, id) {
		if e.Op == "update" && e.OriginatingHook == "hook:ticket@v4:create_invoice" {
			wrote = e.CausationID == fmt.Sprintf("%s:%d", id, approval)
		}
	}
	if !wrote {
		t.Errorf("no write-back by create_invoice caused by the approval (event %d)", approval)
	}
	s.waitDelivered(id)
	s.waitCompleted(id)
}

// The connector is still down: the retry gives up too, recorded under its
// own key, and the incident is open again. A second retry, once the ERP is
// back, makes the one invoice.
func TestE2E_Incident_ARetryThatGivesUp_OpensItAgain(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, customer, _, inc := s.gaveUp(ana)
	first := s.retry(ana, id, inc.ID)

	eventually(t, 30*time.Second, "the retry's hook_failed", func() bool { return len(hookFailedEvents(t, id)) == 2 })
	incs := s.incidents(ana, id)
	if len(incs) != 1 || incs[0].ID != inc.ID || incs[0].Status != item.IncidentOpen {
		t.Fatalf("incidents = %+v, want the same one, open again", incs)
	}
	var keyed bool
	if err := pool.QueryRow(serverCtx(t), `select exists(select 1 from idempotency where key = $1)`,
		lifecycle.RetryFailedKey(id.String(), inc.CauseSeq, "create_invoice", first.ItemSeq)).Scan(&keyed); err != nil {
		t.Fatalf("read the keys: %v", err)
	}
	if !keyed {
		t.Errorf("no write under the retry's own key %s", lifecycle.RetryFailedKey(id.String(), inc.CauseSeq, "create_invoice", first.ItemSeq))
	}

	s.erp.SetOutage(false)
	s.retry(ana, id, inc.ID)
	eventually(t, 30*time.Second, "the invoice written back", func() bool { return s.invoiced(ana, id) })
	s.assertInvoicedOnce(ana, id, customer)
	if incs := s.incidents(ana, id); len(incs) != 0 {
		t.Errorf("incidents = %+v, want none", incs)
	}
}

// Ops skips: the incident closes, and nothing is ever sent for it.
func TestE2E_Incident_Skip_SendsNothing(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	olga := opsUser(t)
	id, _, _, inc := s.gaveUp(ana)
	s.erp.SetOutage(false)
	calls := s.erp.Calls()
	if _, err := s.k.SkipIncident(serverCtx(t), itemservice.SkipIncidentRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: olga, ItemID: id, IncidentID: inc.ID,
		Reason: lifecycle.SkipDoneByHand,
	}); err != nil {
		t.Fatalf("SkipIncident: %v", err)
	}
	s.waitDelivered(id)
	staysFor(t, 3*time.Second, "nothing is sent after the skip", func() bool {
		return s.erp.Calls() == calls && !s.invoiced(ana, id)
	})
	if incs := s.incidents(ana, id); len(incs) != 0 {
		t.Errorf("incidents = %+v, want none", incs)
	}
}

// The ticket moved on into a state with a timer (resolved, reopened, in
// progress): its run is alive when the retry is delivered, and runs the
// hook through the live branch.
func TestE2E_Incident_ARetryReachesALiveRun(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, customer := s.aliveAfterGivingUp(ana)
	inc := s.incidents(ana, id)[0]
	s.erp.SetOutage(false)
	s.retry(ana, id, inc.ID)
	eventually(t, 30*time.Second, "the invoice written back", func() bool { return s.invoiced(ana, id) })
	s.assertInvoicedOnce(ana, id, customer)
}

// aliveAfterGivingUp lets create_invoice give up, then resolves, reopens
// and starts the ticket again, so its run is alive on in_progress's timer.
func (s *invoiceStack) aliveAfterGivingUp(ana item.Principal) (uuid.UUID, string) {
	s.t.Helper()
	id, customer, _, _ := s.gaveUp(ana)
	for _, m := range []struct {
		to     string
		fields map[string]any
	}{{"resolved", map[string]any{"f_resolution": "fixed"}}, {"open", nil}, {"in_progress", nil}} {
		if _, err := s.k.Transition(serverCtx(s.t), itemservice.TransitionRequest{
			IdempotencyKey: "key-" + uuid.NewString(), Principal: ana, ItemID: id, ToState: m.to, Fields: m.fields,
		}); err != nil {
			s.t.Fatalf("to %s: %v", m.to, err)
		}
	}
	s.waitDelivered(id)
	eventually(s.t, 10*time.Second, "the run is alive", func() bool {
		status, _, _, found := runStatus(s.t, id)
		return found && status == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING
	})
	return id, customer
}

func (s *invoiceStack) assertInvoicedOnce(p item.Principal, id uuid.UUID, customer string) {
	s.t.Helper()
	got := s.erp.Invoices(customer)
	if len(got) != 1 {
		s.t.Fatalf("ERP invoices %v, want exactly one", got)
	}
	if f := s.fieldsOf(p, id)["f_invoice_id"]; f != got[0] {
		s.t.Errorf("f_invoice_id %v, want the ERP's %s", f, got[0])
	}
}

// --- at the activities ---

// LoadItem reports a retry asked for and not yet ended, for the workflow
// to run: the hook, its cause and the retry.
func TestActivities_LoadItem_ReportsPendingRetries(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, _, approval, inc := s.gaveUp(ana)
	s.stopWorker()
	retry := s.retry(ana, id, inc.ID)

	a := &wf.Activities{Items: s.k}
	snap, err := a.LoadItem(serverCtx(t), id.String())
	if err != nil {
		t.Fatalf("LoadItem: %v", err)
	}
	if len(snap.PendingRetries) != 1 || snap.PendingRetries[0].HookID != "create_invoice" ||
		snap.PendingRetries[0].CauseSeq != approval || snap.PendingRetries[0].RetrySeq != retry.ItemSeq {
		t.Errorf("PendingRetries = %+v, want create_invoice for the approval (%d), retry %d",
			snap.PendingRetries, approval, retry.ItemSeq)
	}
	if len(snap.PendingActions) != 0 {
		t.Errorf("PendingActions = %+v, want none", snap.PendingActions)
	}
}

// The HookFailed activity records a retry's failure under the retry's own
// key, once, and the incident opens again.
func TestActivities_HookFailed_ARetryHasItsOwnKey(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, _, approval, inc := s.gaveUp(ana)
	s.stopWorker()
	retry := s.retry(ana, id, inc.ID)

	a := &wf.Activities{Items: s.k}
	in := wf.HookFailedInput{Hook: actionInputFor(id, approval), Reason: "budget_exhausted"}
	in.Hook.RetrySeq = retry.ItemSeq
	for i := range 2 {
		if err := a.HookFailed(serverCtx(t), in); err != nil {
			t.Fatalf("HookFailed (%d): %v", i+1, err)
		}
	}
	if n := len(hookFailedEvents(t, id)); n != 2 {
		t.Errorf("hook_failed events = %d, want 2: the first run's and the retry's, once", n)
	}
	if incs := s.incidents(ana, id); len(incs) != 1 || incs[0].Status != item.IncidentOpen {
		t.Errorf("incidents = %+v, want it open again", incs)
	}
}

// RunAction for a retry that is not one (a forged RetrySeq) is refused
// before anything is sent.
func TestActivities_RunAction_AForgedRetryIsNotSent(t *testing.T) {
	s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
	ana := approver(t)
	id, _, approval, _ := s.gaveUp(ana)
	s.stopWorker()
	s.erp.SetOutage(false)
	calls := s.erp.Calls()

	a := &wf.Activities{Items: s.k, Connectors: hooks.NewConnectors(s.crm.URL, s.erp.URL)}
	in := actionInputFor(id, approval)
	in.RetrySeq = approval + 1 // the hook_failed, not a retry
	err := a.RunAction(serverCtx(t), in)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != wf.ErrTypeCauseNotConfirmed {
		t.Errorf("RunAction = %v, want %s", err, wf.ErrTypeCauseNotConfirmed)
	}
	if s.erp.Calls() != calls || s.invoiced(ana, id) {
		t.Errorf("ERP calls %d -> %d, invoiced %v; want nothing sent", calls, s.erp.Calls(), s.invoiced(ana, id))
	}
}

// --- replays ---

// An action that gave up, recorded on main before this step, replays on
// today's workflow code.
func TestReplay_ActionGaveUpBeforeIncidents(t *testing.T) {
	h := openHistory(t, incidentBeforeHistory)
	if h.updates < 2 {
		t.Fatalf("the history has %d accepted updates; want the approval and the hook_failed", h.updates)
	}
	h.replay(t)
}

// A retry that started a run of its own (the loader's path) replays.
func TestReplay_IncidentRetry(t *testing.T) {
	h := openHistory(t, incidentRetryHistory)
	if n := countActivities(h, wf.ActivityRunAction); n < 1 {
		t.Fatalf("the history has %d RunAction, want the retry's", n)
	}
	h.replay(t)
}

// A retry heard by a live run replays, and took the branch.
func TestReplay_IncidentRetryInALiveRun(t *testing.T) {
	h := openHistory(t, incidentRetryLiveHistory)
	if !hasVersionMarker(h, "incident-retry") {
		t.Fatalf("%s has no incident-retry version marker: it did not take the live branch", incidentRetryLiveHistory)
	}
	if n := countActivities(h, wf.ActivityRunAction); n < 1 {
		t.Fatalf("the history has %d RunAction, want the retry's", n)
	}
	h.replay(t)
}

func countActivities(h *historyFile, name string) int {
	n := 0
	for _, e := range h.history.Events {
		if a := e.GetActivityTaskScheduledEventAttributes(); a != nil && a.ActivityType.Name == name {
			n++
		}
	}
	return n
}

func hasVersionMarker(h *historyFile, changeID string) bool {
	for _, e := range h.history.Events {
		m := e.GetMarkerRecordedEventAttributes()
		if m == nil || m.MarkerName != "Version" {
			continue
		}
		for _, p := range m.Details {
			for _, d := range p.Payloads {
				if strings.Contains(string(d.Data), changeID) {
					return true
				}
			}
		}
	}
	return false
}

// TestRecordHistory_Incidents records the three histories. It runs only
// with RECORD_HISTORIES=incidents-before (on main's workflow code) or
// RECORD_HISTORIES=incidents (on this step's).
func TestRecordHistory_Incidents(t *testing.T) {
	switch os.Getenv("RECORD_HISTORIES") {
	case "incidents-before":
		s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
		ana := approver(t)
		s.stopWorker()
		id, _ := s.ticket(ana)
		s.approveByHand(ana, id)
		s.erp.SetOutage(true)
		s.startInvoiceWorker()
		eventually(t, 30*time.Second, "hook_failed recorded", func() bool { return len(hookFailedEvents(t, id)) == 1 })
		s.waitDelivered(id)
		s.waitCompleted(id)
		saveHistory(t, id, incidentBeforeHistory)
	case "incidents":
		s := newInvoiceStack(t, invoiceOpts{budget: 3 * time.Second})
		ana := approver(t)
		id, _, _, inc := s.gaveUp(ana)
		s.waitDelivered(id)
		s.waitCompleted(id)
		s.erp.SetOutage(false)
		s.retry(ana, id, inc.ID)
		eventually(t, 30*time.Second, "the invoice written back", func() bool { return s.invoiced(ana, id) })
		s.waitDelivered(id)
		s.waitCompleted(id)
		saveHistory(t, id, incidentRetryHistory)

		live, _ := s.aliveAfterGivingUp(ana)
		s.erp.SetOutage(false)
		s.retry(ana, live, s.incidents(ana, live)[0].ID)
		eventually(t, 30*time.Second, "the live run's invoice", func() bool { return s.invoiced(ana, live) })
		s.waitDelivered(live)
		saveHistory(t, live, incidentRetryLiveHistory)
	default:
		t.Skip("records replay testdata; set RECORD_HISTORIES=incidents-before (main's workflow code) or incidents (this step's)")
	}
}
