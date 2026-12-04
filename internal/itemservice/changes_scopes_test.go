// Tests for a ListChanges cursor under an agent session's scopes (journal,
// Later: "A ListChanges cursor may still name an Item outside an agent
// session's scopes"). The window ListChanges reads took seeCondition only,
// and the session's scopes were checked after the limit, one Item at a
// time; so a page could fill with Items outside the session, and the cursor
// that continues the window (ai: the last Item, ax: its transaction) named
// one of them.
//
// The world: a user with two open containers, A and B, who reads both; one
// agent acting for them, with a session over the whole namespace and a
// session over A only. Every Item is the user's, so nothing here crosses
// users: what is at stake is the session's narrowing.
//
//  1. A narrow session's cursors name no Item outside its scopes, page
//     after page, and its changes are its scopes' Items, each once.
//  2. A narrow session's pages fill with Items inside its scopes: no empty
//     page while the window continues (the scopes are judged before the
//     limit).
//  3. A cursor started in the whole-namespace session and continued in the
//     narrow one: from then on, only in-scope Items, and no cursor naming
//     one outside.
//  4. The reverse, as designed: a narrow session's cursor continued in the
//     whole-namespace session does not give again the B changes the narrow
//     one passed over (they are behind the cursor); B changes after it are
//     given.
//  5. No regression: the user, and the whole-namespace session, are given
//     the changes in A and in B.
package itemservice_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// scopesWorld: the user, containers A and B, the agent's whole-namespace
// session (wide) and its session over A (narrow).
type scopesWorld struct {
	k      *itemservice.Service
	user   item.Principal
	a, b   uuid.UUID
	wide   item.Principal
	narrow item.Principal
}

func newScopesWorld(t *testing.T) scopesWorld {
	t.Helper()
	k := itemservice.New(pool)
	ns := newNamespace(t, k)
	user := in(person("user"), ns)
	w := scopesWorld{k: k, user: user}
	w.a = createOpenAs(t, k, user, "container A", nil, nil).ItemID
	w.b = createOpenAs(t, k, user, "container B", nil, nil).ItemID
	w.wide = withSession(t, k, item.Principal{Actor: "agent:" + uuid.NewString()[:8], OnBehalfOf: user.Actor, Namespace: ns})
	w.narrow = sessionOf(t, k, w.wide, []uuid.UUID{w.a}, allPowers...)
	return w
}

// ticket creates a ticket in the container, as the user.
func (w scopesWorld) ticket(t *testing.T, container uuid.UUID, title string) uuid.UUID {
	t.Helper()
	return createOpenAs(t, w.k, w.user, title, nil, &container).ItemID
}

// fromNow is p's cursor from now.
func (w scopesWorld) fromNow(t *testing.T, p item.Principal) string {
	t.Helper()
	res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p})
	if err != nil {
		t.Fatalf("ListChanges from now as %s: %v", p.AgentSession, err)
	}
	return res.Next
}

// drained is what paging a window to its end gave: the Items, in order,
// each page's count, the decoded cursors, and the last cursor.
type drained struct {
	ids     []uuid.UUID
	counts  []int
	cursors []string
	next    string
}

// drain pages p's changes from after, pageSize at a time, until a cursor
// no longer continues inside the window (it holds no "hi").
func (w scopesWorld) drain(t *testing.T, p item.Principal, after string, pageSize int) drained {
	t.Helper()
	var d drained
	for page := 0; ; page++ {
		if page > 100 {
			t.Fatalf("ListChanges does not end")
		}
		res, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: p, After: after, PageSize: pageSize})
		if err != nil {
			t.Fatalf("ListChanges, page %d: %v", page, err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(res.Next)
		if err != nil {
			t.Fatalf("page %d: the cursor is not base64: %v", page, err)
		}
		d.ids = append(d.ids, changedIDs(res)...)
		d.counts = append(d.counts, len(res.Changes))
		d.cursors = append(d.cursors, string(raw))
		d.next, after = res.Next, res.Next
		if !strings.Contains(string(raw), `"hi"`) {
			return d
		}
	}
}

// noCursorNames fails for every cursor that names one of the hidden Items.
func noCursorNames(t *testing.T, d drained, hidden []uuid.UUID) {
	t.Helper()
	for page, c := range d.cursors {
		for _, id := range hidden {
			if strings.Contains(c, id.String()) {
				t.Errorf("page %d: the narrow session's cursor %s names %s, outside its scopes", page, c, id)
			}
		}
	}
}

// eachOnce fails unless every wanted Item is in got exactly once and got
// holds nothing outside allowed.
func eachOnce(t *testing.T, got, want, allowed []uuid.UUID) {
	t.Helper()
	for _, id := range want {
		if n := countOf(got, id); n != 1 {
			t.Errorf("%s given %d times, want once", id, n)
		}
	}
	for _, id := range got {
		if !slices.Contains(allowed, id) {
			t.Errorf("%s given, want only %v", id, allowed)
		}
	}
}

