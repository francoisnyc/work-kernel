// Tests for private asks (the owner's answers at Phase A, 2026-12-03, as
// the coordinator relayed them). A Type version may say who reads its
// Items, on top of their scope:
//
//	readers: [creator, 'field:f_to']      question@4
//	readers: [creator, 'role:approver']   action_approval@4
//
// The rule is judged at every read. creator is whoever asked, as a whole:
// the person an agent acted for and that person's agents, or the service
// itself. field: and role: match people only: an agent reads a private
// ask only as part of its creator. Everyone else is answered exactly as
// for an Item that does not exist, on every path.
//
// The world: ana, sam, lea and dana are people; bob holds approver.
// triage-bot is a server agent acting for ana (its own token); the
// assistant acts for ana, sam, lea and bob in sessions their own
// credentials started (the exchange), and holds approver itself, to show
// that a role does not let an agent read. ask-worker is the service the
// two Types name; other-worker is another service.
//
// Acceptance, negative first:
//
//  1. An outsider reads nothing of a private ask, on any path: Get,
//     ListEvents, every write (answered as for an Item that is not there),
//     Search, List, Count, ListChanges, the links and rollups of another
//     Item, "waiting on me" and a role's queue.
//  2. Another user's assistant reads no more than its person (the @4 twin
//     of step 3's test), and the assistant of the person asked reads less.
//  3. A colleague plants nothing on an approval she cannot read.
//  4. A role taken away hides the approval at the next read; a role given
//     shows it.
//  5. f_to pointed at someone else: they read, the person asked before
//     does not. Pointing it away from yourself is refused.
//  6. Nothing is created inside, or moved into, a private ask.
//  7. A ListChanges cursor names no Item the caller cannot read.
//
// And:
//
//  8. Each asker asks on @4, waits with ListChanges (mine), reads the
//     answer or the decision, and withdraws: the server agent, the
//     assistant, the service.
//  9. The requester reads the decision of their approval.
//  10. @1 to @3 are read as before.
package itemservice_test

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// paNoteSrc is a plain Type everyone reads: it links to anything and
// counts what it links to, so a link and a rollup can point at an ask.
const paNoteSrc = `
id: panote
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents]}
states:
  - {id: open, category: active}
links:
  - {name: watches, inverse: watched_by, targets: ['*'], max: one}
rollups:
  - {id: seen, over: watches, count_by: state}
`

type paWorld struct {
	k                        *itemservice.Service
	ns                       string
	ana, sam, bob, lea, dana item.Principal
	botForAna                item.Principal // triage-bot, its own token
	forAna, forSam, forLea   item.Principal // the assistant, exchanged sessions
	forBob                   item.Principal // the assistant for an approver
	worker, other            item.Principal // services
}

func newPaWorld(t *testing.T) paWorld {
	t.Helper()
	k := itemservice.New(pool)
	for _, f := range []string{"question.v1.yaml", "question.v2.yaml", "question.v3.yaml", "question.v4.yaml",
		"action_approval.v1.yaml", "action_approval.v2.yaml", "action_approval.v3.yaml", "action_approval.v4.yaml"} {
		registerFromFile(t, k, f)
	}
	registerInline(t, k, paNoteSrc)
	ns := newNamespace(t, k)
	w := paWorld{k: k, ns: ns, ana: in(person("ana"), ns), sam: in(person("sam"), ns), bob: in(person("bob"), ns),
		lea: in(person("lea"), ns), dana: in(person("dana"), ns)}
	grantRoleIn(t, ns, w.bob, "approver")
	grantRoleIn(t, ns, item.Principal{Actor: assistant}, "approver")
	w.botForAna = agentTokenSession(t, k, askBot, w.ana)
	w.forAna, _ = exchange(t, k, assistant, w.ana)
	w.forSam, _ = exchange(t, k, assistant, w.sam)
	w.forLea, _ = exchange(t, k, assistant, w.lea)
	w.forBob, _ = exchange(t, k, assistant, w.bob)
	w.worker = item.Principal{Actor: askWorker, Namespace: ns}
	w.other = item.Principal{Actor: otherWorker, Namespace: ns}
	return w
}

func paQuestion(to string) map[string]any {
	return map[string]any{"f_question": "Ship the hotfix tonight?", "f_context": "The fix is small.",
		"f_choices": []any{"yes", "no"}, "f_recommended": "yes", "f_to": to}
}

func paApproval() map[string]any {
	return map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": 5000, "f_why": "Broken on arrival."}
}

func (w paWorld) create(t *testing.T, p item.Principal, typeID string, version int, f map[string]any, in *uuid.UUID) (itemservice.WriteResult, error) {
	t.Helper()
	return w.k.Create(testCtx(t), itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: p, TypeID: typeID,
		TypeVersion: version, Fields: f, ContainerID: in})
}

func (w paWorld) mustCreate(t *testing.T, p item.Principal, typeID string, version int, f map[string]any) uuid.UUID {
	t.Helper()
	res, err := w.create(t, p, typeID, version, f, nil)
	if err != nil {
		t.Fatalf("%s (for %q) creates %s@%d: %v", p.Actor, p.OnBehalfOf, typeID, version, err)
	}
	return res.ItemID
}

