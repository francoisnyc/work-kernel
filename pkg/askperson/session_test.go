// Acceptance 11 of leaving the agent session out of keys and cursors,
// through the API: a worker that restarts with a new session (the same
// agent, acting for the same user) asks again and finds the same Item, and
// its follower continues its cursor. The kernel-side tests are
// internal/itemservice/session_keys_test.go.
package askperson_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

func TestAsk_ARestartedWorkerWithANewSession_FindsTheSameItem(t *testing.T) {
	rid := askperson.RequestID(key(), "refund-ok")
	first, err := botClient(t, startSession(t)).AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	// A new process that started its own session.
	again, err := botClient(t, startSession(t)).AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask after the restart, in a new session: %v", err)
	}
	if again != first {
		t.Errorf("after the restart: %q, want %q", again, first)
	}
}

func TestChanges_ARestartedFollowerWithANewSession_ContinuesItsCursor(t *testing.T) {
	before := botClient(t, startSession(t))
	q, err := before.AskQuestion(testCtx(t), askperson.RequestID(key(), "q"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	now, err := before.Changes(testCtx(t), "", 0)
	if err != nil {
		t.Fatalf("Changes from now: %v", err)
	}
	if err := move(t, asUser("tok-ana"), q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}

	after := botClient(t, startSession(t))
	res, err := after.Changes(testCtx(t), now.Next, 0)
	if err != nil {
		t.Fatalf("the cursor continued in a new session: %v", err)
	}
	found := false
	for _, c := range res.Changes {
		if c.Item.GetName() == q {
			found = true
		}
	}
	if !found {
		t.Errorf("changes after the restart miss the answered question %s", q)
	}
}
