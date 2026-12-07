// Tests for item keys, step 2b, the API (docs/design.md, "Item keys").
// Item.key is on every read and every write's answer; CreateItemRequest.key
// gives a keyed container its key (KEY_TAKEN when the namespace holds or
// held it); every request field that names an Item takes
// namespaces/{ns}/items/PAY-123 or …/items/PAY, in canonical upper case
// only, resolved under the UUID's rules (NOT_FOUND when hidden), and the
// answers carry the UUID name; a move that would renumber is
// RENUMBER_LIMIT (limit, count).
//
// The file is named zz_ so that its tests, which register Types of their
// own in the shared database, run after types_test.go (TestListTypes_EveryVersionInOrder), which
// expects exactly the repository's Types (go test runs files in name order,
// as versions_migrate_test.go already relies on).
package api_test

import (
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

const apikSpaceSrc = `
id: apikspace
version: 1
fields:
  - {id: f_name, type: string}
keyed: true
`

const apikEpicSrc = `
id: apikepic
version: 1
fields:
  - {id: f_title, type: string}
`

const apikStorySrc = `
id: apikstory
version: 1
initial_state: open
fields:
  - {id: f_title, type: string}
states:
  - {id: open, category: todo}
  - {id: done, category: done}
transitions:
  - {from: open, to: done}
links:
  - {name: relates, inverse: related_by, targets: [apikstory], max: many, inverse_max: many}
`

const (
	apikSpace = "namespaces/acme/types/apikspace/versions/1"
	apikEpic  = "namespaces/acme/types/apikepic/versions/1"
	apikStory = "namespaces/acme/types/apikstory/versions/1"
)

var apikOnce sync.Once

func apikTypes(t *testing.T) {
	t.Helper()
	apikOnce.Do(func() {
		for _, src := range []string{apikSpaceSrc, apikEpicSrc, apikStorySrc} {
			registerAPIType(t, src)
		}
	})
}

// apikKey is a key no other test uses: K and 8 hex digits, upper case.
func apikKey() string {
	return "K" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
}

func apikCreate(t *testing.T, who string, req *kernelv1.CreateItemRequest) *kernelv1.Item {
	t.Helper()
	req.Parent, req.RequestId = "namespaces/acme", newID()
	res, err := as(who).CreateItem(testCtx(t), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("CreateItem %s as %s: %v", req.Type, who, err)
	}
	return res.Msg.Item
}

// keyName is the name an Item takes by key.
func keyName(key string) string { return "namespaces/acme/items/" + key }

// isUUIDName reports whether name is namespaces/acme/items/{uuid}.
func isUUIDName(name string) bool {
	id, ok := strings.CutPrefix(name, "namespaces/acme/items/")
	if !ok {
		return false
	}
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id
}

// A keyed container is given its key (lower case taken as upper); its
// Items are numbered; Item.key is on the create's answer and on GetItem,
// by UUID or by key, and the answer's name is always the UUID's.
func TestItemKeys_CreateAndGetByKey(t *testing.T) {
	apikTypes(t)
	key := apikKey()
	space := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: strings.ToLower(key)})
	if space.Key != key || !isUUIDName(space.Name) {
		t.Fatalf("the space = %s, key %q; want a UUID name and key %s", space.Name, space.Key, key)
	}
	// The container named by its key.
	story := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key)})
	if story.Key != key+"-1" || !isUUIDName(story.Name) || story.Container != space.Name {
		t.Fatalf("the story = %s in %s, key %q; want a UUID name in %s, key %s-1", story.Name, story.Container, story.Key, space.Name, key)
	}
	for _, name := range []string{story.Name, keyName(key + "-1")} {
		got := get(t, "bob", name)
		if got.Name != story.Name || got.Key != key+"-1" {
			t.Errorf("GetItem %s = %s, key %q; want %s, key %s-1", name, got.Name, got.Key, story.Name, key)
		}
	}
	if got := get(t, "bob", keyName(key)); got.Name != space.Name || got.Key != key {
		t.Errorf("GetItem %s = %s, key %q; want the space", keyName(key), got.Name, got.Key)
	}
	// An Item with no key has an empty one.
	if loose := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory}); loose.Key != "" {
		t.Errorf("an Item outside every keyed container has key %q", loose.Key)
	}
}

