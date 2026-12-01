// Tests for "Ask a person", step 1 (docs/roadmap.md, "Ask a person"; the
// owner's answers at Phase A, 2026-11-30): an agent that runs as a server
// asks a person a question (question@1) or for an approval of a step it
// would take (action_approval@1), and waits through ListChanges. No kernel
// change: the two Types and the rules already built (fields closed to
// agents, required and given, frozen, except: [creator], timers).
//
// The world: triage-bot is an agent with its own token (a server-run
// session, not the token exchange), acting for ana. bob and ana hold the
// role approver; dana is a colleague who sees everything.
//
// Acceptance, negative first:
//
//  1. The agent never answers its own question, acting for ana or alone.
//  2. No agent approves, refuses or says "not yet", even one holding
//     approver.
//  3. The person the agent works for never decides its approval.
//  4. Only the person asked answers.
//  5. A value someone planted does not count: the answer and the approved
//     values must be given in the move itself.
//  6. Refuse needs a reason; "Not yet" needs a note.
//  7. An answer outside the choices breaks the invariant.
//  8. What was decided is frozen.
//  9. Expired means no: no decision after it, and only the timer expires.
//  10. The same key with another question is refused; with the same one,
//     it finds the same Item.
//  11. No free text in item_events.payload.
//
// And:
//
//  12. The agent asks, waits and reads the answer; "Not yet", then an
//     approval of other values than proposed, which the agent reads; it
//     withdraws its own; its own writes do not wake it.
package itemservice_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

type askWorld struct {
	k                   *itemservice.Service
	ns                  string
	ana, bob, dana      item.Principal
	botForAna, botAlone item.Principal
	rogueApprover       item.Principal // an agent acting alone, holding approver
}

const askBot = "agent:triage-bot"

func newAskWorld(t *testing.T) askWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerFromFile(t, k, "question.v1.yaml")
	registerFromFile(t, k, "action_approval.v1.yaml")
	ns := newNamespace(t, k)
	w := askWorld{k: k, ns: ns, ana: in(person("ana"), ns), bob: in(person("bob"), ns), dana: in(person("dana"), ns)}
	grantRoleIn(t, ns, w.bob, "approver")
	grantRoleIn(t, ns, w.ana, "approver")
	w.botForAna = agentTokenSession(t, k, askBot, w.ana)
	w.botAlone = agentTokenSession(t, k, askBot, item.Principal{Namespace: ns})
	w.rogueApprover = agentTokenSession(t, k, "agent:rogue", item.Principal{Namespace: ns})
	grantRoleIn(t, ns, item.Principal{Actor: "agent:rogue"}, "approver")
	return w
}

// ask has the agent (for ana) ask who a question, with choices if any.
func (w askWorld) ask(t *testing.T, to item.Principal, choices ...any) uuid.UUID {
	t.Helper()
	f := map[string]any{"f_question": "Which day suits the release?", "f_context": "The freeze starts Friday.",
		"f_to": to.Actor}
	if len(choices) > 0 {
		f["f_choices"] = choices
		f["f_recommended"] = choices[0]
	}
	return w.create(t, w.botForAna, "question", f)
}

// propose has the agent (for ana) ask approval of a refund of amount.
func (w askWorld) propose(t *testing.T, amount int) uuid.UUID {
	t.Helper()
	return w.create(t, w.botForAna, "action_approval", map[string]any{"f_action": "refund",
		"f_target": "order 42", "f_amount": amount, "f_why": "The parcel arrived broken."})
}

func (w askWorld) create(t *testing.T, p item.Principal, typeID string, f map[string]any) uuid.UUID {
	t.Helper()
	res, err := w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: p,
		TypeID: typeID, TypeVersion: 1, Fields: f})
	if err != nil {
		t.Fatalf("%s asks (%s): %v", p.Actor, typeID, err)
	}
	return res.ItemID
}

func (w askWorld) move(t *testing.T, p item.Principal, id uuid.UUID, to string, f map[string]any) error {
	t.Helper()
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: p,
		ItemID: id, ToState: to, Fields: f})
	return err
}

func (w askWorld) update(t *testing.T, p item.Principal, id uuid.UUID, f map[string]any) error {
	t.Helper()
	_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p,
		ItemID: id, Fields: f})
	return err
}

func (w askWorld) get(t *testing.T, p item.Principal, id uuid.UUID) item.Item {
	t.Helper()
	it, err := w.k.Get(testCtx(t), p, id)
	if err != nil {
		t.Fatalf("Get as %s: %v", p.Actor, err)
	}
	return it
}