func countOf(ids []uuid.UUID, id uuid.UUID) int {
	n := 0
	for _, x := range ids {
		if x == id {
			n++
		}
	}
	return n
}

// --- 1. A narrow session's cursors name nothing outside its scopes ---

func TestChangesScopes_ANarrowSessionsCursorNamesNoItemOutsideItsScopes(t *testing.T) {
	w := newScopesWorld(t)
	from := w.fromNow(t, w.narrow)
	var inA, inB []uuid.UUID
	for range 3 {
		inB = append(inB, w.ticket(t, w.b, "in B"))
		inA = append(inA, w.ticket(t, w.a, "in A"))
		inB = append(inB, w.ticket(t, w.b, "in B"))
	}

	d := w.drain(t, w.narrow, from, 1)
	noCursorNames(t, d, append([]uuid.UUID{w.b}, inB...))
	// A itself may come: it is inside the session (its scope is A).
	eachOnce(t, d.ids, inA, append([]uuid.UUID{w.a}, inA...))
}

// --- 2. A narrow session's pages fill with its own Items ---

func TestChangesScopes_ANarrowSessionsPagesFillWithItemsInsideItsScopes(t *testing.T) {
	w := newScopesWorld(t)
	from := w.fromNow(t, w.narrow)
	// Two B changes before each A change, so a window judged after the
	// limit begins with a page of B only.
	var inA []uuid.UUID
	for range 4 {
		w.ticket(t, w.b, "in B")
		w.ticket(t, w.b, "in B")
		inA = append(inA, w.ticket(t, w.a, "in A"))
	}

	const pageSize = 2
	d := w.drain(t, w.narrow, from, pageSize)
	for page, n := range d.counts[:len(d.counts)-1] {
		if n != pageSize {
			t.Errorf("page %d holds %d changes and the window continues; want a full page of %d (cursor %s)",
				page, n, pageSize, d.cursors[page])
		}
	}
	eachOnce(t, d.ids, inA, append([]uuid.UUID{w.a}, inA...))
}

// --- 3. A wide cursor continued in a narrow session ---

func TestChangesScopes_AWideCursorContinuedInANarrowSessionGivesOnlyItsScopes(t *testing.T) {
	w := newScopesWorld(t)
	from := w.fromNow(t, w.wide)
	var inA, inB []uuid.UUID
	for range 3 {
		inB = append(inB, w.ticket(t, w.b, "in B"))
		inA = append(inA, w.ticket(t, w.a, "in A"))
	}

	d := w.drain(t, w.narrow, from, 1)
	noCursorNames(t, d, append([]uuid.UUID{w.b}, inB...))
	eachOnce(t, d.ids, inA, append([]uuid.UUID{w.a}, inA...))
}

// --- 4. A narrow cursor continued in the wide session, as designed ---

func TestChangesScopes_ANarrowCursorContinuedInTheWideSessionDoesNotGiveTheSkippedChangesAgain(t *testing.T) {
	w := newScopesWorld(t)
	from := w.fromNow(t, w.narrow)
	skipped := w.ticket(t, w.b, "in B, passed over by the narrow session")
	seen := w.ticket(t, w.a, "in A")
	narrow := w.drain(t, w.narrow, from, 1)
	if !slices.Contains(narrow.ids, seen) {
		t.Fatalf("the narrow session's changes = %v, want %s among them", narrow.ids, seen)
	}

	later := w.ticket(t, w.b, "in B, after the cursor")
	wide := w.drain(t, w.wide, narrow.next, 1)
	if slices.Contains(wide.ids, skipped) {
		t.Errorf("%s given again to the wide session: it is behind the cursor", skipped)
	}
	if slices.Contains(wide.ids, seen) {
		t.Errorf("%s given again to the wide session: it is behind the cursor", seen)
	}
	if !slices.Contains(wide.ids, later) {
		t.Errorf("the wide session's changes = %v, want %s, changed after the cursor", wide.ids, later)
	}
}

// --- 5. The user and the whole-namespace session see A and B ---

func TestChangesScopes_TheUserAndAWholeNamespaceSessionAreGivenBothContainers(t *testing.T) {
	w := newScopesWorld(t)
	for _, p := range []item.Principal{w.user, w.wide} {
		t.Run(p.Actor, func(t *testing.T) {
			from := w.fromNow(t, p)
			var made []uuid.UUID
			for range 2 {
				made = append(made, w.ticket(t, w.b, "in B"), w.ticket(t, w.a, "in A"))
			}
			d := w.drain(t, p, from, 1)
			eachOnce(t, d.ids, made, append([]uuid.UUID{w.a, w.b}, made...))
		})
	}
}
