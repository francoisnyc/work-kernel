// Tests for "Ask a person", step 4 (the owner's answers at Phase A,
// 2026-12-03): a service principal, service:<id>, a program that runs as a
// server and acts as itself, for nobody. One worker asks people on behalf
// of a process, and serves many people.
//
// A service is closed by default:
//
//   - it creates Items only of a Type whose `services` names it
//     (question@3, action_approval@3 name service:ask-worker);
//   - it writes a field only where writable_by names it;
//   - it makes a move only where allowed lets it in by name
//     (principal:service:<id>), as creator, or by a field: holding it;
//     never by an empty allowed, never by a role, whatever the role table
//     says; except: [creator] excludes it from what it created;
//   - it reads only the Items it created (R1): anything else does not
//     exist for it (NOT_FOUND), on reads and writes alike;
//   - MirrorItem by a service is refused in this step.
//
// It has no agent session and acts for nobody: its events carry
// actor = service:<id> and nothing else. It is the creator, and so the
// requester, of what it asks: it alone withdraws it.
//
// The world: ana, sam, bob (approver) and lea are people; worker is
// service:ask-worker, which question@3 and action_approval@3 name; other
// is service:other-worker, which no repository Type names; triage-bot is
// an agent acting for ana.
//
// Acceptance, negative first:
//
//  1. A service with a session or acting for someone is no principal.
//  2. It creates no Item of a Type that does not name it.
//  3. It writes no field that does not name it: on create, update, or in a
//     move's patch.
//  4. An empty allowed lets no service in.
//  5. A role counts for nothing, whatever the table says.
//  6. It never answers or decides, even asked itself, even "holding"
//     approver.
//  7. except: [creator] excludes it from what it created.
//  8. It reads only what it created: Get, Search, List, ListEvents,
//     ListChanges; a write on another's Item is NOT_FOUND.
//  9. MirrorItem by a service is refused.
//  10. Another service neither reads nor withdraws its asks; a person, an
//     agent and the approver cannot withdraw them either.
//  11. A customer sees nothing it asked.
//
// And:
//
//  12. It asks both Types, as itself, with a commit_seq; the event says so.
//  13. It withdraws its own.
//  14. A person answers, and it hears it through ListChanges (mine,
//     skip_own).
//  15. One service asks many people, and hears each.
//  16. A replay finds the same Item; keys bind to (namespace, service).
//  17. It writes a field that names it, and moves where allowed names it.
package itemservice_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

const (
	askWorker   = "service:ask-worker"
	otherWorker = "service:other-worker"
)

// svcDocSrc names the service in services and on f_title only. Its moves:
// an empty allowed, a role, and creator (with a field it may not write).
const svcDocSrc = `
id: svcdoc
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_note, type: string, writable_by: [people, agents]}
states:
  - {id: open, category: active}
  - {id: closed, category: done}
  - {id: parked, category: waiting}
  - {id: noted, category: done}
transitions:
  - {from: open, to: closed}
  - {from: open, to: parked, allowed: ['role:lead']}
  - {from: open, to: noted, allowed: [creator]}
services: ['service:ask-worker']
`

// svcOtherSrc names another service only.
const svcOtherSrc = `
id: svcother
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, 'service:other-worker']}
states:
  - {id: open, category: active}
services: ['service:other-worker']
`

// svcMoveSrc lets the service move by name, by a field that holds it, and
// by name but not on what it created.
const svcMoveSrc = `
id: svcmove
version: 1
initial_state: open
fields:
  - {id: f_owner, type: principal, writable_by: [people, 'service:ask-worker']}
states:
  - {id: open, category: active}
  - {id: closed, category: done}
  - {id: held, category: waiting}
  - {id: checked, category: done}
transitions:
  - {from: open, to: closed, allowed: ['principal:service:ask-worker']}
  - {from: open, to: held, allowed: ['field:f_owner']}
  - {from: held, to: checked, allowed: ['principal:service:ask-worker'], except: [creator]}
services: ['service:ask-worker']
`