// The refusals of a key on create: INVALID_ARGUMENT on key (missing for a
// keyed Type, given to another, malformed); ALREADY_EXISTS / KEY_TAKEN,
// with no metadata, even when the holder is hidden; none uses the
// request_id.
func TestItemKeys_CreateRefusals(t *testing.T) {
	apikTypes(t)
	ctx := testCtx(t)
	try := func(who string, req *kernelv1.CreateItemRequest) error {
		req.Parent = "namespaces/acme"
		if req.RequestId == "" {
			req.RequestId = newID()
		}
		_, err := as(who).CreateItem(ctx, connect.NewRequest(req))
		return err
	}
	invalid(t, "a keyed Type without a key", try("ana", &kernelv1.CreateItemRequest{Type: apikSpace}), "key")
	invalid(t, "a key for a Type that is not keyed", try("ana", &kernelv1.CreateItemRequest{Type: apikStory, Key: apikKey()}), "key")
	for _, bad := range []string{"2024", "P", "PA_Y", "PA-Y", "ABCDEFGHIJKLMNOPQ"} {
		invalid(t, "key "+bad, try("ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: bad}), "key")
	}

	key := apikKey()
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: key})
	reused := newID()
	ce := apiError(t, "a key taken", try("bob", &kernelv1.CreateItemRequest{Type: apikSpace, Key: key, RequestId: reused}),
		connect.CodeAlreadyExists, "KEY_TAKEN")
	if ce != nil {
		if md := errorInfo(t, ce).GetMetadata(); len(md) != 0 {
			t.Errorf("KEY_TAKEN metadata = %v, want none", md)
		}
		if strings.Contains(ce.Message(), key) {
			t.Errorf("KEY_TAKEN's message repeats the key: %q", ce.Message())
		}
	}
	// The refused create used no request_id.
	if err := try("bob", &kernelv1.CreateItemRequest{Type: apikSpace, Key: apikKey(), RequestId: reused}); err != nil {
		t.Errorf("the same request_id with a free key: %v", err)
	}
	// Held by a container bob cannot see: the same answer.
	hidden := apikKey()
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: hidden,
		Narrow: &kernelv1.Readers{Principals: []string{"user:ana"}}})
	apiError(t, "a key a hidden container holds", try("bob", &kernelv1.CreateItemRequest{Type: apikSpace, Key: hidden}),
		connect.CodeAlreadyExists, "KEY_TAKEN")
	// Another namespace has its own keys.
	if _, err := as("bea").CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/globex", RequestId: newID(), Type: "namespaces/globex/types/apikspace/versions/1", Key: key,
	})); err != nil {
		t.Errorf("the same key in globex: %v", err)
	}
}

