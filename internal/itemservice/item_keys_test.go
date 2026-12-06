// Tests for item keys, step 2, the kernel (docs/design.md, "Item keys";
// docs/plans/item-keys.md). A keyed container is given its key (PAY) when
// it is created; an Item anywhere below it takes the next number of the
// nearest keyed container above it (PAY-123), on every path that creates
// an Item (Create, a create reaction, MirrorItem). A key is a name, never
// the identity, and never in an event. A key resolves under the UUID's
// rules: hidden and missing are both ErrNotFound. Until moves renumber
// (step 3), a move that would change any Item's nearest keyed container is
// refused (renumber_limit, limit 0).
package itemservice_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

const ikSpaceSrc = `
id: ikspace
version: 1
fields:
  - {id: f_name, type: string}
keyed: true
`

const ikEpicSrc = `
id: ikepic
version: 1
fields:
  - {id: f_title, type: string}
`

const ikStorySrc = `
id: ikstory
version: 1
fields:
  - {id: f_title, type: string}
`

// An Item only its creator reads (private asks).
const ikPrivateSrc = `
id: ikprivate
version: 1
fields:
  - {id: f_title, type: string}
readers: [creator]
`

// A keyed bench that creates a todo inside itself when it opens.
const ikBenchSrc = `
id: ikbench
version: 1
initial_state: draft
fields:
  - {id: f_name, type: string}
states:
  - {id: draft, category: todo}
  - {id: open, category: active}
transitions:
  - {from: draft, to: open}
reactions:
  - {id: make, kind: create, on: enter, state: open, type: iktodo, version: 1, fields: {f_title: '"made"'}}
keyed: true
`

const ikTodoSrc = `
id: iktodo
version: 1
fields:
  - {id: f_title, type: string}
accepts_reactions:
  ikbench:make: {creates: [f_title]}
`

// A mirrored order, kept by the assistant.
const ikOrderSrc = `
id: ikorder
version: 1
initial_state: received
fields:
  - {id: f_reference, type: string}
states:
  - {id: received, category: waiting}
  - {id: shipped, category: done}
mirror: {by: agent:assistant, state: true, owns: all}
`

type ikWorld struct {
	k        *itemservice.Service
	ns       string
	ana, bob item.Principal
}

func newIKWorld(t *testing.T) ikWorld {
	t.Helper()
	k := itemservice.New(pool)
	for _, src := range []string{ikSpaceSrc, ikEpicSrc, ikStorySrc, ikPrivateSrc, ikBenchSrc, ikTodoSrc, ikOrderSrc} {
		registerInline(t, k, src)
	}
	ns := newNamespace(t, k)
	return ikWorld{k: k, ns: ns, ana: in(person("ana"), ns), bob: in(person("bob"), ns)}
}

// try creates an Item of typ (version 1) in container, with key, narrowed
// to readers when any are named.
func (w ikWorld) try(t *testing.T, p item.Principal, typ, key string, container *uuid.UUID, readers ...item.Principal) (uuid.UUID, error) {
	t.Helper()
	req := itemservice.CreateRequest{
		IdempotencyKey: newKey(), Principal: p, TypeID: typ, TypeVersion: 1, ContainerID: container, Key: key,
	}
	if len(readers) > 0 {
		req.Narrow = &itemservice.Narrow{}
		for _, r := range readers {
			req.Narrow.Readers = append(req.Narrow.Readers, r.Actor)
		}
	}
	res, err := w.k.Create(testCtx(t), req)
	return res.ItemID, err
}

func (w ikWorld) mk(t *testing.T, p item.Principal, typ, key string, container *uuid.UUID, readers ...item.Principal) uuid.UUID {
	t.Helper()
	id, err := w.try(t, p, typ, key, container, readers...)
	if err != nil {
		t.Fatalf("%s creates %s (key %q): %v", p.Actor, typ, key, err)
	}
	return id
}

// space makes a keyed container; story an Item in container.
func (w ikWorld) space(t *testing.T, key string, container *uuid.UUID) uuid.UUID {
	t.Helper()
	return w.mk(t, w.ana, "ikspace", key, container)
}

func (w ikWorld) story(t *testing.T, container *uuid.UUID) uuid.UUID {
	t.Helper()
	return w.mk(t, w.ana, "ikstory", "", container)
}

