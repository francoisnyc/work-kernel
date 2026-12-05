// Tests for incidents (docs/design.md, "Next step: incidents"): an action
// hook that gave up opens an incident on its Item, and someone acts on it.
//
//   - hook_failed with budget_exhausted or action_failed opens one, in the
//     same write; key_conflict and no_recipient do not, nor an enrich hook
//     that gave up. hook_failed still settles the run (PendingActions as
//     before), so no run retries it by itself.
//   - Get shows the Item's incidents not yet closed; a customer is never
//     shown one (policy.Project). While one is not closed, a migrate is
//     refused (action_unfinished).
//   - RetryIncident: anyone who may move the Item out of its state, or ops.
//     One write (incident_retried {hook, incident, cause_seq}, by the
//     person), with the caller's key and the if-matches; the incident is
//     then retrying, and StateEntry reports the retry for the workflow's
//     loader. The hook's write-back under its own key resolves it; a retry
//     that gives up records hook_failed under a key of its own and opens it
//     again. A retry of an incident that is not open is REJECTED
//     (incident_not_open).
//   - SkipIncident: ops only, with a reason code. One write (hook_skipped
//     {hook, incident, reason}); the incident is closed and the action
//     counts as complete for its entry.
//   - Agents, services and customers do neither.
//   - ConfirmCause confirms a retry's run only for a retry that is running.
package itemservice_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
)

// incOrderSrc is an order placed by its action hook. new -> placed is
// anyone's; placed -> closed is for clerks only, so a person without the
// role may not move a placed order; closed has no move out. intake, a
// service, may create orders.
func incOrderSrc(version int, rest string) string {
	return fmt.Sprintf(`
id: hook_incident_order
version: %d
initial_state: new
fields:
  - {id: f_customer, type: string, writable_by: [people, 'service:incident-intake']}
  - {id: f_amount,   type: int,    writable_by: [people, 'service:incident-intake']}
  - {id: f_order,    type: string}
states:
  - {id: new,    category: todo}
  - {id: placed, category: active}
  - {id: closed, category: done}
transitions:
  - {from: new, to: placed}
  - {from: placed, to: closed, allowed: ['role:clerk']}
hooks:
  - {id: place, on: enter, state: placed, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_order]}
services: ['service:incident-intake']
`, version) + rest
}

const incCorr = "corr-inc"

// incWorld is one order, placed at event 2 by ana, whose action is owed for
// that entry. ana is staff with no role; cleo is a clerk; olga holds ops;
// sam may migrate orders to version 2.
type incWorld struct {
	k                    *itemservice.Service
	ana, cleo, olga, sam item.Principal
	id                   uuid.UUID
	entry                int64
	placeHook            item.Principal
}

func newIncWorld(t *testing.T) incWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerInline(t, k, incOrderSrc(1, ""))
	registerInline(t, k, incOrderSrc(2, "start:\n  older_versions: all\nmigrate:\n  allowed: ['role:order_admin']\n"))
	w := incWorld{k: k, ana: person("ana"), cleo: person("cleo"), olga: person("olga"), sam: person("sam"),
		placeHook: item.Principal{Actor: "hook:hook_incident_order:place"}}
	grantRole(t, w.cleo, "clerk")
	grantRole(t, w.olga, "ops")
	grantRole(t, w.sam, "order_admin")
	res, err := k.Create(testCtx(t), itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: w.ana, TypeID: "hook_incident_order", TypeVersion: 1,
		Fields: map[string]any{"f_customer": "c-1", "f_amount": 100},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	w.id = res.ItemID
	moveAs(t, k, w.ana, w.id, "placed", nil)
	w.entry = 2
	return w
}

// cause is the attribution of the hook's writes for the entry.
func (w incWorld) cause() item.Attribution {
	return item.Attribution{
		OriginatingHook: "hook:hook_incident_order@v1:place",
		CausationID:     fmt.Sprintf("%s:%d", w.id, w.entry),
		CorrelationID:   incCorr,
		Hop:             1,
	}
}

// gaveUp records that the first run gave up, as the workflow's activity does.
func (w incWorld) gaveUp(t *testing.T, reason string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:%d:place", w.id, w.entry), Principal: w.placeHook,
		ItemID: w.id, Reason: reason, Attribution: w.cause(),
	})
}

