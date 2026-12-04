// Tests for the agent write rule and a Type's readers (the owner's answers
// at Phase A, 2026-12-04, as the coordinator relayed them). Until now the
// rule knew scopes only: an agent that read a private ask (a Type version
// with readers) in an open Space recorded nothing, and could write the
// answer into any open Item with no approval asked.
//
// The rule now:
//
//   - Every Item an agent reads whose Type version declares readers is
//     recorded for its session (agent_session_private_reads), on every
//     read path, next to the narrowing scopes.
//   - A write with content that lands at any other Item needs approval
//     (ErrNeedsApproval, naming the Item the write lands at, as before).
//     A write to the private Item itself, and a plain transition, stay
//     free. A link is judged at both ends.
//   - A readers-widening policy change counts private reads as reads.
//   - Approval is ApproveWiden of the target, as before: no new kind.
//   - People record nothing; an agent that read no private Item writes as
//     before.
//
// The world is private_ask_test.go's: triage-bot asks for ana (its own
// token), lea and sam are asked. The tests use @4, which this package
// registers (registering @5 would close @4 for the other tests sharing
// the database); its readers are @5's.
package itemservice_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

// prNeedsApproval checks err is ErrNeedsApproval naming the Item at (nil:
// the top level) with the audience open (namespace) or restricted.
func prNeedsApproval(t *testing.T, what string, err error, at *uuid.UUID, open bool) {
	t.Helper()
	var na *itemservice.NeedsApprovalError
	if !errors.As(err, &na) {
		t.Errorf("%s: err %v, want ErrNeedsApproval", what, err)
		return
	}
	switch {
	case at == nil && na.ScopeItem != nil:
		t.Errorf("%s: names Item %s, want the top level", what, *na.ScopeItem)
	case at != nil && (na.ScopeItem == nil || *na.ScopeItem != *at):
		t.Errorf("%s: names Item %v, want %s", what, na.ScopeItem, *at)
	}
	if na.Open != open {
		t.Errorf("%s: audience open = %v, want %v", what, na.Open, open)
	}
}

// prAnswered has bot ask lea a question@4 at the top level (an open
// scope), with word in its context, and lea answer it. Nothing is read.
func prAnswered(t *testing.T, w paWorld, bot item.Principal, word string) uuid.UUID {
	t.Helper()
	f := paQuestion(w.lea.Actor)
	f["f_context"] = "The fix is small: " + word
	q := w.mustCreate(t, bot, "question", 4, f)
	if err := w.move(t, w.lea, q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("lea answers: %v", err)
	}
	return q
}

// prNote has p create a plain note at the top level (an open scope).
func prNote(w paWorld, t *testing.T, p item.Principal) error {
	t.Helper()
	_, err := w.create(t, p, "panote", 1, map[string]any{"f_title": "ana said yes"}, nil)
	return err
}

// --- 1. Every read path records the private Item ---