func (w ikWorld) epic(t *testing.T, container *uuid.UUID) uuid.UUID {
	t.Helper()
	return w.mk(t, w.ana, "ikepic", "", container)
}

// keyOf is the key ana reads on the Item.
func (w ikWorld) keyOf(t *testing.T, id uuid.UUID) string {
	t.Helper()
	it, err := w.k.Get(testCtx(t), w.ana, id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return it.Key
}

func assertKeyInvalid(t *testing.T, what string, err error) {
	t.Helper()
	var inv *itemservice.InvalidError
	if !errors.As(err, &inv) || inv.Path != "key" {
		t.Errorf("%s: error = %v, want an InvalidError on key", what, err)
	}
}

// --- The key of a keyed container, and the numbers below it ---

// A keyed container's key is its only key: its first Item is PAY-1. An
// Item anywhere below it (an epic's story too) takes the next number; one
// outside every keyed container has no key.
func TestItemKeys_NumbersFromTheKeyedContainer(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	if got := w.keyOf(t, pay); got != "PAY" {
		t.Errorf("the space's key = %q, want PAY", got)
	}
	s1 := w.story(t, &pay)
	ep := w.epic(t, &pay)
	s2 := w.story(t, &ep)
	loose := w.story(t, nil)
	for id, want := range map[uuid.UUID]string{s1: "PAY-1", ep: "PAY-2", s2: "PAY-3", loose: ""} {
		if got := w.keyOf(t, id); got != want {
			t.Errorf("key of %s = %q, want %q", id, got, want)
		}
	}
	// The key is no field: the Item's fields do not hold it.
	it, err := w.k.Get(testCtx(t), w.ana, pay)
	if err != nil {
		t.Fatal(err)
	}
	for f, v := range it.Fields {
		if v == "PAY" {
			t.Errorf("field %s holds the key", f)
		}
	}
}

// The same request twice is one Item and one number: the next create gets
// the next number, with no gap.
func TestItemKeys_AReplayTakesNoNumber(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	req := itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.ana, TypeID: "ikstory", TypeVersion: 1, ContainerID: &pay}
	first, err := w.k.Create(testCtx(t), req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := w.k.Create(testCtx(t), req)
	if err != nil || again.ItemID != first.ItemID {
		t.Fatalf("replay = %v, %v; want the first Item", again.ItemID, err)
	}
	next := w.story(t, &pay)
	if got := w.keyOf(t, first.ItemID); got != "PAY-1" {
		t.Errorf("first = %q, want PAY-1", got)
	}
	if got := w.keyOf(t, next); got != "PAY-2" {
		t.Errorf("next = %q, want PAY-2", got)
	}
}

// The format: 2 to 16 characters, a capital letter first, then capitals
// and digits. Lower case is taken as upper case.
func TestItemKeys_TheFormat(t *testing.T) {
	w := newIKWorld(t)
	for _, key := range []string{"2024", "9PAY", "P", "ABCDEFGHIJKLMNOPQ", "PA_Y", "PA-Y", "PA Y", " PAY", "PAY-1", "PÄY"} {
		_, err := w.try(t, w.ana, "ikspace", key, nil)
		assertKeyInvalid(t, fmt.Sprintf("key %q", key), err)
	}
	if n := count(t, `select count(*) from items where namespace_id = $1`, w.ns); n != 0 {
		t.Errorf("%d Items written by refused creates, want 0", n)
	}
	for _, key := range []string{"AB", "P2", "ABCDEFGHIJKLMNOP"} {
		id := w.space(t, key, nil)
		if got := w.keyOf(t, id); got != key {
			t.Errorf("key %q reads back as %q", key, got)
		}
	}
}

func TestItemKeys_LowerCaseIsTakenAsUpperCase(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "pay", nil)
	if got := w.keyOf(t, pay); got != "PAY" {
		t.Errorf("key = %q, want PAY", got)
	}
	if got := w.keyOf(t, w.story(t, &pay)); got != "PAY-1" {
		t.Errorf("its first Item = %q, want PAY-1", got)
	}
	_, err := w.try(t, w.ana, "ikspace", "Pay", nil)
	if !errors.Is(err, itemservice.ErrKeyTaken) {
		t.Errorf("Pay after pay: %v, want ErrKeyTaken", err)
	}
}

