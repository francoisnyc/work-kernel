// Tests for a mixed mirrored Item in the item service (Items mirrored from
// a workflow, Phase M). order_review@1 of types/: the assistant, acting for
// the person it works for, owns the order's record (f_reference, f_total,
// f_carrier) and moves the Item only by the moves whose allowed is mirror;
// an approver decides the review under the Type's rules and writes
// f_reason; the state is the Type's.
//
// The acceptance list, negative tests first:
//
//  2. MirrorItem with a field it does not own, or with a state where the
//     Type owns the state, is refused and writes nothing.
//  3. UpdateItem: a person naming an owned field is refused (the field is
//     not theirs); the assistant's session writes no field; readers and
//     placement stay closed.
//  4. TransitionItem: the assistant may not make a people's move; a
//     person may not make a mirror move; the same agent acting for
//     another user may not move the first user's Item.
//  5. The person the order is for may not approve it, nor the assistant
//     acting for them (except: [creator]).
//  6. The workflow's late move after a person decided is refused and
//     writes nothing.
//  7. A person's move with an etag read before a mirror write is stale.
//  9. A mirror write leaves the approver's f_reason alone.
//  12. What works: the assistant's mirror moves, the approver's decision,
//     the people's field, the timer's expiry; and history shows the
//     assistant for its user, and the approver.
//
// (1, the load checks, is typedef's; 8 and 10, ListChanges, are
// changes_mixed_test.go's; 11, the sample, is examples/mirror's.)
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

type mixedWorld struct {
	k  *itemservice.Service
	ns string
	// sam is the person the orders are for (an approver too, so that
	// except: [creator] is what refuses him); bob an approver; ana a
	// colleague. forSam and forAna: the assistant acting for each, in
	// sessions their own credentials started.
	sam, bob, ana  item.Principal
	forSam, forAna item.Principal
}

func newMixedWorld(t *testing.T) mixedWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerFromFile(t, k, "order_review.v1.yaml")
	ns := newNamespace(t, k)
	w := mixedWorld{k: k, ns: ns, sam: in(person("sam"), ns), bob: in(person("bob"), ns), ana: in(person("ana"), ns)}
	grantRoleIn(t, ns, w.sam, "approver")
	grantRoleIn(t, ns, w.bob, "approver")
	w.forSam, _ = exchange(t, k, assistant, w.sam)
	w.forAna, _ = exchange(t, k, assistant, w.ana)
	return w
}

func reviewRecord(ref string, total int, carrier string) map[string]any {
	f := map[string]any{"f_reference": ref}
	if total != 0 {
		f["f_total"] = total
	}
	if carrier != "" {
		f["f_carrier"] = carrier
	}
	return f
}

// rreq is a MirrorItem write of an order_review: no state, the Type's.
func (w mixedWorld) rreq(p item.Principal, ext string, seq int64, fields map[string]any) itemservice.MirrorRequest {
	return itemservice.MirrorRequest{IdempotencyKey: newKey(), Principal: p, TypeID: "order_review", TypeVersion: 1,
		ExternalID: ext, SourceSeq: seq, Fields: fields}
}

// order mirrors a new order for sam and returns its ID.
func (w mixedWorld) order(t *testing.T, total int) uuid.UUID {
	t.Helper()
	res, err := w.k.Mirror(testCtx(t), w.rreq(w.forSam, extID(), 1, reviewRecord("PO-1", total, "post")))
	if err != nil {
		t.Fatalf("the first mirror write: %v", err)
	}
	return res.ItemID
}

func (w mixedWorld) move(t *testing.T, p item.Principal, id uuid.UUID, to string, fields map[string]any) error {
	t.Helper()
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: newKey(), Principal: p, ItemID: id, ToState: to, Fields: fields})
	return err
}

// inReview mirrors an order and has the assistant move it to review.
func (w mixedWorld) inReview(t *testing.T) uuid.UUID {
	t.Helper()
	id := w.order(t, 900)
	if err := w.move(t, w.forSam, id, "review", nil); err != nil {
		t.Fatalf("the assistant's move to review: %v", err)
	}
	return id
}

func (w mixedWorld) get(t *testing.T, id uuid.UUID) item.Item {
	t.Helper()
	it, err := w.k.Get(testCtx(t), w.bob, id)
	if err != nil {
		t.Fatalf("Get as bob: %v", err)
	}
	return it
}