func (w paWorld) move(t *testing.T, p item.Principal, id uuid.UUID, to string, f map[string]any) error {
	t.Helper()
	_, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: p,
		ItemID: id, ToState: to, Fields: f})
	return err
}

func (w paWorld) update(t *testing.T, p item.Principal, id uuid.UUID, f map[string]any) error {
	t.Helper()
	_, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id, Fields: f})
	return err
}

// note creates a plain note as p; watching makes it link to an Item.
func (w paWorld) note(t *testing.T, p item.Principal, title string) uuid.UUID {
	t.Helper()
	return w.mustCreate(t, p, "panote", 1, map[string]any{"f_title": title})
}

func (w paWorld) watch(t *testing.T, p item.Principal, note, target uuid.UUID) {
	t.Helper()
	if _, err := w.k.Link(testCtx(t), itemservice.LinkRequest{IdempotencyKey: newKey(), Principal: p,
		SourceID: note, LinkType: "watches", TargetID: target}); err != nil {
		t.Fatalf("%s links the note to the ask: %v", p.Actor, err)
	}
}

// paWho names a principal in a failure message.
func paWho(p item.Principal) string {
	if p.OnBehalfOf != "" {
		return p.Actor + " for " + p.OnBehalfOf
	}
	return p.Actor
}

// paClass is the kind of answer a call gave: what a caller can tell apart.
func paClass(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, itemservice.ErrNotFound):
		return "not found"
	case errors.Is(err, itemservice.ErrForbidden):
		return "forbidden"
	case errors.Is(err, itemservice.ErrNeedsApproval):
		return "needs approval"
	case errors.Is(err, itemservice.ErrInvalid):
		return "invalid"
	case errors.Is(err, itemservice.ErrRejected):
		return "rejected"
	}
	return "other: " + err.Error()
}

// paOps is every call that names one Item: a read or a write. Each runs
// against the Item given, with a note the caller reads for the calls that
// need a second Item.
func (w paWorld) paOps(t *testing.T, p item.Principal, note uuid.UUID) map[string]func(id uuid.UUID) error {
	ctx := testCtx(t)
	return map[string]func(id uuid.UUID) error{
		"Get": func(id uuid.UUID) error { _, err := w.k.Get(ctx, p, id); return err },
		"ListEvents": func(id uuid.UUID) error {
			_, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: p, ItemID: id})
			return err
		},
		"List (its children)": func(id uuid.UUID) error {
			_, err := w.k.List(ctx, itemservice.ListRequest{Principal: p, ContainerID: &id})
			return err
		},
		"Update (a field)": func(id uuid.UUID) error {
			return w.update(t, p, id, map[string]any{"f_context": "planted", "f_why": "planted"})
		},
		"Update (the approver's amount)": func(id uuid.UUID) error {
			return w.update(t, p, id, map[string]any{"f_approved_amount": 1})
		},
		"Update (readers)": func(id uuid.UUID) error {
			_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: id,
				Policy: &itemservice.PolicyPatch{Readers: []string{p.Actor}}})
			return err
		},
		"Transition (withdraw)": func(id uuid.UUID) error { return w.move(t, p, id, "withdrawn", nil) },
		"Transition (answer)": func(id uuid.UUID) error {
			return w.move(t, p, id, "answered", map[string]any{"f_answer": "yes"})
		},
		"Transition (approve)": func(id uuid.UUID) error {
			return w.move(t, p, id, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 1})
		},
		"Migrate (dry run)": func(id uuid.UUID) error {
			_, err := w.k.Migrate(ctx, itemservice.MigrateRequest{Principal: p, ItemID: id, TypeID: "question",
				TypeVersion: 4, ValidateOnly: true})
			return err
		},
		"Create (inside it)": func(id uuid.UUID) error {
			_, err := w.create(t, p, "panote", 1, map[string]any{"f_title": "inside"}, &id)
			return err
		},
		"Update (move a note into it)": func(id uuid.UUID) error {
			_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: p, ItemID: note,
				Move: &itemservice.Move{To: &id}})
			return err
		},
		"Link (a note to it)": func(id uuid.UUID) error {
			_, err := w.k.Link(ctx, itemservice.LinkRequest{IdempotencyKey: newKey(), Principal: p,
				SourceID: note, LinkType: "watches", TargetID: id})
			return err
		},
	}
}

