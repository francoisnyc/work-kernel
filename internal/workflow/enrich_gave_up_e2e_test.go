// End-to-end tests for the ticket triage step, with the real item service
// on Postgres, the real relay, the workflow on a Temporal dev server, a
// worker in this process and stub CRM and ERP servers.
//
// What was seen (item 6, step 4): a ticket created with no customer ID runs
// get_credit_status, an enrich hook with no fallback, which fails for good
// and records nothing; the hook then stays owed for as long as the ticket
// is in triage, and every migrate is refused with ACTION_UNFINISHED. The
// same happens with a customer ID when the ERP is down for the hook's whole
// budget. Now the hook's giving up is recorded (hook_failed, by the hook,
// under its own key), which settles it.
//
// The Type is credit_case, this file's own, with ticket's two enrich hooks
// on triage. Version 2 adds a migrate block and nothing else.
package workflow_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/typedef"
	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

func creditCaseSrc(version int, rest string) string {
	return fmt.Sprintf(`
id: credit_case
version: %d
initial_state: triage
fields:
  - {id: f_title, type: string}
  - {id: f_customer_id, type: string}
  - {id: f_plan, type: enum, options: [free, pro, enterprise, unknown]}
  - {id: f_on_hold, type: bool}
states:
  - {id: triage, category: triage}
  - {id: open, category: todo}
  - {id: canceled, category: canceled}
transitions:
  - {from: triage, to: open}
  - {from: triage, to: canceled}
hooks:
  - id: get_plan
    on: enter
    state: triage
    kind: enrich
    action: crm.get_plan
    reads: [f_customer_id]
    writes: [f_plan]
    fallback:
      f_plan: unknown
  - id: get_credit_status
    on: enter
    state: triage
    kind: enrich
    action: erp.get_credit_status
    reads: [f_customer_id]
    writes: [f_on_hold]
`, version) + rest
}

const creditStatusHook = "hook:credit_case:get_credit_status"

// creditStack is a hookStack with credit_case registered, and sam, who may
// migrate a credit_case to version 2.
type creditStack struct {
	*hookStack
	sam item.Principal
}

func newCreditStack(t *testing.T) *creditStack {
	t.Helper()
	c := &creditStack{hookStack: newHookStack(t), sam: item.Principal{Actor: "user:sam-" + uuid.NewString()[:8]}}
	for _, src := range []string{
		creditCaseSrc(1, ""),
		creditCaseSrc(2, "start:\n  older_versions: all\nmigrate:\n  allowed: ['role:credit_admin']\n"),
	} {
		ty, err := typedef.Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse credit_case: %v", err)
		}
		if err := c.k.RegisterType(serverCtx(t), ty); err != nil {
			t.Fatalf("register credit_case v%d: %v", ty.Version, err)
		}
	}
	if _, err := pool.Exec(serverCtx(t),
		`insert into principal_roles (namespace_id, principal, role) values ('default', $1, 'credit_admin')`,
		c.sam.Actor); err != nil {
		t.Fatalf("grant credit_admin: %v", err)
	}
	return c
}

// newCase creates a credit_case@1 as sam, in triage.
func (c *creditStack) newCase(fields map[string]any) uuid.UUID {
	c.t.Helper()
	res, err := c.k.Create(serverCtx(c.t), itemservice.CreateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: c.sam, TypeID: "credit_case", TypeVersion: 1,
		Fields:      fields,
		Attribution: item.Attribution{CorrelationID: "corr-" + uuid.NewString()[:8]},
	})
	if err != nil {
		c.t.Fatalf("create credit_case: %v", err)
	}
	return res.ItemID
}

// byHook returns the Item's events written by actor, in no order.
func byHook(t *testing.T, id uuid.UUID, actor string) []eventRow {
	t.Helper()
	var found []eventRow
	for _, e := range events(t, id) {
		if e.Actor == actor {
			found = append(found, e)
		}
	}
	return found
}

// gaveUpRecorded waits for get_credit_status's hook_failed and returns it.
func (c *creditStack) gaveUpRecorded(id uuid.UUID) eventRow {
	c.t.Helper()
	eventually(c.t, 20*time.Second, "get_credit_status's giving up is recorded (a hook_failed event by the hook)", func() bool {
		return len(byHook(c.t, id, creditStatusHook)) > 0
	})
	return hookEvent(c.t, id, creditStatusHook)
}

// assertSettledAndMigrates checks the rest of the story, the same for both
// reasons: the record's shape, nothing owed, and a migrate in triage.
func (c *creditStack) assertSettledAndMigrates(id uuid.UUID, ev eventRow, reason string) {
	c.t.Helper()
	t := c.t
	if ev.Op != "hook_failed" || ev.OnBehalfOf != c.sam.Actor || ev.OriginatingHook != "hook:credit_case@v1:get_credit_status" ||
		ev.CausationID != id.String()+":1" || ev.Hop != 1 {
		t.Errorf("the record = %+v; want hook_failed on behalf of %s, caused by %s:1, hop 1", ev, c.sam.Actor, id)
	}
	if want := map[string]any{"hook": "get_credit_status", "reason": reason}; !reflect.DeepEqual(ev.Payload, want) {
		t.Errorf("payload = %v, want exactly %v", ev.Payload, want)
	}
	if f := c.fields(c.sam, id); f["f_on_hold"] != nil {
		t.Errorf("f_on_hold = %v, want unset: giving up writes no field", f["f_on_hold"])
	}

	c.waitDelivered(id)
	c.waitCompleted(id)
	se, err := c.k.StateEntry(serverCtx(t), id)
	if err != nil {
		t.Fatalf("StateEntry: %v", err)
	}
	if len(se.PendingEnrich) != 0 {
		t.Errorf("PendingEnrich = %v, want none", se.PendingEnrich)
	}
	dry, err := c.k.Migrate(serverCtx(t), itemservice.MigrateRequest{
		Principal: c.sam, ItemID: id, TypeID: "credit_case", TypeVersion: 2, ValidateOnly: true,
	})
	if err != nil || len(dry.Problems) != 0 {
		t.Errorf("the dry run in triage: problems %+v, error %v; want none", dry.Problems, err)
	}
	if _, err := c.k.Migrate(serverCtx(t), itemservice.MigrateRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: c.sam, ItemID: id, TypeID: "credit_case", TypeVersion: 2,
	}); err != nil {
		t.Fatalf("migrate in triage: %v", err)
	}
	// Nothing runs for the entry already made: still one record, and no
	// second one after the migrate is delivered.
	c.waitDelivered(id)
	staysFor(t, 2*time.Second, "one record by get_credit_status", func() bool {
		return len(byHook(t, id, creditStatusHook)) == 1
	})
	// A person still accepts it out of triage.
	if _, err := c.k.Transition(serverCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: "key-" + uuid.NewString(), Principal: c.sam, ItemID: id, ToState: "open",
	}); err != nil {
		t.Errorf("accept out of triage: %v", err)
	}
}