// Every request field that names an Item takes a key, and every answer
// names Items by UUID: GetItem, UpdateItem (a patch and a move),
// TransitionItem, LinkItems and UnlinkItems (source and target),
// ListItems' parent, ListItemEvents' parent, SearchItems' filter.in, and
// an agent session's scopes.
func TestItemKeys_EveryItemFieldTakesAKey(t *testing.T) {
	apikTypes(t)
	ctx := testCtx(t)
	key := apikKey()
	space := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: key})
	epic := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikEpic, Container: keyName(key)}) // -1
	a := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key)})   // -2
	b := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key)})   // -3
	aKey, bKey, epicKey := keyName(key+"-2"), keyName(key+"-3"), keyName(key+"-1")
	ana := as("ana")

	up, err := ana.UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{
		Name: aKey, RequestId: newID(), Fields: fields(t, map[string]any{"f_title": "by key"}),
	}))
	if err != nil || up.Msg.Item.Name != a.Name || up.Msg.Item.Key != key+"-2" {
		t.Errorf("UpdateItem by key = %v, %v; want %s, key %s-2", up, err, a.Name, key)
	}
	moved, err := ana.UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{
		Name: aKey, RequestId: newID(), Move: &kernelv1.Move{Container: epicKey},
	}))
	if err != nil || moved.Msg.Item.Container != epic.Name || moved.Msg.Item.Key != key+"-2" {
		t.Errorf("a move into the epic by key = %v, %v; want in %s, still %s-2", moved, err, epic.Name, key)
	}
	tr, err := ana.TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{
		Name: bKey, RequestId: newID(), ToState: "done",
	}))
	if err != nil || tr.Msg.Item.Name != b.Name || tr.Msg.Item.Key != key+"-3" {
		t.Errorf("TransitionItem by key = %v, %v", tr, err)
	}
	ln, err := ana.LinkItems(ctx, connect.NewRequest(&kernelv1.LinkItemsRequest{
		Name: aKey, RequestId: newID(), LinkType: "relates", Target: bKey,
	}))
	if err != nil || ln.Msg.Item.Name != a.Name {
		t.Fatalf("LinkItems by keys = %v, %v", ln, err)
	}
	linked := false
	for _, l := range ln.Msg.Item.Links {
		if l.LinkType == "relates" && l.Item.GetName() == b.Name {
			linked = true
		}
	}
	if !linked {
		t.Errorf("the link's answer = %v; want relates to %s, by UUID", ln.Msg.Item.Links, b.Name)
	}
	if _, err := ana.UnlinkItems(ctx, connect.NewRequest(&kernelv1.UnlinkItemsRequest{
		Name: aKey, RequestId: newID(), LinkType: "relates", Target: bKey,
	})); err != nil {
		t.Errorf("UnlinkItems by keys: %v", err)
	}

	list, err := ana.ListItems(ctx, connect.NewRequest(&kernelv1.ListItemsRequest{Parent: keyName(key)}))
	if err != nil {
		t.Fatalf("ListItems under a key: %v", err)
	}
	keys := map[string]string{}
	for _, it := range list.Msg.Items {
		keys[it.Name] = it.Key
	}
	if keys[epic.Name] != key+"-1" || keys[b.Name] != key+"-3" || len(keys) != 2 {
		t.Errorf("ListItems under %s = %v; want the epic (-1) and b (-3), by UUID, with their keys", key, keys)
	}
	search, err := ana.SearchItems(ctx, connect.NewRequest(&kernelv1.SearchItemsRequest{
		Parent: "namespaces/acme", Filter: &kernelv1.ItemFilter{In: keyName(key), Types: []string{"namespaces/acme/types/apikstory"}},
	}))
	if err != nil {
		t.Fatalf("SearchItems in a key: %v", err)
	}
	if len(search.Msg.Items) != 2 {
		t.Errorf("SearchItems in %s: %d Items, want 2", key, len(search.Msg.Items))
	}
	for _, it := range search.Msg.Items {
		if !isUUIDName(it.Name) || !strings.HasPrefix(it.Key, key+"-") {
			t.Errorf("a search row: %s, key %q", it.Name, it.Key)
		}
	}
	events, err := ana.ListItemEvents(ctx, connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: aKey}))
	if err != nil || len(events.Msg.Events) < 3 {
		t.Errorf("ListItemEvents of a key = %v, %v; want its create, update and move", events, err)
	}

	// An agent session scoped by key.
	bot := asAgent("bot", startSession(t, "bot", "user:ana", []string{epicKey}, "read"))
	if got, err := bot.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: aKey})); err != nil || got.Msg.Item.Name != a.Name {
		t.Errorf("the bot, scoped to the epic by key, reads a: %v, %v", got, err)
	}
	_, err = bot.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: bKey}))
	notFound(t, "the bot reads b, outside its scope", err)
	_ = space
}

