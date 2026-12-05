// Tests for the ops list of open incidents (docs/design.md, "Ops list of
// open incidents"): a filter on Search and Count, not a new read.
//
//   - Filter.Incident keeps the Items with an incident not yet closed
//     (open or retrying); resolved and skipped ones do not count. Its Hook
//     narrows to one action hook. It combines with TypeIDs and In.
//   - Search then fills Item.Incidents: every incident of the Item not yet
//     closed, as Get shows it to the same caller. Without the filter a
//     search fills none, as before.
//   - Visibility is the search's: scopes and narrowing, a Type's readers,
//     an agent's session scopes, a service's own Items. Anyone may ask;
//     each sees what they can read. A customer is refused (filter.incident),
//     and ListItems refuses the filter.
//   - order_by incident_opened: by when the Item's oldest incident not yet
//     closed opened, oldest first or desc; keyset paging; only with the
//     filter.
//   - Count answers the same filter.
//   - The plan of a filtered search reads the open incidents from their
//     partial index, never every incident.
package itemservice_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
)

// opsIncSrc is an order with two action hooks on entering placed: place
// (erp.create_invoice) and tell (email.notify). Its creator places it
// (people, or the intake service); a placed order is closed by clerks.
// readers, when given, is the Type's readers line.
func opsIncSrc(id, readers string) string {
	return fmt.Sprintf(`
id: %s
version: 1
initial_state: new
fields:
  - {id: f_customer, type: string,    writable_by: [people, 'service:ops-intake']}
  - {id: f_amount,   type: int,       writable_by: [people, 'service:ops-intake']}
  - {id: f_owner,    type: principal, writable_by: [people, 'service:ops-intake']}
  - {id: f_order,    type: string}
states:
  - {id: new,    category: todo}
  - {id: placed, category: active}
  - {id: closed, category: done}
transitions:
  - {from: new, to: placed, allowed: [creator]}
  - {from: placed, to: closed, allowed: ['role:clerk']}
hooks:
  - {id: place, on: enter, state: placed, kind: action, action: erp.create_invoice,
     reads: [f_customer, f_amount], writes: [f_order]}
  - {id: tell, on: enter, state: placed, kind: action, action: email.notify, reads: [f_owner]}
services: ['service:ops-intake']
%s`, id, readers)
}

const (
	opsOrder   = "ops_inc_order"
	opsOther   = "ops_inc_other"
	opsPrivate = "ops_inc_private"
	opsEntry   = int64(2) // every order here is placed at event 2
)

// opsWorld is a namespace of its own, so a search sees only its Items. ana
// is staff with no role and creates the orders; cleo is a clerk; olga
// holds ops.
type opsWorld struct {
	k               *itemservice.Service
	ns              string
	ana, cleo, olga item.Principal
	types           map[uuid.UUID]string
}

func newOpsWorld(t *testing.T) *opsWorld {
	t.Helper()
	k := itemservice.New(pool)
	registerInline(t, k, opsIncSrc(opsOrder, ""))
	registerInline(t, k, opsIncSrc(opsOther, ""))
	registerInline(t, k, opsIncSrc(opsPrivate, "readers: [creator, 'role:clerk']\n"))
	ns := newNamespace(t, k)
	w := &opsWorld{k: k, ns: ns, ana: in(person("ana"), ns), cleo: in(person("cleo"), ns), olga: in(person("olga"), ns),
		types: map[uuid.UUID]string{}}
	grantRoleIn(t, ns, w.cleo, "clerk")
	grantRoleIn(t, ns, w.olga, "ops")
	return w
}

// create makes an order of the Type as p, in container (nil: top level),
// narrowed when narrow is given, and leaves it new.
func (w *opsWorld) create(t *testing.T, p item.Principal, typeID string, container *uuid.UUID, narrow *itemservice.Narrow) uuid.UUID {
	t.Helper()
	res, err := w.k.Create(testCtx(t), itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: p, TypeID: typeID, TypeVersion: 1,
		Fields:      map[string]any{"f_customer": "c-1", "f_amount": 100, "f_owner": w.ana.Actor},
		ContainerID: container, Narrow: narrow,
	})
	if err != nil {
		t.Fatalf("create %s as %s: %v", typeID, p.Actor, err)
	}
	w.types[res.ItemID] = typeID
	return res.ItemID
}