// svcMirrorSrc is mirrored by the service (the load check allows it).
const svcMirrorSrc = `
id: svcmirror
version: 1
initial_state: received
fields:
  - {id: f_reference, type: string}
states:
  - {id: received, category: waiting}
  - {id: shipped, category: done}
mirror: {by: 'service:ask-worker', state: true, owns: all}
`

type svcWorld struct {
	k                  *itemservice.Service
	ns                 string
	ana, sam, bob, lea item.Principal
	worker, other      item.Principal
	botForAna          item.Principal
}

func newSvcWorld(t *testing.T) svcWorld {
	t.Helper()
	k := itemservice.New(pool)
	for _, f := range []string{"question.v1.yaml", "question.v2.yaml", "question.v3.yaml",
		"action_approval.v1.yaml", "action_approval.v2.yaml", "action_approval.v3.yaml"} {
		registerFromFile(t, k, f)
	}
	for _, src := range []string{mCaseSrc, svcDocSrc, svcOtherSrc, svcMirrorSrc} {
		registerInline(t, k, src)
	}
	ns := newNamespace(t, k)
	w := svcWorld{k: k, ns: ns, ana: in(person("ana"), ns), sam: in(person("sam"), ns), bob: in(person("bob"), ns),
		lea: in(person("lea"), ns)}
	w.worker = item.Principal{Actor: askWorker, Namespace: ns}
	w.other = item.Principal{Actor: otherWorker, Namespace: ns}
	grantRoleIn(t, ns, w.bob, "approver")
	w.botForAna = agentTokenSession(t, k, askBot, w.ana)
	return w
}

func (w svcWorld) create(t *testing.T, p item.Principal, typeID string, version int, f map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.createKey(t, p, newKey(), typeID, version, f)
}

func (w svcWorld) createKey(t *testing.T, p item.Principal, key, typeID string, version int, f map[string]any) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: key, Principal: p, TypeID: typeID,
		TypeVersion: version, Fields: f})
}

func (w svcWorld) mustCreate(t *testing.T, p item.Principal, typeID string, version int, f map[string]any) uuid.UUID {
	t.Helper()
	res, err := w.create(t, p, typeID, version, f)
	if err != nil {
		t.Fatalf("%s creates %s@%d: %v", p.Actor, typeID, version, err)
	}
	return res.ItemID
}

func (w svcWorld) move(t *testing.T, p item.Principal, id uuid.UUID, to string, f map[string]any) error {
	t.Helper()
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: p,
		ItemID: id, ToState: to, Fields: f})
	return err
}

func (w svcWorld) state(t *testing.T, id uuid.UUID) string {
	t.Helper()
	it, err := w.k.Get(testCtx(t), w.bob, id)
	if err != nil {
		t.Fatalf("Get as bob: %v", err)
	}
	return it.State
}

func svcForbidden(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("%s: err = %v, want ErrForbidden", what, err)
	}
}

func svcNotFound(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("%s: err = %v, want ErrNotFound", what, err)
	}
}

func svcFieldRefused(t *testing.T, what string, err error, field string) {
	t.Helper()
	var fe *itemservice.FieldNotWritableError
	if !errors.As(err, &fe) || !slices.Contains(fe.Fields, field) {
		t.Errorf("%s: err = %v, want FieldNotWritableError naming %s", what, err, field)
	}
}

func svcQuestion(to string) map[string]any {
	return map[string]any{"f_question": "Ship the hotfix tonight?", "f_context": "The fix is small.",
		"f_choices": []any{"yes", "no"}, "f_recommended": "yes", "f_to": to}
}

func svcApproval() map[string]any {
	return map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": 5000, "f_why": "Broken on arrival."}
}

// --- 1. No session, nobody to act for ---

