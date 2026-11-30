// Tests for ListChanges as the way a workflow hears a person decide
// (Items mirrored from a workflow, Phase M): mine, skip_own and wait. The
// kernel pushes nothing: the workflow's follower asks, from the cursor it
// keeps, for its own Items that someone else changed.
//
// Acceptance 8, negative first:
//
//   - mine and skip_own: the assistant's own writes and moves give
//     nothing;
//   - mine: an Item someone else created is not the assistant's; the same
//     agent acting for another user sees none of the first user's;
//   - a wait above MaxChangesWait is refused.
//
// Acceptance 10:
//
//   - an approver's move gives the Item once, as it is now;
//   - a timer's move counts (the kernel's own changes are not the
//     caller's);
//   - with a wait, the call answers as soon as a change commits, and
//     empty once the wait is over when none does.
package itemservice_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// follow is what the follower asks: its own Items, others' changes.
func (w mixedWorld) follow(t *testing.T, p item.Principal, after string, wait time.Duration) itemservice.ListChangesResult {
	t.Helper()
	res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p, After: after,
		Mine: true, SkipOwn: true, Wait: wait})
	if err != nil {
		t.Fatalf("ListChanges as %s: %v", p.Actor, err)
	}
	if res.Next == "" {
		t.Fatalf("ListChanges: no next cursor")
	}
	return res
}

func ids(res itemservice.ListChangesResult) []uuid.UUID {
	out := make([]uuid.UUID, len(res.Changes))
	for i, c := range res.Changes {
		out[i] = c.Item.ID
	}
	return out
}

// --- 8 ---

func TestFollow_TheAssistantsOwnWrites_GiveNothing(t *testing.T) {
	w := newMixedWorld(t)
	cur := w.follow(t, w.forSam, "", 0).Next
	id := w.order(t, 900)
	if err := w.move(t, w.forSam, id, "review", nil); err != nil {
		t.Fatalf("the assistant's move: %v", err)
	}
	if _, err := w.k.Mirror(testCtx(t), w.rreq(w.forSam, w.get(t, id).Mirror.ExternalID, 2, reviewRecord("PO-1", 950, "post"))); err != nil {
		t.Fatalf("the mirror write: %v", err)
	}
	if res := w.follow(t, w.forSam, cur, 0); len(res.Changes) != 0 {
		t.Errorf("after its own writes: %v, want nothing", ids(res))
	}
}

func TestFollow_Mine_LeavesOutItemsOthersCreated(t *testing.T) {
	w := newMixedWorld(t)
	registerFromFile(t, w.k, "ticket.v1.yaml")
	cur := w.follow(t, w.forSam, "", 0).Next
	// sam creates a ticket himself, and bob edits it: not the assistant's.
	tk := createIn(t, w.k, w.sam, map[string]any{"f_title": "mine, not the assistant's"}, nil)
	if _, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: tk,
		Fields: map[string]any{"f_title": "edited"}}); err != nil {
		t.Fatalf("bob edits the ticket: %v", err)
	}
	if res := w.follow(t, w.forSam, cur, 0); slices.Contains(ids(res), tk) {
		t.Errorf("the ticket sam created is in the assistant's changes: %v", ids(res))
	}
}

func TestFollow_TheSameAgentForAnotherUser_SeesNoneOfTheFirsts(t *testing.T) {
	w := newMixedWorld(t)
	cur := w.follow(t, w.forAna, "", 0).Next
	id := w.inReview(t)
	if err := w.move(t, w.bob, id, "picking", nil); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	if res := w.follow(t, w.forAna, cur, 0); slices.Contains(ids(res), id) {
		t.Errorf("the assistant for ana hears of sam's order: %v", ids(res))
	}
}