// placed makes an order and places it (event 2): both hooks are owed.
func (w *opsWorld) placed(t *testing.T, p item.Principal, typeID string, container *uuid.UUID, narrow *itemservice.Narrow) uuid.UUID {
	t.Helper()
	id := w.create(t, p, typeID, container, narrow)
	moveAs(t, w.k, p, id, "placed", nil)
	return id
}

func (w *opsWorld) hookActor(id uuid.UUID, hook string) item.Principal {
	return item.Principal{Actor: "hook:" + w.types[id] + ":" + hook}
}

func (w *opsWorld) cause(id uuid.UUID, hook string) item.Attribution {
	return item.Attribution{
		OriginatingHook: "hook:" + w.types[id] + "@v1:" + hook,
		CausationID:     fmt.Sprintf("%s:%d", id, opsEntry),
		CorrelationID:   "corr-ops",
		Hop:             1,
	}
}

// gaveUp records that the hook's first run gave up (budget_exhausted): an
// incident opens.
func (w *opsWorld) gaveUp(t *testing.T, id uuid.UUID, hook string) {
	t.Helper()
	if _, err := w.k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:%d:%s", id, opsEntry, hook), Principal: w.hookActor(id, hook),
		ItemID: id, Reason: "budget_exhausted", Attribution: w.cause(id, hook),
	}); err != nil {
		t.Fatalf("HookFailed %s on %s: %v", hook, id, err)
	}
}

// incident is the Item's incident of the hook not yet closed, as olga
// reads it.
func (w *opsWorld) incident(t *testing.T, id uuid.UUID, hook string) item.Incident {
	t.Helper()
	it, err := w.k.Get(testCtx(t), w.olga, id)
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	for _, n := range it.Incidents {
		if n.Hook == hook {
			return n
		}
	}
	t.Fatalf("no incident of %s on %s: %+v", hook, id, it.Incidents)
	return item.Incident{}
}

// retried: olga retries the hook's incident; it is then retrying.
func (w *opsWorld) retried(t *testing.T, id uuid.UUID, hook string) {
	t.Helper()
	if _, err := w.k.RetryIncident(testCtx(t), itemservice.RetryIncidentRequest{
		IdempotencyKey: newKey(), Principal: w.olga, ItemID: id, IncidentID: w.incident(t, id, hook).ID,
	}); err != nil {
		t.Fatalf("retry %s on %s: %v", hook, id, err)
	}
}

// resolved: the place hook's retry writes back; its incident is resolved.
func (w *opsWorld) resolved(t *testing.T, id uuid.UUID) {
	t.Helper()
	w.retried(t, id, "place")
	if _, err := w.k.Internal().Update(testCtx(t), itemservice.UpdateRequest{
		IdempotencyKey: lifecycle.HookKey(id.String(), opsEntry, "place"), Principal: w.hookActor(id, "place"),
		ItemID: id, Fields: map[string]any{"f_order": "ord-1"}, Attribution: w.cause(id, "place"),
	}); err != nil {
		t.Fatalf("the write-back on %s: %v", id, err)
	}
}

// skipped: olga skips the hook's incident.
func (w *opsWorld) skipped(t *testing.T, id uuid.UUID, hook string) {
	t.Helper()
	if _, err := w.k.SkipIncident(testCtx(t), itemservice.SkipIncidentRequest{
		IdempotencyKey: newKey(), Principal: w.olga, ItemID: id, IncidentID: w.incident(t, id, hook).ID,
		Reason: lifecycle.SkipDoneByHand,
	}); err != nil {
		t.Fatalf("skip %s on %s: %v", hook, id, err)
	}
}