// A keyed Type needs a key; any other Type is given none.
func TestItemKeys_AKeyOnlyForAKeyedType(t *testing.T) {
	w := newIKWorld(t)
	_, err := w.try(t, w.ana, "ikspace", "", nil)
	assertKeyInvalid(t, "a keyed Type without a key", err)
	_, err = w.try(t, w.ana, "ikstory", "PAY", nil)
	assertKeyInvalid(t, "a key for a Type that is not keyed", err)
	if n := count(t, `select count(*) from items where namespace_id = $1`, w.ns); n != 0 {
		t.Errorf("%d Items written, want 0", n)
	}
}

// A key is unique in the namespace, and a key once used is never given to
// another container: KEY_TAKEN, even when the container that holds it is
// hidden (the named exception). Another namespace may use it.
func TestItemKeys_KeyTaken(t *testing.T) {
	w := newIKWorld(t)
	w.space(t, "PAY", nil)
	_, err := w.try(t, w.bob, "ikspace", "PAY", nil)
	if !errors.Is(err, itemservice.ErrKeyTaken) {
		t.Errorf("PAY twice: %v, want ErrKeyTaken", err)
	}
	// Hidden from bob, still taken.
	w.mk(t, w.ana, "ikspace", "SECRET", nil, w.ana)
	_, err = w.try(t, w.bob, "ikspace", "SECRET", nil)
	if !errors.Is(err, itemservice.ErrKeyTaken) {
		t.Errorf("a key a hidden container holds: %v, want ErrKeyTaken", err)
	}
	if err != nil && strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the refusal repeats the key: %v", err)
	}
	if n := count(t, `select count(*) from items where namespace_id = $1`, w.ns); n != 2 {
		t.Errorf("%d Items, want the 2 created", n)
	}
	// Another namespace has its own keys.
	other := newNamespace(t, w.k)
	if _, err := w.try(t, in(person("ana"), other), "ikspace", "PAY", nil); err != nil {
		t.Errorf("PAY in another namespace: %v", err)
	}
}

// A former key (one a container held before a rename, step 4) is never
// given again, and still names its container.
func TestItemKeys_AFormerKeyIsTaken(t *testing.T) {
	w := newIKWorld(t)
	old := w.space(t, "OLD", nil)
	story := w.story(t, &old)
	// As a rename will leave it: OLD a former key, NEW the current one.
	if _, err := pool.Exec(testCtx(t),
		`update container_keys set current = false where namespace_id = $1 and key = 'OLD'`, w.ns); err != nil {
		t.Fatalf("make OLD a former key: %v", err)
	}
	if _, err := pool.Exec(testCtx(t),
		`insert into container_keys (namespace_id, key, container_id, current, given_seq) values ($1, 'NEW', $2, true, 1)`,
		w.ns, old); err != nil {
		t.Fatalf("give NEW: %v", err)
	}
	if _, err := w.try(t, w.ana, "ikspace", "OLD", nil); !errors.Is(err, itemservice.ErrKeyTaken) {
		t.Errorf("OLD again: %v, want ErrKeyTaken", err)
	}
	if got := w.keyOf(t, story); got != "NEW-1" {
		t.Errorf("the story's key = %q, want NEW-1 (a number is the container's, not its key's)", got)
	}
	for key, want := range map[string]uuid.UUID{"OLD": old, "NEW": old, "OLD-1": story, "NEW-1": story} {
		got, err := w.k.ResolveKey(testCtx(t), w.ana, key)
		if err != nil || got != want {
			t.Errorf("ResolveKey(%s) = %v, %v; want %v", key, got, err, want)
		}
	}
}

// Two creates at once never get the same number.
func TestItemKeys_ConcurrentCreatesGetDifferentNumbers(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	const n = 20
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i], errs[i] = w.try(t, w.ana, "ikstory", "", &pay)
		}()
	}
	wg.Wait()
	var keys []string
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("create %d: %v", i, errs[i])
		}
		keys = append(keys, w.keyOf(t, ids[i]))
	}
	var want []string
	for i := 1; i <= n; i++ {
		want = append(want, fmt.Sprintf("PAY-%d", i))
	}
	slices.Sort(keys)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want PAY-1 to PAY-%d once each", keys, n)
	}
}

