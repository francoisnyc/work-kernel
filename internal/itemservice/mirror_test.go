// Tests for MirrorItem in the item service (Items mirrored from a workflow,
// Phase B; docs/plans/mirror-from-a-workflow.md). order_case@1 of types/
// is kept by agent:assistant, acting for the person it works for, in a
// session started with that person's own credential (the token exchange).
//
// The acceptance list, negative tests first:
//
//  1. A write older than (or as old as) the last applied is SUPERSEDED,
//     writes nothing, and the Item keeps the newer record.
//  2. The same request_id twice gives the first answer, one event.
//  3. A replace clears an owned field the record leaves out.
//  4. Any principal but the Type's mirror is refused, on every door.
//  6. Two first writes for one external_id at once create one Item.
//  7. A case whose guard waits on a mirrored child moves when the mirror
//     sets the child shipped (a reaction across the mirror).
//  8. History shows the agent and the user it acted for, and each
//     source_seq.
//  9. The same agent acting for another user gets an Item of its own, and
//     writes nothing of the first user's; a session the agent's own token
//     started is refused for a Type the agent mirrors.
//
// (5, the load checks, is typedef's; 10, ListChanges, is changes_test.go.)
// Then the write itself: one transaction, Item row, event and outbox, the
// row locked; the first write a create marked mirror, every later applied
// one a mirrored event; no external ID in any payload; the state set
// outside any transition; the token exchange.
package itemservice_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
)

// assistant is order_case@1's mirror.by (and the test Types' below).
const assistant = "agent:assistant"

// A case that waits on its mirrored orders, and an order that nudges it
// when it ships (acceptance 7). The order is mirrored; its own reaction
// moves its container, which judges it by its own guard.
const mCaseSrc = `
id: mcase
version: 1
initial_state: waiting
states:
  - {id: waiting, category: waiting}
  - {id: ready, category: active}
  - {id: done, category: done}
transitions:
  - {from: waiting, to: ready, guard: 'children.morder.all(c, c.state == "shipped")'}
  - {from: ready, to: done}
accepts_reactions:
  'morder:nudge': {moves: [ready]}
`

const mOrderSrc = `
id: morder
version: 1
initial_state: received
fields:
  - {id: f_reference, type: string}
states:
  - {id: received, category: waiting}
  - {id: picking, category: active}
  - {id: shipped, category: done}
mirror: {by: agent:assistant, state: true, owns: all}
reactions:
  - {id: nudge, kind: move, on: enter, state: shipped, to: ready, on_guard: skip, target: container, target_from: [waiting]}
`

var mirrorPowers = []string{item.PowerRead, item.PowerCreate, item.PowerEditFields, item.PowerTransitionAll}

type mirrorWorld struct {
	k  *itemservice.Service
	ns string
	// sam and ana are people in ns; forSam and forAna the assistant acting
	// for each, in sessions their own credentials started.
	sam, ana       item.Principal
	forSam, forAna item.Principal
}

func newMirrorWorld(t *testing.T) mirrorWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerFromFile(t, k, "order_case.v1.yaml")
	registerInline(t, k, mCaseSrc)
	registerInline(t, k, mOrderSrc)
	ns := newNamespace(t, k)
	w := mirrorWorld{k: k, ns: ns, sam: in(person("sam"), ns), ana: in(person("ana"), ns)}
	w.forSam, _ = exchange(t, k, assistant, w.sam)
	w.forAna, _ = exchange(t, k, assistant, w.ana)
	return w
}

// exchange starts a session for agent acting for user, as the token
// exchange does: the user's credential started it, and the session's
// bearer token is one only its hash is stored of. It returns the agent's
// principal and the token.
func exchange(t *testing.T, k *itemservice.Service, agent string, user item.Principal) (item.Principal, string) {
	t.Helper()
	token := "pst_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	sum := sha256.Sum256([]byte(token))
	p := item.Principal{Actor: agent, OnBehalfOf: user.Actor, Namespace: user.Namespace}
	all := []uuid.UUID{uuid.Nil}
	id, err := k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
		Principal: p, Scopes: all, Powers: mirrorPowers,
		Grant: &itemservice.Grant{Scopes: all, Powers: mirrorPowers}, TokenHash: sum[:],
	})
	if err != nil {
		t.Fatalf("token exchange for %s acting for %s: %v", agent, user.Actor, err)
	}
	p.AgentSession = id
	return p, token
}