func (w askWorld) follow(t *testing.T, after string) itemservice.ListChangesResult {
	t.Helper()
	res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.botForAna, After: after,
		Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges as the agent: %v", err)
	}
	return res
}

// wantState fails unless the Item is in state, as bob sees it.
func (w askWorld) wantState(t *testing.T, id uuid.UUID, state string) {
	t.Helper()
	if got := w.get(t, w.bob, id).State; got != state {
		t.Errorf("state = %s, want %s", got, state)
	}
}

func wantNotWritable(t *testing.T, what string, err error, field string) {
	t.Helper()
	var fe *itemservice.FieldNotWritableError
	if !errors.As(err, &fe) || !slices.Contains(fe.Fields, field) {
		t.Errorf("%s: err = %v, want FieldNotWritableError naming %s", what, err, field)
	}
}

func wantForbidden(t *testing.T, what string, err error) {
	t.Helper()
	var fe *itemservice.FieldNotWritableError
	if !errors.Is(err, itemservice.ErrForbidden) || errors.As(err, &fe) {
		t.Errorf("%s: err = %v, want ErrForbidden (who may move), not a field refusal", what, err)
	}
}

func wantRejected(t *testing.T, what string, err error, code string) *itemservice.RejectedError {
	t.Helper()
	var re *itemservice.RejectedError
	if !errors.As(err, &re) || re.Code != code {
		t.Errorf("%s: err = %v, want RejectedError %s", what, err, code)
		return nil
	}
	return re
}

func approvedValues(target string, amount int) map[string]any {
	return map[string]any{"f_approved_target": target, "f_approved_amount": amount}
}

// --- 1. The agent never answers its own question ---

func TestAsk_TheAgentAnswersItsOwnQuestion_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	// Asked of ana, the person the agent works for: still not the agent's to answer.
	id := w.ask(t, w.ana)
	err := w.move(t, w.botForAna, id, "answered", map[string]any{"f_answer": "Tuesday"})
	wantNotWritable(t, "the agent for ana answers", err, "f_answer")
	w.wantState(t, id, "asked")
}

func TestAsk_TheAgentAloneAnswers_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.create(t, w.botAlone, "question", map[string]any{"f_question": "Ship it?", "f_to": w.bob.Actor})
	err := w.move(t, w.botAlone, id, "answered", map[string]any{"f_answer": "yes"})
	wantNotWritable(t, "the agent alone answers", err, "f_answer")
	w.wantState(t, id, "asked")
}

func TestAsk_TheAgentSetsTheAnswerWhenItAsks_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	_, err := w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.botForAna,
		TypeID: "question", TypeVersion: 1,
		Fields: map[string]any{"f_question": "Ship it?", "f_to": w.bob.Actor, "f_answer": "yes"}})
	wantNotWritable(t, "the agent asks with its own answer", err, "f_answer")
}

func TestAsk_TheAgentPlantsTheAnswer_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.bob)
	wantNotWritable(t, "the agent writes the answer", w.update(t, w.botForAna, id, map[string]any{"f_answer": "Tuesday"}), "f_answer")
}

// --- 2. No agent decides an approval ---

func TestApproval_AnAgentHoldingApprover_DecidesNothing(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	wantNotWritable(t, "the rogue agent approves",
		w.move(t, w.rogueApprover, id, "approved", approvedValues("order 42", 500)), "f_approved_amount")
	wantNotWritable(t, "the rogue agent refuses",
		w.move(t, w.rogueApprover, id, "refused", map[string]any{"f_reason": "no"}), "f_reason")
	wantNotWritable(t, "the rogue agent says not yet",
		w.move(t, w.rogueApprover, id, "pending", map[string]any{"f_note": "later"}), "f_note")
	// With no patch, the move is still not its to make: it cannot give.
	wantRejected(t, "the rogue agent approves with no values", w.move(t, w.rogueApprover, id, "approved", nil), "missing_fields")
	w.wantState(t, id, "pending")
}

func TestApproval_TheAgentApprovesItsOwnStep_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	wantNotWritable(t, "the agent for ana approves",
		w.move(t, w.botForAna, id, "approved", approvedValues("order 42", 500)), "f_approved_amount")
	wantNotWritable(t, "the agent writes the approved amount",
		w.update(t, w.botForAna, id, map[string]any{"f_approved_amount": 5000}), "f_approved_amount")
	w.wantState(t, id, "pending")
}

// --- 3. Never the person the agent works for ---