func TestFollow_AWaitAboveTheMost_IsRefused(t *testing.T) {
	w := newMixedWorld(t)
	_, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.forSam, Mine: true, SkipOwn: true,
		Wait: itemservice.MaxChangesWait + time.Second})
	var ie *itemservice.InvalidError
	if !errors.As(err, &ie) || ie.Path != "wait_seconds" {
		t.Errorf("a wait of %v: err = %v, want InvalidError at wait_seconds", itemservice.MaxChangesWait+time.Second, err)
	}
	if itemservice.MaxChangesWait != 30*time.Second {
		t.Errorf("MaxChangesWait = %v, want 30s", itemservice.MaxChangesWait)
	}
}

// --- 10 ---

func TestFollow_AnApproversMove_GivesTheItemOnce(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	cur := w.follow(t, w.forSam, "", 0).Next
	if err := w.move(t, w.bob, id, "picking", nil); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	// The assistant moves on after: the window has bob's change and its own.
	if err := w.move(t, w.forSam, id, "shipped", nil); err != nil {
		t.Fatalf("the assistant ships: %v", err)
	}
	res := w.follow(t, w.forSam, cur, 0)
	if !slices.Equal(ids(res), []uuid.UUID{id}) {
		t.Fatalf("changes = %v, want the order once", ids(res))
	}
	if res.Changes[0].Item.State != "shipped" {
		t.Errorf("the change shows %s, want the Item as it is now (shipped)", res.Changes[0].Item.State)
	}
	if again := w.follow(t, w.forSam, res.Next, 0); len(again.Changes) != 0 {
		t.Errorf("asked again: %v, want nothing", ids(again))
	}
}

func TestFollow_ATimersMove_Counts(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	cur := w.follow(t, w.forSam, "", 0).Next
	it := w.get(t, id)
	if _, err := w.k.Internal().Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: newKey(), Principal: item.Principal{Actor: "system:timer"}, ItemID: id, ToState: "expired",
		Attribution: item.Attribution{OriginatingHook: "timer:order_review@v1:review",
			CausationID: uuidSeq(id, it.ItemSeq), Hop: 1},
	}); err != nil {
		t.Fatalf("the timer's move: %v", err)
	}
	if res := w.follow(t, w.forSam, cur, 0); !slices.Equal(ids(res), []uuid.UUID{id}) {
		t.Errorf("after the timer: %v, want the order", ids(res))
	}
}

func TestFollow_AWait_AnswersWhenAChangeCommits(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	cur := w.follow(t, w.forSam, "", 0).Next
	type answer struct {
		res itemservice.ListChangesResult
		err error
		at  time.Duration
	}
	got := make(chan answer, 1)
	start := time.Now()
	// A goroutine is Go's lightweight thread; the channel hands its answer
	// back, as a Future would in Java.
	go func() {
		res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.forSam, After: cur,
			Mine: true, SkipOwn: true, Wait: 10 * time.Second})
		got <- answer{res, err, time.Since(start)}
	}()
	time.Sleep(500 * time.Millisecond)
	if err := w.move(t, w.bob, id, "picking", nil); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	a := <-got
	if a.err != nil {
		t.Fatalf("ListChanges: %v", a.err)
	}
	if !slices.Equal(ids(a.res), []uuid.UUID{id}) {
		t.Errorf("changes = %v, want the order", ids(a.res))
	}
	if a.at < 400*time.Millisecond || a.at > 5*time.Second {
		t.Errorf("answered after %v, want soon after the approval (about 0.5s), well before the 10s wait", a.at)
	}
}

func TestFollow_AWait_WithNoChange_AnswersEmptyAtItsEnd(t *testing.T) {
	w := newMixedWorld(t)
	w.order(t, 900)
	cur := w.follow(t, w.forSam, "", 0).Next
	start := time.Now()
	res := w.follow(t, w.forSam, cur, 2*time.Second)
	took := time.Since(start)
	if len(res.Changes) != 0 {
		t.Errorf("changes = %v, want none", ids(res))
	}
	if took < 1800*time.Millisecond || took > 6*time.Second {
		t.Errorf("answered after %v, want about the 2s wait", took)
	}
}

// uuidSeq is a timer's causation ID: the Item and the item_seq it read.
func uuidSeq(id uuid.UUID, seq int64) string { return fmt.Sprintf("%s:%d", id, seq) }
