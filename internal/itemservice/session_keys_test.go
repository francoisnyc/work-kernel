// Tests for leaving the agent session out of idempotency keys and read
// cursors (journal, Later; docs/design.md, "Write path"). Negative tests
// first:
//
//  1. A replay from a new session whose scopes leave out the stored Item is
//     ErrNotFound, as a fresh write there would be.
//  2. A replay of a mirror key from an agent-token session is ErrForbidden;
//     a create key replayed by an exchanged session is ErrForbidden.
//  3. A replay from a read-only new session is ErrForbidden.
//  4. The same key from the same agent acting for another user, or from
//     another agent, is a new write.
//  5. A cursor or page token sent by another agent, or by the same agent
//     acting for another user, is ErrInvalid.
//  6. The same key and request from a new session with the same reach is
//     the stored result, with no second event.
//  7. The same key with another request from a new session is
//     ErrIdempotencyKeyReuse.
//  8. A ListChanges cursor, and Search, List and ListEvents page tokens,
//     continue under a new session: nothing missed, nothing repeated.
//  9. The request hash leaves the agent session out.
//  10. A stored hash or cursor made before the change (with the session in
//     it) still matches from that same session, and only from it.
//
// (11, through the API, is pkg/askperson's session_test.go.)
package itemservice_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// sessionOf starts another session for the same agent acting for the same
// user (a restarted worker), over scopes with powers; the grant is the
// whole namespace and every power.
func sessionOf(t *testing.T, k *itemservice.Service, agent item.Principal, scopes []uuid.UUID, powers ...string) item.Principal {
	t.Helper()
	p := item.Principal{Actor: agent.Actor, OnBehalfOf: agent.OnBehalfOf, Namespace: agent.Namespace}
	req := wholeNamespace(p)
	req.Scopes, req.Powers = scopes, powers
	id, err := k.StartAgentSession(testCtx(t), req)
	if err != nil {
		t.Fatalf("another session for %s acting for %s: %v", agent.Actor, agent.OnBehalfOf, err)
	}
	p.AgentSession = id
	if p.AgentSession == agent.AgentSession {
		t.Fatalf("test bug: the new session has the old one's ID")
	}
	return p
}

// keysWorld: a user in a namespace of their own, their agent in a session
// over the whole namespace with every power, and an open container.
type keysWorld struct {
	k         *itemservice.Service
	ns        string
	user      item.Principal
	agent     item.Principal
	container uuid.UUID
}

func newKeysWorld(t *testing.T) keysWorld {
	t.Helper()
	k := itemservice.New(pool)
	ns := newNamespace(t, k)
	user := in(person("user"), ns)
	agent := withSession(t, k, item.Principal{Actor: "agent:" + uuid.NewString()[:8], OnBehalfOf: user.Actor, Namespace: ns})
	w := keysWorld{k: k, ns: ns, user: user, agent: agent}
	w.container = createOpenAs(t, k, user, "the container", nil, nil).ItemID
	return w
}

func (w keysWorld) createReq(p item.Principal, key, title string, container *uuid.UUID) itemservice.CreateRequest {
	return itemservice.CreateRequest{IdempotencyKey: key, Principal: p, TypeID: "agent_ticket", TypeVersion: 1,
		Fields: map[string]any{"f_title": title}, ContainerID: container}
}

func (w keysWorld) create(t *testing.T, r itemservice.CreateRequest) itemservice.WriteResult {
	t.Helper()
	res, err := w.k.Create(testCtx(t), r)
	if err != nil {
		t.Fatalf("Create as %s (session %s): %v", r.Principal.Actor, r.Principal.AgentSession, err)
	}
	return res
}

// --- 1. A replay outside the new session's scopes ---