// A name takes a key in canonical upper case only: a malformed one is
// INVALID_ARGUMENT on the field, as a malformed UUID is; a well-formed key
// that names nothing, or another namespace's, is NOT_FOUND.
func TestItemKeys_CanonicalFormOnly(t *testing.T) {
	apikTypes(t)
	ctx := testCtx(t)
	key := apikKey()
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: key})
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key)})
	getAs := func(name string) error {
		_, err := as("ana").GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
		return err
	}
	for _, bad := range []string{"nope", strings.ToLower(key) + "-1", key + "-01", key + "-0", key + "-", "1" + key + "-1", key + "-1-1"} {
		invalid(t, "the name …/items/"+bad, getAs(keyName(bad)), "name")
	}
	invalid(t, "a lower-case key as a container", func() error {
		_, err := as("ana").CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
			Parent: "namespaces/acme", RequestId: newID(), Type: apikStory, Container: keyName(strings.ToLower(key)),
		}))
		return err
	}(), "container")
	notFound(t, "a key that names nothing", getAs(keyName(key+"-999")))
	notFound(t, "a container key that names nothing", getAs(keyName("NOPE"+key[1:])))
	notFound(t, "a key in another namespace's name", getAs("namespaces/globex/items/"+key+"-1"))
}

// A key the caller cannot see is NOT_FOUND, in the same bytes as one that
// names nothing: a narrowed Item, outside an agent session's scopes, a
// customer's, on reads and writes.
func TestItemKeys_AHiddenKeyIsNotFound(t *testing.T) {
	apikTypes(t)
	ctx := testCtx(t)
	key := apikKey()
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: key})
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key),
		Narrow: &kernelv1.Readers{Principals: []string{"user:ana"}}}) // -1, ana's only
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(key)}) // -2
	hidden, missing := keyName(key+"-1"), keyName(key+"-99")

	_, hiddenErr := as("bob").GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: hidden}))
	_, missingErr := as("bob").GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: missing}))
	notFound(t, "bob reads a narrowed Item by key", hiddenErr)
	notFound(t, "bob reads a key that names nothing", missingErr)
	if hiddenErr != nil && missingErr != nil && hiddenErr.Error() != missingErr.Error() {
		t.Errorf("hidden and missing differ: %q and %q", hiddenErr, missingErr)
	}
	_, err := as("bob").UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{
		Name: hidden, RequestId: newID(), Fields: fields(t, map[string]any{"f_title": "x"}),
	}))
	notFound(t, "bob updates a narrowed Item by key", err)
	_, err = as("bob").CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: apikStory, Container: hidden,
	}))
	notFound(t, "bob creates inside a narrowed Item by key", err)
	_, err = asCustomer("kim", "").GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: keyName(key + "-2")}))
	notFound(t, "a customer reads by key", err)
	_, err = asCustomer("kim", "").GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: keyName(key)}))
	notFound(t, "a customer reads a container by key", err)
	other := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikEpic})
	bot := asAgent("bot", startSession(t, "bot", "user:ana", []string{other.Name}, "read"))
	_, err = bot.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: keyName(key + "-2")}))
	notFound(t, "an agent reads by key outside its scopes", err)
}

// A move that would give Items new keys is FAILED_PRECONDITION /
// RENUMBER_LIMIT, with the limit and the count, until moves renumber.
func TestItemKeys_RenumberLimit(t *testing.T) {
	apikTypes(t)
	ctx := testCtx(t)
	pay, ops := apikKey(), apikKey()
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: pay})
	apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikSpace, Key: ops})
	story := apikCreate(t, "ana", &kernelv1.CreateItemRequest{Type: apikStory, Container: keyName(pay)})
	_, err := as("ana").UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{
		Name: story.Name, RequestId: newID(), Move: &kernelv1.Move{Container: keyName(ops)},
	}))
	ce := apiError(t, "a story from one keyed container to another", err, connect.CodeFailedPrecondition, "RENUMBER_LIMIT")
	if ce != nil {
		md := errorInfo(t, ce).GetMetadata()
		if md["limit"] != "0" || md["count"] != "1" {
			t.Errorf("RENUMBER_LIMIT metadata = %v, want limit 0, count 1", md)
		}
	}
	if got := get(t, "ana", story.Name); got.Container != story.Container || got.Key != pay+"-1" {
		t.Errorf("after the refusal: in %s, key %q; want unmoved, %s-1", got.Container, got.Key, pay)
	}
}