// --- 2. MirrorItem on a mixed Type ---

func TestMixed_MirrorItem_AFieldItDoesNotOwn_IsRefused(t *testing.T) {
	w := newMixedWorld(t)
	ext := extID()
	f := reviewRecord("PO-1", 900, "post")
	f["f_reason"] = "I decide this myself"
	_, err := w.k.Mirror(testCtx(t), w.rreq(w.forSam, ext, 1, f))
	var ie *itemservice.InvalidError
	if !errors.As(err, &ie) || ie.Field != "f_reason" {
		t.Errorf("a record with the approver's field: err = %v, want InvalidError on f_reason", err)
	}
	if n := countExternal(t, w.ns, ext); n != 0 {
		t.Errorf("Items with the external ID = %d, want 0: a refused write writes nothing", n)
	}
	// On a later write too, and the Item keeps its record.
	id := w.order(t, 900)
	before := w.get(t, id)
	_, err = w.k.Mirror(testCtx(t), w.rreq(w.forSam, before.Mirror.ExternalID, 2, f))
	if !errors.As(err, &ie) || ie.Field != "f_reason" {
		t.Errorf("a later record with the approver's field: err = %v, want InvalidError on f_reason", err)
	}
	if after := w.get(t, id); after.ItemSeq != before.ItemSeq {
		t.Errorf("item_seq %d -> %d, want unchanged", before.ItemSeq, after.ItemSeq)
	}
}

func TestMixed_MirrorItem_AState_WhereTheTypeOwnsIt_IsRefused(t *testing.T) {
	w := newMixedWorld(t)
	ext := extID()
	r := w.rreq(w.forSam, ext, 1, reviewRecord("PO-1", 900, "post"))
	r.State = "picking"
	_, err := w.k.Mirror(testCtx(t), r)
	var ie *itemservice.InvalidError
	if !errors.As(err, &ie) || ie.Path != "state" {
		t.Errorf("a state sent: err = %v, want InvalidError at state", err)
	}
	if n := countExternal(t, w.ns, ext); n != 0 {
		t.Errorf("Items with the external ID = %d, want 0", n)
	}
}

func countExternal(t *testing.T, ns, ext string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(testCtx(t), `select count(*) from items where namespace_id = $1 and mirror_external_id = $2`,
		ns, ext).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// --- 3. UpdateItem ---

func TestMixed_UpdateItem_APersonNamingAnOwnedField_IsRefused(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	for _, p := range []item.Principal{w.sam, w.bob} {
		_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
			Fields: map[string]any{"f_total": 1}})
		var nw *itemservice.FieldNotWritableError
		if !errors.As(err, &nw) || !slices.Contains(nw.Fields, "f_total") {
			t.Errorf("%s writes f_total: err = %v, want FieldNotWritableError naming f_total (the mirror's)", p.Actor, err)
		}
	}
	if it := w.get(t, id); fmt.Sprint(it.Fields["f_total"]) != "900" {
		t.Errorf("f_total = %v, want 900", it.Fields["f_total"])
	}
}

func TestMixed_UpdateItem_TheAssistantsSession_WritesNoField(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	for _, f := range []string{"f_reason", "f_total"} {
		_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.forSam, ItemID: id,
			Fields: map[string]any{f: "x"}})
		if !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("the assistant writes %s by UpdateItem: err = %v, want ErrForbidden", f, err)
		}
	}
}

func TestMixed_UpdateItem_ReadersAndPlacement_StayClosed(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: id,
		Move: &itemservice.Move{To: nil}})
	if !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("bob moves the order: err = %v, want ErrForbidden", err)
	}
	_, err = w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: id,
		Policy: &itemservice.PolicyPatch{Readers: []string{w.bob.Actor}}})
	if !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("bob narrows the order: err = %v, want ErrForbidden", err)
	}
}

func TestMixed_UpdateItem_APeoplesField_IsWritten(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	if _, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: id,
		Fields: map[string]any{"f_reason": "needs a second look"}}); err != nil {
		t.Fatalf("bob writes f_reason: %v", err)
	}
	if it := w.get(t, id); it.Fields["f_reason"] != "needs a second look" {
		t.Errorf("f_reason = %v", it.Fields["f_reason"])
	}
}