// agentTokenSession starts a session the way an agent that runs as a
// server does: with its own token, no exchange.
func agentTokenSession(t *testing.T, k *itemservice.Service, agent string, user item.Principal) item.Principal {
	t.Helper()
	p := item.Principal{Actor: agent, OnBehalfOf: user.Actor, Namespace: user.Namespace}
	all := []uuid.UUID{uuid.Nil}
	id, err := k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
		Principal: p, Scopes: all, Powers: mirrorPowers, Grant: &itemservice.Grant{Scopes: all, Powers: mirrorPowers},
	})
	if err != nil {
		t.Fatalf("session from %s's own token: %v", agent, err)
	}
	p.AgentSession = id
	return p
}

func orderRecord(ref string, lines int, carrier string) map[string]any {
	f := map[string]any{}
	if ref != "" {
		f["f_reference"] = ref
	}
	if lines != 0 {
		f["f_lines"] = lines
	}
	if carrier != "" {
		f["f_carrier"] = carrier
	}
	return f
}

func (w mirrorWorld) req(p item.Principal, ext string, seq int64, state string, fields map[string]any) itemservice.MirrorRequest {
	return itemservice.MirrorRequest{IdempotencyKey: newKey(), Principal: p, TypeID: "order_case", TypeVersion: 1,
		ExternalID: ext, SourceSeq: seq, State: state, Fields: fields}
}

func (w mirrorWorld) mirror(t *testing.T, r itemservice.MirrorRequest) itemservice.WriteResult {
	t.Helper()
	res, err := w.k.Mirror(testCtx(t), r)
	if err != nil {
		t.Fatalf("Mirror(%s seq %d): %v", r.ExternalID, r.SourceSeq, err)
	}
	return res
}

func extID() string { return "order-" + uuid.NewString()[:8] }

// mEvent is one stored event, as the tests read it.
type mEvent struct {
	seq, commit    int64
	op, actor, obo string
	payload        map[string]any
	rawPayload     string
}

func mirrorEvents(t *testing.T, id uuid.UUID) []mEvent {
	t.Helper()
	rows, err := pool.Query(testCtx(t),
		`select item_seq, commit_seq, op, actor, coalesce(on_behalf_of, ''), coalesce(payload::text, '{}')
		   from item_events where item_id = $1 order by item_seq`, id)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	defer rows.Close()
	var out []mEvent
	for rows.Next() {
		var e mEvent
		if err := rows.Scan(&e.seq, &e.commit, &e.op, &e.actor, &e.obo, &e.rawPayload); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		if err := json.Unmarshal([]byte(e.rawPayload), &e.payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read events: %v", err)
	}
	return out
}

func sameFields(got, want map[string]any) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

// --- The write ---

func TestMirror_TheFirstWrite_CreatesTheItem_BoundToItsUser(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	res := w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 2, "post")))
	if res.Outcome != lifecycle.MirrorApplied || res.ItemSeq != 1 || res.CommitSeq == 0 || res.ItemID == uuid.Nil {
		t.Fatalf("result = %+v, want applied, item_seq 1, a commit_seq", res)
	}
	it, err := w.k.Get(testCtx(t), w.sam, res.ItemID)
	if err != nil {
		t.Fatalf("Get as sam: %v", err)
	}
	if it.TypeID != "order_case" || it.TypeVersion != 1 || it.State != "received" ||
		!sameFields(it.Fields, orderRecord("PO-1", 2, "post")) {
		t.Errorf("Item = %s@%d in %s with %v, want order_case@1 in received with the record", it.TypeID, it.TypeVersion, it.State, it.Fields)
	}
	if it.CreatedBy != assistant || it.CreatedOnBehalfOf != w.sam.Actor {
		t.Errorf("created by %s for %s, want %s for %s", it.CreatedBy, it.CreatedOnBehalfOf, assistant, w.sam.Actor)
	}
	if it.Mirror == nil || *it.Mirror != (item.Mirror{Writer: assistant, ExternalID: ext, SourceSeq: 1}) {
		t.Errorf("Mirror = %+v, want {%s %s 1}", it.Mirror, assistant, ext)
	}
	evs := mirrorEvents(t, res.ItemID)
	if len(evs) != 1 || evs[0].op != "create" || evs[0].actor != assistant || evs[0].obo != w.sam.Actor ||
		evs[0].payload["mirror"] != true || fmt.Sprint(evs[0].payload["source_seq"]) != "1" {
		t.Errorf("events = %+v, want one create by the assistant for sam, marked mirror, with source_seq 1", evs)
	}
	if strings.Contains(evs[0].rawPayload, ext) {
		t.Errorf("the create's payload names the external ID (it may be personal data): %s", evs[0].rawPayload)
	}
}