func (w *opsWorld) search(t *testing.T, p item.Principal, f itemservice.Filter) ([]item.Item, error) {
	t.Helper()
	res, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: p, Filter: f})
	return res.Items, err
}

// found searches and fails the test on an error.
func (w *opsWorld) found(t *testing.T, p item.Principal, f itemservice.Filter) []item.Item {
	t.Helper()
	items, err := w.search(t, p, f)
	if err != nil {
		t.Fatalf("Search as %s, filter %+v: %v", p.Actor, f, err)
	}
	return items
}

func anyIncident() *itemservice.IncidentFilter { return &itemservice.IncidentFilter{} }

func ofHook(h string) *itemservice.IncidentFilter { return &itemservice.IncidentFilter{Hook: h} }

func opsItemIDs(items []item.Item) []uuid.UUID {
	out := make([]uuid.UUID, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

// assertIncidentRows compares as sets: the default order is not what is tested.
func assertIncidentRows(t *testing.T, what string, got []item.Item, want ...uuid.UUID) {
	t.Helper()
	g := opsItemIDs(got)
	cmp := func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) }
	slices.SortFunc(g, cmp)
	w := slices.Clone(want)
	slices.SortFunc(w, cmp)
	if !slices.Equal(g, w) {
		t.Errorf("%s: got %v, want %v", what, g, w)
	}
}

// opsFilterWorld: orders in every incident status, two hooks, two Types and
// a container.
type opsFilterWorld struct {
	*opsWorld
	open, retrying, resolved, skipped, none, both, tellOnly, other, box, inBox uuid.UUID
}

func newOpsFilterWorld(t *testing.T) opsFilterWorld {
	t.Helper()
	w := opsFilterWorld{opsWorld: newOpsWorld(t)}
	w.open = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.open, "place")
	w.retrying = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.retrying, "place")
	w.retried(t, w.retrying, "place")
	w.resolved = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.resolved, "place")
	w.opsWorld.resolved(t, w.resolved)
	w.skipped = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.skipped, "place")
	w.opsWorld.skipped(t, w.skipped, "place")
	w.none = w.placed(t, w.ana, opsOrder, nil, nil)
	w.both = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.both, "place")
	w.gaveUp(t, w.both, "tell")
	w.tellOnly = w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, w.tellOnly, "tell")
	w.other = w.placed(t, w.ana, opsOther, nil, nil)
	w.gaveUp(t, w.other, "place")
	w.box = w.create(t, w.ana, opsOrder, nil, nil)
	w.inBox = w.placed(t, w.ana, opsOrder, &w.box, nil)
	w.gaveUp(t, w.inBox, "place")
	return w
}

// --- the filter ---

// Open and retrying incidents keep their Item; resolved and skipped ones
// do not, nor an Item that never had one (nor the container, which has
// none of its own).
func TestOpsIncidents_FilterKeepsOpenAndRetrying(t *testing.T) {
	w := newOpsFilterWorld(t)
	got := w.found(t, w.olga, itemservice.Filter{Incident: anyIncident()})
	assertIncidentRows(t, "filter.incident", got, w.open, w.retrying, w.both, w.tellOnly, w.other, w.inBox)
}

// Hook narrows to one action hook's incidents; a hook no Item has an
// incident of finds nothing (it is not an error: hooks are per Type).
func TestOpsIncidents_HookNarrows(t *testing.T) {
	w := newOpsFilterWorld(t)
	assertIncidentRows(t, "hook place", w.found(t, w.olga, itemservice.Filter{Incident: ofHook("place")}),
		w.open, w.retrying, w.both, w.other, w.inBox)
	assertIncidentRows(t, "hook tell", w.found(t, w.olga, itemservice.Filter{Incident: ofHook("tell")}),
		w.both, w.tellOnly)
	assertIncidentRows(t, "hook nobody has", w.found(t, w.olga, itemservice.Filter{Incident: ofHook("no_such_hook")}))
}