// A create that rolls back after it took its number gives it back: the
// counter is raised in the create's transaction, so the next create takes
// it, and no number is ever given twice. The test hook point
// "item_numbered" runs in the create's transaction just after the number
// is taken.
func TestItemKeys_ARolledBackCreateTakesNoNumber(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	boom := errors.New("boom after numbering")
	failed := false
	restore := itemservice.SetTestHook(func(ctx context.Context, tx pgx.Tx, point string) error {
		if point == "item_numbered" && !failed {
			failed = true
			return boom
		}
		return nil
	})
	_, err := w.try(t, w.ana, "ikstory", "", &pay)
	restore()
	if !errors.Is(err, boom) {
		t.Fatalf("the create = %v, want it to fail at item_numbered", err)
	}
	if got := w.keyOf(t, w.story(t, &pay)); got != "PAY-1" {
		t.Errorf("the next create = %q, want PAY-1 (the rolled-back create took none)", got)
	}
	if n := count(t, "select count(*) from item_numbers n join items i on i.id = n.item_id where i.container_id = $1", pay); n != 1 {
		t.Errorf("%d numbers given, want 1", n)
	}
}

// The nearest keyed container numbers: a story in TEAM, itself in ORG, is
// TEAM-1. A keyed container below another takes no number: ORG's first
// number goes to the first Item that is not keyed.
func TestItemKeys_TheNearestKeyedContainerNumbers(t *testing.T) {
	w := newIKWorld(t)
	org := w.space(t, "ORG", nil)
	ep := w.epic(t, &org)           // ORG-1
	team := w.space(t, "TEAM", &ep) // no number
	inTeam := w.story(t, &team)     // TEAM-1
	inOrg := w.story(t, &ep)        // ORG-2
	for id, want := range map[uuid.UUID]string{ep: "ORG-1", team: "TEAM", inTeam: "TEAM-1", inOrg: "ORG-2"} {
		if got := w.keyOf(t, id); got != want {
			t.Errorf("key of %s = %q, want %q", id, got, want)
		}
	}
	if _, err := w.k.ResolveKey(testCtx(t), w.ana, "ORG-3"); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("ORG-3 (TEAM took no number): %v, want ErrNotFound", err)
	}
}

// No event holds a key: not the payload, not the values. Keys are chosen
// by people and may spell a name.
func TestItemKeys_NoEventHoldsAKey(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAYKEYQ", nil)
	ep := w.epic(t, &pay)
	w.story(t, &ep)
	w.story(t, &pay)
	if n := count(t, `select count(*) from item_events e join items i on i.id = e.item_id
	                  where i.namespace_id = $1 and e.payload::text like '%PAYKEYQ%'`, w.ns); n != 0 {
		t.Errorf("%d event payloads hold the key", n)
	}
	if n := count(t, `select count(*) from item_event_values v join items i on i.id = v.item_id
	                  where i.namespace_id = $1 and v.field_values::text like '%PAYKEYQ%'`, w.ns); n != 0 {
		t.Errorf("%d event value rows hold the key", n)
	}
	if n := count(t, `select count(*) from item_events e join items i on i.id = e.item_id
	                  where i.namespace_id = $1`, w.ns); n != 4 {
		t.Errorf("%d events, want 4 creates (a key adds no event)", n)
	}
}

// --- Resolving a key ---

// PAY-1 names its Item, PAY its container; in canonical form only.
func TestItemKeys_ResolveKey(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	s1 := w.story(t, &pay)
	for key, want := range map[string]uuid.UUID{"PAY": pay, "PAY-1": s1} {
		got, err := w.k.ResolveKey(testCtx(t), w.ana, key)
		if err != nil || got != want {
			t.Errorf("ResolveKey(%s) = %v, %v; want %v", key, got, err, want)
		}
	}
	for _, key := range []string{"PAY-2", "NOPE", "NOPE-1"} {
		if _, err := w.k.ResolveKey(testCtx(t), w.ana, key); !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("ResolveKey(%s) = %v, want ErrNotFound", key, err)
		}
	}
	for _, key := range []string{"", "pay-1", "Pay", "PAY-", "PAY-0", "PAY-01", "PAY--1", "1PAY-1", "PAY-1-2", "P-1", "PAY-x"} {
		_, err := w.k.ResolveKey(testCtx(t), w.ana, key)
		assertKeyInvalid(t, fmt.Sprintf("ResolveKey(%q)", key), err)
	}
}