// Each path that hands an agent a private ask's content records it: after
// the read, a note in an open scope needs approval; before it, it did not.
// Count records as it records a scope: it is a read of the Item, as for
// the scope rule.
func TestAgentPrivateReads_EachReadPathRecords(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	paths := map[string]func(bot item.Principal, q uuid.UUID, word string, from string) (bool, error){
		"Get": func(bot item.Principal, q uuid.UUID, _, _ string) (bool, error) {
			it, err := w.k.Get(ctx, bot, q)
			return it.Fields["f_answer"] == "yes", err
		},
		"ListEvents": func(bot item.Principal, q uuid.UUID, _, _ string) (bool, error) {
			res, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: bot, ItemID: q})
			return len(res.Events) == 2, err
		},
		"List": func(bot item.Principal, q uuid.UUID, _, _ string) (bool, error) {
			res, err := w.k.List(ctx, itemservice.ListRequest{Principal: bot})
			for _, it := range res.Items {
				if it.ID == q {
					return true, err
				}
			}
			return false, err
		},
		"Search": func(bot item.Principal, q uuid.UUID, word, _ string) (bool, error) {
			res, err := w.k.Search(ctx, itemservice.SearchRequest{Principal: bot, Query: word})
			return len(res.Items) == 1 && res.Items[0].ID == q, err
		},
		"Count": func(bot item.Principal, _ uuid.UUID, word, _ string) (bool, error) {
			res, err := w.k.Count(ctx, itemservice.CountRequest{Principal: bot, Query: word})
			return res.Count == 1, err
		},
		"ListChanges": func(bot item.Principal, q uuid.UUID, _, from string) (bool, error) {
			res, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: bot, After: from, Mine: true})
			for _, c := range res.Changes {
				if c.Item.ID == q {
					return true, err
				}
			}
			return false, err
		},
	}
	for name, read := range paths {
		t.Run(name, func(t *testing.T) {
			bot := agentTokenSession(t, w.k, askBot, w.ana)
			from, err := w.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: bot})
			if err != nil {
				t.Fatalf("ListChanges from now: %v", err)
			}
			word := word()
			q := prAnswered(t, w, bot, word)
			if err := prNote(w, t, bot); err != nil {
				t.Fatalf("a note before any read: %v", err)
			}
			ok, err := read(bot, q, word, from.Next)
			if err != nil || !ok {
				t.Fatalf("the bot reads the answered question by %s: found %v, err %v", name, ok, err)
			}
			prNeedsApproval(t, "a note after reading the answer by "+name, prNote(w, t, bot), nil, true)
		})
	}
}

// The read is recorded per session and per Item: one row, whatever path or
// how often. A person's read records nothing.
func TestAgentPrivateReads_RecordsTheItemForTheSessionOnly(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := prAnswered(t, w, bot, word())
	for _, p := range []item.Principal{w.ana, w.lea} {
		if _, err := w.k.Get(ctx, p, q); err != nil {
			t.Fatalf("%s reads the question: %v", p.Actor, err)
		}
	}
	if n := count(t, `select count(*) from agent_session_private_reads where item_id = $1`, q); n != 0 {
		t.Errorf("rows after people read it = %d, want 0", n)
	}
	for range 2 {
		if _, err := w.k.Get(ctx, bot, q); err != nil {
			t.Fatalf("the bot reads the question: %v", err)
		}
	}
	if _, err := w.k.ListEvents(ctx, itemservice.ListEventsRequest{Principal: bot, ItemID: q}); err != nil {
		t.Fatalf("the bot reads its history: %v", err)
	}
	if n := count(t, `select count(*) from agent_session_private_reads where session = $1 and item_id = $2`,
		bot.AgentSession, q); n != 1 {
		t.Errorf("rows for the bot's session = %d, want 1", n)
	}
	// Another session of the same bot, for the same user, read nothing.
	again := agentTokenSession(t, w.k, askBot, w.ana)
	if err := prNote(w, t, again); err != nil {
		t.Errorf("a note from a fresh session: %v", err)
	}
	// People write anywhere, as before.
	if err := prNote(w, t, w.ana); err != nil {
		t.Errorf("ana writes a note after reading the answer: %v", err)
	}
}

// --- 2. The leak, in an open Space and in a narrowed one ---