// retryGaveUp records that the retry at retrySeq gave up, under its own key.
func (w incWorld) retryGaveUp(t *testing.T, retrySeq int64, reason string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: lifecycle.RetryFailedKey(w.id.String(), w.entry, "place", retrySeq),
		Principal:      w.placeHook, ItemID: w.id, Reason: reason, Attribution: w.cause(), RetrySeq: retrySeq,
	})
}

// writeBack writes the order ID as the hook, under its own key.
func (w incWorld) writeBack(t *testing.T, order string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().Update(testCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: lifecycle.HookKey(w.id.String(), w.entry, "place"), Principal: w.placeHook,
		ItemID: w.id, Fields: map[string]any{"f_order": order}, Attribution: w.cause(),
	})
}

func (w incWorld) incidents(t *testing.T, p item.Principal) []item.Incident {
	t.Helper()
	it, err := w.k.Get(testCtx(t), p, w.id)
	if err != nil {
		t.Fatalf("Get as %s: %v", p.Actor, err)
	}
	return it.Incidents
}

// opened gives up and returns the one incident it opened.
func (w incWorld) opened(t *testing.T) item.Incident {
	t.Helper()
	if _, err := w.gaveUp(t, "budget_exhausted"); err != nil {
		t.Fatalf("HookFailed: %v", err)
	}
	got := w.incidents(t, w.cleo)
	if len(got) != 1 {
		t.Fatalf("incidents = %+v, want one", got)
	}
	return got[0]
}

func (w incWorld) retry(t *testing.T, p item.Principal, inc uuid.UUID, key string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.RetryIncident(testCtx(t), itemservice.RetryIncidentRequest{
		IdempotencyKey: key, Principal: p, ItemID: w.id, IncidentID: inc,
	})
}

func (w incWorld) skip(t *testing.T, p item.Principal, inc uuid.UUID, reason, key string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.SkipIncident(testCtx(t), itemservice.SkipIncidentRequest{
		IdempotencyKey: key, Principal: p, ItemID: w.id, IncidentID: inc, Reason: reason,
	})
}

func (w incWorld) dryRun(t *testing.T) []lifecycle.MigrationCheck {
	t.Helper()
	deliverAll(t, w.id)
	res, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
		Principal: w.sam, ItemID: w.id, TypeID: "hook_incident_order", TypeVersion: 2, ValidateOnly: true,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	return checks(res.Problems)
}

