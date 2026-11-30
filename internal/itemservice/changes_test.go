// Tests for ListChanges (Items mirrored from a workflow, Phase B): the read
// a poller asks, "what that I can read changed since I last asked?".
//
// Acceptance 10: after the last cursor seen, nothing when nothing changed,
// and every change the caller can read when something did. Besides:
//
//   - An empty cursor means "from now": no change, only a cursor.
//   - Each Item comes once, with the commit_seq of its latest change in
//     the window, oldest change first; through policy.Project (a hidden
//     Item is not there, another namespace's never).
//   - No commit is skipped. commit_seq is not a cursor: a write that took
//     a lower number and commits later would be missed by "after S". The
//     cursor is the transaction watermark, so the write still committing
//     is returned by a later call. The test holds a mirror write open after
//     its event is written (the "mirror_applied" test point), commits
//     another write meanwhile, and asks on each side of the commit.
//   - A cursor is bound to its caller; a customer may not ask at all.
package itemservice_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

func (w mirrorWorld) changes(t *testing.T, p item.Principal, after string) itemservice.ListChangesResult {
	t.Helper()
	res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p, After: after})
	if err != nil {
		t.Fatalf("ListChanges(%q) as %s: %v", after, p.Actor, err)
	}
	if res.Next == "" {
		t.Fatalf("ListChanges(%q): no next cursor", after)
	}
	return res
}

func changedIDs(res itemservice.ListChangesResult) []uuid.UUID {
	ids := make([]uuid.UUID, len(res.Changes))
	for i, c := range res.Changes {
		ids[i] = c.Item.ID
	}
	return ids
}

func TestListChanges_FromNow_GivesACursorAndNoChange(t *testing.T) {
	w := newMirrorWorld(t)
	w.mirror(t, w.req(w.forSam, extID(), 1, "received", orderRecord("PO-1", 0, "")))
	if res := w.changes(t, w.forSam, ""); len(res.Changes) != 0 {
		t.Errorf("from now: %d changes, want none (only a cursor)", len(res.Changes))
	}
}

// Acceptance 10, first half.
func TestListChanges_NothingChanged_GivesNothing(t *testing.T) {
	w := newMirrorWorld(t)
	w.mirror(t, w.req(w.forSam, extID(), 1, "received", orderRecord("PO-1", 0, "")))
	cur := w.changes(t, w.forSam, "").Next
	res := w.changes(t, w.forSam, cur)
	if len(res.Changes) != 0 {
		t.Errorf("nothing changed: %d changes, want none", len(res.Changes))
	}
	// Asking again with the new cursor: still nothing.
	if again := w.changes(t, w.forSam, res.Next); len(again.Changes) != 0 {
		t.Errorf("asked again: %d changes, want none", len(again.Changes))
	}
}

// Acceptance 10, second half.
func TestListChanges_GivesEveryChangeTheCallerCanRead(t *testing.T) {
	w := newMirrorWorld(t)
	ctx := testCtx(t)
	cur := w.changes(t, w.sam, "").Next
	ext1, ext2 := extID(), extID()
	a := w.mirror(t, w.req(w.forSam, ext1, 1, "received", orderRecord("A", 0, "")))
	b := w.mirror(t, w.req(w.forSam, ext2, 1, "received", orderRecord("B", 0, "")))
	aAgain := w.mirror(t, w.req(w.forSam, ext1, 2, "picking", orderRecord("A", 2, "")))
	// A case narrowed to ana: sam cannot read it.
	hidden, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.ana, TypeID: "mcase", TypeVersion: 1,
		Narrow: &itemservice.Narrow{Readers: []string{w.ana.Actor}}})
	if err != nil {
		t.Fatalf("create the hidden case: %v", err)
	}
	// Another namespace's change is never there.
	other := newNamespace(t, w.k)
	if _, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: in(person("zed"), other),
		TypeID: "mcase", TypeVersion: 1}); err != nil {
		t.Fatalf("create in another namespace: %v", err)
	}

	res := w.changes(t, w.sam, cur)
	// Oldest change first: b's latest change is older than a's.
	if got, want := changedIDs(res), []uuid.UUID{b.ItemID, a.ItemID}; !slices.Equal(got, want) {
		t.Fatalf("changes = %v, want b then a, each once (%v); not the hidden case %s", got, want, hidden.ItemID)
	}
	for _, c := range res.Changes {
		want := b.CommitSeq
		if c.Item.ID == a.ItemID {
			want = aAgain.CommitSeq
		}
		if c.CommitSeq != want {
			t.Errorf("%s: commit_seq %d, want its latest, %d", c.Item.ID, c.CommitSeq, want)
		}
	}
	if a := res.Changes[1].Item; a.State != "picking" || a.Mirror == nil || a.Mirror.SourceSeq != 2 {
		t.Errorf("a as returned: %s, mirror %+v; want the Item as it is now", a.State, a.Mirror)
	}
	// ana sees her case.
	if anas := w.changes(t, w.ana, w.changes(t, w.ana, "").Next); len(anas.Changes) != 0 {
		t.Errorf("ana from now: %d changes, want none", len(anas.Changes))
	}
}

