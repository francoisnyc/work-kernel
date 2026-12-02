// Tests for "Ask a person", step 3 (the owner's answers at Phase A,
// 2026-12-02): an assistant on the user's machine asks. A session the
// user's own credential started (the token exchange) wrote by MirrorItem
// only; now it may also create Items of a Type that declares
//
//	exchanged: [create, withdraw]
//
// (question@2, action_approval@2), and make a withdraw move on the Items it
// created: a move allowed only to creator, giving nothing, into a canceled
// state. Everything else stays refused (ErrForbidden, as before): any other
// move, UpdateItem, MigrateItem, links, any Type without the key. The
// replay gate keeps the same rule, per operation and Type.
//
// The world: sam and ana are people; forAna and forSam the assistant acting
// for each, in sessions their own credentials started (the exchange); bob
// holds approver; triage-bot is an agent with its own token, acting for
// ana. agent:assistant also holds approver, to show that a role does not
// let it decide.
//
// Acceptance, negative first:
//
//  1. It never answers a question, its own or one it is asked (f_to the
//     assistant itself), nor writes the answer at create.
//  2. It never approves, refuses or says "not yet", though it holds
//     approver; nor writes the approver's fields at create.
//  3. It never updates what it asked.
//  4. It creates no Item of a Type without the key: question@1, a plain
//     Type, a mirrored Type.
//  5. It withdraws only what it created: not triage-bot's ask for the same
//     person, not one the person asked, not one another assistant asked.
//  6. Another user's assistant gets no more than its person: it reads what
//     that person reads, cannot withdraw it, and sees it in no "mine"
//     change. (An Item at a namespace's top is every member's to read;
//     making asks private is a later decision, the owner, 2026-12-02.)
//  7. A read-only session writes nothing; a customer cannot exchange.
//  8. A replay is answered only where a fresh write would be: a key an
//     agent-token session used for another Type or move is refused.
//
// And:
//
//  9. It asks (both Types), bound to its person, with a commit_seq.
//  10. It withdraws its own.
//  11. A person answers in the Inbox, as for any ask, and the assistant
//     reads the answer through ListChanges (mine).
//  12. A new session (a restart) replays the same key to the same Item.
package itemservice_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

type exWorld struct {
	k                    *itemservice.Service
	ns                   string
	ana, sam, bob, lea   item.Principal
	forAna, forSam       item.Principal // exchanged sessions
	botForAna            item.Principal // triage-bot, its own token
	assistantTokenForAna item.Principal // agent:assistant, its own token (no exchange)
}

func newExWorld(t *testing.T) exWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerFromFile(t, k, "question.v1.yaml")
	registerFromFile(t, k, "action_approval.v1.yaml")
	registerFromFile(t, k, "question.v2.yaml")
	registerFromFile(t, k, "action_approval.v2.yaml")
	registerInline(t, k, mCaseSrc)
	registerInline(t, k, mOrderSrc)
	ns := newNamespace(t, k)
	w := exWorld{k: k, ns: ns, ana: in(person("ana"), ns), sam: in(person("sam"), ns), bob: in(person("bob"), ns),
		lea: in(person("lea"), ns)}
	grantRoleIn(t, ns, w.bob, "approver")
	grantRoleIn(t, ns, item.Principal{Actor: assistant}, "approver")
	w.forAna, _ = exchange(t, k, assistant, w.ana)
	w.forSam, _ = exchange(t, k, assistant, w.sam)
	w.botForAna = agentTokenSession(t, k, askBot, w.ana)
	w.assistantTokenForAna = agentTokenSession(t, k, assistant, w.ana)
	return w
}

// exchangeWith is exchange with the powers given (the grant allows them).
func exchangeWith(t *testing.T, k *itemservice.Service, agent string, user item.Principal, powers []string) item.Principal {
	t.Helper()
	sum := sha256.Sum256([]byte("pst_" + strings.ReplaceAll(uuid.NewString(), "-", "")))
	p := item.Principal{Actor: agent, OnBehalfOf: user.Actor, Namespace: user.Namespace}
	all := []uuid.UUID{uuid.Nil}
	id, err := k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
		Principal: p, Scopes: all, Powers: powers, Grant: &itemservice.Grant{Scopes: all, Powers: powers}, TokenHash: sum[:],
	})
	if err != nil {
		t.Fatalf("token exchange for %s acting for %s: %v", agent, user.Actor, err)
	}
	p.AgentSession = id
	return p
}