func contentSeq(t *testing.T, k *itemservice.Service, p item.Principal, id uuid.UUID) int64 {
	t.Helper()
	it, err := k.Get(testCtx(t), p, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return it.ContentSeq
}

func assertIncidentNotOpen(t *testing.T, what string, err error) {
	t.Helper()
	var rej *itemservice.RejectedError
	if !errors.Is(err, itemservice.ErrRejected) || !errors.As(err, &rej) || rej.Code != string(lifecycle.IncidentNotOpen) {
		t.Errorf("%s: %v, want ErrRejected with code %s", what, err, lifecycle.IncidentNotOpen)
	}
}

// --- an incident opens ---

// The ERP was down for the hook's whole budget: hook_failed is recorded as
// before (its payload, its attribution, PendingActions settled), and the
// same write opens an incident: the hook, its cause, why, and the record
// that opened it. The etag stays; the same record again opens no second.
func TestIncident_OpensWithHookFailed(t *testing.T) {
	w := newIncWorld(t)
	before := contentSeq(t, w.k, w.cleo, w.id)
	res, err := w.gaveUp(t, "budget_exhausted")
	if err != nil || res.ItemSeq != 3 {
		t.Fatalf("HookFailed = %+v, %v; want item_seq 3", res, err)
	}
	op, payload := event(t, w.id, 3)
	if op != "hook_failed" || len(payload) != 2 || payload["hook"] != "place" || payload["reason"] != "budget_exhausted" {
		t.Errorf("event 3 = %s %v, want hook_failed {hook, reason} as before", op, payload)
	}
	got := w.incidents(t, w.cleo)
	if len(got) != 1 {
		t.Fatalf("incidents = %+v, want one", got)
	}
	inc := got[0]
	if inc.ID == uuid.Nil || inc.Hook != "place" || inc.CauseSeq != 2 || inc.Status != item.IncidentOpen ||
		inc.Reason != "budget_exhausted" || inc.OpenedSeq != 3 || inc.OpenedAt.IsZero() {
		t.Errorf("incident = %+v; want place, caused by 2, open, budget_exhausted, opened by event 3", inc)
	}
	if se := stateEntry(t, w.k, w.id); len(se.PendingActions) != 0 || len(se.PendingRetries) != 0 {
		t.Errorf("pending actions %+v, retries %+v; want none: hook_failed settles the run, nothing retries by itself",
			se.PendingActions, se.PendingRetries)
	}
	if after := contentSeq(t, w.k, w.cleo, w.id); after != before {
		t.Errorf("content_seq %d -> %d, want unchanged: an incident is no content", before, after)
	}
	if again, err := w.gaveUp(t, "budget_exhausted"); err != nil || again != res {
		t.Errorf("HookFailed again = %+v, %v; want the stored %+v", again, err, res)
	}
	if got := w.incidents(t, w.cleo); len(got) != 1 || got[0].ID != inc.ID {
		t.Errorf("incidents after the replay = %+v, want the same one", got)
	}
}

// action_failed opens one too; key_conflict and no_recipient record
// hook_failed and open none.
func TestIncident_WhichReasonsOpenOne(t *testing.T) {
	for reason, want := range map[string]int{
		"action_failed": 1, "budget_exhausted": 1, "key_conflict": 0, "no_recipient": 0,
	} {
		t.Run(reason, func(t *testing.T) {
			w := newIncWorld(t)
			if _, err := w.gaveUp(t, reason); err != nil {
				t.Fatalf("HookFailed(%s): %v", reason, err)
			}
			if got := w.incidents(t, w.cleo); len(got) != want {
				t.Errorf("incidents = %+v, want %d", got, want)
			}
		})
	}
}

// An enrich hook that gave up records hook_failed, and opens no incident:
// it follows its input.
func TestIncident_AnEnrichHookThatGaveUpOpensNone(t *testing.T) {
	w := newCreditWorld(t)
	if _, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted"); err != nil {
		t.Fatalf("enrich gave up: %v", err)
	}
	it, err := w.k.Get(testCtx(t), w.ana, w.id)
	if err != nil || len(it.Incidents) != 0 {
		t.Errorf("Get = %+v, %v; want no incident", it.Incidents, err)
	}
}

// While the incident is not closed, the Item does not migrate; skipped, it
// does.
func TestIncident_RefusesTheMigrateUntilClosed(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	if got := w.dryRun(t); !slices.Equal(got, []lifecycle.MigrationCheck{lifecycle.ActionUnfinished}) {
		t.Errorf("dry run with the incident open = %v, want [action_unfinished]", got)
	}
	_, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
		IdempotencyKey: newKey(), Principal: w.sam, ItemID: w.id, TypeID: "hook_incident_order", TypeVersion: 2,
	})
	assertNotMigratable(t, "the migrate", err, lifecycle.ActionUnfinished)

	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := w.dryRun(t); !slices.Equal(got, []lifecycle.MigrationCheck{lifecycle.ActionUnfinished}) {
		t.Errorf("dry run with a retry running = %v, want [action_unfinished]", got)
	}
	if _, err := w.retryGaveUp(t, 4, "budget_exhausted"); err != nil {
		t.Fatalf("the retry gave up: %v", err)
	}
	if _, err := w.skip(t, w.olga, inc.ID, lifecycle.SkipNotNeeded, newKey()); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if got := w.dryRun(t); len(got) != 0 {
		t.Errorf("dry run once skipped = %v, want none", got)
	}
}

// --- retry ---