// The bot reads ana's private answer, then writes into an open note: that
// needs approval, naming the note, with the namespace as its audience.
// ana approves the note (as she would any Item), and the retry is written.
// An approval by someone else does not count.
func TestAgentPrivateReads_AnOpenItemNeedsApprovalThenIsApproved(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := prAnswered(t, w, bot, word())
	open := w.note(t, w.ana, "release notes")
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	write := func() error { return w.update(t, bot, open, map[string]any{"f_title": "lea said yes"}) }
	prNeedsApproval(t, "the bot writes the answer into an open note", write(), &open, true)

	a, err := w.k.ApprovalAudience(ctx, itemservice.ApproveWidenRequest{Principal: w.ana,
		Session: bot.AgentSession, ScopeItem: &open})
	if err != nil || !a.Open {
		t.Errorf("ApprovalAudience of the note: %+v, err %v; want the namespace", a, err)
	}
	if err := w.k.ApproveWiden(ctx, itemservice.ApproveWidenRequest{IdempotencyKey: newKey(), Principal: w.lea,
		Session: bot.AgentSession, ScopeItem: &open, ExpectedAudience: &itemservice.Audience{Open: true}}); err != nil {
		t.Fatalf("lea approves (recorded, never counts): %v", err)
	}
	prNeedsApproval(t, "after lea's approval", write(), &open, true)
	if err := w.k.ApproveWiden(ctx, itemservice.ApproveWidenRequest{IdempotencyKey: newKey(), Principal: w.ana,
		Session: bot.AgentSession, ScopeItem: &open, ExpectedAudience: &itemservice.Audience{Open: true}}); err != nil {
		t.Fatalf("ana approves the note: %v", err)
	}
	if err := write(); err != nil {
		t.Errorf("the write after ana's approval: %v", err)
	}
}

// In a narrowed Space S (ana, lea, sam, and the bot), the bot asks lea inside S and
// reads her answer. S is recorded, so today a write anywhere in S passes,
// and sam, who reads S but not the question, reads the answer. Now it
// needs approval, naming S, with S's readers as the audience; ana approves
// S as restricted, and the retry is written.
func TestAgentPrivateReads_ANarrowedSpaceNeedsApprovalToo(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	space, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.ana,
		TypeID: "panote", TypeVersion: 1, Fields: map[string]any{"f_title": "hotfix room"},
		Narrow: &itemservice.Narrow{Readers: append(readers(w.ana, w.lea, w.sam), askBot)}})
	if err != nil {
		t.Fatalf("ana creates the narrowed Space: %v", err)
	}
	s := space.ItemID
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	asked, err := w.create(t, bot, "question", 4, paQuestion(w.lea.Actor), &s)
	if err != nil {
		t.Fatalf("the bot asks lea inside the Space: %v", err)
	}
	if err := w.move(t, w.lea, asked.ItemID, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("lea answers: %v", err)
	}
	if _, err := w.k.Get(ctx, w.sam, asked.ItemID); !errors.Is(err, itemservice.ErrNotFound) {
		t.Fatalf("sam reads the question: err %v, want ErrNotFound", err)
	}
	if _, err := w.k.Get(ctx, bot, asked.ItemID); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	write := func() error {
		_, err := w.create(t, bot, "panote", 1, map[string]any{"f_title": "lea said yes"}, &s)
		return err
	}
	prNeedsApproval(t, "the bot writes the answer into a note in the Space", write(), &s, false)
	if err := w.k.ApproveWiden(ctx, itemservice.ApproveWidenRequest{IdempotencyKey: newKey(), Principal: w.ana,
		Session: bot.AgentSession, ScopeItem: &s, ExpectedAudience: &itemservice.Audience{Open: false}}); err != nil {
		t.Fatalf("ana approves the Space: %v", err)
	}
	if err := write(); err != nil {
		t.Errorf("the write after ana's approval: %v", err)
	}
}

// --- 3. What stays free, and what does not ---

// A write to the private Item itself lands where only its readers read it:
// free. A write into another private ask is not: the bot read what ana
// wrote in her question to lea and would hand it to sam.
func TestAgentPrivateReads_TheItemItselfIsFreeAnotherAskIsNot(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	toLea := w.mustCreate(t, bot, "question", 4, paQuestion(w.lea.Actor))
	toSam := w.mustCreate(t, bot, "question", 4, paQuestion(w.sam.Actor))
	if err := w.update(t, w.ana, toLea, map[string]any{"f_context": "Between us: the fix is two lines."}); err != nil {
		t.Fatalf("ana adds to the question to lea: %v", err)
	}
	if _, err := w.k.Get(ctx, bot, toLea); err != nil {
		t.Fatalf("the bot reads its question to lea: %v", err)
	}
	if err := w.update(t, bot, toLea, map[string]any{"f_context": "More: the fix is two lines."}); err != nil {
		t.Errorf("the bot edits the question it read: %v", err)
	}
	prNeedsApproval(t, "the bot edits its question to sam",
		w.update(t, bot, toSam, map[string]any{"f_context": "lea's question says the fix is two lines."}), &toSam, true)
}

