// Property test for private asks: a Type version's readers, in its two
// forms, against one naive evaluator.
//
// The rule has two forms of one meaning: policy.ReadersCondition, a
// predicate over an Item row that the item service's SQL uses, and
// policy.Reads, the pure rule policy.Project applies. Random Items of four
// Types (readers by creator and a field; by creator and a role; by a
// field of several and a role, without creator; none), created by people,
// by agents acting for people, by an agent for nobody and by a service;
// some narrowed to a few readers as well; then fields pointed elsewhere
// and roles given and taken. At the end, for every principal and every
// Item of the namespace:
//
//   - policy.Reads agrees with the evaluator (the Go form);
//   - the Items policy.ReadersCondition keeps are exactly the evaluator's
//     (the SQL form);
//   - Get agrees with the evaluator, the scope test and the service rule
//     together;
//   - Search over the four Types finds exactly those Items, paged two at
//     a time, and Count counts them.
//
// The evaluator is written out here from the rule's words alone. Seeds
// are fixed, so a failure replays.
package itemservice_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const (
	readersPropertySeeds = 3
	readersPropertySteps = 70
)

// The four Types. Every field is open to people, agents and the service,
// so who writes is never what the test is about.
const rpTypes = `
id: rpq
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_to, type: principal, writable_by: [people, agents, 'service:ask-worker']}
states:
  - {id: open, category: active}
services: ['service:ask-worker']
readers: [creator, 'field:f_to']
---
id: rpa
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_to, type: principal, writable_by: [people, agents, 'service:ask-worker']}
states:
  - {id: open, category: active}
services: ['service:ask-worker']
readers: [creator, 'role:approver']
---
id: rpw
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_watchers, type: principal, multiple: true, max: 4, writable_by: [people, agents, 'service:ask-worker']}
states:
  - {id: open, category: active}
services: ['service:ask-worker']
readers: ['field:f_watchers', 'role:auditor']
---
id: rpn
version: 1
initial_state: open
fields:
  - {id: f_title, type: string, writable_by: [people, agents, 'service:ask-worker']}
  - {id: f_to, type: principal, writable_by: [people, agents, 'service:ask-worker']}
states:
  - {id: open, category: active}
services: ['service:ask-worker']
`

var rpTypeIDs = []string{"rpq", "rpa", "rpw", "rpn"}

// rpReaders is the readers of each Type, as the evaluator reads them.
var rpReaders = map[string][]string{
	"rpq": {"creator", "field:f_to"},
	"rpa": {"creator", "role:approver"},
	"rpw": {"field:f_watchers", "role:auditor"},
	"rpn": nil,
}

// rpItem is what the evaluator knows of an Item.
type rpItem struct {
	id                uuid.UUID
	typeID            string
	createdBy, forWho string
	fields            map[string]any
	narrowed          []string // nil: not narrowed
}

type rpProp struct {
	k        *itemservice.Service
	ns       string
	r        *rand.Rand
	users    []item.Principal
	callers  []item.Principal // everyone who reads at the end
	creators []item.Principal
	holdable []string // what a principal field may hold
	roles    map[string]map[string]bool
	items    []*rpItem
}

func TestProperty_Readers_SQLAndGoMatchTheEvaluator(t *testing.T) {
	for seed := range readersPropertySeeds {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) { runReadersProperty(t, uint64(seed)) })
	}
}

func runReadersProperty(t *testing.T, seed uint64) {
	k := itemservice.New(pool)
	for _, src := range strings.Split(rpTypes, "\n---\n") {
		registerInline(t, k, src)
	}
	ns := newNamespace(t, k)
	p := &rpProp{k: k, ns: ns, r: rand.New(rand.NewPCG(seed, 7)), roles: map[string]map[string]bool{}}
	for _, name := range []string{"ana", "bob", "lea", "sam"} {
		p.users = append(p.users, in(person(name), ns))
	}
	ana, bob, lea := p.users[0], p.users[1], p.users[2]
	botForAna := agentTokenSession(t, k, askBot, ana)
	botAlone := agentTokenSession(t, k, askBot, item.Principal{Namespace: ns})
	forLea := agentTokenSession(t, k, assistant, lea)
	forBob := agentTokenSession(t, k, assistant, bob)
	worker := item.Principal{Actor: askWorker, Namespace: ns}
	other := item.Principal{Actor: otherWorker, Namespace: ns}
	p.creators = append(slices.Clone(p.users), botForAna, botAlone, forLea, worker)
	p.callers = append(slices.Clone(p.creators), forBob, other)
	for _, u := range p.users {
		p.holdable = append(p.holdable, u.Actor)
	}
	p.holdable = append(p.holdable, askBot, assistant, askWorker)

	for range readersPropertySteps {
		switch n := p.r.IntN(10); {
		case n < 5 || len(p.items) == 0:
			p.create(t)
		case n < 7:
			p.repoint(t)
		default:
			p.changeRole(t)
		}
	}
	p.check(t)
}