func TestSessionKeys_AReplayOutsideTheNewSessionsScopes_IsNotFound(t *testing.T) {
	w := newKeysWorld(t)
	// The first session made an Item at the top level, then updated it.
	made := w.createReq(w.agent, newKey(), "top level", nil)
	res := w.create(t, made)
	upd := itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.agent, ItemID: res.ItemID,
		Fields: map[string]any{"f_title": "renamed"}}
	if _, err := w.k.Update(testCtx(t), upd); err != nil {
		t.Fatalf("Update: %v", err)
	}

	// A new session of the same agent, for the same user, sees only the
	// container: the Item does not exist for it.
	narrow := sessionOf(t, w.k, w.agent, []uuid.UUID{w.container}, allPowers...)
	made.Principal, upd.Principal = narrow, narrow
	if _, err := w.k.Create(testCtx(t), made); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("Create replayed outside the session's scopes: err = %v, want ErrNotFound", err)
	}
	if _, err := w.k.Update(testCtx(t), upd); !errors.Is(err, itemservice.ErrNotFound) {
		t.Errorf("Update replayed outside the session's scopes: err = %v, want ErrNotFound", err)
	}
	if n := eventCount(t, res.ItemID); n != 2 {
		t.Errorf("events = %d, want 2: a refused replay writes nothing", n)
	}
}

// --- 2. A session of the other kind ---

func TestSessionKeys_AMirrorKeyReplayedByAnAgentTokenSession_IsForbidden(t *testing.T) {
	w := newMirrorWorld(t)
	r := w.req(w.forSam, extID(), 1, "received", orderRecord("A-1", 2, ""))
	w.mirror(t, r)

	r.Principal = agentTokenSession(t, w.k, assistant, w.sam)
	if _, err := w.k.Mirror(testCtx(t), r); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the mirror's key replayed from the agent's own token: err = %v, want ErrForbidden, as a fresh mirror would be", err)
	}
}

func TestSessionKeys_ACreateKeyReplayedByAnExchangedSession_IsForbidden(t *testing.T) {
	w := newMirrorWorld(t)
	own := agentTokenSession(t, w.k, assistant, w.sam)
	r := itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: own, TypeID: "mcase", TypeVersion: 1}
	if _, err := w.k.Create(testCtx(t), r); err != nil {
		t.Fatalf("Create from the agent's own token: %v", err)
	}

	r.Principal = w.forSam
	if _, err := w.k.Create(testCtx(t), r); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("the create's key replayed from an exchanged session: err = %v, want ErrForbidden, as a fresh create would be", err)
	}
}

// --- 3. A read-only session ---

func TestSessionKeys_AReplayFromAReadOnlySession_IsForbidden(t *testing.T) {
	w := newKeysWorld(t)
	made := w.createReq(w.agent, newKey(), "made", &w.container)
	res := w.create(t, made)

	readOnly := sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, item.PowerRead)
	made.Principal = readOnly
	if _, err := w.k.Create(testCtx(t), made); !errors.Is(err, itemservice.ErrForbidden) {
		t.Errorf("Create replayed from a read-only session: err = %v, want ErrForbidden", err)
	}
	if n := eventCount(t, res.ItemID); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
}

// --- 4. Another user, another agent ---

func TestSessionKeys_TheSameKeyForAnotherUserOrFromAnotherAgent_IsANewWrite(t *testing.T) {
	w := newKeysWorld(t)
	key := newKey()
	first := w.create(t, w.createReq(w.agent, key, "for the user", nil))

	other := in(person("other"), w.ns)
	forOther := withSession(t, w.k, item.Principal{Actor: w.agent.Actor, OnBehalfOf: other.Actor, Namespace: w.ns})
	second := w.create(t, w.createReq(forOther, key, "for the user", nil))
	if second.ItemID == first.ItemID {
		t.Errorf("the same agent acting for another user got the first user's Item %s", first.ItemID)
	}

	anotherAgent := withSession(t, w.k, item.Principal{Actor: "agent:" + uuid.NewString()[:8], OnBehalfOf: w.user.Actor, Namespace: w.ns})
	third := w.create(t, w.createReq(anotherAgent, key, "for the user", nil))
	if third.ItemID == first.ItemID || third.ItemID == second.ItemID {
		t.Errorf("another agent got an Item another principal made (%s)", third.ItemID)
	}
}

// --- 5. Cursors and tokens stay the caller's ---