func exQuestion(to string) map[string]any {
	return map[string]any{"f_question": "Ship the hotfix tonight?", "f_context": "The fix is small.",
		"f_choices": []any{"yes", "no"}, "f_recommended": "yes", "f_to": to}
}

func exApproval() map[string]any {
	return map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": 5000, "f_why": "Broken on arrival."}
}

func (w exWorld) create(t *testing.T, p item.Principal, typeID string, version int, f map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.createKey(t, p, newKey(), typeID, version, f)
}

func (w exWorld) createKey(t *testing.T, p item.Principal, key, typeID string, version int, f map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: key, Principal: p, TypeID: typeID,
		TypeVersion: version, Fields: f})
}

func (w exWorld) mustCreate(t *testing.T, p item.Principal, typeID string, version int, f map[string]any) uuid.UUID {
	t.Helper()
	res, err := w.create(t, p, typeID, version, f)
	if err != nil {
		t.Fatalf("%s creates %s@%d: %v", p.Actor, typeID, version, err)
	}
	return res.ItemID
}

func (w exWorld) move(t *testing.T, p item.Principal, id uuid.UUID, to string, f map[string]any) error {
	t.Helper()
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: p,
		ItemID: id, ToState: to, Fields: f})
	return err
}

func (w exWorld) state(t *testing.T, id uuid.UUID) string {
	t.Helper()
	it, err := w.k.Get(testCtx(t), w.bob, id)
	if err != nil {
		t.Fatalf("Get as bob: %v", err)
	}
	return it.State
}

// The assistant's questions and approvals for ana, made by the person
// (ana asks for herself when the kernel refuses the assistant: the
// negative tests need an Item to exist whatever the rule does).
func (w exWorld) anasQuestion(t *testing.T, to item.Principal) uuid.UUID {
	t.Helper()
	return w.mustCreate(t, w.ana, "question", 2, exQuestion(to.Actor))
}

func exForbidden(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("%s: err = %v, want ErrForbidden", what, err)
	}
}

// --- 1. It never answers ---

func TestExchangedAsk_NeverAnswersAQuestion(t *testing.T) {
	w := newExWorld(t)
	// A question to ana (the person it works for), and one to the
	// assistant itself: field:f_to then names it, yet the answer is closed
	// to agents and the move is no withdraw.
	for _, to := range []string{w.ana.Actor, assistant} {
		id := w.mustCreate(t, w.ana, "question", 2, exQuestion(to))
		exForbidden(t, "the assistant answers a question to "+to,
			w.move(t, w.forAna, id, "answered", map[string]any{"f_answer": "yes"}))
		if got := w.state(t, id); got != "asked" {
			t.Errorf("question to %s is %s, want asked", to, got)
		}
	}
}

func TestExchangedAsk_NeverWritesTheAnswerAtCreate(t *testing.T) {
	w := newExWorld(t)
	f := exQuestion(w.ana.Actor)
	f["f_answer"] = "yes"
	_, err := w.create(t, w.forAna, "question", 2, f)
	var fe *itemservice.FieldNotWritableError
	if !errors.As(err, &fe) || !strings.Contains(strings.Join(fe.Fields, ","), "f_answer") {
		t.Errorf("create with f_answer: err = %v, want FieldNotWritableError naming f_answer", err)
	}
}

// --- 2. It never decides an approval ---

func TestExchangedAsk_NeverDecidesAnApproval(t *testing.T) {
	w := newExWorld(t)
	id := w.mustCreate(t, w.ana, "action_approval", 2, exApproval())
	for _, m := range []struct {
		to string
		f  map[string]any
	}{
		{"approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 5000}},
		{"pending", map[string]any{"f_note": "later"}},
		{"refused", map[string]any{"f_reason": "no"}},
	} {
		exForbidden(t, "the assistant (holding approver) moves the approval to "+m.to, w.move(t, w.forAna, id, m.to, m.f))
	}
	if got := w.state(t, id); got != "pending" {
		t.Errorf("approval is %s, want pending", got)
	}
}

func TestExchangedAsk_NeverWritesTheApproversFieldsAtCreate(t *testing.T) {
	w := newExWorld(t)
	planted := map[string]any{"f_approved_target": "order 42", "f_approved_amount": 5000, "f_note": "later", "f_reason": "no"}
	for _, field := range []string{"f_approved_target", "f_approved_amount", "f_note", "f_reason"} {
		f := exApproval()
		f[field] = planted[field]
		_, err := w.create(t, w.forAna, "action_approval", 2, f)
		var fe *itemservice.FieldNotWritableError
		if !errors.As(err, &fe) || !strings.Contains(strings.Join(fe.Fields, ","), field) {
			t.Errorf("create with %s: err = %v, want FieldNotWritableError naming it", field, err)
		}
	}
}

// --- 3. It never updates what it asked ---

func TestExchangedAsk_NeverUpdates(t *testing.T) {
	w := newExWorld(t)
	id := w.mustCreate(t, w.ana, "question", 2, exQuestion(w.ana.Actor))
	_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.forAna, ItemID: id,
		Fields: map[string]any{"f_question": "Something else?"}})
	exForbidden(t, "UpdateItem by the exchanged session", err)
	aid := w.mustCreate(t, w.ana, "action_approval", 2, exApproval())
	_, err = w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.forAna, ItemID: aid,
		Fields: map[string]any{"f_amount": 50}})
	exForbidden(t, "UpdateItem of an approval's proposal by the exchanged session", err)
}