func (p *rpProp) pick(s []string) string { return s[p.r.IntN(len(s))] }

func (p *rpProp) create(t *testing.T) {
	t.Helper()
	c := p.creators[p.r.IntN(len(p.creators))]
	typeID := p.pick(rpTypeIDs)
	fields := map[string]any{"f_title": "an item"}
	switch {
	case typeID == "rpw":
		var held []any
		for _, h := range p.holdable {
			if p.r.IntN(3) == 0 && len(held) < 4 {
				held = append(held, h)
			}
		}
		if len(held) > 0 {
			fields["f_watchers"] = held
		}
	case p.r.IntN(5) > 0:
		fields["f_to"] = p.pick(p.holdable)
	}
	req := itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: c, TypeID: typeID, TypeVersion: 1, Fields: fields}
	it := &rpItem{typeID: typeID, createdBy: c.Actor, forWho: c.OnBehalfOf, fields: fields}
	// A person sometimes narrows what they create, to themselves and one
	// or two others: the scope test and the readers must both admit.
	if strings.HasPrefix(c.Actor, "user:") && p.r.IntN(4) == 0 {
		it.narrowed = []string{c.Actor}
		for _, u := range p.users {
			if u.Actor != c.Actor && p.r.IntN(2) == 0 {
				it.narrowed = append(it.narrowed, u.Actor)
			}
		}
		req.Narrow = &itemservice.Narrow{Readers: it.narrowed}
	}
	res, err := p.k.Create(testCtx(t), req)
	if err != nil {
		// A create that would hide the Item from its maker is refused
		// (rpw has no creator entry): nothing was written.
		if errors.Is(err, itemservice.ErrInvalid) && !rpReads(c, p.rolesOf(c.Actor), it) {
			return
		}
		t.Fatalf("%s creates %s: %v", paWho(c), typeID, err)
	}
	it.id = res.ItemID
	p.items = append(p.items, it)
}

// repoint has the creator of an rpq, rpa or rpn Item point f_to elsewhere
// (the creator keeps reading an rpq and an rpa, so it hides nothing from
// them).
func (p *rpProp) repoint(t *testing.T) {
	t.Helper()
	it := p.items[p.r.IntN(len(p.items))]
	if it.typeID == "rpw" || it.narrowed != nil {
		return
	}
	var by item.Principal
	for _, c := range p.creators {
		if c.Actor == it.createdBy && c.OnBehalfOf == it.forWho {
			by = c
		}
	}
	to := p.pick(p.holdable)
	if _, err := p.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: by, ItemID: it.id,
		Fields: map[string]any{"f_to": to}}); err != nil {
		t.Fatalf("%s points f_to of its %s at %s: %v", paWho(by), it.typeID, to, err)
	}
	it.fields["f_to"] = to
}

// changeRole gives or takes approver or auditor, to or from a person, or
// an agent or a service (for whom a role must count for nothing).
func (p *rpProp) changeRole(t *testing.T) {
	t.Helper()
	who, role := p.pick(p.holdable), p.pick([]string{"approver", "auditor"})
	if p.roles[who] == nil {
		p.roles[who] = map[string]bool{}
	}
	if p.roles[who][role] {
		if _, err := pool.Exec(testCtx(t), `delete from principal_roles where namespace_id = $1 and principal = $2 and role = $3`,
			p.ns, who, role); err != nil {
			t.Fatalf("take %s from %s: %v", role, who, err)
		}
	} else {
		grantRoleIn(t, p.ns, item.Principal{Actor: who}, role)
	}
	p.roles[who][role] = !p.roles[who][role]
}

func (p *rpProp) rolesOf(principal string) []string {
	var out []string
	for role, held := range p.roles[principal] {
		if held {
			out = append(out, role)
		}
	}
	slices.Sort(out)
	return out
}

// rpReads is the readers rule, written out from its words: no readers,
// everyone; creator, when the caller's effective user (the user an agent
// acts for, else the actor) is the Item's effective creator; field: and
// role:, for a person acting as themselves only.
func rpReads(c item.Principal, roles []string, it *rpItem) bool {
	readers := rpReaders[it.typeID]
	if len(readers) == 0 {
		return true
	}
	user, creator := c.Actor, it.createdBy
	if c.OnBehalfOf != "" {
		user = c.OnBehalfOf
	}
	if it.forWho != "" {
		creator = it.forWho
	}
	person := strings.HasPrefix(c.Actor, "user:") && c.OnBehalfOf == ""
	for _, e := range readers {
		switch {
		case e == "creator":
			if user == creator {
				return true
			}
		case strings.HasPrefix(e, "field:"):
			if !person {
				continue
			}
			switch held := it.fields[strings.TrimPrefix(e, "field:")].(type) {
			case string:
				if held == c.Actor {
					return true
				}
			case []any:
				if slices.Contains(held, any(c.Actor)) {
					return true
				}
			}
		case strings.HasPrefix(e, "role:"):
			if person && slices.Contains(roles, strings.TrimPrefix(e, "role:")) {
				return true
			}
		}
	}
	return false
}