func TestSessionKeys_ACursorOrTokenFromAnotherAgentOrUser_IsInvalid(t *testing.T) {
	w := newKeysWorld(t)
	other := in(person("other"), w.ns)
	forOther := withSession(t, w.k, item.Principal{Actor: w.agent.Actor, OnBehalfOf: other.Actor, Namespace: w.ns})
	anotherAgent := withSession(t, w.k, item.Principal{Actor: "agent:" + uuid.NewString()[:8], OnBehalfOf: w.user.Actor, Namespace: w.ns})
	for i := 0; i < 3; i++ {
		createOpenAs(t, w.k, w.user, "child", nil, &w.container)
	}

	cur, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.agent})
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	page, err := w.k.List(testCtx(t), itemservice.ListRequest{Principal: w.agent, ContainerID: &w.container, Limit: 2})
	if err != nil || page.NextPageToken == "" {
		t.Fatalf("List: %+v, %v; want a next page", page, err)
	}
	for _, c := range []struct {
		name string
		p    item.Principal
	}{{"the same agent acting for another user", forOther}, {"another agent for the same user", anotherAgent}} {
		_, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: c.p, After: cur.Next})
		if !errors.Is(err, itemservice.ErrInvalid) {
			t.Errorf("%s continues the cursor: err = %v, want ErrInvalid", c.name, err)
		}
		_, err = w.k.List(testCtx(t), itemservice.ListRequest{Principal: c.p, ContainerID: &w.container, Limit: 2, PageToken: page.NextPageToken})
		assertInvalidAt(t, c.name+" continues the page token", err, "page_token")
	}
}

// --- 6. A new session with the same reach replays ---

func TestSessionKeys_AReplayFromANewSessionWithTheSameReach_IsTheStoredResult(t *testing.T) {
	w := newKeysWorld(t)
	made := w.createReq(w.agent, newKey(), "made", &w.container)
	res := w.create(t, made)
	upd := itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.agent, ItemID: res.ItemID,
		Fields: map[string]any{"f_title": "renamed"}}
	updRes, err := w.k.Update(testCtx(t), upd)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	tr := itemservice.TransitionRequest{IdempotencyKey: newKey(), Principal: w.agent, ItemID: res.ItemID, ToState: "canceled"}
	trRes, err := w.k.Transition(testCtx(t), tr)
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}

	// The worker restarts and starts a new session: the same agent, the
	// same user, the same scopes and powers.
	again := sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)
	made.Principal, upd.Principal, tr.Principal = again, again, again
	if got, err := w.k.Create(testCtx(t), made); err != nil || got != res {
		t.Errorf("Create replayed from a new session = %+v, %v; want the stored %+v", got, err, res)
	}
	if got, err := w.k.Update(testCtx(t), upd); err != nil || got != updRes {
		t.Errorf("Update replayed from a new session = %+v, %v; want the stored %+v", got, err, updRes)
	}
	if got, err := w.k.Transition(testCtx(t), tr); err != nil || got.ItemID != trRes.ItemID ||
		got.CommitSeq != trRes.CommitSeq || got.ItemSeq != trRes.ItemSeq {
		t.Errorf("Transition replayed from a new session = %+v, %v; want the stored %+v", got, err, trRes)
	}
	if n := eventCount(t, res.ItemID); n != 3 {
		t.Errorf("events = %d, want 3: a replay writes nothing", n)
	}
}

// A mirror's follower restarts with a new exchanged session.
func TestSessionKeys_AMirrorReplayedFromANewExchangedSession_IsTheStoredResult(t *testing.T) {
	w := newMirrorWorld(t)
	r := w.req(w.forSam, extID(), 1, "received", orderRecord("A-1", 2, ""))
	res := w.mirror(t, r)

	r.Principal, _ = exchange(t, w.k, assistant, w.sam)
	if got, err := w.k.Mirror(testCtx(t), r); err != nil || got != res {
		t.Errorf("Mirror replayed from a new exchanged session = %+v, %v; want the stored %+v", got, err, res)
	}
	if n := eventCount(t, res.ItemID); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
}

// --- 7. Another request is still a reuse ---