func TestServiceAsk_ASessionOrAPersonMakesItNoPrincipal(t *testing.T) {
	w := newSvcWorld(t)
	for name, p := range map[string]item.Principal{
		"with an agent session": {Actor: askWorker, Namespace: w.ns, AgentSession: "s-1"},
		"acting for ana":        {Actor: askWorker, Namespace: w.ns, OnBehalfOf: w.ana.Actor},
	} {
		if _, err := w.create(t, p, "question", 3, svcQuestion(w.ana.Actor)); !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("the service %s asks: err = %v, want ErrInvalid", name, err)
		}
	}
	// As itself, it asks.
	if _, err := w.create(t, w.worker, "question", 3, svcQuestion(w.ana.Actor)); err != nil {
		t.Errorf("the service as itself asks: %v", err)
	}
}

// --- 2. Only Types that name it ---

func TestServiceAsk_CreatesNoTypeThatDoesNotNameIt(t *testing.T) {
	w := newSvcWorld(t)
	for _, c := range []struct {
		typeID  string
		version int
		f       map[string]any
	}{
		{"question", 1, svcQuestion(w.ana.Actor)},
		{"question", 2, svcQuestion(w.ana.Actor)}, // names agents and the exchange, not services
		{"action_approval", 1, svcApproval()},
		{"action_approval", 2, svcApproval()},
		{"mcase", 1, nil},                                   // a plain Type: anyone else may create it
		{"svcother", 1, map[string]any{"f_title": "mine?"}}, // names another service
	} {
		_, err := w.create(t, w.worker, c.typeID, c.version, c.f)
		svcForbidden(t, "the service creates "+c.typeID, err)
		// A person may: the Type is not closed to others.
		if c.typeID != "svcother" {
			if _, err := w.create(t, w.ana, c.typeID, c.version, c.f); err != nil {
				t.Errorf("ana creates %s@%d: %v", c.typeID, c.version, err)
			}
		}
	}
	// And the other service, named by svcother, creates it: the name is the rule.
	if _, err := w.create(t, w.other, "svcother", 1, map[string]any{"f_title": "mine"}); err != nil {
		t.Errorf("service:other-worker creates svcother: %v", err)
	}
}

// --- 3. Only fields that name it ---

func TestServiceAsk_WritesNoFieldThatDoesNotNameIt_AtCreate(t *testing.T) {
	w := newSvcWorld(t)
	q := svcQuestion(w.ana.Actor)
	q["f_answer"] = "yes"
	_, err := w.create(t, w.worker, "question", 3, q)
	svcFieldRefused(t, "the service writes the answer at create", err, "f_answer")
	for field, v := range map[string]any{"f_approved_target": "order 42", "f_approved_amount": 5000, "f_note": "later", "f_reason": "no"} {
		a := svcApproval()
		a[field] = v
		_, err := w.create(t, w.worker, "action_approval", 3, a)
		svcFieldRefused(t, "the service writes "+field+" at create", err, field)
	}
	_, err = w.create(t, w.worker, "svcdoc", 1, map[string]any{"f_title": "t", "f_note": "open to agents, not to it"})
	svcFieldRefused(t, "the service writes f_note ([people, agents]) at create", err, "f_note")
}

func TestServiceAsk_WritesNoFieldThatDoesNotNameIt_OnUpdateAndInAMove(t *testing.T) {
	w := newSvcWorld(t)
	id := w.mustCreate(t, w.worker, "svcdoc", 1, map[string]any{"f_title": "t"})
	_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.worker, ItemID: id,
		Fields: map[string]any{"f_note": "n"}})
	svcFieldRefused(t, "the service updates f_note", err, "f_note")
	svcFieldRefused(t, "the service's move writes f_note in its patch",
		w.move(t, w.worker, id, "noted", map[string]any{"f_note": "n"}), "f_note")
	if got := w.state(t, id); got != "open" {
		t.Errorf("svcdoc is %s, want open", got)
	}
}