// --- 4. Only Types with the key ---

func TestExchangedAsk_CreatesNoOtherType(t *testing.T) {
	w := newExWorld(t)
	for _, c := range []struct {
		typeID  string
		version int
		f       map[string]any
	}{
		{"question", 1, exQuestion(w.ana.Actor)}, // the older version has no key
		{"action_approval", 1, exApproval()},
		{"mcase", 1, nil},                                    // a plain Type
		{"morder", 1, map[string]any{"f_reference": "PO-1"}}, // a mirrored Type, by CreateItem
	} {
		_, err := w.create(t, w.forAna, c.typeID, c.version, c.f)
		exForbidden(t, "the exchanged session creates "+c.typeID, err)
	}
}

// --- 5. It withdraws only what it created ---

func TestExchangedAsk_WithdrawsOnlyWhatItCreated(t *testing.T) {
	w := newExWorld(t)
	// triage-bot's ask for the same person: the same user, another agent.
	bots := w.mustCreate(t, w.botForAna, "question", 2, exQuestion(w.ana.Actor))
	// One the person asked herself.
	anas := w.mustCreate(t, w.ana, "question", 2, exQuestion(w.sam.Actor))
	for name, id := range map[string]uuid.UUID{"triage-bot's": bots, "ana's own": anas} {
		exForbidden(t, "the assistant for ana withdraws "+name+" question", w.move(t, w.forAna, id, "withdrawn", nil))
		if got := w.state(t, id); got != "asked" {
			t.Errorf("%s question is %s, want asked", name, got)
		}
	}
}

func TestExchangedAsk_AnotherAssistantNeitherWithdrawsNorAnswers(t *testing.T) {
	w := newExWorld(t)
	// ana's assistant asks sam: sam sees the question (he is asked), and so
	// may his assistant; it neither withdraws it nor answers it.
	id, err := w.create(t, w.forAna, "question", 2, exQuestion(w.sam.Actor))
	if err != nil {
		t.Fatalf("the assistant for ana asks sam: %v", err)
	}
	exForbidden(t, "sam's assistant withdraws ana's assistant's question", w.move(t, w.forSam, id.ItemID, "withdrawn", nil))
	exForbidden(t, "sam's assistant answers the question sam is asked",
		w.move(t, w.forSam, id.ItemID, "answered", map[string]any{"f_answer": "yes"}))
	if got := w.state(t, id.ItemID); got != "asked" {
		t.Errorf("question is %s, want asked", got)
	}
}

// --- 6. Another user's assistant gets no more than its person ---

func TestExchangedAsk_AnotherUsersAssistantGetsNoMoreThanItsPerson(t *testing.T) {
	w := newExWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forSam})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	// ana's assistant asks lea: sam may read it, as any member may read an
	// Item at the namespace's top; his assistant reads no more than he does.
	res, err := w.create(t, w.forAna, "question", 2, exQuestion(w.lea.Actor))
	if err != nil {
		t.Fatalf("the assistant for ana asks lea: %v", err)
	}
	asSam, errSam := w.k.Get(ctx, w.sam, res.ItemID)
	asForSam, errForSam := w.k.Get(ctx, w.forSam, res.ItemID)
	if errSam != nil || errForSam != nil || asSam.State != asForSam.State ||
		fmt.Sprint(asSam.Fields) != fmt.Sprint(asForSam.Fields) {
		t.Errorf("sam's assistant reads other than sam: sam %v %v (err %v), assistant %v %v (err %v)",
			asSam.State, asSam.Fields, errSam, asForSam.State, asForSam.Fields, errForSam)
	}
	exForbidden(t, "sam's assistant withdraws ana's assistant's question (not its creator)",
		w.move(t, w.forSam, res.ItemID, "withdrawn", nil))
	if got := w.state(t, res.ItemID); got != "asked" {
		t.Errorf("after sam's assistant's withdraw, state = %q, want asked", got)
	}
	ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forSam, After: from.Next, Mine: true})
	if err != nil {
		t.Fatalf("ListChanges (mine) by sam's assistant: %v", err)
	}
	for _, c := range ch.Changes {
		if c.Item.ID == res.ItemID {
			t.Errorf("ListChanges (mine) by sam's assistant returns ana's assistant's question")
		}
	}
}