// It combines with the Types, the container and the hook.
func TestOpsIncidents_WithTypesAndIn(t *testing.T) {
	w := newOpsFilterWorld(t)
	assertIncidentRows(t, "types", w.found(t, w.olga, itemservice.Filter{Incident: anyIncident(), TypeIDs: []string{opsOther}}),
		w.other)
	assertIncidentRows(t, "in", w.found(t, w.olga, itemservice.Filter{Incident: anyIncident(), In: &w.box}),
		w.inBox)
	assertIncidentRows(t, "types and hook",
		w.found(t, w.olga, itemservice.Filter{Incident: ofHook("tell"), TypeIDs: []string{opsOrder}}),
		w.both, w.tellOnly)
	res, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.olga, Query: "c-1",
		Filter: itemservice.Filter{Incident: anyIncident(), In: &w.box}})
	if err != nil {
		t.Fatalf("words and the filter: %v", err)
	}
	assertIncidentRows(t, "words and the filter", res.Items, w.inBox)
}

// With the filter each row carries the Item's incidents not yet closed,
// exactly as Get shows them to the same caller, whatever hook narrowed
// the search. Without it a search fills none.
func TestOpsIncidents_RowsCarryTheIncidents(t *testing.T) {
	w := newOpsFilterWorld(t)
	for _, f := range []*itemservice.IncidentFilter{anyIncident(), ofHook("tell")} {
		rows := w.found(t, w.olga, itemservice.Filter{Incident: f})
		if len(rows) == 0 {
			t.Fatalf("hook %q: no rows", f.Hook)
		}
		for _, row := range rows {
			got, err := w.k.Get(testCtx(t), w.olga, row.ID)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if len(row.Incidents) == 0 || !sameIncidents(row.Incidents, got.Incidents) {
				t.Errorf("hook %q, row %s: incidents %+v; want Get's %+v", f.Hook, row.ID, row.Incidents, got.Incidents)
			}
		}
	}
	both := w.incident(t, w.both, "place")
	rows := w.found(t, w.olga, itemservice.Filter{Incident: ofHook("tell"), TypeIDs: []string{opsOrder}})
	for _, row := range rows {
		if row.ID == w.both && (len(row.Incidents) != 2 || !slices.ContainsFunc(row.Incidents,
			func(n item.Incident) bool { return n.ID == both.ID })) {
			t.Errorf("both, narrowed to tell: incidents %+v; want both of them, place's %s too", row.Incidents, both.ID)
		}
	}
	retrying := w.found(t, w.olga, itemservice.Filter{Incident: anyIncident(), TypeIDs: []string{opsOrder}})
	for _, row := range retrying {
		if row.ID == w.retrying && (len(row.Incidents) != 1 || row.Incidents[0].Status != item.IncidentRetrying) {
			t.Errorf("the retrying order: incidents %+v; want one, retrying", row.Incidents)
		}
	}

	for _, row := range w.found(t, w.olga, itemservice.Filter{TypeIDs: []string{opsOrder}}) {
		if row.Incidents != nil {
			t.Errorf("a search without the filter: %s carries incidents %+v; want none filled", row.ID, row.Incidents)
		}
	}
}

func sameIncidents(a, b []item.Incident) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Hook != b[i].Hook || a[i].Status != b[i].Status || a[i].Reason != b[i].Reason ||
			a[i].CauseSeq != b[i].CauseSeq || !a[i].OpenedAt.Equal(b[i].OpenedAt) {
			return false
		}
	}
	return true
}

// Count answers the same filter, the hook included.
func TestOpsIncidents_Count(t *testing.T) {
	w := newOpsFilterWorld(t)
	for _, c := range []struct {
		f    itemservice.Filter
		want int
	}{
		{itemservice.Filter{Incident: anyIncident()}, 6},
		{itemservice.Filter{Incident: ofHook("tell")}, 2},
		{itemservice.Filter{Incident: anyIncident(), In: &w.box}, 1},
	} {
		got, err := w.k.Count(testCtx(t), itemservice.CountRequest{Principal: w.olga, Filter: c.f})
		if err != nil {
			t.Fatalf("Count %+v: %v", c.f, err)
		}
		if got.Count != c.want || got.Capped {
			t.Errorf("Count %+v = %+v, want %d, not capped", c.f, got, c.want)
		}
	}
}