// A clerk retries: one write by the clerk, with the hook, the incident and
// the cause in its payload and nothing else. The incident is retrying, the
// etag stays, and the loader is told to run the hook again for its cause.
func TestRetryIncident_RecordsTheRetry(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	before := contentSeq(t, w.k, w.cleo, w.id)
	res, err := w.retry(t, w.cleo, inc.ID, newKey())
	if err != nil || res.ItemSeq != 4 || res.CommitSeq == 0 || res.ItemID != w.id {
		t.Fatalf("RetryIncident = %+v, %v; want item_seq 4 and a commit_seq", res, err)
	}
	op, payload := event(t, w.id, 4)
	if op != lifecycle.OpIncidentRetried || len(payload) != 3 || payload["hook"] != "place" ||
		payload["incident"] != inc.ID.String() || payload["cause_seq"] != float64(2) {
		t.Errorf("event 4 = %s %v, want incident_retried {hook: place, incident, cause_seq: 2}", op, payload)
	}
	if actor, a := attribution(t, w.id, 4); actor != w.cleo.Actor || a.OriginatingHook != "" || a.Hop != 0 {
		t.Errorf("event 4 by %s, %+v; want the clerk, no hook, hop 0", actor, a)
	}
	got := w.incidents(t, w.cleo)
	if len(got) != 1 || got[0].ID != inc.ID || got[0].Status != item.IncidentRetrying {
		t.Errorf("incidents = %+v, want the one, retrying", got)
	}
	se := stateEntry(t, w.k, w.id)
	if len(se.PendingRetries) != 1 || se.PendingRetries[0].Hook != "place" || se.PendingRetries[0].CauseSeq != 2 ||
		se.PendingRetries[0].RetrySeq != 4 {
		t.Errorf("pending retries = %+v, want place for cause 2, retry 4", se.PendingRetries)
	}
	if len(se.PendingActions) != 0 {
		t.Errorf("pending actions = %+v, want none: a retry is not a first run", se.PendingActions)
	}
	if after := contentSeq(t, w.k, w.cleo, w.id); after != before {
		t.Errorf("content_seq %d -> %d, want unchanged", before, after)
	}
	evs, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: in(w.cleo, "default"), ItemID: w.id})
	if err != nil || len(evs.Events) != 4 {
		t.Fatalf("ListEvents = %d events, %v; want 4", len(evs.Events), err)
	}
	if e := evs.Events[3]; e.Op != lifecycle.OpIncidentRetried || e.Hook != "place" || e.Incident == nil || *e.Incident != inc.ID {
		t.Errorf("history's event 4 = %s, hook %q, incident %v; want incident_retried, place, %s", e.Op, e.Hook, e.Incident, inc.ID)
	}
}

// Who may retry: anyone who may move the Item out of its state, or ops.
// Nobody else; a refusal writes nothing.
func TestRetryIncident_WhoMay(t *testing.T) {
	cases := []struct {
		name string
		who  func(t *testing.T, w incWorld) item.Principal
		want error // nil: allowed
	}{
		{"a clerk, who may close it", func(t *testing.T, w incWorld) item.Principal { return w.cleo }, nil},
		{"ops", func(t *testing.T, w incWorld) item.Principal { return w.olga }, nil},
		{"staff with no move out of placed", func(t *testing.T, w incWorld) item.Principal { return w.ana }, itemservice.ErrForbidden},
		{"an agent for the clerk", func(t *testing.T, w incWorld) item.Principal { return agentFor(t, w.k, w.cleo) }, itemservice.ErrForbidden},
		{"an agent for ops", func(t *testing.T, w incWorld) item.Principal { return agentFor(t, w.k, w.olga) }, itemservice.ErrForbidden},
		{"a customer", func(t *testing.T, w incWorld) item.Principal { return customer("kim", "default") }, itemservice.ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newIncWorld(t)
			inc := w.opened(t)
			_, err := w.retry(t, c.who(t, w), inc.ID, newKey())
			if c.want == nil {
				if err != nil {
					t.Errorf("RetryIncident: %v, want it allowed", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Errorf("RetryIncident: %v, want %v", err, c.want)
			}
			assertEventCount(t, w.id, 3)
			if got := w.incidents(t, w.cleo); len(got) != 1 || got[0].Status != item.IncidentOpen {
				t.Errorf("incidents = %+v, want it still open", got)
			}
		})
	}
}

// The same key and request again returns the stored result and writes
// nothing; the same key with another request is a reuse.
func TestRetryIncident_Idempotent(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	key := newKey()
	first, err := w.retry(t, w.cleo, inc.ID, key)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	again, err := w.retry(t, w.cleo, inc.ID, key)
	if err != nil || again != first {
		t.Errorf("retry again = %+v, %v; want the stored %+v", again, err, first)
	}
	assertEventCount(t, w.id, 4)
	if _, err := w.k.RetryIncident(testCtx(t), itemservice.RetryIncidentRequest{
		IdempotencyKey: key, Principal: w.cleo, ItemID: w.id, IncidentID: inc.ID, ExpectedItemSeq: 3,
	}); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("the key with another request: %v, want ErrIdempotencyKeyReuse", err)
	}
}