// --- 7. A read-only session, a customer ---

func TestExchangedAsk_AReadOnlySessionWritesNothing(t *testing.T) {
	w := newExWorld(t)
	ro := exchangeWith(t, w.k, assistant, w.ana, []string{item.PowerRead})
	_, err := w.create(t, ro, "question", 2, exQuestion(w.ana.Actor))
	exForbidden(t, "a read-only exchanged session asks", err)
	// One that may create but not move: it asks, and does not withdraw.
	noMove := exchangeWith(t, w.k, assistant, w.ana, []string{item.PowerRead, item.PowerCreate})
	res, err := w.create(t, noMove, "question", 2, exQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("an exchanged session with create asks: %v", err)
	}
	exForbidden(t, "an exchanged session without a move power withdraws",
		w.move(t, ro, res.ItemID, "withdrawn", nil))
}

func TestExchangedAsk_ACustomerCannotExchange(t *testing.T) {
	w := newExWorld(t)
	sum := sha256.Sum256([]byte("pst_customer"))
	all := []uuid.UUID{uuid.Nil}
	powers := []string{item.PowerRead, item.PowerCreate, item.PowerTransitionAll}
	_, err := w.k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
		Principal: item.Principal{Actor: assistant, OnBehalfOf: "customer:kim", Namespace: w.ns},
		Scopes:    all, Powers: powers, Grant: &itemservice.Grant{Scopes: all, Powers: powers}, TokenHash: sum[:],
	})
	if !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("an exchange acting for a customer: err = %v, want ErrInvalid", err)
	}
	// And a customer sees nothing the assistant asked for ana.
	res, err := w.create(t, w.forAna, "question", 2, exQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("the assistant for ana asks: %v", err)
	}
	if _, err := w.k.Get(testCtx(t), customer("kim", w.ns), res.ItemID); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("GetItem by a customer: err = %v, want ErrNotFound", err)
	}
}

// --- 8. The replay gate ---

func TestExchangedAsk_ReplayOfAnotherTypesKey_IsRefused(t *testing.T) {
	w := newExWorld(t)
	// The agent's own-token session (same agent, same person: keys are
	// shared) creates a plain case with key K; the exchanged session sends
	// the same request: a fresh one would be refused, so the replay is.
	key := newKey()
	if _, err := w.createKey(t, w.assistantTokenForAna, key, "mcase", 1, nil); err != nil {
		t.Fatalf("the agent-token session creates a case: %v", err)
	}
	_, err := w.createKey(t, w.forAna, key, "mcase", 1, nil)
	exForbidden(t, "the exchanged session replays a case's create", err)
}

func TestExchangedAsk_ReplayOfAnotherMovesKey_IsRefused(t *testing.T) {
	w := newExWorld(t)
	box, err := w.create(t, w.assistantTokenForAna, "mcase", 1, nil)
	if err != nil {
		t.Fatalf("create a case: %v", err)
	}
	// Move it by a key the agent-token session used; the exchanged session
	// replays the same move: no withdraw, so refused.
	key := newKey()
	req := itemservice.TransitionRequest{IdempotencyKey: key, Principal: w.assistantTokenForAna, ItemID: box.ItemID, ToState: "ready"}
	if _, err := w.k.Transition(testCtx(t), req); err != nil {
		t.Fatalf("the agent-token session moves the case: %v", err)
	}
	req.Principal = w.forAna
	_, err = w.k.Transition(testCtx(t), req)
	exForbidden(t, "the exchanged session replays a case's move", err)
	// And an answer the person gave is not the assistant's to replay.
	id := w.mustCreate(t, w.ana, "question", 2, exQuestion(w.ana.Actor))
	akey := newKey()
	ans := itemservice.TransitionRequest{IdempotencyKey: akey, Principal: w.ana, ItemID: id, ToState: "answered",
		Fields: map[string]any{"f_answer": "yes"}}
	if _, err := w.k.Transition(testCtx(t), ans); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	ans.Principal = w.forAna
	_, err = w.k.Transition(testCtx(t), ans)
	if err == nil {
		t.Errorf("the exchanged session replays ana's answer by its key: no error")
	}
}