// --- who sees what ---

// Anyone may ask; each sees the Items they can read, as in any search.
func TestOpsIncidents_Visibility(t *testing.T) {
	w := newOpsWorld(t)
	plain := w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, plain, "place")
	// Narrowed to ana and cleo: olga, ops or not, does not see it.
	narrowed := w.placed(t, w.ana, opsOrder, nil, &itemservice.Narrow{Readers: []string{w.ana.Actor, w.cleo.Actor}})
	w.gaveUp(t, narrowed, "place")
	// readers: [creator, role:clerk]: ana and cleo, not olga.
	private := w.placed(t, w.ana, opsPrivate, nil, nil)
	w.gaveUp(t, private, "place")
	// In a box an agent's session is scoped to.
	box := w.create(t, w.ana, opsOrder, nil, nil)
	boxed := w.placed(t, w.ana, opsOrder, &box, nil)
	w.gaveUp(t, boxed, "place")
	// The intake service's own order.
	intake := item.Principal{Actor: "service:ops-intake", Namespace: w.ns}
	svc := w.placed(t, intake, opsOrder, nil, nil)
	w.gaveUp(t, svc, "place")

	f := itemservice.Filter{Incident: anyIncident()}
	dave := in(person("dave"), w.ns) // staff, no role
	for _, c := range []struct {
		name string
		p    item.Principal
		want []uuid.UUID
	}{
		{"olga, ops", w.olga, []uuid.UUID{plain, boxed, svc}},
		{"dave, staff with no role", dave, []uuid.UUID{plain, boxed, svc}},
		{"cleo, a clerk and a reader of the narrowed order", w.cleo, []uuid.UUID{plain, narrowed, private, boxed, svc}},
		{"ana, the creator", w.ana, []uuid.UUID{plain, narrowed, private, boxed, svc}},
		{"an agent for olga", agentIn(t, w.k, w.olga), []uuid.UUID{plain, boxed, svc}},
		{"an agent for ana, scoped to the box", scoped(t, w.k, w.ana, []uuid.UUID{box}, item.PowerRead), []uuid.UUID{boxed}},
		{"the intake service: its own Items only", intake, []uuid.UUID{svc}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertIncidentRows(t, c.name, w.found(t, c.p, f), c.want...)
			n, err := w.k.Count(testCtx(t), itemservice.CountRequest{Principal: c.p, Filter: f})
			if err != nil {
				t.Fatalf("Count: %v", err)
			}
			if n.Count != len(c.want) {
				t.Errorf("Count = %d, want %d: a count never tells of an Item a page hides", n.Count, len(c.want))
			}
		})
	}
}

// agentIn is an agent for user over the whole of user's namespace.
func agentIn(t *testing.T, k *itemservice.Service, user item.Principal) item.Principal {
	t.Helper()
	p := item.Principal{Actor: "agent:" + uuid.NewString()[:8], OnBehalfOf: user.Actor, Namespace: user.Namespace}
	return withSession(t, k, p)
}

// Every row goes through policy.Project: what an agent is shown of an
// Item in the list is what Get shows it, fields and incidents.
func TestOpsIncidents_RowsAreProjected(t *testing.T) {
	w := newOpsWorld(t)
	id := w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, id, "place")
	for _, p := range []item.Principal{w.olga, agentIn(t, w.k, w.olga)} {
		rows := w.found(t, p, itemservice.Filter{Incident: anyIncident()})
		if len(rows) != 1 {
			t.Fatalf("as %s: rows %v, want one", p.Actor, opsItemIDs(rows))
		}
		got, err := w.k.Get(testCtx(t), p, id)
		if err != nil {
			t.Fatalf("Get as %s: %v", p.Actor, err)
		}
		if fmt.Sprint(rows[0].Fields) != fmt.Sprint(got.Fields) || !sameIncidents(rows[0].Incidents, got.Incidents) {
			t.Errorf("as %s: row fields %v, incidents %+v; Get shows %v, %+v",
				p.Actor, rows[0].Fields, rows[0].Incidents, got.Fields, got.Incidents)
		}
	}
}