// --- 4. An empty allowed ---

func TestServiceAsk_AnEmptyAllowedLetsNoServiceIn(t *testing.T) {
	w := newSvcWorld(t)
	id := w.mustCreate(t, w.worker, "svcdoc", 1, map[string]any{"f_title": "t"})
	svcForbidden(t, "the service makes a move whose allowed is empty", w.move(t, w.worker, id, "closed", nil))
	if got := w.state(t, id); got != "open" {
		t.Errorf("svcdoc is %s, want open", got)
	}
	// Anyone else who may see it may.
	if err := w.move(t, w.ana, id, "closed", nil); err != nil {
		t.Errorf("ana makes the same move: %v", err)
	}
}

// --- 5. No role ---

func TestServiceAsk_ARoleCountsForNothing(t *testing.T) {
	w := newSvcWorld(t)
	grantRoleIn(t, w.ns, w.worker, "lead")
	grantRoleIn(t, w.ns, w.worker, "approver")
	id := w.mustCreate(t, w.worker, "svcdoc", 1, map[string]any{"f_title": "t"})
	svcForbidden(t, "the service, the table giving it lead, makes lead's move", w.move(t, w.worker, id, "parked", nil))
	if got := w.state(t, id); got != "open" {
		t.Errorf("svcdoc is %s, want open", got)
	}
}

// --- 6. It never answers or decides ---

func TestServiceAsk_NeverAnswersAQuestion(t *testing.T) {
	w := newSvcWorld(t)
	// A question to ana, and one to the service itself: field:f_to then
	// names it, yet the answer is people's.
	for _, to := range []string{w.ana.Actor, askWorker} {
		id := w.mustCreate(t, w.worker, "question", 3, svcQuestion(to))
		err := w.move(t, w.worker, id, "answered", map[string]any{"f_answer": "yes"})
		svcForbidden(t, "the service answers a question to "+to, err)
		if got := w.state(t, id); got != "asked" {
			t.Errorf("question to %s is %s, want asked", to, got)
		}
	}
}

