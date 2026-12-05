// Tests for gap 2 of private asks, ex-approvers (the owner's answers at
// Phase A, 2026-12-05, as the coordinator relayed them). An approver who
// decided and then lost the role read nothing of the decision. Now the
// decision records its decider, `sets: {f_decided_by: mover}`, where mover
// is the move's effective user (the user an agent acts for, else the
// actor), and readers names the field: whoever decided reads it, on every
// path, whatever roles they hold later.
//
// The Type here, tdecided, has action_approval@6's shape under its own ID:
// registering the repository's @6 into the database these tests share
// would close @1 to @5 for every other test (see "The older asks closed,
// as built"). The API's tests run on the repository's @6.
//
// Acceptance:
//
//  1. An approver who approved or refused, then lost the role, reads it:
//     Get, ListEvents, Search, Count, ListChanges.
//  2. One who lost the role and did not decide reads nothing, on every
//     path; "Not yet" records nobody.
//  3. Nobody writes f_decided_by: not on create, not in a move's patch,
//     not by an update.
//  4. Agents are unaffected: the decider's assistant reads nothing by the
//     field (field: matches people only).
//  5. mover is the effective user: an agent's move records the user it
//     acts for.
package itemservice_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

const tdecidedSrc = `
id: tdecided
version: 1
initial_state: pending
fields:
  - {id: f_action, type: string, writable_by: [people, agents]}
  - {id: f_target, type: string, writable_by: [people, agents]}
  - {id: f_approved_amount, type: int}
  - {id: f_note, type: string}
  - {id: f_reason, type: string}
  - {id: f_decided_by, type: principal, writable_by: kernel}
  - {id: f_withdrawn_by, type: principal, writable_by: kernel}
states:
  - {id: pending, category: waiting}
  - {id: approved, category: done, frozen: [f_action, f_target, f_approved_amount, f_note, f_reason, f_decided_by]}
  - {id: refused, category: done, frozen: [f_action, f_target, f_approved_amount, f_note, f_reason, f_decided_by]}
  - {id: withdrawn, category: canceled}
transitions:
  - {from: pending, to: approved, required: [f_approved_amount], given: [f_approved_amount],
     allowed: ['role:approver'], except: [creator], sets: {f_decided_by: mover}}
  - {from: pending, to: pending, required: [f_note], given: [f_note], allowed: ['role:approver'], except: [creator]}
  - {from: pending, to: refused, required: [f_reason], given: [f_reason],
     allowed: ['role:approver'], except: [creator], sets: {f_decided_by: mover}}
  - {from: pending, to: withdrawn, allowed: [creator], sets: {f_withdrawn_by: mover}}
readers: [creator, 'role:approver', 'field:f_decided_by']
`

// tdWorld is the private asks' world (bob holds approver; the assistant
// holds it too, and acts for bob in forBob) with tdecided registered.
func tdWorld(t *testing.T) paWorld {
	t.Helper()
	w := newPaWorld(t)
	registerInline(t, w.k, tdecidedSrc)
	return w
}

func (w paWorld) tdAsk(t *testing.T, p item.Principal) uuid.UUID {
	t.Helper()
	return w.mustCreate(t, p, "tdecided", 1, map[string]any{"f_action": "refund", "f_target": "order 42"})
}

func (w paWorld) takeRole(t *testing.T, p item.Principal, role string) {
	t.Helper()
	if _, err := pool.Exec(testCtx(t), `delete from principal_roles where namespace_id = $1 and principal = $2 and role = $3`,
		w.ns, p.Actor, role); err != nil {
		t.Fatalf("take %s from %s: %v", role, p.Actor, err)
	}
}

// tdFrom is a ListChanges cursor taken before the Items of a test.
func (w paWorld) tdFrom(t *testing.T, p item.Principal) string {
	t.Helper()
	from, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p})
	if err != nil {
		t.Fatalf("ListChanges as %s: %v", paWho(p), err)
	}
	return from.Next
}

// tdPaths are the paths a reader of the decision must find it on.
var tdPaths = []string{"Search (its Type)", "Search (words of the approval)", "List (the top level)", "Count (its Type)", "ListChanges"}

func TestDecidedBy_AnExApproverWhoDecidedStillReads(t *testing.T) {
	for _, c := range []struct {
		to string
		f  map[string]any
	}{
		{"approved", map[string]any{"f_approved_amount": 500}},
		{"refused", map[string]any{"f_reason": "not this month"}},
	} {
		t.Run(c.to, func(t *testing.T) {
			w := tdWorld(t)
			ctx := testCtx(t)
			from := w.tdFrom(t, w.bob)
			id := w.tdAsk(t, w.ana)
			if err := w.move(t, w.bob, id, c.to, c.f); err != nil {
				t.Fatalf("bob, an approver, moves it to %s: %v", c.to, err)
			}
			it, err := w.k.Get(ctx, w.ana, id)
			if err != nil || it.Fields["f_decided_by"] != w.bob.Actor {
				t.Fatalf("the requester reads f_decided_by %v (err %v), want %s", it.Fields["f_decided_by"], err, w.bob.Actor)
			}

			w.takeRole(t, w.bob, "approver")
			if _, err := w.k.Get(ctx, w.bob, id); err != nil {
				t.Errorf("bob, who decided and lost approver, Gets it: %v", err)
			}
			if _, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: w.bob, ItemID: id}); err != nil {
				t.Errorf("bob, who decided and lost approver, reads its history: %v", err)
			}
			found := w.paListed(t, w.bob, id, "tdecided", from)
			for _, path := range tdPaths {
				if !slices.ContainsFunc(found, func(f string) bool { return f == path || len(f) > len(path) && f[:len(path)] == path }) {
					t.Errorf("bob, who decided and lost approver, does not find it on %s (found on %v)", path, found)
				}
			}
		})
	}
}