// A key the caller cannot see is ErrNotFound, as a key that names nothing:
// a narrowed Item, an Item its Type's readers keep from them, outside an
// agent session's scopes, a customer's, a service's, another namespace.
func TestItemKeys_AHiddenKeyIsNotFound(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	open := w.story(t, &pay)                               // PAY-1
	narrowed := w.mk(t, w.ana, "ikstory", "", &pay, w.ana) // PAY-2
	private := w.mk(t, w.ana, "ikprivate", "", &pay)       // PAY-3
	ep := w.epic(t, &pay)                                  // PAY-4
	inEpic := w.story(t, &ep)                              // PAY-5

	resolves := func(p item.Principal, key string, want uuid.UUID) {
		t.Helper()
		got, err := w.k.ResolveKey(testCtx(t), p, key)
		if err != nil || got != want {
			t.Errorf("%s resolves %s = %v, %v; want %v", p.Actor, key, got, err, want)
		}
	}
	hidden := func(p item.Principal, key string) {
		t.Helper()
		if _, err := w.k.ResolveKey(testCtx(t), p, key); !errors.Is(err, itemservice.ErrNotFound) {
			t.Errorf("%s resolves %s: %v, want ErrNotFound", p.Actor, key, err)
		}
	}

	resolves(w.ana, "PAY-2", narrowed)
	resolves(w.ana, "PAY-3", private)
	resolves(w.bob, "PAY-1", open)
	hidden(w.bob, "PAY-2") // narrowed to ana
	hidden(w.bob, "PAY-3") // readers: [creator]

	// An agent session reads only inside its scopes.
	bot := item.Principal{Actor: "agent:ikbot", OnBehalfOf: w.ana.Actor, Namespace: w.ns}
	scopes := []uuid.UUID{ep}
	powers := []string{item.PowerRead}
	sid, err := w.k.StartAgentSession(testCtx(t), itemservice.StartAgentSessionRequest{
		Principal: bot, Scopes: scopes, Powers: powers, Grant: &itemservice.Grant{Scopes: scopes, Powers: powers},
	})
	if err != nil {
		t.Fatalf("start the session: %v", err)
	}
	bot.AgentSession = sid
	resolves(bot, "PAY-5", inEpic)
	hidden(bot, "PAY-1")
	hidden(bot, "PAY")

	// A customer and a service read only their own Items.
	hidden(customer("kim", w.ns), "PAY-1")
	hidden(item.Principal{Actor: "service:ikworker", Namespace: w.ns}, "PAY-1")

	// Another namespace.
	hidden(in(person("ana"), newNamespace(t, w.k)), "PAY-1")
}

// --- Reads carry the key ---