// paListed runs every read that returns many Items as p, and reports each
// that returned the Item, or counted it.
func (w paWorld) paListed(t *testing.T, p item.Principal, id uuid.UUID, typeID string, from string) []string {
	t.Helper()
	ctx := testCtx(t)
	var found []string
	has := func(items []item.Item) bool {
		return slices.ContainsFunc(items, func(it item.Item) bool { return it.ID == id })
	}
	search := func(name string, req itemservice.SearchRequest) {
		t.Helper()
		req.Principal = p
		res, err := w.k.Search(ctx, req)
		if err != nil {
			// A caller with no such queue (a service has no role) is
			// refused: that returns nothing.
			return
		}
		if has(res.Items) {
			found = append(found, name)
		}
	}
	search("Search (words)", itemservice.SearchRequest{Query: "hotfix"})
	search("Search (words of the approval)", itemservice.SearchRequest{Query: "refund"})
	search("Search (its Type)", itemservice.SearchRequest{Filter: itemservice.Filter{TypeIDs: []string{typeID}}})
	search("Search (everything)", itemservice.SearchRequest{})
	search("Search (waiting on me)", itemservice.SearchRequest{Filter: itemservice.Filter{WaitingOn: "me"}})
	search("Search (waiting on role:approver)", itemservice.SearchRequest{Filter: itemservice.Filter{WaitingOn: "role:approver"}})
	if res, err := w.k.List(ctx, itemservice.ListRequest{Principal: p}); err == nil && has(res.Items) {
		found = append(found, "List (the top level)")
	}
	for name, f := range map[string]itemservice.Filter{
		"Count (its Type)":                 {TypeIDs: []string{typeID}},
		"Count (waiting on me)":            {TypeIDs: []string{typeID}, WaitingOn: "me"},
		"Count (waiting on role:approver)": {TypeIDs: []string{typeID}, WaitingOn: "role:approver"},
	} {
		if n, err := w.k.Count(ctx, itemservice.CountRequest{Principal: p, Filter: f}); err == nil && (n.Count != 0 || n.Capped) {
			found = append(found, fmt.Sprintf("%s = %d (capped %v)", name, n.Count, n.Capped))
		}
	}
	if from != "" {
		ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: p, After: from})
		if err != nil {
			t.Fatalf("ListChanges as %s: %v", paWho(p), err)
		}
		if slices.ContainsFunc(ch.Changes, func(c itemservice.Change) bool { return c.Item.ID == id }) {
			found = append(found, "ListChanges")
		}
	}
	return found
}

// paAsk is one private ask and who is concerned by it.
type paAsk struct {
	name      string
	typeID    string
	asker     func(w paWorld) item.Principal
	fields    func(w paWorld) map[string]any
	readers   func(w paWorld) []item.Principal
	outsiders func(w paWorld) []item.Principal
}

var paAsks = []paAsk{
	{
		name: "a question triage-bot asks lea for ana", typeID: "question",
		asker:  func(w paWorld) item.Principal { return w.botForAna },
		fields: func(w paWorld) map[string]any { return paQuestion(w.lea.Actor) },
		readers: func(w paWorld) []item.Principal {
			return []item.Principal{w.ana, w.botForAna, w.forAna, w.lea}
		},
		outsiders: func(w paWorld) []item.Principal {
			// sam, a colleague; his assistant; bob, an approver nobody
			// asked; the assistant of the person asked; both services.
			return []item.Principal{w.sam, w.dana, w.forSam, w.bob, w.forBob, w.forLea, w.worker, w.other}
		},
	},
	{
		name: "an approval triage-bot asks for ana", typeID: "action_approval",
		asker:  func(w paWorld) item.Principal { return w.botForAna },
		fields: func(w paWorld) map[string]any { return paApproval() },
		readers: func(w paWorld) []item.Principal {
			return []item.Principal{w.ana, w.botForAna, w.forAna, w.bob}
		},
		outsiders: func(w paWorld) []item.Principal {
			// sam and dana, colleagues; lea; the assistant, though it
			// holds approver itself, for sam and for bob the approver;
			// both services.
			return []item.Principal{w.sam, w.dana, w.lea, w.forSam, w.forBob, w.forLea, w.worker, w.other}
		},
	},
	{
		name: "a question the service asks lea", typeID: "question",
		asker:   func(w paWorld) item.Principal { return w.worker },
		fields:  func(w paWorld) map[string]any { return paQuestion(w.lea.Actor) },
		readers: func(w paWorld) []item.Principal { return []item.Principal{w.worker, w.lea} },
		outsiders: func(w paWorld) []item.Principal {
			return []item.Principal{w.ana, w.sam, w.bob, w.botForAna, w.forAna, w.forLea, w.other}
		},
	},
	{
		name: "an approval the service asks", typeID: "action_approval",
		asker:   func(w paWorld) item.Principal { return w.worker },
		fields:  func(w paWorld) map[string]any { return paApproval() },
		readers: func(w paWorld) []item.Principal { return []item.Principal{w.worker, w.bob} },
		outsiders: func(w paWorld) []item.Principal {
			return []item.Principal{w.ana, w.sam, w.lea, w.botForAna, w.forAna, w.forBob, w.other}
		},
	},
	{
		name: "a question ana asks lea herself", typeID: "question",
		asker:  func(w paWorld) item.Principal { return w.ana },
		fields: func(w paWorld) map[string]any { return paQuestion(w.lea.Actor) },
		readers: func(w paWorld) []item.Principal {
			return []item.Principal{w.ana, w.botForAna, w.forAna, w.lea}
		},
		outsiders: func(w paWorld) []item.Principal {
			return []item.Principal{w.sam, w.bob, w.forSam, w.forLea, w.worker, w.other}
		},
	},
}