func TestMirror_ANewerWrite_ReplacesTheRecord_AndSetsTheState(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	first := w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 2, "")))
	before, err := w.k.Get(testCtx(t), w.sam, first.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	time.Sleep(5 * time.Millisecond) // the entry time must be seen to move
	// received -> shipped: the Type has no transition at all.
	res := w.mirror(t, w.req(w.forSam, ext, 4, "shipped", orderRecord("PO-1", 3, "courier")))
	if res.Outcome != lifecycle.MirrorApplied || res.ItemID != first.ItemID || res.ItemSeq != 2 || res.CommitSeq == first.CommitSeq {
		t.Fatalf("result = %+v, want applied on the same Item at item_seq 2, a new commit_seq", res)
	}
	it, err := w.k.Get(testCtx(t), w.sam, res.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if it.State != "shipped" || !sameFields(it.Fields, orderRecord("PO-1", 3, "courier")) || it.Mirror == nil || it.Mirror.SourceSeq != 4 {
		t.Errorf("Item in %s with %v, mirror %+v; want shipped, the new record, source_seq 4", it.State, it.Fields, it.Mirror)
	}
	if !it.StateEnteredAt.After(before.StateEnteredAt) || it.StateActor != assistant || it.StateActorOnBehalfOf != w.sam.Actor {
		t.Errorf("entered %v (was %v) by %s for %s; want later, by the assistant for sam",
			it.StateEnteredAt, before.StateEnteredAt, it.StateActor, it.StateActorOnBehalfOf)
	}
	if it.ContentSeq != before.ContentSeq+1 {
		t.Errorf("content_seq = %d, want %d: a mirror write changes the etag", it.ContentSeq, before.ContentSeq+1)
	}
	evs := mirrorEvents(t, res.ItemID)
	e := evs[len(evs)-1]
	if e.op != lifecycle.OpMirrored || e.payload["from"] != "received" || e.payload["to"] != "shipped" ||
		e.payload["state"] != "shipped" || fmt.Sprint(e.payload["source_seq"]) != "4" {
		t.Errorf("event = %s %v, want mirrored from received to shipped, source_seq 4", e.op, e.payload)
	}
	if strings.Contains(e.rawPayload, ext) {
		t.Errorf("the payload names the external ID: %s", e.rawPayload)
	}
}

func TestMirror_TheSameState_KeepsWhenItWasEntered(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	first := w.mirror(t, w.req(w.forSam, ext, 1, "picking", orderRecord("PO-1", 0, "")))
	before, err := w.k.Get(testCtx(t), w.sam, first.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	w.mirror(t, w.req(w.forSam, ext, 2, "picking", orderRecord("PO-1", 5, "")))
	it, err := w.k.Get(testCtx(t), w.sam, first.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !it.StateEnteredAt.Equal(before.StateEnteredAt) {
		t.Errorf("entered %v, was %v: a write that keeps the state enters nothing", it.StateEnteredAt, before.StateEnteredAt)
	}
	e := mirrorEvents(t, first.ItemID)[1]
	if _, moved := e.payload["to"]; moved || e.payload["state"] != "picking" {
		t.Errorf("payload = %v, want the state and no move", e.payload)
	}
}

// Acceptance 1.
func TestMirror_AnOlderWrite_IsSuperseded_AndWritesNothing(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 1, "")))
	newer := w.mirror(t, w.req(w.forSam, ext, 3, "picking", orderRecord("PO-1", 3, "")))
	events := len(mirrorEvents(t, newer.ItemID))
	for _, seq := range []int64{2, 3} {
		late := w.req(w.forSam, ext, seq, "received", orderRecord("PO-1", 2, ""))
		res := w.mirror(t, late)
		if res.Outcome != lifecycle.MirrorSuperseded || res.ItemID != newer.ItemID ||
			res.ItemSeq != newer.ItemSeq || res.CommitSeq != newer.CommitSeq {
			t.Errorf("seq %d after 3: result = %+v, want superseded with the Item's latest item_seq %d and commit_seq %d",
				seq, res, newer.ItemSeq, newer.CommitSeq)
		}
		// Its answer is kept under its key, as every write's.
		if n := count(t, `select count(*) from idempotency where key = $1 and result ->> 'outcome' = $2`,
			late.IdempotencyKey, lifecycle.MirrorSuperseded); n != 1 {
			t.Errorf("seq %d: %d stored superseded answers for its key, want 1", seq, n)
		}
	}
	if n := len(mirrorEvents(t, newer.ItemID)); n != events {
		t.Errorf("events = %d, want %d: a superseded write writes no event", n, events)
	}
	if n := count(t, `select count(*) from outbox where item_id = $1`, newer.ItemID); n != 0 {
		t.Errorf("outbox rows = %d, want 0 (order_case has no listener, and a superseded write adds none)", n)
	}
	it, err := w.k.Get(testCtx(t), w.sam, newer.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if it.State != "picking" || !sameFields(it.Fields, orderRecord("PO-1", 3, "")) || it.Mirror.SourceSeq != 3 || it.ItemSeq != newer.ItemSeq {
		t.Errorf("Item in %s with %v at source_seq %d, item_seq %d; want the newer record kept",
			it.State, it.Fields, it.Mirror.SourceSeq, it.ItemSeq)
	}
}

// Acceptance 2.
func TestMirror_TheSameRequestIDTwice_GivesTheFirstAnswer_OneEvent(t *testing.T) {
	w := newMirrorWorld(t)
	r := w.req(w.forSam, extID(), 1, "received", orderRecord("PO-1", 1, ""))
	first := w.mirror(t, r)
	again := w.mirror(t, r)
	if again != first {
		t.Errorf("retry = %+v, want the first answer %+v", again, first)
	}
	if n := len(mirrorEvents(t, first.ItemID)); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
}

func TestMirror_ARetryAfterNewerWrites_GivesTheFirstAnswer(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	r := w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 1, ""))
	first := w.mirror(t, r)
	w.mirror(t, w.req(w.forSam, ext, 2, "picking", orderRecord("PO-1", 1, "")))
	// The retried activity: answered from its key, not judged again.
	if again := w.mirror(t, r); again != first {
		t.Errorf("retry after a newer write = %+v, want the first answer %+v (applied)", again, first)
	}
	// A superseded answer is replayed as is, too.
	late := w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 9, ""))
	sup := w.mirror(t, late)
	w.mirror(t, w.req(w.forSam, ext, 3, "shipped", orderRecord("PO-1", 1, "")))
	if again := w.mirror(t, late); again != sup || again.Outcome != lifecycle.MirrorSuperseded {
		t.Errorf("retry of a superseded write = %+v, want its first answer %+v", again, sup)
	}
}