// The if-matches: an item_seq or a content_seq the Item has left is STALE,
// and nothing is written; the current ones go through.
func TestRetryIncident_Stale(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	cs := contentSeq(t, w.k, w.cleo, w.id)
	for name, req := range map[string]itemservice.RetryIncidentRequest{
		"item_seq":    {ExpectedItemSeq: 2},
		"content_seq": {ExpectedContentSeq: cs + 7},
	} {
		req.IdempotencyKey, req.Principal, req.ItemID, req.IncidentID = newKey(), w.cleo, w.id, inc.ID
		if _, err := w.k.RetryIncident(testCtx(t), req); !errors.Is(err, itemservice.ErrStale) {
			t.Errorf("an old %s: %v, want ErrStale", name, err)
		}
	}
	assertEventCount(t, w.id, 3)
	if _, err := w.k.RetryIncident(testCtx(t), itemservice.RetryIncidentRequest{
		IdempotencyKey: newKey(), Principal: w.cleo, ItemID: w.id, IncidentID: inc.ID,
		ExpectedItemSeq: 3, ExpectedContentSeq: cs,
	}); err != nil {
		t.Errorf("the current item_seq and content_seq: %v", err)
	}
}

// An incident is retried only while open: not while a retry runs, not once
// resolved, not once skipped.
func TestRetryIncident_NotOpen_IsRejected(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	_, err := w.retry(t, w.olga, inc.ID, newKey())
	assertIncidentNotOpen(t, "a second retry while the first runs", err)
	if _, err := w.writeBack(t, "ord-1"); err != nil {
		t.Fatalf("the write-back: %v", err)
	}
	_, err = w.retry(t, w.cleo, inc.ID, newKey())
	assertIncidentNotOpen(t, "a retry once resolved", err)

	s := newIncWorld(t)
	sinc := s.opened(t)
	if _, err := s.skip(t, s.olga, sinc.ID, lifecycle.SkipDoneByHand, newKey()); err != nil {
		t.Fatalf("skip: %v", err)
	}
	_, err = s.retry(t, s.cleo, sinc.ID, newKey())
	assertIncidentNotOpen(t, "a retry once skipped", err)
}

// An incident the Item does not have is NOT_FOUND, as a hidden Item is:
// an unknown ID, or another Item's incident.
func TestRetryIncident_UnknownIncident_IsNotFound(t *testing.T) {
	w := newIncWorld(t)
	w.opened(t)
	other := newIncWorld(t)
	oinc := other.opened(t)
	for name, id := range map[string]uuid.UUID{"unknown": uuid.New(), "another Item's": oinc.ID} {
		if _, err := w.retry(t, w.olga, id, newKey()); !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("%s incident: %v, want ErrNotFound", name, err)
		}
	}
	assertEventCount(t, w.id, 3)
}

// The retried run writes back under the hook's own key (unused: the first
// run wrote nothing), and that write resolves the incident: none shown,
// nothing pending, the order ID set.
func TestRetryIncident_ResolvedByTheWriteBack(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := w.writeBack(t, "ord-1"); err != nil {
		t.Fatalf("the write-back: %v", err)
	}
	if got := w.incidents(t, w.cleo); len(got) != 0 {
		t.Errorf("incidents = %+v, want none: resolved", got)
	}
	if f := fieldsOf(t, w.k, w.cleo, w.id); f["f_order"] != "ord-1" {
		t.Errorf("f_order = %v, want ord-1", f["f_order"])
	}
	if se := stateEntry(t, w.k, w.id); len(se.PendingRetries) != 0 || len(se.PendingActions) != 0 {
		t.Errorf("pending retries %+v, actions %+v; want none", se.PendingRetries, se.PendingActions)
	}
	if got := w.dryRun(t); len(got) != 0 {
		t.Errorf("dry run = %v, want none", got)
	}
}