func TestDecidedBy_AnExApproverWhoDidNotDecideReadsNothing(t *testing.T) {
	w := tdWorld(t)
	ctx := testCtx(t)
	grantRoleIn(t, w.ns, w.dana, "approver")
	from := w.tdFrom(t, w.dana)

	decided := w.tdAsk(t, w.ana)
	if err := w.move(t, w.bob, decided, "approved", map[string]any{"f_approved_amount": 500}); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	notYet := w.tdAsk(t, w.ana)
	if err := w.move(t, w.dana, notYet, "pending", map[string]any{"f_note": "ask me Monday"}); err != nil {
		t.Fatalf("dana says not yet: %v", err)
	}
	if it, err := w.k.Get(ctx, w.ana, notYet); err != nil || it.Fields["f_decided_by"] != nil {
		t.Errorf("after Not yet, f_decided_by = %v (err %v), want unset: Not yet records nobody", it.Fields["f_decided_by"], err)
	}

	w.takeRole(t, w.dana, "approver")
	for _, id := range []uuid.UUID{decided, notYet} {
		if _, err := w.k.Get(ctx, w.dana, id); !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("dana, no longer an approver, Gets %s: err %v, want ErrNotFound", id, err)
		}
		if _, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: w.dana, ItemID: id}); !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("dana, no longer an approver, reads the history of %s: err %v, want ErrNotFound", id, err)
		}
		if found := w.paListed(t, w.dana, id, "tdecided", from); len(found) > 0 {
			t.Errorf("dana, no longer an approver, finds %s on %v", id, found)
		}
	}
}

func TestDecidedBy_NobodyWritesTheDecider(t *testing.T) {
	w := tdWorld(t)
	if _, err := w.create(t, w.ana, "tdecided", 1,
		map[string]any{"f_action": "refund", "f_target": "order 42", "f_decided_by": w.sam.Actor}, nil); err == nil {
		t.Errorf("ana creates an approval naming sam its decider: created; want refused")
	}
	id := w.tdAsk(t, w.ana)
	if err := w.update(t, w.ana, id, map[string]any{"f_decided_by": w.sam.Actor}); err == nil {
		t.Errorf("ana points f_decided_by at sam: written; want refused")
	}
	if err := w.move(t, w.bob, id, "approved", map[string]any{"f_approved_amount": 500, "f_decided_by": w.sam.Actor}); err == nil {
		t.Errorf("bob approves naming sam the decider: moved; want refused")
	}
	if it, err := w.k.Get(testCtx(t), w.ana, id); err != nil || it.Fields["f_decided_by"] != nil || it.State != "pending" {
		t.Errorf("after the refusals: state %q, f_decided_by %v (err %v); want pending, unset", it.State, it.Fields["f_decided_by"], err)
	}
	if _, err := w.k.Get(testCtx(t), w.sam, id); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("sam reads it: err %v, want ErrNotFound", err)
	}
}

// field: matches people only: bob's assistant reads nothing by the field,
// though bob does.
func TestDecidedBy_TheDecidersAssistantReadsNothing(t *testing.T) {
	w := tdWorld(t)
	ctx := testCtx(t)
	id := w.tdAsk(t, w.ana)
	if err := w.move(t, w.bob, id, "refused", map[string]any{"f_reason": "no"}); err != nil {
		t.Fatalf("bob refuses: %v", err)
	}
	w.takeRole(t, w.bob, "approver")
	if _, err := w.k.Get(ctx, w.bob, id); err != nil {
		t.Errorf("bob, who refused, reads it: %v", err)
	}
	if _, err := w.k.Get(ctx, w.forBob, id); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("bob's assistant reads what bob refused: err %v, want ErrNotFound", err)
	}
}

// mover is the effective user: the triage-bot withdrawing ana's ask for her
// records ana.
func TestDecidedBy_MoverIsTheEffectiveUser(t *testing.T) {
	w := tdWorld(t)
	id := w.tdAsk(t, w.botForAna)
	if err := w.move(t, w.botForAna, id, "withdrawn", nil); err != nil {
		t.Fatalf("the bot withdraws ana's ask: %v", err)
	}
	it, err := w.k.Get(testCtx(t), w.ana, id)
	if err != nil || it.Fields["f_withdrawn_by"] != w.ana.Actor {
		t.Errorf("f_withdrawn_by = %v (err %v), want %s (the user the bot acts for)", it.Fields["f_withdrawn_by"], err, w.ana.Actor)
	}
}