func TestServiceAsk_NeverDecidesAnApproval(t *testing.T) {
	w := newSvcWorld(t)
	grantRoleIn(t, w.ns, w.worker, "approver") // the table says so; it counts for nothing
	id := w.mustCreate(t, w.worker, "action_approval", 3, svcApproval())
	for _, m := range []struct {
		to string
		f  map[string]any
	}{
		{"approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 5000}},
		{"pending", map[string]any{"f_note": "later"}},
		{"refused", map[string]any{"f_reason": "no"}},
	} {
		svcForbidden(t, "the service moves its approval to "+m.to, w.move(t, w.worker, id, m.to, m.f))
	}
	if got := w.state(t, id); got != "pending" {
		t.Errorf("approval is %s, want pending", got)
	}
}

// --- 7. except: [creator] ---

func TestServiceAsk_ExceptCreatorExcludesIt(t *testing.T) {
	w := newSvcWorld(t)
	registerInline(t, w.k, svcMoveSrc)
	id := w.mustCreate(t, w.worker, "svcmove", 1, map[string]any{"f_owner": askWorker})
	if err := w.move(t, w.worker, id, "held", nil); err != nil {
		t.Fatalf("the service moves by field:f_owner, which holds it: %v", err)
	}
	svcForbidden(t, "the service makes a move except: [creator] keeps from it, on its own Item",
		w.move(t, w.worker, id, "checked", nil))
	if got := w.state(t, id); got != "held" {
		t.Errorf("svcmove is %s, want held", got)
	}
}

// --- 8. It reads only what it created ---

func TestServiceAsk_ReadsOnlyWhatItCreated(t *testing.T) {
	w := newSvcWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker})
	if err != nil {
		t.Fatalf("ListChanges from now, as the service: %v", err)
	}
	word := "w" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	q := svcQuestion(w.bob.Actor)
	q["f_question"] = "Ship " + word + " tonight?"
	anas := w.mustCreate(t, w.ana, "question", 3, q)
	mine := w.mustCreate(t, w.worker, "question", 3, q)

	_, err = w.k.Get(ctx, w.worker, anas)
	svcNotFound(t, "the service reads ana's question", err)
	if _, err := w.k.Get(ctx, w.worker, mine); err != nil {
		t.Errorf("the service reads its own question: %v", err)
	}
	if res, err := w.k.Search(ctx, itemservice.SearchRequest{Principal: w.worker, Query: word}); err != nil {
		t.Errorf("Search as the service: %v", err)
	} else if ids := svcIDs(res.Items); slices.Contains(ids, anas) || !slices.Contains(ids, mine) {
		t.Errorf("Search as the service = %v, want its own question (%s) and not ana's (%s)", ids, mine, anas)
	}
	if res, err := w.k.List(ctx, itemservice.ListRequest{Principal: w.worker}); err != nil {
		t.Errorf("List as the service: %v", err)
	} else if ids := svcIDs(res.Items); slices.Contains(ids, anas) || !slices.Contains(ids, mine) {
		t.Errorf("List as the service = %v, want its own question and not ana's", ids)
	}
	_, err = w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: w.worker, ItemID: anas})
	svcNotFound(t, "the service reads ana's question's history", err)
	ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker, After: from.Next})
	if err != nil {
		t.Fatalf("ListChanges as the service: %v", err)
	}
	for _, c := range ch.Changes {
		if c.Item.ID == anas {
			t.Errorf("ListChanges (not mine) as the service returns ana's question")
		}
	}
	// A write on an Item it may not read: it does not exist.
	svcNotFound(t, "the service withdraws ana's question", w.move(t, w.worker, anas, "withdrawn", nil))
	_, err = w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.worker, ItemID: anas,
		Fields: map[string]any{"f_context": "planted"}})
	svcNotFound(t, "the service updates ana's question", err)
	// Nor does it create inside one.
	_, err = w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.worker, TypeID: "question",
		TypeVersion: 3, Fields: svcQuestion(w.ana.Actor), ContainerID: &anas})
	if !errors.Is(err, itemservice.ErrNotFound) && !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the service creates inside ana's question: err = %v, want ErrNotFound or ErrForbidden", err)
	}
}

func svcIDs(items []item.Item) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// --- 9. No mirror ---

func TestServiceAsk_MirrorItemIsRefused(t *testing.T) {
	w := newSvcWorld(t)
	_, err := w.k.Mirror(testCtx(t), itemservice.MirrorRequest{IdempotencyKey: newKey(), Principal: w.worker,
		TypeID: "svcmirror", TypeVersion: 1, ExternalID: "PO-1", SourceSeq: 1, State: "received",
		Fields: map[string]any{"f_reference": "PO-1"}})
	svcForbidden(t, "MirrorItem by the service its Type names", err)
}

// --- 10. Who withdraws ---

func TestServiceAsk_OnlyItWithdrawsItsAsks(t *testing.T) {
	w := newSvcWorld(t)
	qid := w.mustCreate(t, w.worker, "question", 3, svcQuestion(w.ana.Actor))
	aid := w.mustCreate(t, w.worker, "action_approval", 3, svcApproval())
	for _, id := range []uuid.UUID{qid, aid} {
		// Another service cannot even see it.
		_, err := w.k.Get(testCtx(t), w.other, id)
		svcNotFound(t, "another service reads the service's ask", err)
		svcNotFound(t, "another service withdraws the service's ask", w.move(t, w.other, id, "withdrawn", nil))
		// The person asked, an agent for her, the approver: not the creator.
		for name, p := range map[string]item.Principal{"ana": w.ana, "triage-bot for ana": w.botForAna, "bob": w.bob} {
			svcForbidden(t, name+" withdraws the service's ask", w.move(t, p, id, "withdrawn", nil))
		}
		if got := w.state(t, id); got == "withdrawn" {
			t.Errorf("the service's ask is withdrawn by someone else")
		}
	}
}

