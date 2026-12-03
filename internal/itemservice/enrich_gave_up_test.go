// Tests for the ticket triage step: an enrich hook with no fallback that
// gives up records hook_failed, and that settles what it owed.
//
// Before this step such a hook recorded nothing, so "gave up" read the same
// as "not run yet": it stayed owed for as long as the Item stayed in the
// state, and a migrate was refused with ACTION_UNFINISHED for ever (nine
// tickets in triage with no customer ID, item 6 step 4).
//
// The rule: only an action hook records hook_failed, and an enrich hook
// with no fallback, when it gives up; that settles it. The record is
// written under the hook's own key (hook:<item>:<entry>:<hook>), so there
// is one write per hook and entry: the hook's value, its fallback, or this.
//
// The Type here is credit_case, this file's own (two versions; the second
// adds words and a migrate block), so the tests do not move what the
// package's other tests read as the latest ticket.
package itemservice_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// creditCaseSrc is credit_case at a version: triage runs two enrich hooks
// on the customer ID, get_plan with a fallback and get_credit_status with
// none, as ticket does. rest is appended (version 2's start and migrate).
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

const creditCorr = "corr-credit"

// creditWorld is one credit_case in triage, created by ana with no
// customer ID, and sam, who may migrate it to version 2.
type creditWorld struct {
	k        *itemservice.Service
	ana, sam item.Principal
	id       uuid.UUID
}

func newCreditWorld(t *testing.T) creditWorld {
	t.Helper()
	k := itemservice.New(pool)
	for _, src := range []string{
		creditCaseSrc(1, ""),
		creditCaseSrc(2, "start:\n  older_versions: all\nmigrate:\n  allowed: ['role:credit_admin']\n"),
	} {
		ty, err := typedef.Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse credit_case: %v", err)
		}
		if err := k.RegisterType(testCtx(t), ty); err != nil {
			t.Fatalf("register credit_case v%d: %v", ty.Version, err)
		}
	}
	w := creditWorld{k: k, ana: person("ana"), sam: person("sam")}
	grantRole(t, w.sam, "credit_admin")
	res, err := k.Create(testCtx(t), itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: w.ana, TypeID: "credit_case", TypeVersion: 1,
		Fields:      map[string]any{"f_title": "No customer"},
		Attribution: item.Attribution{CorrelationID: creditCorr},
	})
	if err != nil {
		t.Fatalf("create credit_case: %v", err)
	}
	w.id = res.ItemID
	return w
}

func creditHook(hook string) item.Principal {
	return item.Principal{Actor: "hook:credit_case:" + hook}
}

// creditCause is the attribution of a write by hook, caused by event seq of
// the Item, under version 1.
func (w creditWorld) creditCause(hook string, seq int64) item.Attribution {
	return item.Attribution{
		OriginatingHook: "hook:credit_case@v1:" + hook,
		CausationID:     fmt.Sprintf("%s:%d", w.id, seq),
		CorrelationID:   creditCorr,
		Hop:             1,
	}
}

// gaveUp records that hook gave up for the entry at seq, as the workflow's
// activity will: under the hook's own key.
func (w creditWorld) gaveUp(t *testing.T, hook string, seq int64, reason string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: lifecycle.HookKey(w.id.String(), seq, hook), Principal: creditHook(hook), ItemID: w.id,
		Reason: reason, Attribution: w.creditCause(hook, seq),
	})
}

// wrote writes fields as hook for the entry at seq, under the hook's key.
func (w creditWorld) wrote(t *testing.T, hook string, seq int64, fields map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().Update(testCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: lifecycle.HookKey(w.id.String(), seq, hook), Principal: creditHook(hook), ItemID: w.id,
		Fields: fields, Attribution: w.creditCause(hook, seq),
	})
}

func (w creditWorld) failedEvents(t *testing.T) int {
	t.Helper()
	return count(t, `select count(*) from item_events where item_id = $1 and op = 'hook_failed'`, w.id)
}

// dryRun asks whether the Item would migrate to version 2. The relay is
// not part of these tests, so the outbox is marked delivered first: what
// is left is what the hooks owe.
func (w creditWorld) dryRun(t *testing.T) []lifecycle.MigrationCheck {
	t.Helper()
	deliverAll(t, w.id)
	res, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
		Principal: w.sam, ItemID: w.id, TypeID: "credit_case", TypeVersion: 2, ValidateOnly: true,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	return checks(res.Problems)
}

// --- what is still refused ---

// An enrich hook with a fallback never records hook_failed: its fallback is
// its record. Nothing is written.
func TestEnrichGaveUp_AHookWithAFallbackRecordsNothing(t *testing.T) {
	w := newCreditWorld(t)
	for _, reason := range []string{"budget_exhausted", "action_failed"} {
		if _, err := w.gaveUp(t, "get_plan", 1, reason); !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("get_plan (it has a fallback) recording hook_failed %s: error = %v, want ErrInvalid", reason, err)
		}
	}
	if n := w.failedEvents(t); n != 0 {
		t.Errorf("%d hook_failed events, want none", n)
	}
}