// A retry that gives up records hook_failed under its own key and opens
// the incident again, with the new reason; a further retry is then taken.
// The first run's key is refused for a retry's record.
func TestRetryIncident_AFailedRetryOpensItAgain(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:%d:place", w.id, w.entry), Principal: w.placeHook,
		ItemID: w.id, Reason: "action_failed", Attribution: w.cause(), RetrySeq: 4,
	}); !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("a retry's record under the first run's key: %v, want ErrInvalid", err)
	}
	res, err := w.retryGaveUp(t, 4, "action_failed")
	if err != nil || res.ItemSeq != 5 {
		t.Fatalf("the retry gave up = %+v, %v; want item_seq 5", res, err)
	}
	if op, payload := event(t, w.id, 5); op != "hook_failed" || payload["reason"] != "action_failed" {
		t.Errorf("event 5 = %s %v, want hook_failed action_failed", op, payload)
	}
	got := w.incidents(t, w.cleo)
	if len(got) != 1 || got[0].ID != inc.ID || got[0].Status != item.IncidentOpen || got[0].Reason != "action_failed" {
		t.Errorf("incidents = %+v, want the same one, open again, action_failed", got)
	}
	if se := stateEntry(t, w.k, w.id); len(se.PendingRetries) != 0 {
		t.Errorf("pending retries = %+v, want none", se.PendingRetries)
	}
	if res, err := w.retry(t, w.olga, inc.ID, newKey()); err != nil || res.ItemSeq != 6 {
		t.Errorf("a second retry = %+v, %v; want item_seq 6", res, err)
	}
}

// --- skip ---

// Ops skips: one write by ops, with the hook, the incident and the reason.
// The incident is closed, the action counts as complete for its entry, and
// nothing is pending.
func TestSkipIncident_ClosesIt(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	res, err := w.skip(t, w.olga, inc.ID, lifecycle.SkipDoneByHand, newKey())
	if err != nil || res.ItemSeq != 4 || res.CommitSeq == 0 {
		t.Fatalf("SkipIncident = %+v, %v; want item_seq 4 and a commit_seq", res, err)
	}
	op, payload := event(t, w.id, 4)
	if op != lifecycle.OpHookSkipped || len(payload) != 3 || payload["hook"] != "place" ||
		payload["incident"] != inc.ID.String() || payload["reason"] != "done_by_hand" {
		t.Errorf("event 4 = %s %v, want hook_skipped {hook: place, incident, reason: done_by_hand}", op, payload)
	}
	if actor, _ := attribution(t, w.id, 4); actor != w.olga.Actor {
		t.Errorf("event 4 by %s, want ops", actor)
	}
	if got := w.incidents(t, w.cleo); len(got) != 0 {
		t.Errorf("incidents = %+v, want none", got)
	}
	if se := stateEntry(t, w.k, w.id); len(se.PendingActions) != 0 || len(se.PendingRetries) != 0 {
		t.Errorf("pending actions %+v, retries %+v; want none", se.PendingActions, se.PendingRetries)
	}
	if again, err := w.skip(t, w.olga, inc.ID, lifecycle.SkipDoneByHand, newKey()); err == nil {
		t.Errorf("a second skip = %+v, want refused", again)
	} else {
		assertIncidentNotOpen(t, "a second skip", err)
	}
}

// Only ops skips, acting for themselves; a clerk who may retry may not.
func TestSkipIncident_OpsOnly(t *testing.T) {
	cases := []struct {
		name string
		who  func(t *testing.T, w incWorld) item.Principal
		want error
	}{
		{"a clerk", func(t *testing.T, w incWorld) item.Principal { return w.cleo }, itemservice.ErrForbidden},
		{"staff", func(t *testing.T, w incWorld) item.Principal { return w.ana }, itemservice.ErrForbidden},
		{"an agent for ops", func(t *testing.T, w incWorld) item.Principal { return agentFor(t, w.k, w.olga) }, itemservice.ErrForbidden},
		{"a customer", func(t *testing.T, w incWorld) item.Principal { return customer("kim", "default") }, itemservice.ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newIncWorld(t)
			inc := w.opened(t)
			if _, err := w.skip(t, c.who(t, w), inc.ID, lifecycle.SkipNotNeeded, newKey()); !errors.Is(err, c.want) {
				t.Errorf("SkipIncident: %v, want %v", err, c.want)
			}
			assertEventCount(t, w.id, 3)
		})
	}
}