// --- 11. Customers ---

func TestServiceAsk_ACustomerSeesNothingItAsked(t *testing.T) {
	w := newSvcWorld(t)
	id := w.mustCreate(t, w.worker, "question", 3, svcQuestion(w.ana.Actor))
	_, err := w.k.Get(testCtx(t), customer("kim", w.ns), id)
	svcNotFound(t, "a customer reads the service's question", err)
}

// --- 12 to 17. It asks, withdraws, hears, serves many, replays, moves ---

func TestServiceAsk_AsksBothTypes_AsItself(t *testing.T) {
	w := newSvcWorld(t)
	for _, c := range []struct {
		typeID string
		f      map[string]any
	}{{"question", svcQuestion(w.ana.Actor)}, {"action_approval", svcApproval()}} {
		res, err := w.create(t, w.worker, c.typeID, 3, c.f)
		if err != nil {
			t.Errorf("the service asks (%s@3): %v", c.typeID, err)
			continue
		}
		if res.CommitSeq <= 0 {
			t.Errorf("%s: commit_seq = %d, want > 0", c.typeID, res.CommitSeq)
		}
		it, err := w.k.Get(testCtx(t), w.worker, res.ItemID)
		if err != nil {
			t.Fatalf("Get by the service: %v", err)
		}
		if it.CreatedBy != askWorker || it.CreatedOnBehalfOf != "" || it.TypeVersion != 3 {
			t.Errorf("%s: created by %q for %q, version %d; want %s for nobody, version 3", c.typeID,
				it.CreatedBy, it.CreatedOnBehalfOf, it.TypeVersion, askWorker)
		}
		ev, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: w.bob, ItemID: res.ItemID})
		if err != nil || len(ev.Events) == 0 {
			t.Fatalf("ListEvents as bob: %v (%d events)", err, len(ev.Events))
		}
		if e := ev.Events[0]; e.Op != "create" || e.Actor != askWorker || e.OnBehalfOf != "" {
			t.Errorf("%s: the create's event: op %s, actor %q, on_behalf_of %q; want create by %s for nobody",
				c.typeID, e.Op, e.Actor, e.OnBehalfOf, askWorker)
		}
	}
}

func TestServiceAsk_WithdrawsItsOwn(t *testing.T) {
	w := newSvcWorld(t)
	for _, c := range []struct {
		typeID string
		f      map[string]any
	}{{"question", svcQuestion(w.sam.Actor)}, {"action_approval", svcApproval()}} {
		res, err := w.create(t, w.worker, c.typeID, 3, c.f)
		if err != nil {
			t.Errorf("the service asks (%s@3): %v", c.typeID, err)
			continue
		}
		if err := w.move(t, w.worker, res.ItemID, "withdrawn", nil); err != nil {
			t.Errorf("the service withdraws its %s: %v", c.typeID, err)
		}
		if got := w.state(t, res.ItemID); got != "withdrawn" {
			t.Errorf("%s is %s, want withdrawn", c.typeID, got)
		}
	}
}