func TestItemKeys_ReadsCarryTheKey(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	s1 := w.story(t, &pay)
	s2 := w.story(t, &pay)
	want := map[uuid.UUID]string{s1: "PAY-1", s2: "PAY-2"}

	list, err := w.k.List(testCtx(t), itemservice.ListRequest{Principal: w.bob, ContainerID: &pay})
	if err != nil {
		t.Fatal(err)
	}
	search, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.bob,
		Filter: itemservice.Filter{TypeIDs: []string{"ikstory"}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, items := range map[string][]item.Item{"List": list.Items, "Search": search.Items} {
		if len(items) != 2 {
			t.Errorf("%s: %d Items, want 2", name, len(items))
		}
		for _, it := range items {
			if it.Key != want[it.ID] {
				t.Errorf("%s: %s has key %q, want %q", name, it.ID, it.Key, want[it.ID])
			}
		}
	}
	top, err := w.k.List(testCtx(t), itemservice.ListRequest{Principal: w.bob})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range top.Items {
		if it.ID == pay && it.Key != "PAY" {
			t.Errorf("List at the top: the space's key = %q, want PAY", it.Key)
		}
	}
}

// --- Moves, until step 3 ---

// assertRenumberRefused checks a move was refused because it would
// renumber count Items, over a limit of 0, and moved nothing.
func assertRenumberRefused(t *testing.T, what string, id uuid.UUID, before *uuid.UUID, count int, err error) {
	t.Helper()
	var rej *itemservice.RejectedError
	if !errors.As(err, &rej) || rej.Code != itemservice.CodeRenumberLimit {
		t.Errorf("%s: %v, want rejected with %s", what, err, itemservice.CodeRenumberLimit)
		return
	}
	if rej.Metadata["limit"] != "0" || rej.Metadata["count"] != fmt.Sprint(count) {
		t.Errorf("%s: metadata = %v, want limit 0, count %d", what, rej.Metadata, count)
	}
	if got := containerOf(t, id); (got == nil) != (before == nil) || (got != nil && *got != *before) {
		t.Errorf("%s: the Item moved to %v", what, got)
	}
}

// A move that would change any Item's nearest keyed container is refused
// (renumber_limit: limit 0, count the Items it would renumber). A move
// that changes none is made, and keeps every key.
func TestItemKeys_AMoveThatWouldRenumberIsRefused(t *testing.T) {
	w := newIKWorld(t)
	pay := w.space(t, "PAY", nil)
	ops := w.space(t, "OPS", nil)
	story := w.story(t, &pay) // PAY-1
	ep := w.epic(t, &pay)     // PAY-2
	w.story(t, &ep)           // PAY-3
	w.story(t, &ep)           // PAY-4
	loose := w.story(t, nil)
	seq := itemSeqOf(t, story)

	_, err := moveTo(t, w.k, w.ana, story, &ops, true)
	assertRenumberRefused(t, "a story from PAY to OPS", story, &pay, 1, err)
	if itemSeqOf(t, story) != seq {
		t.Error("the refused move wrote an event")
	}
	_, err = moveTo(t, w.k, w.ana, ep, nil, true)
	assertRenumberRefused(t, "an epic and its 2 stories out of PAY", ep, &pay, 3, err)
	_, err = moveTo(t, w.k, w.ana, loose, &pay, true)
	assertRenumberRefused(t, "a story with no key into PAY", loose, nil, 1, err)

	// Inside PAY: nothing is renumbered, and it moves.
	if _, err := moveTo(t, w.k, w.ana, story, &ep, true); err != nil {
		t.Fatalf("a move inside PAY: %v", err)
	}
	if got := w.keyOf(t, story); got != "PAY-1" {
		t.Errorf("after a move inside PAY: %q, want PAY-1", got)
	}
	// A keyed container moved keeps its Items' numbers: theirs is its own.
	team := w.space(t, "TEAM", &ep)
	w.story(t, &team)
	if _, err := moveTo(t, w.k, w.ana, team, nil, true); err != nil {
		t.Fatalf("TEAM out of PAY: %v", err)
	}
	// Outside every keyed container, moves are as before.
	other := w.epic(t, nil)
	if _, err := moveTo(t, w.k, w.ana, loose, &other, true); err != nil {
		t.Errorf("a move with no keyed container: %v", err)
	}
}

// --- The walk: a create locks its containers up to the nearest keyed one ---

// lockRow holds an Item row FOR UPDATE, as a move does, until release.
func lockRow(t *testing.T, id uuid.UUID) (release func()) {
	t.Helper()
	tx, err := pool.Begin(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(testCtx(t), `select 1 from items where id = $1 for update`, id); err != nil {
		t.Fatal(err)
	}
	return func() { _ = tx.Rollback(context.Background()) }
}

// A create waits while a container above its own, below the nearest keyed
// one, is held by a move (FOR KEY SHARE against FOR UPDATE), then numbers
// from the chain as it is. In a namespace with no keyed container it takes
// no such lock.
func TestItemKeys_ACreateWaitsForAMoveAboveIt(t *testing.T) {
	w := newIKWorld(t)
	org := w.space(t, "ORG", nil)
	a := w.epic(t, &org) // ORG-1
	b := w.epic(t, &a)   // ORG-2

	release := lockRow(t, a)
	done := make(chan error, 1)
	var id uuid.UUID
	go func() {
		var err error
		id, err = w.try(t, w.ana, "ikstory", "", &b)
		done <- err
	}()
	select {
	case err := <-done:
		release()
		t.Fatalf("the create finished (%v) while a container above it was held; want it to wait", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the create after the release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the create never finished")
	}
	if got := w.keyOf(t, id); got != "ORG-3" {
		t.Errorf("key = %q, want ORG-3", got)
	}

	// No keyed container in the namespace: no walk, no wait.
	plain := newIKWorld(t)
	pa := plain.epic(t, nil)
	pb := plain.epic(t, &pa)
	release = lockRow(t, pa)
	defer release()
	ctx, cancel := context.WithTimeout(testCtx(t), 2*time.Second)
	defer cancel()
	if _, err := plain.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: plain.ana,
		TypeID: "ikstory", TypeVersion: 1, ContainerID: &pb}); err != nil {
		t.Errorf("a create with no keyed container while its grandparent is held: %v, want it made at once", err)
	}
}

// Creates deep in a keyed container and moves of the containers above
// them, all at once, never deadlock, and every number is given once.
func TestItemKeys_CreatesAndMovesNeverDeadlock(t *testing.T) {
	w := newIKWorld(t)
	org := w.space(t, "ORG", nil)
	a := w.epic(t, &org) // ORG-1
	b := w.epic(t, &org) // ORG-2
	c := w.epic(t, &a)   // ORG-3
	d := w.epic(t, &c)   // ORG-4

	const creates, moves = 24, 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	var made []uuid.UUID
	var errs []error
	for i := range creates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			into := &d
			if i%2 == 0 {
				into = &c
			}
			id, err := w.try(t, w.ana, "ikstory", "", into)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("create: %w", err))
				return
			}
			made = append(made, id)
		}()
	}
	for i := range moves {
		wg.Add(1)
		go func() {
			defer wg.Done()
			to := &a
			if i%2 == 0 {
				to = &b
			}
			if _, err := moveTo(t, w.k, w.ana, c, to, true); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("move: %w", err))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		t.Error(err)
	}
	seen := map[string]bool{}
	for _, id := range made {
		k := w.keyOf(t, id)
		if !strings.HasPrefix(k, "ORG-") || seen[k] {
			t.Errorf("key %q: want an ORG number given once", k)
		}
		seen[k] = true
	}
	if len(seen) != creates {
		t.Errorf("%d distinct keys, want %d", len(seen), creates)
	}
}