// An enrich hook gives up for one of two reasons: its budget ran out, or it
// failed for good. The action hooks' other reasons, and anything else, are
// refused.
func TestEnrichGaveUp_OnlyItsTwoReasons(t *testing.T) {
	w := newCreditWorld(t)
	for _, reason := range []string{"key_conflict", "no_recipient", "cause_not_confirmed", "no_input", ""} {
		if _, err := w.gaveUp(t, "get_credit_status", 1, reason); !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("reason %q: error = %v, want ErrInvalid", reason, err)
		}
	}
	if n := w.failedEvents(t); n != 0 {
		t.Errorf("%d hook_failed events, want none", n)
	}
}

// The record is for the entry the Item is in. One that names a state the
// Item has left, or an event that entered no state, would be false history
// (and would settle nothing): it is refused as a cause not confirmed, and
// nothing is written.
func TestEnrichGaveUp_OnlyForTheEntryTheItemIsIn(t *testing.T) {
	t.Run("an event that entered no state", func(t *testing.T) {
		w := newCreditWorld(t)
		upd, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{
			IdempotencyKey: newKey(), Principal: w.ana, ItemID: w.id, Fields: map[string]any{"f_title": "Renamed"},
		})
		if err != nil {
			t.Fatalf("update: %v", err)
		}
		if _, err := w.gaveUp(t, "get_credit_status", upd.ItemSeq, "action_failed"); !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
			t.Errorf("naming the update at %d: error = %v, want ErrCauseNotConfirmed", upd.ItemSeq, err)
		}
		if n := w.failedEvents(t); n != 0 {
			t.Errorf("%d hook_failed events, want none", n)
		}
		if se := stateEntry(t, w.k, w.id); !slices.Contains(se.PendingEnrich, "get_credit_status") {
			t.Errorf("PendingEnrich = %v, want get_credit_status still owed", se.PendingEnrich)
		}
	})
	t.Run("a state already left", func(t *testing.T) {
		w := newCreditWorld(t)
		moveAs(t, w.k, w.ana, w.id, "open", nil)
		if _, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted"); !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
			t.Errorf("naming the entry into triage, once in open: error = %v, want ErrCauseNotConfirmed", err)
		}
		if n := w.failedEvents(t); n != 0 {
			t.Errorf("%d hook_failed events, want none", n)
		}
	})
}

// A hook that has neither written nor given up is still owed: the migrate
// is refused with action_unfinished, as before this step. (Loosening the
// quiet check was the option not taken.)
func TestEnrichGaveUp_AHookThatHasNotRunStillRefusesTheMigrate(t *testing.T) {
	w := newCreditWorld(t)
	if _, err := w.wrote(t, "get_plan", 1, map[string]any{"f_plan": "unknown"}); err != nil {
		t.Fatalf("get_plan's fallback: %v", err)
	}
	if se := stateEntry(t, w.k, w.id); !slices.Equal(se.PendingEnrich, []string{"get_credit_status"}) {
		t.Fatalf("PendingEnrich = %v, want [get_credit_status]", se.PendingEnrich)
	}
	if got := w.dryRun(t); !slices.Equal(got, []lifecycle.MigrationCheck{lifecycle.ActionUnfinished}) {
		t.Errorf("the dry run: %v, want action_unfinished alone", got)
	}
	_, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
		IdempotencyKey: newKey(), Principal: w.sam, ItemID: w.id, TypeID: "credit_case", TypeVersion: 2,
	})
	assertNotMigratable(t, "the migrate", err, lifecycle.ActionUnfinished)
}

// --- the record ---