func TestServiceAsk_APersonAnswers_TheServiceHearsIt(t *testing.T) {
	w := newSvcWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	id := w.mustCreate(t, w.worker, "question", 3, svcQuestion(w.ana.Actor))
	if err := w.move(t, w.ana, id, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker, After: from.Next, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	if len(ch.Changes) != 1 || ch.Changes[0].Item.ID != id || ch.Changes[0].Item.State != "answered" ||
		ch.Changes[0].Item.Fields["f_answer"] != "no" {
		t.Errorf("changes = %+v, want the question, answered no", ch.Changes)
	}
}

func TestServiceAsk_OneServiceAsksManyPeople(t *testing.T) {
	w := newSvcWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	toAna := w.mustCreate(t, w.worker, "question", 3, svcQuestion(w.ana.Actor))
	toSam := w.mustCreate(t, w.worker, "question", 3, svcQuestion(w.sam.Actor))
	refund := w.mustCreate(t, w.worker, "action_approval", 3, svcApproval())
	if err := w.move(t, w.ana, toAna, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	if err := w.move(t, w.sam, toSam, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("sam answers: %v", err)
	}
	// The approver is not the requester: the service is.
	if err := w.move(t, w.bob, refund, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 500}); err != nil {
		t.Fatalf("bob approves the service's request: %v", err)
	}
	ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.worker, After: from.Next, Mine: true, SkipOwn: true})
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	got := map[uuid.UUID]string{}
	for _, c := range ch.Changes {
		got[c.Item.ID] = c.Item.State
	}
	want := map[uuid.UUID]string{toAna: "answered", toSam: "answered", refund: "approved"}
	if len(got) != len(want) || got[toAna] != want[toAna] || got[toSam] != want[toSam] || got[refund] != want[refund] {
		t.Errorf("changes = %v, want %v (and none of its own creates)", got, want)
	}
}

func TestServiceAsk_AReplayFindsTheSameItem(t *testing.T) {
	w := newSvcWorld(t)
	key := newKey()
	first, err := w.createKey(t, w.worker, key, "question", 3, svcQuestion(w.ana.Actor))
	if err != nil {
		t.Fatalf("the service asks: %v", err)
	}
	again, err := w.createKey(t, w.worker, key, "question", 3, svcQuestion(w.ana.Actor))
	if err != nil || again.ItemID != first.ItemID || again.CommitSeq != first.CommitSeq {
		t.Errorf("replay = %+v, %v; want %+v", again, err, first)
	}
	if _, err := w.createKey(t, w.worker, key, "question", 3, svcQuestion(w.sam.Actor)); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("the same key, another question: err = %v, want ErrIdempotencyKeyReuse", err)
	}
	// Keys are the service's own: ana's key is not its, nor its ana's.
	if res, err := w.createKey(t, w.ana, key, "question", 3, svcQuestion(w.sam.Actor)); err != nil || res.ItemID == first.ItemID {
		t.Errorf("ana creates with the service's key: %+v, %v; want a new Item", res, err)
	}
	if res, err := w.createKey(t, w.other, key, "svcother", 1, map[string]any{"f_title": "t"}); err != nil || res.ItemID == first.ItemID {
		t.Errorf("another service creates with the service's key: %+v, %v; want a new Item", res, err)
	}
}

func TestServiceAsk_WritesAFieldThatNamesIt(t *testing.T) {
	w := newSvcWorld(t)
	id := w.mustCreate(t, w.worker, "svcdoc", 1, map[string]any{"f_title": "first"})
	if _, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.worker, ItemID: id,
		Fields: map[string]any{"f_title": "second"}}); err != nil {
		t.Errorf("the service updates f_title, which names it: %v", err)
	}
	if err := w.move(t, w.worker, id, "noted", nil); err != nil {
		t.Errorf("the service makes its creator's move, writing nothing: %v", err)
	}
}

func TestServiceAsk_MovesWhereAllowedNamesIt(t *testing.T) {
	w := newSvcWorld(t)
	registerInline(t, w.k, svcMoveSrc)
	id := w.mustCreate(t, w.worker, "svcmove", 1, nil)
	if err := w.move(t, w.worker, id, "closed", nil); err != nil {
		t.Errorf("the service moves by principal:service:ask-worker: %v", err)
	}
	// A person may not: the move is the service's by name.
	other := w.mustCreate(t, w.worker, "svcmove", 1, nil)
	svcForbidden(t, "ana makes the service's move", w.move(t, w.ana, other, "closed", nil))
}