// --- 4. TransitionItem ---

func TestMixed_TheAssistant_MayNotMakeAPeoplesMove(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	for _, to := range []string{"picking", "rejected", "expired"} {
		if err := w.move(t, w.forSam, id, to, map[string]any{}); !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("the assistant moves review -> %s: err = %v, want ErrForbidden", to, err)
		}
	}
	if it := w.get(t, id); it.State != "review" {
		t.Errorf("state = %s, want review", it.State)
	}
}

func TestMixed_APerson_MayNotMakeAMirrorMove(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	for _, p := range []item.Principal{w.sam, w.bob} {
		if err := w.move(t, p, id, "review", nil); !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("%s makes the mirror's move to review: err = %v, want ErrForbidden", p.Actor, err)
		}
	}
	if it := w.get(t, id); it.State != "received" {
		t.Errorf("state = %s, want received", it.State)
	}
}

func TestMixed_TheSameAgentForAnotherUser_MayNotMoveIt(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	err := w.move(t, w.forAna, id, "review", nil)
	if !errors.Is(err, itemservice.ErrForbidden) && !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("the assistant for ana moves sam's order: err = %v, want ErrForbidden or ErrNotFound", err)
	}
	if it := w.get(t, id); it.State != "received" {
		t.Errorf("state = %s, want received", it.State)
	}
}

func TestMixed_ASessionFromTheAgentsOwnToken_MayNotMakeAMirrorMove(t *testing.T) {
	// Only a session the user's own credential started acts as the mirror.
	w := newMixedWorld(t)
	id := w.order(t, 900)
	own := agentTokenSession(t, w.k, assistant, w.sam)
	if err := w.move(t, own, id, "review", nil); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the assistant's own-token session moves the order: err = %v, want ErrForbidden", err)
	}
}

// --- 5. Separation of duties ---

func TestMixed_ThePersonItIsFor_MayNotApproveIt_NorTheirAssistant(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	for _, p := range []item.Principal{w.sam, w.forSam} {
		if err := w.move(t, p, id, "picking", nil); !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("%s (for %q) approves sam's order: err = %v, want ErrForbidden", p.Actor, p.OnBehalfOf, err)
		}
	}
	if it := w.get(t, id); it.State != "review" {
		t.Errorf("state = %s, want review", it.State)
	}
}

// --- 6. A late move ---

func TestMixed_TheWorkflowsLateMove_AfterAPersonDecided_IsRefused(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	if err := w.move(t, w.bob, id, "rejected", map[string]any{"f_reason": "over budget"}); err != nil {
		t.Fatalf("bob rejects: %v", err)
	}
	before := w.get(t, id)
	// The workflow had not heard yet: it ships what it thinks is picking.
	err := w.move(t, w.forSam, id, "shipped", nil)
	if err == nil {
		t.Fatalf("the assistant's late move after a rejection: applied, want refused")
	}
	if !errors.Is(err, itemservice.ErrRejected) {
		t.Errorf("the late move: err = %v, want ErrRejected (no such move from rejected)", err)
	}
	if after := w.get(t, id); after.State != "rejected" || after.ItemSeq != before.ItemSeq {
		t.Errorf("after the late move: %s at item_seq %d, want rejected at %d", after.State, after.ItemSeq, before.ItemSeq)
	}
}

// --- 7. The etag ---

func TestMixed_AnApprovalReadBeforeAMirrorWrite_IsStale(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	read := w.get(t, id)
	// The workflow raises the total after bob read it.
	if _, err := w.k.Mirror(testCtx(t), w.rreq(w.forSam, read.Mirror.ExternalID, 2, reviewRecord("PO-1", 5000, "post"))); err != nil {
		t.Fatalf("the mirror write: %v", err)
	}
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: id,
		ToState: "picking", ExpectedContentSeq: read.ContentSeq})
	if !errors.Is(err, itemservice.ErrStale) {
		t.Errorf("bob approves what he read before the total changed: err = %v, want ErrStale", err)
	}
	if it := w.get(t, id); it.State != "review" {
		t.Errorf("state = %s, want review", it.State)
	}
}

// --- 9. The approver's field survives the mirror ---