// A customer is refused the filter, on Search and on Count, whatever it
// would find; ListItems refuses it for everyone.
func TestOpsIncidents_CustomersAndListRefused(t *testing.T) {
	w := newOpsWorld(t)
	id := w.placed(t, w.ana, opsOrder, nil, nil)
	w.gaveUp(t, id, "place")
	kim := customer("kim", w.ns)
	_, err := w.search(t, kim, itemservice.Filter{Incident: anyIncident()})
	assertInvalidAt(t, "a customer's search", err, "filter.incident")
	_, err = w.k.Count(testCtx(t), itemservice.CountRequest{Principal: kim, Filter: itemservice.Filter{Incident: ofHook("place")}})
	assertInvalidAt(t, "a customer's count", err, "filter.incident")
	_, err = w.k.List(testCtx(t), itemservice.ListRequest{Principal: w.olga, Filter: itemservice.Filter{Incident: anyIncident()}})
	assertInvalidAt(t, "ListItems", err, "filter.incident")
}

// --- the order ---

// order_by incident_opened sorts by when the Item's oldest incident not
// yet closed opened: a closed one does not count. Pages follow in both
// directions; without it the filter keeps newest-created first.
func TestOpsIncidents_OrderIncidentOpened(t *testing.T) {
	w := newOpsWorld(t)
	a := w.placed(t, w.ana, opsOrder, nil, nil)
	b := w.placed(t, w.ana, opsOrder, nil, nil)
	c := w.placed(t, w.ana, opsOrder, nil, nil)
	d := w.placed(t, w.ana, opsOrder, nil, nil)
	e := w.placed(t, w.ana, opsOrder, nil, nil)
	// In this order: e's place (later skipped, so it no longer counts),
	// d's tell, b, a, c, d's place, e's tell.
	w.gaveUp(t, e, "place")
	w.gaveUp(t, d, "tell")
	w.gaveUp(t, b, "place")
	w.gaveUp(t, a, "place")
	w.gaveUp(t, c, "place")
	w.gaveUp(t, d, "place")
	w.gaveUp(t, e, "tell")
	w.skipped(t, e, "place")

	pages := func(desc bool) [][]uuid.UUID {
		t.Helper()
		var out [][]uuid.UUID
		token := ""
		for range 5 {
			res, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.olga, Limit: 2, PageToken: token,
				Filter:  itemservice.Filter{Incident: anyIncident()},
				OrderBy: &itemservice.OrderBy{Field: itemservice.OrderIncidentOpened, Desc: desc}})
			if err != nil {
				t.Fatalf("Search (desc %v): %v", desc, err)
			}
			out = append(out, opsItemIDs(res.Items))
			if token = res.NextPageToken; token == "" {
				return out
			}
		}
		t.Fatalf("more than 5 pages: %v", out)
		return nil
	}
	if got, want := pages(false), [][]uuid.UUID{{d, b}, {a, c}, {e}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("oldest first = %v, want %v", got, want)
	}
	if got, want := pages(true), [][]uuid.UUID{{e, c}, {a, b}, {d}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("newest first = %v, want %v", got, want)
	}
	if got, want := opsItemIDs(w.found(t, w.olga, itemservice.Filter{Incident: anyIncident()})), []uuid.UUID{e, d, c, b, a}; !slices.Equal(got, want) {
		t.Errorf("no order_by = %v, want newest created first %v", got, want)
	}
}

