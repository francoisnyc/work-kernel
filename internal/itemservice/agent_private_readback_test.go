// The agent write rule and a Type's readers: what the session wrote itself
// it did not learn (the owner's answer at Phase B, 2026-12-04). A private
// Item is recorded only once it holds a write by another actor or session.
// Without this, the API's answer to an agent's CreateItem (the Item read
// back) would count as a read, and every later write elsewhere would need
// approval. The world is private_ask_test.go's; helpers are in
// agent_private_reads_test.go.
package itemservice_test

import "testing"

// The bot asks lea and reads its question back: nothing recorded, so it
// asks for an approval and writes a note with no approval. Once lea has
// answered, the bot's read of the answer is recorded, and a note needs
// approval.
func TestAgentPrivateReads_ItsOwnAskReadBackRecordsNothing(t *testing.T) {
	w := newPaWorld(t)
	ctx := testCtx(t)
	bot := agentTokenSession(t, w.k, askBot, w.ana)
	q := w.mustCreate(t, bot, "question", 4, paQuestion(w.lea.Actor))
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads its question back: %v", err)
	}
	if _, err := w.create(t, bot, "action_approval", 4, paApproval(), nil); err != nil {
		t.Errorf("the bot asks for an approval after reading its own question: %v", err)
	}
	if err := prNote(w, t, bot); err != nil {
		t.Errorf("a note after reading its own question: %v", err)
	}
	if err := w.move(t, w.lea, q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("lea answers: %v", err)
	}
	if _, err := w.k.Get(ctx, bot, q); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}
	prNeedsApproval(t, "a note after reading lea's answer", prNote(w, t, bot), nil, true)
}