// --- 1. An outsider reads nothing, on any path ---

func TestPrivateAsk_AnOutsiderIsAnsweredAsForAnItemThatIsNotThere(t *testing.T) {
	for _, a := range paAsks {
		t.Run(a.name, func(t *testing.T) {
			w := newPaWorld(t)
			id := w.mustCreate(t, a.asker(w), a.typeID, 4, a.fields(w))
			for _, p := range a.outsiders(w) {
				// A note the outsider reads, for the calls that need one.
				note := w.note(t, w.ana, "a note for "+paWho(p))
				for name, op := range w.paOps(t, p, note) {
					// The same call on an Item that does not exist: the
					// outsider must not be able to tell the two apart.
					missing, got := paClass(op(uuid.New())), paClass(op(id))
					if got == "ok" || got != missing {
						t.Errorf("%s, %s: answered %q; an Item that is not there is answered %q", paWho(p), name, got, missing)
					}
				}
				// A person, and a service, is told "not found" by a read.
				for _, name := range []string{"Get", "ListEvents"} {
					if got := paClass(w.paOps(t, p, note)[name](id)); got != "not found" {
						t.Errorf("%s, %s: answered %q, want not found", paWho(p), name, got)
					}
				}
			}
			// Nothing an outsider tried changed the ask.
			it, err := w.k.Get(testCtx(t), a.asker(w), id)
			if err != nil {
				t.Fatalf("the asker no longer reads its ask, so a write by an outsider went through: %v", err)
			}
			if it.ItemSeq != 1 || it.Fields["f_approved_amount"] != nil || it.Fields["f_answer"] != nil {
				t.Errorf("after the outsiders' writes: item_seq %d, fields %v; want the ask as created", it.ItemSeq, it.Fields)
			}
		})
	}
}

func TestPrivateAsk_AnOutsiderFindsItInNoListCountOrChange(t *testing.T) {
	for _, a := range paAsks {
		t.Run(a.name, func(t *testing.T) {
			w := newPaWorld(t)
			cursors := map[string]string{}
			everyone := append(a.readers(w), a.outsiders(w)...)
			for _, p := range everyone {
				from, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p})
				if err != nil {
					t.Fatalf("ListChanges from now as %s: %v", paWho(p), err)
				}
				cursors[paWho(p)] = from.Next
			}
			id := w.mustCreate(t, a.asker(w), a.typeID, 4, a.fields(w))
			for _, p := range a.outsiders(w) {
				if found := w.paListed(t, p, id, a.typeID, cursors[paWho(p)]); len(found) > 0 {
					t.Errorf("%s finds the ask in: %s", paWho(p), strings.Join(found, "; "))
				}
			}
			// The people it concerns find it (so the test above is not
			// passing on an empty world).
			for _, p := range a.readers(w) {
				if _, err := w.k.Get(testCtx(t), p, id); err != nil {
					t.Errorf("%s reads the ask: %v", paWho(p), err)
				}
				found := w.paListed(t, p, id, a.typeID, cursors[paWho(p)])
				for _, want := range []string{"Search (its Type)", "List (the top level)", "Count (its Type) = 1 (capped false)", "ListChanges"} {
					if !slices.Contains(found, want) {
						t.Errorf("%s does not find the ask in %s (found in: %v)", paWho(p), want, found)
					}
				}
			}
		})
	}
}

// A link to a private ask, and a rollup over it, tell an outsider nothing:
// the link is restricted and names no Item; the rollup does not count it.
func TestPrivateAsk_LinksAndRollupsOfAnotherItemHideIt(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	q := w.mustCreate(t, w.botForAna, "question", 4, paQuestion(w.lea.Actor))
	note := w.note(t, w.ana, "watching the question")
	w.watch(t, w.ana, note, q)

	counted := func(it item.Item) int64 {
		var n int64
		for _, c := range it.Rollups["seen"].Counts {
			n += c
		}
		return n
	}
	asAna, err := w.k.Get(ctx, w.ana, note)
	if err != nil {
		t.Fatalf("ana reads the note: %v", err)
	}
	if len(asAna.Links) != 1 || asAna.Links[0].Other != q || asAna.Links[0].Restricted || counted(asAna) != 1 {
		t.Fatalf("ana's note: links %+v, seen %d; want one link to the question, counted once", asAna.Links, counted(asAna))
	}
	for _, p := range []item.Principal{w.sam, w.bob, w.forSam, w.forLea} {
		it, err := w.k.Get(ctx, p, note)
		if err != nil {
			t.Fatalf("%s reads the note: %v", paWho(p), err)
		}
		for _, l := range it.Links {
			if l.Other == q || !l.Restricted {
				t.Errorf("%s reads the note's link %+v; want it restricted, naming no Item", paWho(p), l)
			}
		}
		if n := counted(it); n != 0 {
			t.Errorf("%s: the note's rollup counts %d Items, want 0 (it counts only what the reader sees)", paWho(p), n)
		}
		// A search for what links to the question finds nothing either.
		res, err := w.k.Search(ctx, itemservice.SearchRequest{Principal: p,
			Filter: itemservice.Filter{Links: []itemservice.LinkFilter{{LinkType: "watches", Direction: item.LinkOutgoing, ItemID: q}}}})
		if err == nil && len(res.Items) > 0 {
			t.Errorf("%s finds %d Items that watch the question, want none", paWho(p), len(res.Items))
		}
	}
}