// --- 9 to 12. It asks, withdraws, reads the answer, survives a restart ---

func TestExchangedAsk_AsksBothTypes_BoundToItsPerson(t *testing.T) {
	w := newExWorld(t)
	for _, c := range []struct {
		typeID string
		f      map[string]any
	}{{"question", exQuestion(w.ana.Actor)}, {"action_approval", exApproval()}} {
		res, err := w.create(t, w.forAna, c.typeID, 2, c.f)
		if err != nil {
			t.Errorf("the exchanged session asks (%s@2): %v", c.typeID, err)
			continue
		}
		if res.CommitSeq <= 0 {
			t.Errorf("%s: commit_seq = %d, want > 0", c.typeID, res.CommitSeq)
		}
		it, err := w.k.Get(testCtx(t), w.forAna, res.ItemID)
		if err != nil {
			t.Fatalf("Get by the exchanged session: %v", err)
		}
		if it.CreatedBy != assistant || it.CreatedOnBehalfOf != w.ana.Actor || it.TypeVersion != 2 {
			t.Errorf("%s: created by %s for %s, version %d; want %s for %s, version 2", c.typeID,
				it.CreatedBy, it.CreatedOnBehalfOf, it.TypeVersion, assistant, w.ana.Actor)
		}
	}
}

func TestExchangedAsk_WithdrawsItsOwn(t *testing.T) {
	w := newExWorld(t)
	for _, c := range []struct {
		typeID string
		f      map[string]any
	}{{"question", exQuestion(w.sam.Actor)}, {"action_approval", exApproval()}} {
		res, err := w.create(t, w.forAna, c.typeID, 2, c.f)
		if err != nil {
			t.Errorf("the exchanged session asks (%s@2): %v", c.typeID, err)
			continue
		}
		if err := w.move(t, w.forAna, res.ItemID, "withdrawn", nil); err != nil {
			t.Errorf("the exchanged session withdraws its %s: %v", c.typeID, err)
		}
		if got := w.state(t, res.ItemID); got != "withdrawn" {
			t.Errorf("%s is %s, want withdrawn", c.typeID, got)
		}
	}
}

func TestExchangedAsk_APersonAnswers_TheAssistantReadsIt(t *testing.T) {
	w := newExWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forAna, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	res, err := w.create(t, w.forAna, "question", 2, exQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("the exchanged session asks: %v", err)
	}
	if err := w.move(t, w.ana, res.ItemID, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forAna, After: from.Next, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	if len(ch.Changes) != 1 || ch.Changes[0].Item.ID != res.ItemID || ch.Changes[0].Item.State != "answered" ||
		ch.Changes[0].Item.Fields["f_answer"] != "no" {
		t.Errorf("changes = %+v, want the question, answered no", ch.Changes)
	}
}

func TestExchangedAsk_ANewSession_ReplaysToTheSameItem(t *testing.T) {
	w := newExWorld(t)
	key := newKey()
	first, err := w.createKey(t, w.forAna, key, "question", 2, exQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("the exchanged session asks: %v", err)
	}
	restarted, _ := exchange(t, w.k, assistant, w.ana)
	again, err := w.createKey(t, restarted, key, "question", 2, exQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("the new session replays the ask: %v", err)
	}
	if again.ItemID != first.ItemID || again.CommitSeq != first.CommitSeq {
		t.Errorf("replay = %+v, want %+v", again, first)
	}
	// The same key with another question is refused.
	if _, err := w.createKey(t, restarted, key, "question", 2, exQuestion(w.sam.Actor)); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("the same key, another question: err = %v, want ErrIdempotencyKeyReuse", err)
	}
	// A withdrawal replays the same way.
	wkey := key + ":withdraw"
	wreq := itemservice.TransitionRequest{IdempotencyKey: wkey, Principal: w.forAna, ItemID: first.ItemID, ToState: "withdrawn"}
	done, err := w.k.Transition(testCtx(t), wreq)
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	wreq.Principal = restarted
	if again, err := w.k.Transition(testCtx(t), wreq); err != nil || again.CommitSeq != done.CommitSeq {
		t.Errorf("the withdrawal replayed in the new session: %+v, %v; want %+v", again, err, done)
	}
}