func TestApproval_ThePersonTheAgentWorksFor_DoesNotDecide(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500) // ana holds approver too
	wantForbidden(t, "ana approves her agent's refund", w.move(t, w.ana, id, "approved", approvedValues("order 42", 500)))
	wantForbidden(t, "ana refuses it", w.move(t, w.ana, id, "refused", map[string]any{"f_reason": "no"}))
	wantForbidden(t, "ana says not yet", w.move(t, w.ana, id, "pending", map[string]any{"f_note": "later"}))
	w.wantState(t, id, "pending")
}

func TestApproval_SomeoneWithoutTheRole_DoesNotDecide(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	wantForbidden(t, "dana approves", w.move(t, w.dana, id, "approved", approvedValues("order 42", 500)))
	w.wantState(t, id, "pending")
}

// --- 4. Only the person asked answers ---

func TestAsk_SomeoneNotAsked_DoesNotAnswer(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.bob)
	wantForbidden(t, "dana answers bob's question", w.move(t, w.dana, id, "answered", map[string]any{"f_answer": "Tuesday"}))
	wantForbidden(t, "ana answers bob's question", w.move(t, w.ana, id, "answered", map[string]any{"f_answer": "Tuesday"}))
	w.wantState(t, id, "asked")
}

func TestAsk_ThePersonTheAgentWorksFor_AnswersWhenAsked(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.ana)
	if err := w.move(t, w.ana, id, "answered", map[string]any{"f_answer": "Tuesday"}); err != nil {
		t.Fatalf("ana answers her agent's question: %v", err)
	}
	w.wantState(t, id, "answered")
}

// --- 5. A planted value does not count ---

func TestAsk_APlantedAnswer_DoesNotCount(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.bob)
	if err := w.update(t, w.dana, id, map[string]any{"f_answer": "Friday"}); err != nil {
		t.Fatalf("dana plants an answer (people write the field): %v", err)
	}
	wantRejected(t, "bob answers without giving one", w.move(t, w.bob, id, "answered", nil), "missing_fields")
	if err := w.move(t, w.bob, id, "answered", map[string]any{"f_answer": "Tuesday"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	if got := w.get(t, w.bob, id).Fields["f_answer"]; got != "Tuesday" {
		t.Errorf("f_answer = %v, want bob's Tuesday", got)
	}
}

func TestApproval_APlantedAmount_DoesNotCount(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	if err := w.update(t, w.dana, id, map[string]any{"f_approved_amount": 5000}); err != nil {
		t.Fatalf("dana plants an approved amount: %v", err)
	}
	re := wantRejected(t, "bob approves giving the target only",
		w.move(t, w.bob, id, "approved", map[string]any{"f_approved_target": "order 42"}), "missing_fields")
	if re != nil && re.Metadata["fields"] != "f_approved_amount" {
		t.Errorf("missing fields = %q, want f_approved_amount", re.Metadata["fields"])
	}
	w.wantState(t, id, "pending")
}

// --- 6. Reasons and notes ---

func TestApproval_RefuseWithoutAReason_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	wantRejected(t, "bob refuses with no reason", w.move(t, w.bob, id, "refused", nil), "missing_fields")
	w.wantState(t, id, "pending")
}

func TestApproval_NotYetWithoutANote_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	wantRejected(t, "bob says not yet with no note", w.move(t, w.bob, id, "pending", nil), "missing_fields")
	if it := w.get(t, w.bob, id); it.ItemSeq != 1 {
		t.Errorf("item_seq = %d, want 1: a refused move writes nothing", it.ItemSeq)
	}
}

func TestApproval_ApproveWithoutTheValues_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	re := wantRejected(t, "bob approves with no values", w.move(t, w.bob, id, "approved", nil), "missing_fields")
	if re != nil && re.Metadata["fields"] != "f_approved_amount,f_approved_target" {
		t.Errorf("missing fields = %q, want f_approved_amount,f_approved_target", re.Metadata["fields"])
	}
}

func TestApproval_AProposalWithoutAnAmount_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	_, err := w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.botForAna,
		TypeID: "action_approval", TypeVersion: 1,
		Fields: map[string]any{"f_action": "deploy", "f_target": "production"}})
	if re := wantRejected(t, "a proposal with no amount", err, "invariant_failed"); re != nil && re.Metadata["invariant"] != "action_missing" {
		t.Errorf("invariant = %q, want action_missing", re.Metadata["invariant"])
	}
}

// --- 7. Choices ---