func TestMixed_AMirrorWrite_LeavesThePeoplesFieldAlone(t *testing.T) {
	w := newMixedWorld(t)
	id := w.order(t, 900)
	if _, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.bob, ItemID: id,
		Fields: map[string]any{"f_reason": "checked the supplier"}}); err != nil {
		t.Fatalf("bob writes f_reason: %v", err)
	}
	ext := w.get(t, id).Mirror.ExternalID
	// The record leaves out f_total (cleared) and f_reason (not its own).
	res, err := w.k.Mirror(testCtx(t), w.rreq(w.forSam, ext, 2, reviewRecord("PO-1", 0, "courier")))
	if err != nil {
		t.Fatalf("the mirror write: %v", err)
	}
	if res.Outcome != lifecycle.MirrorApplied {
		t.Errorf("outcome = %s, want applied", res.Outcome)
	}
	it := w.get(t, id)
	if it.Fields["f_reason"] != "checked the supplier" {
		t.Errorf("f_reason = %v, want the approver's text kept", it.Fields["f_reason"])
	}
	if _, ok := it.Fields["f_total"]; ok || it.Fields["f_carrier"] != "courier" {
		t.Errorf("fields = %v, want f_total cleared and f_carrier courier", it.Fields)
	}
	if it.State != "received" {
		t.Errorf("state = %s, want received: a mirror write keeps the Type's state", it.State)
	}
	evs := mirrorEvents(t, id)
	last := evs[len(evs)-1].payload
	if cl := fmt.Sprint(last["cleared_field_ids"]); cl != "[f_total]" {
		t.Errorf("cleared_field_ids = %s, want [f_total]", cl)
	}
	if _, ok := last["to"]; ok {
		t.Errorf("the mirrored event has to = %v: the state did not change", last["to"])
	}
}

// --- 12. What works, and its history ---

func TestMixed_TheWholeReview_AndItsHistory(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	if err := w.move(t, w.bob, id, "picking", nil); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	if err := w.move(t, w.forSam, id, "shipped", nil); err != nil {
		t.Fatalf("the assistant ships: %v", err)
	}
	if it := w.get(t, id); it.State != "shipped" {
		t.Errorf("state = %s, want shipped", it.State)
	}
	type who struct{ op, actor, obo string }
	var got []who
	for _, e := range mirrorEvents(t, id) {
		got = append(got, who{e.op, e.actor, e.obo})
	}
	want := []who{
		{"create", assistant, w.sam.Actor},
		{"transition", assistant, w.sam.Actor},
		{"transition", w.bob.Actor, ""},
		{"transition", assistant, w.sam.Actor},
	}
	if !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

func TestMixed_ARejection_GivesTheReason(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	if err := w.move(t, w.bob, id, "rejected", map[string]any{"f_reason": "over budget"}); err != nil {
		t.Fatalf("bob rejects with a reason: %v", err)
	}
	if it := w.get(t, id); it.State != "rejected" || it.Fields["f_reason"] != "over budget" {
		t.Errorf("Item = %s with %v, want rejected with the reason", it.State, it.Fields)
	}
}

func TestMixed_NobodyDecides_TheTimerExpiresIt(t *testing.T) {
	w := newMixedWorld(t)
	id := w.inReview(t)
	it := w.get(t, id)
	_, err := w.k.Internal().Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: newKey(), Principal: item.Principal{Actor: "system:timer"}, ItemID: id, ToState: "expired",
		Attribution: item.Attribution{OriginatingHook: "timer:order_review@v1:review",
			CausationID: fmt.Sprintf("%s:%d", id, it.ItemSeq), Hop: 1},
	})
	if err != nil {
		t.Fatalf("the timer's move: %v", err)
	}
	if it := w.get(t, id); it.State != "expired" {
		t.Errorf("state = %s, want expired", it.State)
	}
}

func TestMixed_TheAssistantsMoves_AreRetriedOnce(t *testing.T) {
	// The request_id makes a retried activity one move.
	w := newMixedWorld(t)
	id := w.order(t, 900)
	key := newKey()
	for range 2 {
		if _, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: key, Principal: w.forSam,
			ItemID: id, ToState: "review"}); err != nil {
			t.Fatalf("the assistant's move to review: %v", err)
		}
	}
	if n := len(mirrorEvents(t, id)); n != 2 {
		t.Errorf("events = %d, want 2 (the create and one move)", n)
	}
}