// The hook gives up, for either reason: one hook_failed event, by the hook,
// on behalf of the person who created the Item, caused by the entry, whose
// payload is the hook and the reason and nothing else. No field and no
// content changes. The hook is no longer owed, so the Item is quiet: it
// migrates where it stands, in triage.
func TestEnrichGaveUp_RecordsItAndSettles(t *testing.T) {
	for _, reason := range []string{"action_failed", "budget_exhausted"} {
		t.Run(reason, func(t *testing.T) {
			w := newCreditWorld(t)
			if _, err := w.wrote(t, "get_plan", 1, map[string]any{"f_plan": "unknown"}); err != nil {
				t.Fatalf("get_plan's fallback: %v", err)
			}
			before, err := w.k.Get(testCtx(t), w.ana, w.id)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}

			res, err := w.gaveUp(t, "get_credit_status", 1, reason)
			if err != nil {
				t.Fatalf("get_credit_status recording hook_failed %s: %v", reason, err)
			}
			if res.ItemSeq != before.ItemSeq+1 || res.CommitSeq == 0 {
				t.Errorf("result = %+v, want item_seq %d and a commit_seq: it is a write like any other", res, before.ItemSeq+1)
			}

			var op, actor, onBehalfOf, origin, causation string
			var raw []byte
			if err := pool.QueryRow(testCtx(t),
				`select op, actor, coalesce(on_behalf_of, ''), coalesce(originating_hook, ''), coalesce(causation_id, ''), payload
				 from item_events where item_id = $1 and item_seq = $2`, w.id, res.ItemSeq,
			).Scan(&op, &actor, &onBehalfOf, &origin, &causation, &raw); err != nil {
				t.Fatalf("read the event: %v", err)
			}
			if op != "hook_failed" || actor != "hook:credit_case:get_credit_status" || onBehalfOf != w.ana.Actor ||
				origin != "hook:credit_case@v1:get_credit_status" || causation != w.id.String()+":1" {
				t.Errorf("event = %s by %s on behalf of %s, origin %s, cause %s; want hook_failed by the hook, on behalf of %s, caused by the create",
					op, actor, onBehalfOf, origin, causation, w.ana.Actor)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			if want := map[string]any{"hook": "get_credit_status", "reason": reason}; !reflect.DeepEqual(payload, want) {
				t.Errorf("payload = %v, want exactly %v", payload, want)
			}

			after, err := w.k.Get(testCtx(t), w.ana, w.id)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if !reflect.DeepEqual(after.Fields, before.Fields) || after.State != before.State {
				t.Errorf("after: %s %v; want unchanged from %s %v", after.State, after.Fields, before.State, before.Fields)
			}
			if after.ContentSeq != before.ContentSeq {
				t.Errorf("content_seq %d, was %d: hook_failed changes no content, so the etag stays", after.ContentSeq, before.ContentSeq)
			}

			if se := stateEntry(t, w.k, w.id); len(se.PendingEnrich) != 0 {
				t.Errorf("PendingEnrich = %v, want none: giving up settles it", se.PendingEnrich)
			}
			if got := w.dryRun(t); len(got) != 0 {
				t.Errorf("the dry run: %v, want no problem", got)
			}
			deliverAll(t, w.id)
			if _, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
				IdempotencyKey: newKey(), Principal: w.sam, ItemID: w.id, TypeID: "credit_case", TypeVersion: 2,
			}); err != nil {
				t.Fatalf("migrate in triage: %v", err)
			}
			if v := versionOf(t, w.id); v != 2 {
				t.Errorf("the Item is on version %d, want 2", v)
			}
			// Nothing became owed by the migrate, and a person still moves it.
			if se := stateEntry(t, w.k, w.id); len(se.PendingEnrich) != 0 {
				t.Errorf("after the migrate, PendingEnrich = %v, want none", se.PendingEnrich)
			}
			moveAs(t, w.k, w.ana, w.id, "open", nil)
		})
	}
}

// One write per hook and entry, whichever comes first.
func TestEnrichGaveUp_OnePerHookAndEntry(t *testing.T) {
	// The same record sent again (the activity retried) answers with the
	// first result and writes nothing more.
	t.Run("recorded twice", func(t *testing.T) {
		w := newCreditWorld(t)
		first, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted")
		if err != nil {
			t.Fatalf("first record: %v", err)
		}
		again, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted")
		if err != nil || again.ItemSeq != first.ItemSeq || again.CommitSeq != first.CommitSeq {
			t.Errorf("the same record again = %+v, %v; want the first result %+v", again, err, first)
		}
		if n := w.failedEvents(t); n != 1 {
			t.Errorf("%d hook_failed events, want one", n)
		}
	})
	// The hook did write after all: its key is taken, so giving up records
	// nothing, and the value stands.
	t.Run("after the hook wrote", func(t *testing.T) {
		w := newCreditWorld(t)
		if _, err := w.wrote(t, "get_credit_status", 1, map[string]any{"f_on_hold": true}); err != nil {
			t.Fatalf("the hook's write: %v", err)
		}
		if _, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted"); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
			t.Errorf("giving up after the write: error = %v, want ErrIdempotencyKeyReuse", err)
		}
		if n := w.failedEvents(t); n != 0 {
			t.Errorf("%d hook_failed events, want none", n)
		}
		if f := fieldsOf(t, w.k, w.ana, w.id); f["f_on_hold"] != true {
			t.Errorf("f_on_hold = %v, want the hook's true", f["f_on_hold"])
		}
	})
	// The hook gave up, and an answer comes late: the key is taken by the
	// record, so the late answer writes nothing.
	t.Run("a late answer after giving up", func(t *testing.T) {
		w := newCreditWorld(t)
		if _, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted"); err != nil {
			t.Fatalf("record: %v", err)
		}
		if _, err := w.wrote(t, "get_credit_status", 1, map[string]any{"f_on_hold": true}); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
			t.Errorf("the late write: error = %v, want ErrIdempotencyKeyReuse", err)
		}
		if f := fieldsOf(t, w.k, w.ana, w.id); f["f_on_hold"] != nil {
			t.Errorf("f_on_hold = %v, want unset", f["f_on_hold"])
		}
	})
}