// --- 2. Another user's assistant reads no more than its person ---

// The @4 twin of TestExchangedAsk_AnotherUsersAssistantGetsNoMoreThanItsPerson:
// on question@2, sam reads the question ana's assistant put to lea, and so
// does his assistant. On @4 neither does.
func TestPrivateAsk_AnotherUsersAssistantReadsNoMoreThanItsPerson(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forSam})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	res, err := w.create(t, w.forAna, "question", 4, paQuestion(w.lea.Actor), nil)
	if err != nil {
		t.Fatalf("the assistant for ana asks lea: %v", err)
	}
	_, errSam := w.k.Get(ctx, w.sam, res.ItemID)
	_, errForSam := w.k.Get(ctx, w.forSam, res.ItemID)
	if !errors.Is(errSam, itemservice.ErrNotFound) || !errors.Is(errForSam, itemservice.ErrNotFound) {
		t.Errorf("sam reads it: err %v; his assistant: err %v; want ErrNotFound for both", errSam, errForSam)
	}
	// It withdraws nothing it cannot read, and is told no more than for an
	// Item that is not there.
	missing := paClass(w.move(t, w.forSam, uuid.New(), "withdrawn", nil))
	if got := paClass(w.move(t, w.forSam, res.ItemID, "withdrawn", nil)); got == "ok" || got != missing {
		t.Errorf("sam's assistant withdraws ana's assistant's question: answered %q, want %q", got, missing)
	}
	for _, mine := range []bool{true, false} {
		ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.forSam, After: from.Next, Mine: mine})
		if err != nil {
			t.Fatalf("ListChanges (mine %v) by sam's assistant: %v", mine, err)
		}
		for _, c := range ch.Changes {
			if c.Item.ID == res.ItemID {
				t.Errorf("ListChanges (mine %v) by sam's assistant returns ana's assistant's question", mine)
			}
		}
	}
	// lea is asked and reads it; her assistant does not (field: matches
	// people only), so it reads less than its person, never more.
	if it, err := w.k.Get(ctx, w.lea, res.ItemID); err != nil || it.State != "asked" {
		t.Errorf("lea reads the question she is asked: state %q, err %v", it.State, err)
	}
	if _, err := w.k.Get(ctx, w.forLea, res.ItemID); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("lea's assistant reads the question lea is asked: err %v, want ErrNotFound", err)
	}
	// ana's assistant, which asked, and ana read it.
	for _, p := range []item.Principal{w.forAna, w.ana} {
		if it, err := w.k.Get(ctx, p, res.ItemID); err != nil || it.State != "asked" {
			t.Errorf("%s reads the question: state %q, err %v", paWho(p), it.State, err)
		}
	}
}

// --- 3. A colleague plants nothing ---

// On action_approval@1 dana, who is no approver, writes f_approved_amount
// (people write the field; ask_test.go). On @4 she cannot read the
// approval, so she writes nothing on it.
func TestPrivateAsk_AColleaguePlantsNoApprovedAmount(t *testing.T) {
	w := newPaWorld(t)
	id := w.mustCreate(t, w.botForAna, "action_approval", 4, paApproval())
	if err := w.update(t, w.dana, id, map[string]any{"f_approved_amount": 5000}); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("dana plants an approved amount: err %v, want ErrNotFound", err)
	}
	it, err := w.k.Get(testCtx(t), w.bob, id)
	if err != nil {
		t.Fatalf("bob, an approver, reads the approval: %v", err)
	}
	if it.Fields["f_approved_amount"] != nil || it.ItemSeq != 1 {
		t.Errorf("f_approved_amount = %v, item_seq %d; want nothing written", it.Fields["f_approved_amount"], it.ItemSeq)
	}
}

// --- 4. The approver role's holders change ---