// No customer ID: both hooks fail for good at once. get_plan writes its
// fallback and records nothing else; get_credit_status records that it
// gave up (action_failed). The case then migrates where it stands.
func TestE2E_EnrichGaveUp_NoCustomerID_IsRecordedAndTheCaseMigrates(t *testing.T) {
	c := newCreditStack(t)
	id := c.newCase(map[string]any{"f_title": "No customer"})

	ev := c.gaveUpRecorded(id)
	eventually(t, 15*time.Second, "f_plan falls back to unknown", func() bool {
		return c.fields(c.sam, id)["f_plan"] == "unknown"
	})
	if plan := hookEvent(t, id, "hook:credit_case:get_plan"); plan.Op != "update" {
		t.Errorf("get_plan's one event = %+v, want its fallback's update: a hook with a fallback records no hook_failed", plan)
	}
	c.assertSettledAndMigrates(id, ev, "action_failed")
}

// A customer ID, and the ERP down for the hook's whole budget:
// get_credit_status records budget_exhausted. The CRM answers, so get_plan
// writes the plan.
func TestE2E_EnrichGaveUp_ERPDownForTheBudget_IsRecordedAndTheCaseMigrates(t *testing.T) {
	c := newCreditStack(t)
	c.erp.SetOutage(true)
	id := c.newCase(map[string]any{"f_title": "ERP down", "f_customer_id": c.customer})

	ev := c.gaveUpRecorded(id)
	if plan := c.fields(c.sam, id)["f_plan"]; plan != "enterprise" {
		t.Errorf("f_plan = %v, want enterprise: the CRM answered", plan)
	}
	c.assertSettledAndMigrates(id, ev, "budget_exhausted")
}

// --- replay ---

// enrichGaveUpHistory was recorded by TestRecordHistory_EnrichGaveUp on the
// workflow code as it was before this step (main at 0458fa1): a credit_case
// with no customer ID, whose get_credit_status failed for good and whose
// run then completed, having called nothing for it. Do not re-record it
// after changing the workflow: then it would prove nothing.
const enrichGaveUpHistory = "credit_case_enrich_gave_up_before_the_record.json"

// A run recorded before the change replays on today's workflow code: the
// new call is behind workflow.GetVersion, so the old history, which has no
// EnrichGaveUp activity, is not a non-determinism error.
func TestReplay_EnrichGaveUpBeforeTheChange(t *testing.T) {
	f, err := os.Open(filepath.Join(historiesDir, enrichGaveUpHistory))
	if err != nil {
		t.Fatalf("open recorded history: %v", err)
	}
	defer f.Close()
	history, err := client.HistoryFromJSON(f, client.HistoryJSONOptions{})
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	// The history must be what its name says, or the replay proves nothing.
	var enrich, gaveUp, failed int
	for _, e := range history.Events {
		if a := e.GetActivityTaskScheduledEventAttributes(); a != nil {
			switch a.ActivityType.Name {
			case wf.ActivityRunEnrich:
				enrich++
			case wf.ActivityEnrichGaveUp:
				gaveUp++
			}
		}
		if e.GetActivityTaskFailedEventAttributes() != nil {
			failed++
		}
	}
	if enrich != 2 || failed != 2 || gaveUp != 0 {
		t.Fatalf("the history has %d RunEnrich, %d failed activities and %d EnrichGaveUp; want 2, 2 and 0 (recorded before the change)",
			enrich, failed, gaveUp)
	}
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(wf.ItemWorkflow, workflow.RegisterOptions{Name: wf.Name})
	if err := replayer.ReplayWorkflowHistory(nil, history); err != nil {
		t.Fatalf("replay %s: %v", enrichGaveUpHistory, err)
	}
}

// TestRecordHistory_EnrichGaveUp records the history above. It runs only
// with RECORD_HISTORIES=1, and only on the workflow code from before this
// step.
func TestRecordHistory_EnrichGaveUp(t *testing.T) {
	if os.Getenv("RECORD_HISTORIES") != "1" {
		t.Skip("records replay testdata; set RECORD_HISTORIES=1 (on the workflow code before this step only)")
	}
	c := newCreditStack(t)
	id := c.newCase(map[string]any{"f_title": "No customer"})
	eventually(t, 15*time.Second, "f_plan falls back to unknown", func() bool {
		return c.fields(c.sam, id)["f_plan"] == "unknown"
	})
	c.waitDelivered(id)
	c.waitCompleted(id)
	saveHistory(t, id, enrichGaveUpHistory)
}