// A plain transition puts no content anywhere: the bot withdraws another
// question after reading an answer, with no approval.
func TestAgentPrivateReads_APlainTransitionStaysFree(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := prAnswered(t, w, bot, word())
	other := w.mustCreate(t, bot, "question", 4, paQuestion(w.sam.Actor))
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	if err := w.move(t, bot, other, "withdrawn", nil); err != nil {
		t.Errorf("the bot withdraws its question to sam: %v", err)
	}
}

// A follow-up ask is a create in an open scope: it could carry lea's answer
// to sam, so it needs approval (the owner's Q5; judging a create of a
// private Type by its own readers is Later).
func TestAgentPrivateReads_AFollowUpAskNeedsApproval(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := prAnswered(t, w, bot, word())
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	f := paQuestion(w.sam.Actor)
	f["f_context"] = "lea said yes."
	_, err := w.create(t, bot, "question", 4, f, nil)
	prNeedsApproval(t, "the bot asks sam a follow-up", err, nil, true)
}

// A link is judged at both ends: the private ask itself is free, the open
// note it would link from needs approval.
func TestAgentPrivateReads_ALinkIsJudgedAtBothEnds(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := prAnswered(t, w, bot, word())
	open := w.note(t, w.ana, "release notes")
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	_, err := w.k.Link(ctx, itemservice.LinkRequest{IdempotencyKey: newKey(), Principal: bot,
		SourceID: open, LinkType: "watches", TargetID: q})
	prNeedsApproval(t, "the bot links the open note to the question", err, &open, true)
}

// A policy change that widens readers needs approval once the session read
// anything: a private read counts. The narrowed note was never read by the
// bot, and the question sits in an open scope, so today nothing is on
// record and the widening passes.
func TestAgentPrivateReads_AWideningPolicyChangeNeedsApproval(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	room, err := w.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: newKey(), Principal: w.ana,
		TypeID: "panote", TypeVersion: 1, Fields: map[string]any{"f_title": "room"},
		Narrow: &itemservice.Narrow{Readers: []string{w.ana.Actor, askBot}}})
	if err != nil {
		t.Fatalf("ana creates a narrowed note: %v", err)
	}
	q := prAnswered(t, w, bot, word())
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	_, err = w.k.Update(ctx, itemservice.UpdateRequest{IdempotencyKey: newKey(), Principal: bot, ItemID: room.ItemID,
		Policy: &itemservice.PolicyPatch{Readers: []string{w.ana.Actor, askBot, w.lea.Actor}}})
	prNeedsApproval(t, "the bot lets lea read the room", err, &room.ItemID, false)
}

// --- 4. Nothing changes without a private read ---

// An agent that read only Items without readers (a note, a question@3)
// writes into an open note as before.
func TestAgentPrivateReads_NoPrivateReadNoChange(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	old := w.mustCreate(t, bot, "question", 3, paQuestion(w.lea.Actor))
	if err := w.move(t, w.lea, old, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("lea answers the question@3: %v", err)
	}
	open := w.note(t, w.ana, "release notes")
	for _, id := range []uuid.UUID{old, open} {
		if _, err := w.k.Get(ctx, bot, id); err != nil {
			t.Fatalf("the bot reads %s: %v", id, err)
		}
	}
	if err := w.update(t, bot, open, map[string]any{"f_title": "lea said yes"}); err != nil {
		t.Errorf("the bot writes into the open note: %v", err)
	}
}