func TestPrivateAsk_ARoleTakenAwayHidesItAndARoleGivenShowsIt(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	id := w.mustCreate(t, w.botForAna, "action_approval", 4, paApproval())
	queue := func(p item.Principal) bool {
		res, err := w.k.Search(ctx, itemservice.SearchRequest{Principal: p,
			Filter: itemservice.Filter{WaitingOn: "role:approver"}})
		if err != nil {
			t.Fatalf("the approvers' queue as %s: %v", p.Actor, err)
		}
		return slices.ContainsFunc(res.Items, func(it item.Item) bool { return it.ID == id })
	}
	if _, err := w.k.Get(ctx, w.bob, id); err != nil || !queue(w.bob) {
		t.Fatalf("bob, an approver, reads the approval and finds it in the queue: err %v, in the queue %v", err, queue(w.bob))
	}
	if _, err := w.k.Get(ctx, w.sam, id); !errors.Is(err, itemservice.ErrNotFound) || queue(w.sam) {
		t.Errorf("sam, no approver: Get err %v (want ErrNotFound), in the approvers' queue %v (want false)", err, queue(w.sam))
	}

	// bob loses the role, sam gets it: the very next read follows.
	if _, err := pool.Exec(ctx, `delete from principal_roles where namespace_id = $1 and principal = $2 and role = 'approver'`,
		w.ns, w.bob.Actor); err != nil {
		t.Fatalf("take approver from bob: %v", err)
	}
	grantRoleIn(t, w.ns, w.sam, "approver")
	if _, err := w.k.Get(ctx, w.bob, id); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("bob, no longer an approver, reads the approval: err %v, want ErrNotFound", err)
	}
	if queue(w.bob) {
		t.Errorf("bob, no longer an approver, finds the approval in the approvers' queue")
	}
	if n, err := w.k.Count(ctx, itemservice.CountRequest{Principal: w.bob,
		Filter: itemservice.Filter{TypeIDs: []string{"action_approval"}}}); err != nil || n.Count != 0 {
		t.Errorf("bob counts %d approvals (err %v), want 0", n.Count, err)
	}
	if _, err := w.k.Get(ctx, w.sam, id); err != nil {
		t.Errorf("sam, now an approver, reads the approval: %v", err)
	}
	if !queue(w.sam) {
		t.Errorf("sam, now an approver, does not find the approval in the approvers' queue")
	}
	// And sam decides it; the requester reads the decision.
	if err := w.move(t, w.sam, id, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 500}); err != nil {
		t.Fatalf("sam approves 500: %v", err)
	}
	for _, p := range []item.Principal{w.ana, w.botForAna} {
		it, err := w.k.Get(ctx, p, id)
		if err != nil || it.State != "approved" || fmt.Sprint(it.Fields["f_approved_amount"]) != "500" {
			t.Errorf("%s reads the decision: state %q, approved amount %v, err %v; want approved, 500",
				paWho(p), it.State, it.Fields["f_approved_amount"], err)
		}
	}
	// bob, who lost the role, cannot decide what he cannot read.
	other := w.mustCreate(t, w.botForAna, "action_approval", 4, paApproval())
	if err := w.move(t, w.bob, other, "refused", map[string]any{"f_reason": "no"}); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("bob, no longer an approver, refuses an approval: err %v, want ErrNotFound", err)
	}
}

// --- 5. f_to changes ---

func TestPrivateAsk_FToPointedAtSomeoneElse(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	id := w.mustCreate(t, w.botForAna, "question", 4, paQuestion(w.lea.Actor))
	waitsOn := func(p item.Principal) bool {
		res, err := w.k.Search(ctx, itemservice.SearchRequest{Principal: p, Filter: itemservice.Filter{WaitingOn: "me"}})
		if err != nil {
			t.Fatalf("waiting on me as %s: %v", p.Actor, err)
		}
		return slices.ContainsFunc(res.Items, func(it item.Item) bool { return it.ID == id })
	}
	if !waitsOn(w.lea) || waitsOn(w.sam) {
		t.Fatalf("before: waiting on lea %v (want true), on sam %v (want false)", waitsOn(w.lea), waitsOn(w.sam))
	}

	// lea, the person asked, may not point it away from herself: that
	// would hide the Item from the one making the change.
	err := w.update(t, w.lea, id, map[string]any{"f_to": w.sam.Actor})
	if !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("lea points the question at sam, hiding it from herself: err %v, want ErrInvalid", err)
	}
	if it, err := w.k.Get(ctx, w.lea, id); err != nil || it.Fields["f_to"] != w.lea.Actor {
		t.Errorf("after lea's refused change: lea reads f_to %v, err %v; want %s", it.Fields["f_to"], err, w.lea.Actor)
	}
	if _, err := w.k.Get(ctx, w.sam, id); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("after lea's refused change, sam reads the question: err %v, want ErrNotFound", err)
	}

	// The asker points it at sam: sam reads it at once, lea no longer.
	if err := w.update(t, w.botForAna, id, map[string]any{"f_to": w.sam.Actor}); err != nil {
		t.Fatalf("triage-bot, which asked, points the question at sam: %v", err)
	}
	if it, err := w.k.Get(ctx, w.sam, id); err != nil || it.Fields["f_to"] != w.sam.Actor {
		t.Errorf("sam, now asked, reads the question: f_to %v, err %v", it.Fields["f_to"], err)
	}
	if !waitsOn(w.sam) {
		t.Errorf("the question does not wait on sam, who is now asked")
	}
	if _, err := w.k.Get(ctx, w.lea, id); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("lea, no longer asked, reads the question: err %v, want ErrNotFound", err)
	}
	if _, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: w.lea, ItemID: id}); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("lea, no longer asked, reads the question's history: err %v, want ErrNotFound", err)
	}
	if waitsOn(w.lea) {
		t.Errorf("the question still waits on lea, who is no longer asked")
	}
	if err := w.move(t, w.lea, id, "answered", map[string]any{"f_answer": "yes"}); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("lea, no longer asked, answers: err %v, want ErrNotFound", err)
	}
	if err := w.move(t, w.sam, id, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Errorf("sam, now asked, answers: %v", err)
	}
	// The asker and ana still read it, with the answer.
	for _, p := range []item.Principal{w.botForAna, w.ana} {
		if it, err := w.k.Get(ctx, p, id); err != nil || it.Fields["f_answer"] != "no" {
			t.Errorf("%s reads the answer: %v, err %v; want no", paWho(p), it.Fields["f_answer"], err)
		}
	}
}