func TestAsk_AnAnswerOutsideTheChoices_IsRefused(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.bob, "Tuesday", "Thursday")
	err := w.move(t, w.bob, id, "answered", map[string]any{"f_answer": "Friday"})
	if re := wantRejected(t, "bob answers Friday", err, "invariant_failed"); re != nil && re.Metadata["invariant"] != "answer_not_a_choice" {
		t.Errorf("invariant = %q, want answer_not_a_choice", re.Metadata["invariant"])
	}
	if err := w.move(t, w.bob, id, "answered", map[string]any{"f_answer": "Thursday"}); err != nil {
		t.Fatalf("bob answers one of the choices: %v", err)
	}
}

// --- 8. Frozen once decided ---

func TestAsk_AnAnswer_IsFrozen(t *testing.T) {
	w := newAskWorld(t)
	id := w.ask(t, w.bob)
	if err := w.move(t, w.bob, id, "answered", map[string]any{"f_answer": "Tuesday"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	wantRejected(t, "bob changes his answer", w.update(t, w.bob, id, map[string]any{"f_answer": "Friday"}), "field_frozen")
	wantRejected(t, "the agent rewrites its question", w.update(t, w.botForAna, id, map[string]any{"f_question": "Ship Friday?"}), "field_frozen")
}

func TestApproval_TheApprovedValues_AreFrozen(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	if err := w.move(t, w.bob, id, "approved", approvedValues("order 42", 500)); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	wantRejected(t, "dana raises the approved amount", w.update(t, w.dana, id, map[string]any{"f_approved_amount": 5000}), "field_frozen")
	wantRejected(t, "the agent raises its proposal", w.update(t, w.botForAna, id, map[string]any{"f_amount": 5000}), "field_frozen")
}

// --- 9. Expired means no ---

// expire makes the timer's move, as the workflow does when the day is over.
func (w askWorld) expire(t *testing.T, id uuid.UUID, typeID, state string) {
	t.Helper()
	it := w.get(t, w.bob, id)
	if _, err := w.k.Internal().Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: newKey(), Principal: item.Principal{Actor: "system:timer"}, ItemID: id, ToState: "expired",
		Attribution: item.Attribution{OriginatingHook: fmt.Sprintf("timer:%s@v1:%s", typeID, state),
			CausationID: uuidSeq(id, it.ItemSeq), Hop: 1},
	}); err != nil {
		t.Fatalf("the timer's move: %v", err)
	}
}

func TestApproval_Expired_IsNo(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 500)
	w.expire(t, id, "action_approval", "pending")
	wantRejected(t, "bob approves after it expired", w.move(t, w.bob, id, "approved", approvedValues("order 42", 500)), "no_transition")
	w.wantState(t, id, "expired")
}

func TestAsk_OnlyTheTimerExpires(t *testing.T) {
	w := newAskWorld(t)
	q := w.ask(t, w.bob)
	a := w.propose(t, 500)
	wantForbidden(t, "bob expires the question", w.move(t, w.bob, q, "expired", nil))
	wantForbidden(t, "the agent expires its question", w.move(t, w.botForAna, q, "expired", nil))
	wantForbidden(t, "bob expires the approval", w.move(t, w.bob, a, "expired", nil))
	w.expire(t, q, "question", "asked")
	w.wantState(t, q, "expired")
}

// --- 10. The caller's key ---

func TestAsk_TheSameKey_FindsTheSameQuestion(t *testing.T) {
	w := newAskWorld(t)
	// The key comes from the agent's run and pause: asked again after a
	// redeploy, the same pause finds the same Item.
	key := "run-7:pause-1"
	f := map[string]any{"f_question": "Ship it?", "f_to": w.bob.Actor}
	req := itemservice.CreateRequest{IdempotencyKey: key, Principal: w.botForAna, TypeID: "question", TypeVersion: 1, Fields: f}
	first, err := w.k.Create(testCtx(t), req)
	if err != nil {
		t.Fatalf("the agent asks: %v", err)
	}
	again, err := w.k.Create(testCtx(t), req)
	if err != nil || again.ItemID != first.ItemID {
		t.Errorf("asked again with the same key: %v, %v; want the same Item %v", again.ItemID, err, first.ItemID)
	}
	other := req
	other.Fields = map[string]any{"f_question": "Ship it Friday?", "f_to": w.bob.Actor}
	if _, err := w.k.Create(testCtx(t), other); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("the same key with another question: err = %v, want ErrIdempotencyKeyReuse", err)
	}
}

// --- 11. No free text in payloads ---