func TestSessionKeys_TheSameKeyWithAnotherRequestFromANewSession_IsAReuse(t *testing.T) {
	w := newKeysWorld(t)
	made := w.createReq(w.agent, newKey(), "made", &w.container)
	w.create(t, made)

	other := made
	other.Principal = sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)
	other.Fields = map[string]any{"f_title": "something else"}
	if _, err := w.k.Create(testCtx(t), other); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("same key, another request, new session: err = %v, want ErrIdempotencyKeyReuse", err)
	}
}

// --- 8. Cursors and page tokens continue under a new session ---

func TestSessionKeys_AChangesCursorContinuesUnderANewSession(t *testing.T) {
	w := newKeysWorld(t)
	first, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.agent})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	changed := createOpenAs(t, w.k, w.user, "changed", nil, &w.container).ItemID

	again := sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)
	second, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: again, After: first.Next})
	if err != nil {
		t.Fatalf("the cursor continued under a new session: %v", err)
	}
	if got := changedIDs(second); !slices.Contains(got, changed) {
		t.Errorf("changes = %v, want %s among them", got, changed)
	}
	third, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: again, After: second.Next})
	if err != nil {
		t.Fatalf("the next cursor: %v", err)
	}
	if slices.Contains(changedIDs(third), changed) {
		t.Errorf("%s given again after the cursor moved past it", changed)
	}
}

func TestSessionKeys_PageTokensContinueUnderANewSession(t *testing.T) {
	w := newKeysWorld(t)
	words := word()
	var made []uuid.UUID
	for i := 0; i < 3; i++ {
		made = append(made, createOpenAs(t, w.k, w.user, words, nil, &w.container).ItemID)
	}
	item0 := made[0]
	for _, title := range []string{"a", "b", "c"} {
		if _, err := w.k.Update(testCtx(t), itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: w.user,
			ItemID: item0, Fields: map[string]any{"f_title": words + " " + title}}); err != nil {
			t.Fatalf("Update: %v", err)
		}
	}
	again := sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)

	// Search
	s1, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: w.agent, Query: words, Limit: 2})
	if err != nil || s1.NextPageToken == "" {
		t.Fatalf("Search page 1: %+v, %v; want a next page", s1, err)
	}
	s2, err := w.k.Search(testCtx(t), itemservice.SearchRequest{Principal: again, Query: words, Limit: 2, PageToken: s1.NextPageToken})
	if err != nil {
		t.Errorf("Search page 2 under a new session: %v", err)
	} else if got := append(itemIDs(s1.Items), itemIDs(s2.Items)...); !sameIDs(got, made) {
		t.Errorf("Search pages = %v, want each of %v once", got, made)
	}

	// List
	l1, err := w.k.List(testCtx(t), itemservice.ListRequest{Principal: w.agent, ContainerID: &w.container, Limit: 2})
	if err != nil || l1.NextPageToken == "" {
		t.Fatalf("List page 1: %+v, %v; want a next page", l1, err)
	}
	l2, err := w.k.List(testCtx(t), itemservice.ListRequest{Principal: again, ContainerID: &w.container, Limit: 2, PageToken: l1.NextPageToken})
	if err != nil {
		t.Errorf("List page 2 under a new session: %v", err)
	} else if got := append(itemIDs(l1.Items), itemIDs(l2.Items)...); !sameIDs(got, made) {
		t.Errorf("List pages = %v, want each of %v once", got, made)
	}

	// ListEvents: the create and three updates.
	e1, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: w.agent, ItemID: item0, Limit: 2})
	if err != nil || e1.NextPageToken == "" {
		t.Fatalf("ListEvents page 1: %+v, %v; want a next page", e1, err)
	}
	e2, err := w.k.ListEvents(testCtx(t), itemservice.ListEventsRequest{Principal: again, ItemID: item0, Limit: 2, PageToken: e1.NextPageToken})
	if err != nil {
		t.Errorf("ListEvents page 2 under a new session: %v", err)
	} else if n := len(e1.Events) + len(e2.Events); n != 4 {
		t.Errorf("events across the pages = %d, want 4", n)
	}
}