// The creator is always a reader of a question, so ana, who asked through
// her agent, may point it at anyone, herself included.
func TestPrivateAsk_TheAskerMayPointFToAnywhere(t *testing.T) {
	w := newPaWorld(t)
	id := w.mustCreate(t, w.ana, "question", 4, paQuestion(w.lea.Actor))
	for _, to := range []string{w.sam.Actor, w.ana.Actor, w.lea.Actor} {
		if err := w.update(t, w.ana, id, map[string]any{"f_to": to}); err != nil {
			t.Errorf("ana, who asked, points the question at %s: %v", to, err)
		}
	}
}

// --- 6. Nothing inside a private ask ---

func TestPrivateAsk_NothingIsCreatedInsideOrMovedIntoIt(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	for _, a := range []struct {
		typeID string
		fields map[string]any
	}{{"question", paQuestion(w.lea.Actor)}, {"action_approval", paApproval()}} {
		id := w.mustCreate(t, w.botForAna, a.typeID, 4, a.fields)
		// The people it concerns read it, and still create nothing in it:
		// a child would sit in the open scope, for everyone to read.
		for _, p := range []item.Principal{w.ana, w.botForAna} {
			_, err := w.create(t, p, "panote", 1, map[string]any{"f_title": "a note inside"}, &id)
			var refused *itemservice.StartRefusedError
			if !errors.As(err, &refused) || refused.Reason != itemservice.StartNotIn {
				t.Errorf("%s creates a note inside the %s: err %v, want a StartRefusedError START_NOT_IN", paWho(p), a.typeID, err)
			}
		}
		note := w.note(t, w.ana, "a note to move")
		_, err := w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.ana, ItemID: note,
			Move: &itemservice.Move{To: &id, ConfirmWiden: true}})
		if !errors.Is(err, itemservice.ErrForbidden) {
			t.Errorf("ana moves a note into the %s: err %v, want ErrForbidden", a.typeID, err)
		}
		if it, err := w.k.Get(ctx, w.ana, note); err != nil || it.ContainerID != nil {
			t.Errorf("the note after the refused move: container %v, err %v; want the top level", it.ContainerID, err)
		}
		res, err := w.k.List(ctx, itemservice.ListRequest{Principal: w.ana, ContainerID: &id})
		if err != nil || len(res.Items) != 0 {
			t.Errorf("the %s holds %d Items (err %v), want none", a.typeID, len(res.Items), err)
		}
	}
	// An ask of an older version still takes a child, as before.
	old := w.mustCreate(t, w.botForAna, "question", 3, paQuestion(w.lea.Actor))
	if _, err := w.create(t, w.ana, "panote", 1, map[string]any{"f_title": "a note inside"}, &old); err != nil {
		t.Errorf("ana creates a note inside a question@3: %v", err)
	}
}

// --- 7. A ListChanges cursor names no Item the caller cannot read ---