// A skip takes one of the codes, never free text; a retry running is not
// skipped.
func TestSkipIncident_Reasons_AndNotWhileRetrying(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	for _, reason := range []string{"", "DONE_BY_HAND", "the ERP was down all morning"} {
		if _, err := w.skip(t, w.olga, inc.ID, reason, newKey()); !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("reason %q: %v, want ErrInvalid", reason, err)
		}
	}
	assertEventCount(t, w.id, 3)
	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	_, err := w.skip(t, w.olga, inc.ID, lifecycle.SkipNotNeeded, newKey())
	assertIncidentNotOpen(t, "a skip while a retry runs", err)
}

// --- services ---

// A service that created the order may not retry or skip it (closed by
// default); another service does not see it.
func TestIncident_Services(t *testing.T) {
	k := itemservice.New(pool)
	registerInline(t, k, incOrderSrc(1, ""))
	intake := item.Principal{Actor: "service:incident-intake"}
	res, err := k.Create(testCtx(t), itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: intake, TypeID: "hook_incident_order", TypeVersion: 1,
		Fields: map[string]any{"f_customer": "c-1", "f_amount": 100},
	})
	if err != nil {
		t.Fatalf("the service creates an order: %v", err)
	}
	w := incWorld{k: k, cleo: person("cleo"), olga: person("olga"), id: res.ItemID, entry: 2,
		placeHook: item.Principal{Actor: "hook:hook_incident_order:place"}}
	grantRole(t, w.cleo, "clerk")
	moveAs(t, k, w.cleo, w.id, "placed", nil)
	inc := w.opened(t)
	if _, err := w.retry(t, intake, inc.ID, newKey()); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the service retries its order: %v, want ErrForbidden", err)
	}
	if _, err := w.skip(t, intake, inc.ID, lifecycle.SkipNotNeeded, newKey()); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the service skips: %v, want ErrForbidden", err)
	}
	other := item.Principal{Actor: "service:other-worker"}
	if _, err := w.retry(t, other, inc.ID, newKey()); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("another service retries: %v, want ErrNotFound", err)
	}
	assertEventCount(t, w.id, 3)
}

// --- the cause of a retried run ---

// ConfirmCause confirms a retry's run (RetrySeq) only while that retry is
// running: the event must be the incident_retried of this hook and cause.
// A forged retry of a skipped incident is refused, and so is a retry
// sequence that names another event.
func TestConfirmCause_ARetry(t *testing.T) {
	w := newIncWorld(t)
	inc := w.opened(t)
	confirm := func(retrySeq int64) error {
		return w.k.Internal().ConfirmCause(testCtx(t), itemservice.ConfirmCauseRequest{
			ItemID: w.id, TypeID: "hook_incident_order", TypeVersion: 1, Hook: "place", CauseSeq: w.entry,
			IdempotencyKey: lifecycle.HookKey(w.id.String(), w.entry, "place"), RetrySeq: retrySeq,
		})
	}
	if err := confirm(3); !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
		t.Errorf("a retry naming the hook_failed event: %v, want ErrCauseNotConfirmed", err)
	}
	if _, err := w.retry(t, w.cleo, inc.ID, newKey()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if err := confirm(4); err != nil {
		t.Errorf("the running retry: %v, want confirmed", err)
	}
	if _, err := w.retryGaveUp(t, 4, "budget_exhausted"); err != nil {
		t.Fatalf("the retry gave up: %v", err)
	}
	if err := confirm(4); !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
		t.Errorf("a retry that has ended: %v, want ErrCauseNotConfirmed", err)
	}
	if _, err := w.skip(t, w.olga, inc.ID, lifecycle.SkipNotNeeded, newKey()); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if err := confirm(4); !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
		t.Errorf("a retry of a skipped incident: %v, want ErrCauseNotConfirmed", err)
	}
	if f := fieldsOf(t, w.k, w.cleo, w.id); f["f_order"] != nil {
		t.Errorf("f_order = %v, want unset", f["f_order"])
	}
}