func TestMirror_TheSameRequestID_AnotherRecord_IsAReuse(t *testing.T) {
	w := newMirrorWorld(t)
	r := w.req(w.forSam, extID(), 1, "received", orderRecord("PO-1", 1, ""))
	w.mirror(t, r)
	r.Fields = orderRecord("PO-1", 2, "")
	if _, err := w.k.Mirror(testCtx(t), r); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("same key, another record: err = %v, want ErrIdempotencyKeyReuse", err)
	}
}

// Acceptance 3.
func TestMirror_AReplace_ClearsTheOwnedFieldsTheRecordLeavesOut(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 2, "post")))
	res := w.mirror(t, w.req(w.forSam, ext, 2, "received", orderRecord("PO-1", 0, "")))
	it, err := w.k.Get(testCtx(t), w.sam, res.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !sameFields(it.Fields, orderRecord("PO-1", 0, "")) {
		t.Errorf("fields = %v, want only f_reference: an owned field left out is cleared", it.Fields)
	}
	e := mirrorEvents(t, res.ItemID)[1]
	cleared := fmt.Sprint(e.payload["cleared_field_ids"])
	if cleared != "[f_carrier f_lines]" {
		t.Errorf("cleared_field_ids = %s, want [f_carrier f_lines]", cleared)
	}
	h, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: w.sam, ItemID: res.ItemID})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	last := h.Events[len(h.Events)-1]
	if v, ok := last.Values["f_lines"]; !ok || v != nil {
		t.Errorf("history values = %v, want f_lines cleared (null)", last.Values)
	}
}