// rpSees is everything a read applies: the scope test (both the actor and
// the person acted for are readers of a narrowed Item), the service rule
// (a service reads only what it created, for nobody), and the readers.
func rpSees(c item.Principal, roles []string, it *rpItem) bool {
	if it.narrowed != nil && (!slices.Contains(it.narrowed, c.Actor) ||
		(c.OnBehalfOf != "" && !slices.Contains(it.narrowed, c.OnBehalfOf))) {
		return false
	}
	if strings.HasPrefix(c.Actor, "service:") && (it.createdBy != c.Actor || it.forWho != "") {
		return false
	}
	return rpReads(c, roles, it)
}

func (p *rpProp) check(t *testing.T) {
	t.Helper()
	ctx := testCtx(t)
	all, err := p.k.ListTypes(ctx)
	if err != nil {
		t.Fatalf("ListTypes: %v", err)
	}
	rules := policy.ReaderRulesOf(all)
	types := map[string]*typedef.Type{}
	for _, ty := range all {
		if slices.Contains(rpTypeIDs, ty.ID) {
			types[ty.ID] = ty
		}
	}
	sorted := func(ids []uuid.UUID) []string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = id.String()
		}
		slices.Sort(out)
		return out
	}
	for _, c := range p.callers {
		roles := p.rolesOf(c.Actor)
		var wantRule, wantSees []uuid.UUID
		for _, it := range p.items {
			want := rpReads(c, roles, it)
			if want {
				wantRule = append(wantRule, it.id)
			}
			// The Go form.
			if got := policy.Reads(c, roles, item.Item{ID: it.id, CreatedBy: it.createdBy, CreatedOnBehalfOf: it.forWho,
				Fields: it.fields}, types[it.typeID]); got != want {
				t.Errorf("policy.Reads(%s, roles %v, %s by %s for %q, fields %v) = %v, the evaluator says %v",
					paWho(c), roles, it.typeID, it.createdBy, it.forWho, it.fields, got, want)
			}
			// Get: the scope test, the service rule and the readers.
			sees := rpSees(c, roles, it)
			if sees {
				wantSees = append(wantSees, it.id)
			}
			_, err := p.k.Get(ctx, c, it.id)
			if sees && err != nil {
				t.Errorf("Get as %s of %s (by %s for %q, fields %v, narrowed %v): %v, the evaluator says they read it",
					paWho(c), it.typeID, it.createdBy, it.forWho, it.fields, it.narrowed, err)
			}
			if !sees && !errors.Is(err, itemservice.ErrNotFound) {
				t.Errorf("Get as %s (roles %v) of %s (by %s for %q, fields %v, narrowed %v): err %v, the evaluator says ErrNotFound",
					paWho(c), roles, it.typeID, it.createdBy, it.forWho, it.fields, it.narrowed, err)
			}
		}

		// The SQL form, alone: the Items of the namespace the predicate keeps.
		args := pgx.NamedArgs{"ns": p.ns, "types": rpTypeIDs}
		policy.ReadersArgs(c, roles, rules, args)
		rows, err := pool.Query(ctx, `select m.id from items m where m.namespace_id = @ns and m.type_id = any(@types) and `+
			policy.ReadersCondition("m"), args)
		if err != nil {
			t.Fatalf("the SQL form as %s: %v", paWho(c), err)
		}
		gotRule, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			t.Fatalf("the SQL form as %s: %v", paWho(c), err)
		}
		if got, want := sorted(gotRule), sorted(wantRule); !slices.Equal(got, want) {
			t.Errorf("policy.ReadersCondition as %s (roles %v) keeps %d Items, the evaluator %d", paWho(c), roles, len(got), len(want))
		}

		// Search, two at a time, and Count.
		filter := itemservice.Filter{TypeIDs: rpTypeIDs}
		var found []uuid.UUID
		token := ""
		for page := 0; ; page++ {
			res, err := p.k.Search(ctx, itemservice.SearchRequest{Principal: c, Filter: filter, Limit: 2, PageToken: token})
			if err != nil {
				t.Fatalf("Search as %s, page %d: %v", paWho(c), page, err)
			}
			for _, it := range res.Items {
				found = append(found, it.ID)
			}
			if token = res.NextPageToken; token == "" {
				break
			}
		}
		if got, want := sorted(found), sorted(wantSees); !slices.Equal(got, want) {
			t.Errorf("Search as %s (roles %v) finds %d Items, the evaluator %d", paWho(c), roles, len(got), len(want))
		}
		n, err := p.k.Count(ctx, itemservice.CountRequest{Principal: c, Filter: filter})
		if err != nil {
			t.Fatalf("Count as %s: %v", paWho(c), err)
		}
		if want := min(len(wantSees), itemservice.CountCap); n.Count != want {
			t.Errorf("Count as %s = %d, the evaluator says %d", paWho(c), n.Count, want)
		}
	}
}