func TestListChanges_AWriteStillCommitting_IsNotSkipped(t *testing.T) {
	w := newMirrorWorld(t)
	cur := w.changes(t, w.sam, "").Next
	slowExt := extID()

	// The slow write stops after its event is written, uncommitted, until
	// it is let go. Only that write: it is the one with slowExt.
	reached, release := make(chan struct{}), make(chan struct{})
	type slowKey struct{}
	restore := itemservice.SetTestHook(func(ctx context.Context, _ pgx.Tx, point string) error {
		if point == "mirror_applied" && ctx.Value(slowKey{}) != nil {
			close(reached)
			<-release
		}
		return nil
	})
	defer restore()
	slowDone := make(chan itemservice.WriteResult, 1)
	go func() {
		ctx := context.WithValue(context.Background(), slowKey{}, true)
		res, err := w.k.Mirror(ctx, w.req(w.forSam, slowExt, 1, "received", orderRecord("SLOW", 0, "")))
		if err != nil {
			t.Errorf("the slow write: %v", err)
		}
		slowDone <- res
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the slow write never reached mirror_applied")
	}
	// Meanwhile a quick write commits, with a later commit_seq.
	quick := w.mirror(t, w.req(w.forSam, extID(), 1, "received", orderRecord("QUICK", 0, "")))
	first := w.changes(t, w.sam, cur)

	close(release)
	slow := <-slowDone
	if slow.CommitSeq >= quick.CommitSeq {
		t.Fatalf("test bug: the slow write's commit_seq %d is not below the quick one's %d", slow.CommitSeq, quick.CommitSeq)
	}
	second := w.changes(t, w.sam, first.Next)

	seen := map[uuid.UUID]int{}
	for _, id := range append(changedIDs(first), changedIDs(second)...) {
		seen[id]++
	}
	if seen[slow.ItemID] != 1 || seen[quick.ItemID] != 1 {
		t.Errorf("across the two calls: slow seen %d times, quick %d; want each exactly once (a commit_seq cursor misses the slow one)",
			seen[slow.ItemID], seen[quick.ItemID])
	}
	// While the slow write was open, nothing after it was given: the
	// watermark holds the window there.
	if slices.Contains(changedIDs(first), quick.ItemID) {
		t.Errorf("the quick write came before the slow one committed; the cursor would then pass the slow one")
	}
}

func TestListChanges_ACursorIsTheCallers(t *testing.T) {
	w := newMirrorWorld(t)
	cur := w.changes(t, w.sam, "").Next
	if _, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.ana, After: cur}); !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("sam's cursor sent by ana: err = %v, want ErrInvalid", err)
	}
	if _, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.sam, After: "not-a-cursor"}); !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("a cursor this server never made: err = %v, want ErrInvalid", err)
	}
}

func TestListChanges_ACustomerMayNotAsk(t *testing.T) {
	w := newMirrorWorld(t)
	kim := in(item.Principal{Actor: "customer:kim-" + uuid.NewString()[:6]}, w.ns)
	if _, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: kim}); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("a customer: err = %v, want ErrForbidden", err)
	}
}