func TestMirror_AMalformedRecord_IsRefused_AndWritesNothing(t *testing.T) {
	w := newMirrorWorld(t)
	long := strings.Repeat("x", itemservice.MaxExternalID+1)
	cases := []struct {
		name string
		edit func(r *itemservice.MirrorRequest)
	}{
		{"a state the Type does not declare", func(r *itemservice.MirrorRequest) { r.State = "lost" }},
		{"no state", func(r *itemservice.MirrorRequest) { r.State = "" }},
		{"a field the Type does not declare", func(r *itemservice.MirrorRequest) { r.Fields["f_colour"] = "red" }},
		{"a value of the wrong type", func(r *itemservice.MirrorRequest) { r.Fields["f_lines"] = "many" }},
		{"an option the enum does not offer", func(r *itemservice.MirrorRequest) { r.Fields["f_carrier"] = "drone" }},
		{"a source_seq of 0", func(r *itemservice.MirrorRequest) { r.SourceSeq = 0 }},
		{"a negative source_seq", func(r *itemservice.MirrorRequest) { r.SourceSeq = -3 }},
		{"no external ID", func(r *itemservice.MirrorRequest) { r.ExternalID = "" }},
		{"an external ID too long", func(r *itemservice.MirrorRequest) { r.ExternalID = long }},
		{"a Type that is not mirrored", func(r *itemservice.MirrorRequest) { r.TypeID, r.TypeVersion = "ticket", 1 }},
		{"a version that is not registered", func(r *itemservice.MirrorRequest) { r.TypeVersion = 9 }},
		{"no request ID", func(r *itemservice.MirrorRequest) { r.IdempotencyKey = "" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ext := extID()
			r := w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 1, "post"))
			c.edit(&r)
			if _, err := w.k.Mirror(testCtx(t), r); !errors.Is(err, itemservice.ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
			if n := count(t, `select count(*) from items where namespace_id = $1 and mirror_external_id = $2`, w.ns, r.ExternalID); n != 0 {
				t.Errorf("%d Items written, want none", n)
			}
		})
	}
}

// Acceptance 4: MirrorItem itself, by anyone but the Type's mirror.
func TestMirror_OnlyItsWriter_Mirrors(t *testing.T) {
	w := newMirrorWorld(t)
	other, _ := exchange(t, w.k, "agent:other-"+uuid.NewString()[:6], w.sam)
	callers := []struct {
		name string
		p    item.Principal
	}{
		{"the person themself", w.sam},
		{"another agent acting for the same person", other},
		{"a customer", in(item.Principal{Actor: "customer:c-" + uuid.NewString()[:6]}, w.ns)},
		{"the kernel's timer", in(item.Principal{Actor: "system:timer"}, w.ns)},
		// Acceptance 9, second half.
		{"the assistant, in a session its own token started", agentTokenSession(t, w.k, assistant, w.sam)},
	}
	for _, c := range callers {
		t.Run(c.name, func(t *testing.T) {
			ext := extID()
			_, err := w.k.Mirror(testCtx(t), w.req(c.p, ext, 1, "received", orderRecord("PO-1", 1, "")))
			if !errors.Is(err, itemservice.ErrForbidden) {
				t.Errorf("err = %v, want ErrForbidden", err)
			}
			if n := count(t, `select count(*) from items where namespace_id = $1 and mirror_external_id = $2`, w.ns, ext); n != 0 {
				t.Errorf("%d Items written, want none", n)
			}
		})
	}
	// And on an existing Item: the same callers, a newer source_seq.
	ext := extID()
	res := w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 1, "")))
	for _, c := range callers {
		_, err := w.k.Mirror(testCtx(t), w.req(c.p, ext, 5, "shipped", orderRecord("PO-2", 1, "")))
		if !errors.Is(err, itemservice.ErrForbidden) && !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("%s on the existing Item: err = %v, want ErrForbidden (or ErrNotFound, when hidden)", c.name, err)
		}
	}
	if n := len(mirrorEvents(t, res.ItemID)); n != 1 {
		t.Errorf("events = %d, want 1: nobody else wrote", n)
	}
}

// Acceptance 4: every other door, for a person who sees the Item, and for
// the assistant itself.
func TestMirror_NoOtherDoorWritesAMirroredItem(t *testing.T) {
	w := newMirrorWorld(t)
	ctx := testCtx(t)
	res := w.mirror(t, w.req(w.forSam, extID(), 1, "received", orderRecord("PO-1", 1, "post")))
	id := res.ItemID
	box, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.sam, TypeID: "mcase", TypeVersion: 1})
	if err != nil {
		t.Fatalf("create a container: %v", err)
	}
	if _, err := w.k.Get(ctx, w.ana, id); err != nil {
		t.Fatalf("ana should see the order (open scope): %v", err)
	}
	doors := map[string]func(p item.Principal) error{
		"UpdateItem, a field": func(p item.Principal) error {
			_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
				Fields: map[string]any{"f_reference": "PO-9"}})
			return err
		},
		"UpdateItem, the readers": func(p item.Principal) error {
			_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
				Policy: &itemservice.PolicyPatch{Readers: []string{p.Actor, w.sam.Actor}}})
			return err
		},
		"UpdateItem, a move": func(p item.Principal) error {
			_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
				Move: &itemservice.Move{To: &box.ItemID}})
			return err
		},
		"TransitionItem": func(p item.Principal) error {
			_, err := w.k.Transition(ctx, itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id, ToState: "shipped"})
			return err
		},
		"MigrateItem": func(p item.Principal) error {
			_, err := w.k.Migrate(ctx, itemservice.MigrateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
				TypeID: "order_case", TypeVersion: 1})
			return err
		},
	}
	for _, who := range []struct {
		name string
		p    item.Principal
	}{{"sam", w.sam}, {"ana", w.ana}, {"the assistant for sam", w.forSam}} {
		for name, door := range doors {
			if err := door(who.p); !errors.Is(err, itemservice.ErrForbidden) {
				t.Errorf("%s by %s: err = %v, want ErrForbidden", name, who.name, err)
			}
		}
	}
	if n := len(mirrorEvents(t, id)); n != 1 {
		t.Errorf("events = %d, want 1: no door wrote", n)
	}
	// CreateItem of a mirrored Type: only MirrorItem creates one.
	for _, p := range []item.Principal{w.sam, w.forSam} {
		_, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: p, TypeID: "order_case", TypeVersion: 1,
			Fields: orderRecord("PO-1", 1, "")})
		if !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("CreateItem of order_case by %s: err = %v, want ErrForbidden", p.Actor, err)
		}
	}
}