// A window with more changes than a page gives a cursor that continues
// inside it, after the last Item of the page. That Item must be one the
// caller reads: the cursor is the caller's to keep, and to decode.
func TestPrivateAsk_AChangesCursorNamesNoItemTheCallerCannotRead(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.sam})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	// Private asks sam cannot read, then notes he can, then more asks.
	var hidden, shown []uuid.UUID
	for range 3 {
		hidden = append(hidden, w.mustCreate(t, w.botForAna, "question", 4, paQuestion(w.lea.Actor)))
		hidden = append(hidden, w.mustCreate(t, w.botForAna, "action_approval", 4, paApproval()))
		shown = append(shown, w.note(t, w.ana, "a note sam reads"))
	}
	hidden = append(hidden, w.mustCreate(t, w.worker, "question", 4, paQuestion(w.lea.Actor)))

	var got []uuid.UUID
	after := from.Next
	for page := 0; ; page++ {
		if page > 20 {
			t.Fatalf("ListChanges does not end")
		}
		res, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: w.sam, After: after, PageSize: 1})
		if err != nil {
			t.Fatalf("ListChanges, page %d: %v", page, err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(res.Next)
		if err != nil {
			t.Fatalf("the cursor is not base64: %v", err)
		}
		for _, id := range hidden {
			if strings.Contains(string(raw), id.String()) {
				t.Errorf("page %d: sam's cursor %s names %s, an ask he cannot read", page, raw, id)
			}
		}
		for _, c := range res.Changes {
			got = append(got, c.Item.ID)
		}
		if res.Next == after {
			break
		}
		// The window is over when a page comes back empty from a cursor
		// that no longer continues inside it.
		if len(res.Changes) == 0 && !strings.Contains(string(raw), `"hi"`) {
			break
		}
		after = res.Next
	}
	slices.SortFunc(got, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	want := slices.Clone(shown)
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(got, want) {
		t.Errorf("sam's changes = %v, want the three notes %v, each once", got, want)
	}
}

// --- 8. Each asker asks, waits, reads the answer and withdraws on @4 ---

func TestPrivateAsk_EachAskerAsksWaitsReadsAndWithdraws(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	for name, p := range map[string]item.Principal{
		"the server agent, for ana":      w.botForAna,
		"the assistant on ana's machine": w.forAna,
		"the service":                    w.worker,
	} {
		t.Run(name, func(t *testing.T) {
			from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: p})
			if err != nil {
				t.Fatalf("ListChanges from now: %v", err)
			}
			q, err := w.create(t, p, "question", 4, paQuestion(w.lea.Actor), nil)
			if err != nil || q.CommitSeq == 0 {
				t.Fatalf("asks lea a question: commit_seq %d, err %v", q.CommitSeq, err)
			}
			a, err := w.create(t, p, "action_approval", 4, paApproval(), nil)
			if err != nil || a.CommitSeq == 0 {
				t.Fatalf("asks for an approval: commit_seq %d, err %v", a.CommitSeq, err)
			}
			gone, err := w.create(t, p, "question", 4, paQuestion(w.sam.Actor), nil)
			if err != nil {
				t.Fatalf("asks sam a question: %v", err)
			}
			// Its own writes do not wake it.
			ch, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: p, After: from.Next, Mine: true, SkipOwn: true})
			if err != nil || len(ch.Changes) != 0 {
				t.Fatalf("ListChanges (mine, skip_own) before anyone answered: %d changes, err %v; want none", len(ch.Changes), err)
			}
			// lea answers; bob approves 500 of the 5000.
			if err := w.move(t, w.lea, q.ItemID, "answered", map[string]any{"f_answer": "yes"}); err != nil {
				t.Fatalf("lea answers: %v", err)
			}
			if err := w.move(t, w.bob, a.ItemID, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": 500}); err != nil {
				t.Fatalf("bob approves: %v", err)
			}
			ch, err = w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: p, After: ch.Next, Mine: true, SkipOwn: true})
			if err != nil {
				t.Fatalf("ListChanges (mine, skip_own): %v", err)
			}
			states := map[uuid.UUID]string{}
			for _, c := range ch.Changes {
				states[c.Item.ID] = c.Item.State
				if c.Item.ID == q.ItemID && c.Item.Fields["f_answer"] != "yes" {
					t.Errorf("the change holds the answer %v, want yes", c.Item.Fields["f_answer"])
				}
			}
			if len(states) != 2 || states[q.ItemID] != "answered" || states[a.ItemID] != "approved" {
				t.Errorf("changes = %v, want the question answered and the approval approved", states)
			}
			if it, err := w.k.Get(ctx, p, q.ItemID); err != nil || it.Fields["f_answer"] != "yes" {
				t.Errorf("reads the answer: %v, err %v; want yes", it.Fields["f_answer"], err)
			}
			if it, err := w.k.Get(ctx, p, a.ItemID); err != nil || fmt.Sprint(it.Fields["f_approved_amount"]) != "500" {
				t.Errorf("reads the approved amount: %v, err %v; want 500", it.Fields["f_approved_amount"], err)
			}
			if err := w.move(t, p, gone.ItemID, "withdrawn", nil); err != nil {
				t.Errorf("withdraws its question to sam: %v", err)
			}
			if it, err := w.k.Get(ctx, p, gone.ItemID); err != nil || it.State != "withdrawn" {
				t.Errorf("reads its withdrawn question: state %q, err %v", it.State, err)
			}
			// Its history is its own to read.
			if ev, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: p, ItemID: q.ItemID}); err != nil || len(ev.Events) != 2 {
				t.Errorf("reads the question's history: %d events, err %v; want 2", len(ev.Events), err)
			}
		})
	}
}

// --- 10. @1 to @3 are read as before ---

func TestPrivateAsk_OlderVersionsAreReadAsBefore(t *testing.T) {
	w := newPaWorld(t)
	for v := 1; v <= 3; v++ {
		q := w.mustCreate(t, w.botForAna, "question", v, paQuestion(w.lea.Actor))
		a := w.mustCreate(t, w.botForAna, "action_approval", v, paApproval())
		for _, id := range []uuid.UUID{q, a} {
			for _, p := range []item.Principal{w.sam, w.dana, w.bob, w.lea} {
				if _, err := w.k.Get(testCtx(t), p, id); err != nil {
					t.Errorf("version %d: %s reads the ask: %v (an older version has no readers)", v, p.Actor, err)
				}
			}
		}
	}
}
