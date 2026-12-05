// Tests for "an enrich hook follows its input" (after the ticket triage
// step): while an Item is in an enrich hook's state, an update by a person,
// an agent, a service or a customer that sets or clears one of the hook's
// reads makes the hook owed again for that entry, caused by the update.
//
// What the item service decides:
//   - What is owed (StateEntry, so the workflow's loader and the migrate's
//     quiet check): for each enrich hook of the current entry, its latest
//     cause, the entry or the latest change of its input since, until an
//     event by the hook names that cause. EnrichReruns are the owed
//     changes; PendingEnrich stays the owed entry.
//   - The key of a rerun is the hook's key for the change,
//     hook:<item>:<change seq>:<hook>: one write per hook and cause (its
//     value, its fallback, or hook_failed).
//   - Only the latest cause writes. A write (value, fallback or
//     hook_failed) caused by anything else, or once the Item has left the
//     entry, is refused as a cause not confirmed, and nothing is written.
//     That binds the entry's own writes too, once its input changed.
//
// The Type is follow_case, this file's own (one version), so the package's
// other tests read the same latest versions as before.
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
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// followCaseSrc is credit_case's triage (get_plan with a fallback,
// get_credit_status with none, both on the customer ID), with the customer
// ID open to agents, a way back into triage, and version 2 to migrate to.
func followCaseSrc(version int, rest string) string {
	return fmt.Sprintf(`
id: follow_case
version: %d
initial_state: triage
fields:
  - {id: f_title, type: string}
  - {id: f_customer_id, type: string, writable_by: [people, agents]}
  - {id: f_plan, type: enum, options: [free, pro, enterprise, unknown]}
  - {id: f_on_hold, type: bool}
states:
  - {id: triage, category: triage}
  - {id: open, category: todo}
  - {id: canceled, category: canceled}
transitions:
  - {from: triage, to: open}
  - {from: open, to: triage}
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

// followWorld is one follow_case in triage, created by ana with no
// customer ID (event 1), and sam, who may migrate it to version 2.
type followWorld struct {
	k        *itemservice.Service
	ana, sam item.Principal
	id       uuid.UUID
}

func newFollowWorld(t *testing.T) followWorld {
	t.Helper()
	k := itemservice.New(pool)
	for _, src := range []string{
		followCaseSrc(1, ""),
		followCaseSrc(2, "start:\n  older_versions: all\nmigrate:\n  allowed: ['role:follow_admin']\n"),
	} {
		ty, err := typedef.Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse follow_case: %v", err)
		}
		if err := k.RegisterType(testCtx(t), ty); err != nil {
			t.Fatalf("register follow_case v%d: %v", ty.Version, err)
		}
	}
	w := followWorld{k: k, ana: person("ana"), sam: person("sam")}
	grantRole(t, w.sam, "follow_admin")
	res, err := k.Create(testCtx(t), itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: w.ana, TypeID: "follow_case", TypeVersion: 1,
		Fields: map[string]any{"f_title": "No customer"},
	})
	if err != nil {
		t.Fatalf("create follow_case: %v", err)
	}
	w.id = res.ItemID
	return w
}

func (w followWorld) attr(hook string, seq int64) item.Attribution {
	return item.Attribution{
		OriginatingHook: "hook:follow_case@v1:" + hook,
		CausationID:     fmt.Sprintf("%s:%d", w.id, seq),
		Hop:             1,
	}
}

// wrote writes fields as hook for the cause at seq, under the hook's key
// for that cause, as RunEnrich and EnrichFallback do.
func (w followWorld) wrote(t *testing.T, hook string, seq int64, fields map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().Update(testCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: lifecycle.HookKey(w.id.String(), seq, hook),
		Principal:      item.Principal{Actor: "hook:follow_case:" + hook}, ItemID: w.id,
		Fields: fields, Attribution: w.attr(hook, seq),
	})
}

// gaveUp records that hook gave up for the cause at seq, as EnrichGaveUp does.
func (w followWorld) gaveUp(t *testing.T, hook string, seq int64, reason string) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: lifecycle.HookKey(w.id.String(), seq, hook),
		Principal:      item.Principal{Actor: "hook:follow_case:" + hook}, ItemID: w.id,
		Reason: reason, Attribution: w.attr(hook, seq),
	})
}

// settleEntry has both hooks settle the entry at seq as a ticket with no
// customer does: get_plan's fallback, get_credit_status gives up.
func (w followWorld) settleEntry(t *testing.T, seq int64) {
	t.Helper()
	if _, err := w.wrote(t, "get_plan", seq, map[string]any{"f_plan": "unknown"}); err != nil {
		t.Fatalf("get_plan's fallback for %d: %v", seq, err)
	}
	if _, err := w.gaveUp(t, "get_credit_status", seq, "action_failed"); err != nil {
		t.Fatalf("get_credit_status gives up for %d: %v", seq, err)
	}
}

// set updates fields as p and returns the event's seq.
func (w followWorld) set(t *testing.T, p item.Principal, fields map[string]any) int64 {
	t.Helper()
	res, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: newKey(), Principal: p, ItemID: w.id, Fields: fields,
	})
	if err != nil {
		t.Fatalf("update %v as %s: %v", fields, p.Actor, err)
	}
	return res.ItemSeq
}

func (w followWorld) dryRun(t *testing.T) []lifecycle.MigrationCheck {
	t.Helper()
	deliverAll(t, w.id)
	res, err := w.k.Migrate(testCtx(t), itemservice.MigrateRequest{
		Principal: w.sam, ItemID: w.id, TypeID: "follow_case", TypeVersion: 2, ValidateOnly: true,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	return checks(res.Problems)
}

// reruns is StateEntry's EnrichReruns as "hook@seq", for comparing.
func reruns(t *testing.T, w followWorld) []string {
	t.Helper()
	var out []string
	for _, r := range stateEntry(t, w.k, w.id).EnrichReruns {
		out = append(out, fmt.Sprintf("%s@%d", r.Hook, r.CauseSeq))
	}
	return out
}

func both(seq int64) []string {
	return []string{fmt.Sprintf("get_plan@%d", seq), fmt.Sprintf("get_credit_status@%d", seq)}
}

func (w followWorld) eventCount(t *testing.T) int {
	t.Helper()
	return count(t, `select count(*) from item_events where item_id = $1`, w.id)
}

func assertCauseNotConfirmed(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, itemservice.ErrCauseNotConfirmed) {
		t.Errorf("%s: error = %v, want ErrCauseNotConfirmed", what, err)
	}
}

// --- what is owed ---

// The ticket example: both hooks settled the entry with no customer; the
// customer ID set later, still in triage, makes both owed again, caused by
// the update, in the Type's order. The entry itself is not owed again. The
// Item is not quiet until they settle: the migrate is refused.
func TestEnrichFollows_AChangedInputIsOwedAgain(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	if got := reruns(t, w); got != nil {
		t.Fatalf("before the change, EnrichReruns = %v, want none", got)
	}
	seq := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})

	if got := reruns(t, w); !slices.Equal(got, both(seq)) {
		t.Errorf("EnrichReruns = %v, want %v", got, both(seq))
	}
	if se := stateEntry(t, w.k, w.id); len(se.PendingEnrich) != 0 {
		t.Errorf("PendingEnrich = %v, want none: the entry is settled", se.PendingEnrich)
	}
	if got := w.dryRun(t); !slices.Equal(got, []lifecycle.MigrationCheck{lifecycle.ActionUnfinished}) {
		t.Errorf("the dry run: %v, want action_unfinished alone", got)
	}
}

// A field no enrich hook reads owes nothing.
func TestEnrichFollows_AnotherFieldOwesNothing(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	w.set(t, w.ana, map[string]any{"f_title": "Renamed"})
	if got := reruns(t, w); got != nil {
		t.Errorf("EnrichReruns = %v, want none", got)
	}
	if got := w.dryRun(t); len(got) != 0 {
		t.Errorf("the dry run: %v, want no problem", got)
	}
}

// An agent's change counts as a person's (the loop guard lets people,
// agents, services and customers through).
func TestEnrichFollows_AnAgentsChangeCounts(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	seq := w.set(t, agentFor(t, w.k, w.ana), map[string]any{"f_customer_id": "cust-1"})
	if got := reruns(t, w); !slices.Equal(got, both(seq)) {
		t.Errorf("EnrichReruns after the agent's change = %v, want %v", got, both(seq))
	}
}

// --- the rerun's writes ---

// The rerun writes under the change's key, caused by the change: the
// fallback written for the entry is overwritten ("unknown" becomes "pro"),
// the credit status fills in, and the Item is quiet again.
func TestEnrichFollows_TheRerunWritesAndSettles(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	seq := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})

	plan, err := w.wrote(t, "get_plan", seq, map[string]any{"f_plan": "pro"})
	if err != nil {
		t.Fatalf("get_plan's rerun: %v", err)
	}
	if _, err := w.wrote(t, "get_credit_status", seq, map[string]any{"f_on_hold": false}); err != nil {
		t.Fatalf("get_credit_status's rerun: %v", err)
	}
	if f := fieldsOf(t, w.k, w.ana, w.id); f["f_plan"] != "pro" || f["f_on_hold"] != false {
		t.Errorf("fields = %v, want f_plan pro and f_on_hold false", f)
	}
	var actor, causation string
	if err := pool.QueryRow(testCtx(t),
		`select actor, coalesce(causation_id, '') from item_events where item_id = $1 and item_seq = $2`,
		w.id, plan.ItemSeq).Scan(&actor, &causation); err != nil {
		t.Fatalf("read the rerun's event: %v", err)
	}
	if actor != "hook:follow_case:get_plan" || causation != fmt.Sprintf("%s:%d", w.id, seq) {
		t.Errorf("the rerun's event: by %s caused by %s; want the hook, caused by the change", actor, causation)
	}
	if got := reruns(t, w); got != nil {
		t.Errorf("EnrichReruns = %v, want none: both wrote", got)
	}
	if got := w.dryRun(t); len(got) != 0 {
		t.Errorf("the dry run: %v, want no problem", got)
	}
	// One write per hook and cause: the same rerun again writes nothing.
	if _, err := w.wrote(t, "get_plan", seq, map[string]any{"f_plan": "free"}); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("a second write for the same change: error = %v, want ErrIdempotencyKeyReuse", err)
	}
}

// A rerun that gives up settles as the entry's does: the fallback under the
// change's key, or hook_failed caused by the change.
func TestEnrichFollows_ARerunThatGivesUpSettles(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	seq := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-404"})
	if _, err := w.wrote(t, "get_plan", seq, map[string]any{"f_plan": "unknown"}); err != nil {
		t.Errorf("get_plan's fallback for the change: %v", err)
	}
	if _, err := w.gaveUp(t, "get_credit_status", seq, "budget_exhausted"); err != nil {
		t.Errorf("get_credit_status gives up for the change: %v", err)
	}
	if got := reruns(t, w); got != nil {
		t.Errorf("EnrichReruns = %v, want none", got)
	}
}

// A cleared input is a change too: the hooks run again, and fail for good.
// A hook with no fallback leaves its old value in place (as on entry).
func TestEnrichFollows_AClearedInputIsAChange(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	set := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})
	if _, err := w.wrote(t, "get_plan", set, map[string]any{"f_plan": "pro"}); err != nil {
		t.Fatalf("get_plan: %v", err)
	}
	if _, err := w.wrote(t, "get_credit_status", set, map[string]any{"f_on_hold": true}); err != nil {
		t.Fatalf("get_credit_status: %v", err)
	}
	cleared := w.set(t, w.ana, map[string]any{"f_customer_id": nil})
	if got := reruns(t, w); !slices.Equal(got, both(cleared)) {
		t.Fatalf("EnrichReruns after the clear = %v, want %v", got, both(cleared))
	}
	if _, err := w.wrote(t, "get_plan", cleared, map[string]any{"f_plan": "unknown"}); err != nil {
		t.Errorf("get_plan's fallback: %v", err)
	}
	if _, err := w.gaveUp(t, "get_credit_status", cleared, "action_failed"); err != nil {
		t.Errorf("get_credit_status gives up: %v", err)
	}
	if f := fieldsOf(t, w.k, w.ana, w.id); f["f_plan"] != "unknown" || f["f_on_hold"] != true {
		t.Errorf("fields = %v, want f_plan unknown and f_on_hold still true", f)
	}
}

// --- only the latest cause writes ---

// Two changes: only the second is owed, and a write or a record for the
// first is refused, with nothing written. The second's writes land.
func TestEnrichFollows_OnlyTheLatestChange(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	first := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})
	second := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-2"})
	if got := reruns(t, w); !slices.Equal(got, both(second)) {
		t.Errorf("EnrichReruns = %v, want %v", got, both(second))
	}
	before := w.eventCount(t)
	_, err := w.wrote(t, "get_plan", first, map[string]any{"f_plan": "free"})
	assertCauseNotConfirmed(t, "get_plan for the first change", err)
	_, err = w.gaveUp(t, "get_credit_status", first, "budget_exhausted")
	assertCauseNotConfirmed(t, "get_credit_status gives up for the first change", err)
	if n := w.eventCount(t); n != before {
		t.Errorf("%d events, was %d: nothing is written for a superseded change", n, before)
	}
	if _, err := w.wrote(t, "get_plan", second, map[string]any{"f_plan": "enterprise"}); err != nil {
		t.Errorf("get_plan for the second change: %v", err)
	}
	if f := fieldsOf(t, w.k, w.ana, w.id); f["f_plan"] != "enterprise" {
		t.Errorf("f_plan = %v, want enterprise", f["f_plan"])
	}
}

// The entry's own writes are bound too: once the input changed, a slow
// entry run (its value or fallback, or its giving up) writes nothing, so it
// cannot overwrite what the rerun reads. The entry is no longer owed; the
// change is.
func TestEnrichFollows_AnEntryWriteAfterAChangeIsRefused(t *testing.T) {
	w := newFollowWorld(t)
	seq := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})
	se := stateEntry(t, w.k, w.id)
	if len(se.PendingEnrich) != 0 {
		t.Errorf("PendingEnrich = %v, want none: the change supersedes the entry", se.PendingEnrich)
	}
	if got := reruns(t, w); !slices.Equal(got, both(seq)) {
		t.Errorf("EnrichReruns = %v, want %v", got, both(seq))
	}
	before := w.eventCount(t)
	_, err := w.wrote(t, "get_plan", 1, map[string]any{"f_plan": "unknown"})
	assertCauseNotConfirmed(t, "get_plan's fallback for the entry", err)
	_, err = w.gaveUp(t, "get_credit_status", 1, "action_failed")
	assertCauseNotConfirmed(t, "get_credit_status gives up for the entry", err)
	if n := w.eventCount(t); n != before {
		t.Errorf("%d events, was %d: nothing is written for the entry", n, before)
	}
}

// With no change since the entry, the entry's writes land as before.
func TestEnrichFollows_WithNoChangeTheEntryWritesAsBefore(t *testing.T) {
	w := newFollowWorld(t)
	w.set(t, w.ana, map[string]any{"f_title": "Renamed"}) // not an input
	if _, err := w.wrote(t, "get_plan", 1, map[string]any{"f_plan": "pro"}); err != nil {
		t.Errorf("get_plan for the entry: %v", err)
	}
	if _, err := w.gaveUp(t, "get_credit_status", 1, "budget_exhausted"); err != nil {
		t.Errorf("get_credit_status gives up for the entry: %v", err)
	}
}

// --- the state left ---

// Once the Item has left the state, nothing is owed and nothing is written
// for a change made there, nor for one made outside it. Entering the state
// again owes the new entry, not the old change.
func TestEnrichFollows_NotOnceTheItemLeftTheState(t *testing.T) {
	w := newFollowWorld(t)
	w.settleEntry(t, 1)
	change := w.set(t, w.ana, map[string]any{"f_customer_id": "cust-1"})
	moveAs(t, w.k, w.ana, w.id, "open", nil)
	if got := reruns(t, w); got != nil {
		t.Errorf("in open, EnrichReruns = %v, want none", got)
	}
	before := w.eventCount(t)
	_, err := w.wrote(t, "get_plan", change, map[string]any{"f_plan": "pro"})
	assertCauseNotConfirmed(t, "get_plan for a change in a state left", err)
	_, err = w.gaveUp(t, "get_credit_status", change, "budget_exhausted")
	assertCauseNotConfirmed(t, "get_credit_status gives up for a change in a state left", err)
	if n := w.eventCount(t); n != before {
		t.Errorf("%d events, was %d", n, before)
	}

	w.set(t, w.ana, map[string]any{"f_customer_id": "cust-2"}) // in open: no hook of open reads it
	if got := reruns(t, w); got != nil {
		t.Errorf("after a change in open, EnrichReruns = %v, want none", got)
	}

	moveAs(t, w.k, w.ana, w.id, "triage", nil)
	se := stateEntry(t, w.k, w.id)
	if !slices.Equal(se.PendingEnrich, []string{"get_plan", "get_credit_status"}) || len(se.EnrichReruns) != 0 {
		t.Errorf("back in triage: PendingEnrich %v, EnrichReruns %v; want both for the entry, no rerun",
			se.PendingEnrich, se.EnrichReruns)
	}
	_, err = w.wrote(t, "get_plan", change, map[string]any{"f_plan": "pro"})
	assertCauseNotConfirmed(t, "get_plan for a change before the new entry", err)
}