func itemIDs(items []item.Item) []uuid.UUID {
	ids := make([]uuid.UUID, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

// --- 9. The hash leaves the session out ---

func TestSessionKeys_TheRequestHashLeavesTheSessionOut(t *testing.T) {
	p := item.Principal{Actor: "agent:bot", OnBehalfOf: "user:ana", Namespace: "acme"}
	req := func(session string) itemservice.CreateRequest {
		q := p
		q.AgentSession = session
		return itemservice.CreateRequest{IdempotencyKey: "k", Principal: q, TypeID: "agent_ticket", TypeVersion: 1,
			Fields: map[string]any{"f_title": "x"}}
	}
	none, err := itemservice.RequestHash("create", req(""))
	if err != nil {
		t.Fatalf("RequestHash: %v", err)
	}
	for _, s := range []string{"session-1", "session-2"} {
		if got, err := itemservice.RequestHash("create", req(s)); err != nil || got != none {
			t.Errorf("hash with session %s = %s, %v; want the hash without a session, %s", s, got, err, none)
		}
	}
}

// --- 10. Rows and cursors from before the change ---

// legacyHash is the request hash as it was before the change: the request
// with the principal's session in it.
func legacyHash(t *testing.T, op string, req any) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Op      string `json:"op"`
		Request any    `json:"request"`
	}{op, req})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSessionKeys_ALegacyRowReplaysFromItsOwnSessionOnly(t *testing.T) {
	w := newKeysWorld(t)
	made := w.createReq(w.agent, newKey(), "made", &w.container)
	res := w.create(t, made)
	// The row as a write before the change stored it.
	tag, err := pool.Exec(testCtx(t),
		`update idempotency set request_hash = $1 where namespace_id = $2 and actor = $3 and effective_user = $4 and key = $5`,
		legacyHash(t, "create", made), w.ns, w.agent.Actor, w.user.Actor, made.IdempotencyKey)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("make the row a legacy one: %v (%d rows)", err, tag.RowsAffected())
	}

	if got, err := w.k.Create(testCtx(t), made); err != nil || got != res {
		t.Errorf("a legacy row replayed from its own session = %+v, %v; want the stored %+v", got, err, res)
	}
	other := made
	other.Principal = sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)
	if _, err := w.k.Create(testCtx(t), other); !errors.Is(err, itemservice.ErrIdempotencyKeyReuse) {
		t.Errorf("a legacy row replayed from another session: err = %v, want ErrIdempotencyKeyReuse (it names the old session)", err)
	}
}

// legacyChangesKey is a ListChanges cursor's key as it was before the
// change: the caller's session in it (reads.go, requestKey).
func legacyChangesKey(p item.Principal) string {
	b, _ := json.Marshal(struct {
		Read      string
		Actor     string
		OnBehalf  string
		Session   string
		Namespace string
		Params    any
	}{"changes", p.Actor, p.OnBehalfOf, p.AgentSession, p.Namespace, nil})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func TestSessionKeys_ALegacyCursorContinuesFromItsOwnSessionOnly(t *testing.T) {
	w := newKeysWorld(t)
	now, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.agent})
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	// Rewrite the cursor as one made before the change.
	b, err := base64.RawURLEncoding.DecodeString(now.Next)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	var tok map[string]any
	if err := json.Unmarshal(b, &tok); err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	tok["k"] = legacyChangesKey(w.agent)
	b, _ = json.Marshal(tok)
	legacy := base64.RawURLEncoding.EncodeToString(b)

	changed := createOpenAs(t, w.k, w.user, "changed", nil, &w.container).ItemID
	got, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: w.agent, After: legacy})
	if err != nil {
		t.Fatalf("a legacy cursor from its own session: %v", err)
	}
	if !slices.Contains(changedIDs(got), changed) {
		t.Errorf("changes = %v, want %s among them", changedIDs(got), changed)
	}
	other := sessionOf(t, w.k, w.agent, []uuid.UUID{uuid.Nil}, allPowers...)
	if _, err := w.k.ListChanges(testCtx(t), itemservice.ListChangesRequest{Principal: other, After: legacy}); !errors.Is(err, itemservice.ErrInvalid) {
		t.Errorf("a legacy cursor from another session: err = %v, want ErrInvalid (it names the old session)", err)
	}
}