// Acceptance 6.
func TestMirror_TwoFirstWritesAtOnce_CreateOneItem(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	const writers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []itemservice.WriteResult
		errs    []error
	)
	start := make(chan struct{})
	for i := 1; i <= writers; i++ {
		wg.Add(1)
		// A goroutine is a lightweight thread; the channel start is a gate
		// they all wait on, so the writes race.
		go func(seq int64) {
			defer wg.Done()
			<-start
			res, err := w.k.Mirror(context.Background(), w.req(w.forSam, ext, seq, "received", orderRecord(fmt.Sprintf("PO-%d", seq), 0, "")))
			mu.Lock()
			defer mu.Unlock()
			results, errs = append(results, res), append(errs, err)
		}(int64(i))
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a concurrent first write failed: %v", err)
		}
	}
	if n := count(t, `select count(*) from items where namespace_id = $1 and mirror_external_id = $2`, w.ns, ext); n != 1 {
		t.Fatalf("%d Items for one external ID, want 1", n)
	}
	applied := 0
	for _, r := range results {
		if r.ItemID != results[0].ItemID {
			t.Errorf("two Item IDs answered: %s and %s", r.ItemID, results[0].ItemID)
		}
		if r.Outcome == lifecycle.MirrorApplied {
			applied++
		}
	}
	if n := len(mirrorEvents(t, results[0].ItemID)); n != applied || applied == 0 {
		t.Errorf("events = %d, applied answers = %d: each applied write is one event", n, applied)
	}
	it, err := w.k.Get(testCtx(t), w.sam, results[0].ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if it.Mirror.SourceSeq != writers || it.Fields["f_reference"] != fmt.Sprintf("PO-%d", writers) {
		t.Errorf("Item at source_seq %d with %v, want the newest (%d) kept", it.Mirror.SourceSeq, it.Fields, writers)
	}
}

// Acceptance 7.
func TestMirror_AShippedChild_MovesItsCase(t *testing.T) {
	w := newMirrorWorld(t)
	ctx := testCtx(t)
	c, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.sam, TypeID: "mcase", TypeVersion: 1})
	if err != nil {
		t.Fatalf("create the case: %v", err)
	}
	ext := extID()
	child := itemservice.MirrorRequest{IdempotencyKey: newKey(), Principal: w.forSam, TypeID: "morder", TypeVersion: 1,
		ExternalID: ext, SourceSeq: 1, State: "received", Fields: map[string]any{"f_reference": "PO-1"}, ContainerID: &c.ItemID}
	first := w.mirror(t, child)
	child.IdempotencyKey, child.SourceSeq, child.State = newKey(), 2, "shipped"
	shipped := w.mirror(t, child)
	if shipped.ItemID != first.ItemID {
		t.Fatalf("the second write made another Item")
	}
	// The relay delivers the entry: morder listens (its reaction).
	if n := count(t, `select count(*) from outbox where item_id = $1 and item_seq = $2`, shipped.ItemID, shipped.ItemSeq); n != 1 {
		t.Errorf("outbox rows for the mirrored entry = %d, want 1", n)
	}
	out, err := w.k.Internal().ReactMove(ctx, itemservice.ReactionRunRequest{SourceID: shipped.ItemID, Reaction: "nudge",
		CauseItem: shipped.ItemID, CauseSeq: shipped.ItemSeq, CorrelationID: "corr-" + uuid.NewString()[:8], Hop: 1})
	if err != nil {
		t.Fatalf("ReactMove: %v", err)
	}
	if out.Outcome != itemservice.ReactionApplied || out.Target != c.ItemID {
		t.Errorf("outcome = %+v, want applied on the case", out)
	}
	got, err := w.k.Get(ctx, w.sam, c.ItemID)
	if err != nil {
		t.Fatalf("Get the case: %v", err)
	}
	if got.State != "ready" {
		t.Errorf("case in %s, want ready: its guard reads the mirrored child", got.State)
	}
}