// --- The other create paths ---

// A create reaction numbers the Item it creates.
func TestItemKeys_ACreateReactionNumbers(t *testing.T) {
	w := newIKWorld(t)
	bench := w.mk(t, w.ana, "ikbench", "BEN", nil)
	if _, err := w.k.Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: newKey(), Principal: w.ana, ItemID: bench, ToState: "open",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := w.k.Internal().ReactCreate(testCtx(t), entered(bench, 2, "make"))
	if err != nil || out.Target == uuid.Nil {
		t.Fatalf("ReactCreate = %+v, %v", out, err)
	}
	if got := w.keyOf(t, out.Target); got != "BEN-1" {
		t.Errorf("the todo's key = %q, want BEN-1", got)
	}
}

// MirrorItem numbers the Item it creates, and a later record keeps the
// number.
func TestItemKeys_MirrorItemNumbers(t *testing.T) {
	w := newIKWorld(t)
	sam := in(person("sam"), w.ns)
	ord := w.mk(t, sam, "ikspace", "ORD", nil)
	forSam, _ := exchange(t, w.k, assistant, sam)
	ext := extID()
	req := func(seq int64, state string) itemservice.MirrorRequest {
		return itemservice.MirrorRequest{IdempotencyKey: newKey(), Principal: forSam, TypeID: "ikorder", TypeVersion: 1,
			ExternalID: ext, SourceSeq: seq, State: state, Fields: map[string]any{"f_reference": "R1"}, ContainerID: &ord}
	}
	first, err := w.k.Mirror(testCtx(t), req(1, "received"))
	if err != nil {
		t.Fatalf("mirror: %v", err)
	}
	if _, err := w.k.Mirror(testCtx(t), req(2, "shipped")); err != nil {
		t.Fatalf("mirror again: %v", err)
	}
	it, err := w.k.Get(testCtx(t), sam, first.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	if it.Key != "ORD-1" {
		t.Errorf("the mirrored order's key = %q, want ORD-1", it.Key)
	}
}