func TestAsk_NoFreeTextInPayloads(t *testing.T) {
	w := newAskWorld(t)
	q := w.ask(t, w.bob, "Tuesday", "Thursday")
	if err := w.move(t, w.bob, q, "answered", map[string]any{"f_answer": "Thursday"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	a := w.propose(t, 5000)
	if err := w.move(t, w.bob, a, "pending", map[string]any{"f_note": "Send me the photo first."}); err != nil {
		t.Fatalf("bob says not yet: %v", err)
	}
	if err := w.move(t, w.bob, a, "refused", map[string]any{"f_reason": "Outside the return window."}); err != nil {
		t.Fatalf("bob refuses: %v", err)
	}
	rows, err := pool.Query(testCtx(t), `select payload::text from item_events where item_id = any($1)`, []uuid.UUID{q, a})
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			t.Fatal(err)
		}
		n++
		for _, text := range []string{"Which day", "freeze", "Thursday", "Tuesday", "refund", "order 42", "broken", "photo", "return window"} {
			if strings.Contains(payload, text) {
				t.Errorf("a payload holds %q: %s", text, payload)
			}
		}
	}
	if n < 5 {
		t.Errorf("read %d events, want at least 5", n)
	}
}

// --- 12. Ask, wait, read ---

func TestAsk_TheAgentAsksWaitsAndReadsTheAnswer(t *testing.T) {
	w := newAskWorld(t)
	cur := w.follow(t, "").Next
	id := w.ask(t, w.bob, "Tuesday", "Thursday")
	res := w.follow(t, cur)
	if len(res.Changes) != 0 {
		t.Errorf("after asking: %d changes, want none: its own write does not wake it", len(res.Changes))
	}
	if err := w.move(t, w.bob, id, "answered", map[string]any{"f_answer": "Thursday"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	res = w.follow(t, res.Next)
	if len(res.Changes) != 1 || res.Changes[0].Item.ID != id {
		t.Fatalf("after bob answers: %d changes, want the question", len(res.Changes))
	}
	got := res.Changes[0].Item
	if got.State != "answered" || got.Fields["f_answer"] != "Thursday" {
		t.Errorf("the agent sees %s with answer %v, want answered, Thursday", got.State, got.Fields["f_answer"])
	}
}

func TestApproval_NotYet_ThenApprovedWithTheApproversValues(t *testing.T) {
	w := newAskWorld(t)
	id := w.propose(t, 5000)
	cur := w.follow(t, "").Next
	if err := w.move(t, w.bob, id, "pending", map[string]any{"f_note": "Send me the photo first."}); err != nil {
		t.Fatalf("bob says not yet: %v", err)
	}
	res := w.follow(t, cur)
	if len(res.Changes) != 1 {
		t.Fatalf("after not yet: %d changes, want the approval", len(res.Changes))
	}
	if it := res.Changes[0].Item; it.State != "pending" || it.Fields["f_note"] != "Send me the photo first." {
		t.Errorf("the agent sees %s with note %v, want pending and bob's note", it.State, it.Fields["f_note"])
	}
	// The agent may revise its proposal while it waits.
	if err := w.update(t, w.botForAna, id, map[string]any{"f_why": "Photo attached to the order."}); err != nil {
		t.Fatalf("the agent revises its proposal: %v", err)
	}
	if err := w.move(t, w.bob, id, "approved", approvedValues("order 42", 500)); err != nil {
		t.Fatalf("bob approves 500: %v", err)
	}
	res = w.follow(t, res.Next)
	if len(res.Changes) != 1 {
		t.Fatalf("after the approval: %d changes, want the approval", len(res.Changes))
	}
	it := res.Changes[0].Item
	if it.State != "approved" || fmt.Sprint(it.Fields["f_approved_amount"]) != "500" || fmt.Sprint(it.Fields["f_amount"]) != "5000" {
		t.Errorf("the agent sees %s, approved %v of %v proposed; want approved, 500 of 5000",
			it.State, it.Fields["f_approved_amount"], it.Fields["f_amount"])
	}
	if it.Fields["f_approved_target"] != "order 42" {
		t.Errorf("approved target = %v, want order 42", it.Fields["f_approved_target"])
	}
}

func TestAsk_TheAgentWithdrawsItsOwn(t *testing.T) {
	w := newAskWorld(t)
	q := w.ask(t, w.bob)
	a := w.propose(t, 500)
	wantForbidden(t, "bob withdraws the agent's question", w.move(t, w.bob, q, "withdrawn", nil))
	if err := w.move(t, w.botForAna, q, "withdrawn", nil); err != nil {
		t.Errorf("the agent withdraws its question: %v", err)
	}
	if err := w.move(t, w.botForAna, a, "withdrawn", nil); err != nil {
		t.Errorf("the agent withdraws its approval: %v", err)
	}
	w.wantState(t, q, "withdrawn")
	w.wantState(t, a, "withdrawn")
}