// Acceptance 8.
func TestMirror_History_ShowsTheAgentForItsUser_AndEachSourceSeq(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	var id uuid.UUID
	for _, seq := range []int64{1, 2, 5} {
		id = w.mirror(t, w.req(w.forSam, ext, seq, "picking", orderRecord("PO-1", int(seq), ""))).ItemID
	}
	h, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: w.sam, ItemID: id})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	var got []string
	for _, e := range h.Events {
		got = append(got, fmt.Sprintf("%s %s for %s seq %d", e.Op, e.Actor, e.OnBehalfOf, e.SourceSeq))
	}
	want := []string{
		fmt.Sprintf("create %s for %s seq 1", assistant, w.sam.Actor),
		fmt.Sprintf("%s %s for %s seq 2", lifecycle.OpMirrored, assistant, w.sam.Actor),
		fmt.Sprintf("%s %s for %s seq 5", lifecycle.OpMirrored, assistant, w.sam.Actor),
	}
	if !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

// Acceptance 9, first half.
func TestMirror_TheSameAgentForAnotherUser_GetsAnItemOfItsOwn(t *testing.T) {
	w := newMirrorWorld(t)
	ctx := testCtx(t)
	ext := extID()
	sams := w.mirror(t, w.req(w.forSam, ext, 3, "picking", orderRecord("SAM", 1, "")))
	anas := w.mirror(t, w.req(w.forAna, ext, 1, "received", orderRecord("ANA", 1, "")))
	if anas.ItemID == sams.ItemID || anas.Outcome != lifecycle.MirrorApplied {
		t.Fatalf("ana's assistant with sam's external ID: %+v, want an Item of its own, applied", anas)
	}
	it, err := w.k.Get(ctx, w.sam, sams.ItemID)
	if err != nil {
		t.Fatalf("Get sam's: %v", err)
	}
	if it.Fields["f_reference"] != "SAM" || it.State != "picking" || it.Mirror.SourceSeq != 3 || it.CreatedOnBehalfOf != w.sam.Actor {
		t.Errorf("sam's Item = %s %v seq %d for %s, want sam's record untouched", it.State, it.Fields, it.Mirror.SourceSeq, it.CreatedOnBehalfOf)
	}
	theirs, err := w.k.Get(ctx, w.ana, anas.ItemID)
	if err != nil {
		t.Fatalf("Get ana's: %v", err)
	}
	if theirs.CreatedOnBehalfOf != w.ana.Actor {
		t.Errorf("ana's Item is bound to %s, want %s", theirs.CreatedOnBehalfOf, w.ana.Actor)
	}
	// No door lets the assistant for ana write sam's Item.
	if _, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.forAna, ItemID: sams.ItemID,
		Fields: map[string]any{"f_reference": "ANA"}}); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("UpdateItem of sam's Item by the assistant for ana: err = %v, want ErrForbidden", err)
	}
	if n := len(mirrorEvents(t, sams.ItemID)); n != 1 {
		t.Errorf("sam's Item has %d events, want 1", n)
	}
}

func TestMirror_SearchFindsAnItemByItsExternalID(t *testing.T) {
	w := newMirrorWorld(t)
	ext := extID()
	res := w.mirror(t, w.req(w.forSam, ext, 1, "received", orderRecord("PO-1", 0, "")))
	w.mirror(t, w.req(w.forSam, extID(), 1, "received", orderRecord("PO-2", 0, "")))
	found, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.sam, Filter: itemservice.Filter{ExternalID: ext}})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(found.Items) != 1 || found.Items[0].ID != res.ItemID || found.Items[0].Mirror == nil || found.Items[0].Mirror.ExternalID != ext {
		t.Errorf("search by external ID = %+v, want the one Item, with its mirror", found.Items)
	}
}

func TestMirror_AnItemThatIsNotMirrored_ShowsNoMirror(t *testing.T) {
	w := newMirrorWorld(t)
	res, err := w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.sam, TypeID: "mcase", TypeVersion: 1})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	it, err := w.k.Get(testCtx(t), w.sam, res.ItemID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if it.Mirror != nil {
		t.Errorf("Mirror = %+v on an Item that is not mirrored, want nil", it.Mirror)
	}
}