// incident_opened is the filter's order: without it, INVALID at order_by.
// A page token is bound to the hook.
func TestOpsIncidents_OrderAndTokenRefusals(t *testing.T) {
	w := newOpsWorld(t)
	for range 3 {
		id := w.placed(t, w.ana, opsOrder, nil, nil)
		w.gaveUp(t, id, "place")
		w.gaveUp(t, id, "tell")
	}
	_, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.olga,
		Filter: itemservice.Filter{TypeIDs: []string{opsOrder}}, OrderBy: &itemservice.OrderBy{Field: itemservice.OrderIncidentOpened}})
	assertInvalidAt(t, "incident_opened without the filter", err, "order_by")

	first, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.olga, Limit: 1,
		Filter: itemservice.Filter{Incident: ofHook("place")}})
	if err != nil || first.NextPageToken == "" {
		t.Fatalf("first page: %v, token %q; want a token", err, first.NextPageToken)
	}
	_, err = w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.olga, Limit: 1, PageToken: first.NextPageToken,
		Filter: itemservice.Filter{Incident: ofHook("tell")}})
	assertInvalidAt(t, "a token of hook place, sent with hook tell", err, "page_token")
}

// --- the plan ---

// On a namespace of 20,000 placed orders whose incidents are all resolved
// and a few open ones, the plan of a filtered search reads the open
// incidents through their partial index (item_incidents_open), never by
// scanning every incident.
func TestOpsIncidents_Plan_UsesThePartialIndex(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 20,000 Items")
	}
	w := newOpsWorld(t)
	for range 3 {
		id := w.placed(t, w.ana, opsOrder, nil, nil)
		w.gaveUp(t, id, "place")
	}
	var root uuid.UUID
	if err := pool.QueryRow(testCtx(t), `select scope_id from items where namespace_id = $1 limit 1`, w.ns).Scan(&root); err != nil {
		t.Fatalf("the namespace's scope: %v", err)
	}
	ctx := testCtx(t)
	for _, q := range []string{
		// Items, each with one event (not an entry, so its state time is
		// its create time) and one resolved incident opened by it.
		`insert into items (id, namespace_id, type_id, type_version, scope_id, state, fields, item_seq, content_seq,
		                    created_at, created_by, state_entered_at)
		 select gen_random_uuid(), $1, 'ops_inc_order', 1, $2, 'placed', jsonb_build_object('f_customer', 'c-' || n), 1, 1,
		        now() - (n || ' minutes')::interval, 'user:seed', now() - (n || ' minutes')::interval
		 from generate_series(1, 20000) n`,
		`insert into item_events (item_id, item_seq, actor, op, created_at)
		 select id, 1, 'hook:ops_inc_order:place', 'hook_failed', created_at from items
		 where namespace_id = $1 and created_by = 'user:seed'`,
		`insert into item_incidents (id, item_id, hook, cause_seq, status, reason, opened_seq, closed_seq, closed_at)
		 select gen_random_uuid(), id, 'place', 1, 'resolved', 'budget_exhausted', 1, 1, now() from items
		 where namespace_id = $1 and created_by = 'user:seed'`,
	} {
		args := []any{w.ns}
		if strings.Contains(q, "$2") {
			args = append(args, root)
		}
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, q := range []string{`analyze items`, `analyze item_incidents`, `analyze item_events`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for name, req := range map[string]itemservice.SearchRequest{
		"any hook, newest created first": {Principal: w.olga, Filter: itemservice.Filter{Incident: anyIncident()}},
		"one hook":                       {Principal: w.olga, Filter: itemservice.Filter{Incident: ofHook("place")}},
		"oldest incident first": {Principal: w.olga, Filter: itemservice.Filter{Incident: anyIncident()},
			OrderBy: &itemservice.OrderBy{Field: itemservice.OrderIncidentOpened}},
		"with a Type": {Principal: w.olga, Filter: itemservice.Filter{Incident: anyIncident(), TypeIDs: []string{opsOrder}}},
	} {
		plan, err := itemservice.ExplainSearch(w.k, ctx, req)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !strings.Contains(plan, "item_incidents_open") || strings.Contains(plan, "Seq Scan on item_incidents") {
			t.Errorf("%s: the plan does not read the open incidents from item_incidents_open:\n%s", name, plan)
		}
	}
}