// --- The token exchange ---

func TestExchange_StoresOnlyTheTokensHash_StartedByTheUser(t *testing.T) {
	w := newMirrorWorld(t)
	p, token := exchange(t, w.k, assistant, w.sam)
	var startedBy string
	var hash []byte
	if err := pool.QueryRow(testCtx(t), `select started_by, token_hash from agent_sessions where session = $1`, p.AgentSession).
		Scan(&startedBy, &hash); err != nil {
		t.Fatalf("read the session: %v", err)
	}
	sum := sha256.Sum256([]byte(token))
	if startedBy != itemservice.SessionByUser || string(hash) != string(sum[:]) {
		t.Errorf("started_by %q, hash %x; want %q and the token's SHA-256", startedBy, hash, itemservice.SessionByUser)
	}
	var leaked int
	if err := pool.QueryRow(testCtx(t), `select count(*) from agent_sessions where session = $1 and position($2 in row(agent_sessions.*)::text) > 0`,
		p.AgentSession, token).Scan(&leaked); err != nil {
		t.Fatalf("look for the token: %v", err)
	}
	if leaked != 0 {
		t.Errorf("the session row holds the token itself")
	}
	own := agentTokenSession(t, w.k, assistant, w.sam)
	if err := pool.QueryRow(testCtx(t), `select started_by from agent_sessions where session = $1`, own.AgentSession).Scan(&startedBy); err != nil {
		t.Fatalf("read the session: %v", err)
	}
	if startedBy != itemservice.SessionByAgent {
		t.Errorf("a session from the agent's own token: started_by %q, want %q", startedBy, itemservice.SessionByAgent)
	}
}

func TestExchange_AgentSession_FindsTheSessionByItsToken(t *testing.T) {
	w := newMirrorWorld(t)
	p, token := exchange(t, w.k, assistant, w.sam)
	// With no actor, the session field is an exchanged session's bearer
	// token: the API knows nothing else of the caller.
	s, err := w.k.AgentSession(testCtx(t), item.Principal{AgentSession: token})
	if err != nil {
		t.Fatalf("AgentSession by token: %v", err)
	}
	if s.ID != p.AgentSession || s.Agent != assistant || s.OnBehalfOf != w.sam.Actor || s.Namespace != w.ns ||
		s.StartedBy != itemservice.SessionByUser {
		t.Errorf("session = %+v, want %s, the assistant for sam in %s, started by the user", s, p.AgentSession, w.ns)
	}
	for _, bad := range []string{"pst_" + uuid.NewString(), p.AgentSession, ""} {
		if _, err := w.k.AgentSession(testCtx(t), item.Principal{AgentSession: bad}); !errors.Is(err, itemservice.ErrSessionInvalid) {
			t.Errorf("AgentSession(token %q): err = %v, want ErrSessionInvalid", bad, err)
		}
	}
}

func TestExchange_OnlyForAUser(t *testing.T) {
	w := newMirrorWorld(t)
	sum := sha256.Sum256([]byte("pst_x"))
	all := []uuid.UUID{uuid.Nil}
	for _, obo := range []string{"", "customer:kim", "agent:triage-bot"} {
		_, err := w.k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
			Principal: item.Principal{Actor: assistant, OnBehalfOf: obo, Namespace: w.ns},
			Scopes:    all, Powers: mirrorPowers, Grant: &itemservice.Grant{Scopes: all, Powers: mirrorPowers}, TokenHash: sum[:],
		})
		if !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("an exchange acting for %q: err = %v, want ErrInvalid (a user's own credential only)", obo, err)
		}
	}
}

func TestExchange_ASessionTheUserStarted_WritesOnlyMirrors(t *testing.T) {
	// The exchanged token is for that user's mirrored Items only: on any
	// other write it is refused, whatever its powers.
	w := newMirrorWorld(t)
	ctx := testCtx(t)
	box, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.sam, TypeID: "mcase", TypeVersion: 1})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.forSam, TypeID: "mcase", TypeVersion: 1}); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("CreateItem of a case by the exchanged session: err = %v, want ErrForbidden", err)
	}
	if _, err := w.k.Transition(ctx, itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: w.forSam, ItemID: box.ItemID, ToState: "ready"}); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("TransitionItem of a case by the exchanged session: err = %v, want ErrForbidden", err)
	}
	// It still reads what its user may read.
	if _, err := w.k.Get(ctx, w.forSam, box.ItemID); err != nil {
		t.Errorf("GetItem by the exchanged session: %v", err)
	}
}
