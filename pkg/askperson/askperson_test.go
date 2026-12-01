// The client's acceptance, kernel side (tests 1 to 7 of step 2's Phase A),
// negative tests first:
//
//  1. Asking twice with one request ID is one Item.
//  2. The same key from a restarted worker that reuses its session is the
//     same Item.
//  3. The same key with another question is a final error.
//  4. The agent cannot answer its own question, nor approve its own step.
//  5. Withdraw moves a waiting Item to withdrawn; after a decision it is
//     ErrAlreadyDecided and changes nothing.
//  6. An expired Item reads as Expired, and an expired approval is no.
//  7. An approval reads the approver's values, never the proposal; a
//     refusal its reason; a question its answer.
package askperson_test

import (
	"errors"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

func TestRequestID_IsTheRunAndThePause(t *testing.T) {
	if got := askperson.RequestID("order:42", "refund-ok"); got != "order:42:refund-ok" {
		t.Errorf("RequestID = %q, want order:42:refund-ok", got)
	}
}

func TestAgentSessionHeader_IsTheAPIs(t *testing.T) {
	if askperson.AgentSessionHeader != api.AgentSessionHeader {
		t.Errorf("AgentSessionHeader = %q, want the API's %q", askperson.AgentSessionHeader, api.AgentSessionHeader)
	}
}

// --- 1. One request ID, one Item ---

func TestAsk_TwiceWithOneRequestID_IsOneItem(t *testing.T) {
	c := botClient(t, startSession(t))
	rid := askperson.RequestID(key(), "refund-ok")
	first, err := c.AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	again, err := c.AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask again: %v", err)
	}
	if first == "" || again != first {
		t.Errorf("asked twice: %q then %q, want one Item", first, again)
	}

	a1, err := c.AskApproval(testCtx(t), rid+":approval", approval())
	if err != nil {
		t.Fatalf("ask approval: %v", err)
	}
	a2, err := c.AskApproval(testCtx(t), rid+":approval", approval())
	if err != nil || a2 != a1 {
		t.Errorf("approval asked twice: %q then %q (%v), want one Item", a1, a2, err)
	}
}

// --- 2. A restarted worker on the same session ---

func TestAsk_ARestartedWorkerOnTheSameSession_FindsTheSameItem(t *testing.T) {
	session := startSession(t)
	rid := askperson.RequestID(key(), "refund-ok")
	first, err := botClient(t, session).AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	// A new process: a new connection and a new client, the same session
	// ID from its config.
	again, err := botClient(t, session).AskQuestion(testCtx(t), rid, question())
	if err != nil {
		t.Fatalf("ask after the restart: %v", err)
	}
	if again != first {
		t.Errorf("after the restart: %q, want %q", again, first)
	}
}

// --- 3. The same key, another question ---

func TestAsk_TheSameKeyWithAnotherQuestion_IsFinal(t *testing.T) {
	c := botClient(t, startSession(t))
	rid := askperson.RequestID(key(), "refund-ok")
	if _, err := c.AskQuestion(testCtx(t), rid, question()); err != nil {
		t.Fatalf("ask: %v", err)
	}
	other := question()
	other.Text = "Refund order 43 instead?"
	_, err := c.AskQuestion(testCtx(t), rid, other)
	var refused *askperson.RefusedError
	if !errors.As(err, &refused) || refused.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Errorf("another question on the same key: %v, want RefusedError IDEMPOTENCY_KEY_REUSED", err)
	}
}

// --- 4. The agent does not decide ---

func TestAsk_TheAgentAnswersItsOwnQuestion_IsRefused(t *testing.T) {
	session := startSession(t)
	c := botClient(t, session)
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(key(), "p"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	// The client offers no answer; the raw API, on the same session, is refused.
	raw := askperson.Dial(srv.Client(), srv.URL, "tok-bot", session, connect.WithProtoJSON())
	err = move(t, raw, q, "answered", map[string]any{"f_answer": "yes"})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("the agent answers: %v, want PERMISSION_DENIED (FIELD_NOT_WRITABLE)", err)
	}
	if got := state(t, q); got != "asked" {
		t.Errorf("state = %s, want asked", got)
	}
}

func TestAsk_TheAgentApprovesItsOwnStep_IsRefused(t *testing.T) {
	session := startSession(t)
	c := botClient(t, session)
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "p"), approval())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	raw := askperson.Dial(srv.Client(), srv.URL, "tok-bot", session, connect.WithProtoJSON())
	err = move(t, raw, a, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "5000"})
	if err == nil {
		t.Errorf("the agent approves its own step: accepted, want refused")
	}
	if got := state(t, a); got != "pending" {
		t.Errorf("state = %s, want pending", got)
	}
}

// --- 5. Withdraw ---

func TestWithdraw_AfterADecision_IsAlreadyDecided_AndChangesNothing(t *testing.T) {
	c := botClient(t, startSession(t))
	run := key()
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(run, "p"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if err := move(t, asUser("tok-ana"), q, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	err = c.Withdraw(testCtx(t), askperson.RequestID(run, "p:withdraw"), q)
	if !errors.Is(err, askperson.ErrAlreadyDecided) {
		t.Errorf("withdraw after the answer: %v, want ErrAlreadyDecided", err)
	}
	if got := state(t, q); got != "answered" {
		t.Errorf("state = %s, want answered", got)
	}
}

func TestWithdraw_AWaitingAsk_IsWithdrawn(t *testing.T) {
	c := botClient(t, startSession(t))
	run := key()
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(run, "q"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(run, "a"), approval())
	if err != nil {
		t.Fatalf("ask approval: %v", err)
	}
	for _, name := range []string{q, a} {
		rid := askperson.RequestID(run, name+":withdraw")
		if err := c.Withdraw(testCtx(t), rid, name); err != nil {
			t.Fatalf("withdraw %s: %v", name, err)
		}
		// A retry of the same withdrawal is the same write.
		if err := c.Withdraw(testCtx(t), rid, name); err != nil {
			t.Errorf("withdraw %s again: %v, want the same answer", name, err)
		}
		if got := state(t, name); got != "withdrawn" {
			t.Errorf("%s: state = %s, want withdrawn", name, got)
		}
	}
	ans, err := c.ReadAnswer(testCtx(t), q)
	if err != nil || ans.Outcome != askperson.Withdrawn {
		t.Errorf("ReadAnswer = %+v, %v, want Withdrawn", ans, err)
	}
}

// --- 6. Expired is no ---

func TestRead_Expired(t *testing.T) {
	c := botClient(t, startSession(t))
	run := key()
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(run, "q"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(run, "a"), approval())
	if err != nil {
		t.Fatalf("ask approval: %v", err)
	}
	expire(t, q, "question", "asked")
	expire(t, a, "action_approval", "pending")

	ans, err := c.ReadAnswer(testCtx(t), q)
	if err != nil || ans.Outcome != askperson.Expired || ans.Text != "" {
		t.Errorf("ReadAnswer = %+v, %v, want Expired and no text", ans, err)
	}
	d, err := c.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Expired || d.Approved() {
		t.Errorf("ReadDecision = %+v (approved %v), %v, want Expired, not approved", d, d.Approved(), err)
	}
}

// --- 7. What a person decided ---

func TestReadDecision_GivesTheApproversValues_NotTheProposal(t *testing.T) {
	c := botClient(t, startSession(t))
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "a"), approval())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	d, err := c.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Waiting || d.Approved() {
		t.Errorf("before a decision: %+v, %v, want Waiting", d, err)
	}
	// bob approves 5000 as 500.
	if err := move(t, asUser("tok-bob"), a, "approved",
		map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"}); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	d, err = c.ReadDecision(testCtx(t), a)
	want := askperson.Decision{Item: a, Outcome: askperson.Approved, Target: "order 42", Amount: 500}
	if err != nil || d != want || !d.Approved() {
		t.Errorf("ReadDecision = %+v, %v, want %+v", d, err, want)
	}
}

func TestReadDecision_ARefusal_GivesItsReason(t *testing.T) {
	c := botClient(t, startSession(t))
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "a"), approval())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if err := move(t, asUser("tok-bob"), a, "refused", map[string]any{"f_reason": "over budget"}); err != nil {
		t.Fatalf("bob refuses: %v", err)
	}
	d, err := c.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Refused || d.Reason != "over budget" || d.Approved() {
		t.Errorf("ReadDecision = %+v, %v, want Refused, over budget", d, err)
	}
}

func TestReadDecision_NotYet_IsStillWaiting_WithTheNote(t *testing.T) {
	c := botClient(t, startSession(t))
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "a"), approval())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if err := move(t, asUser("tok-bob"), a, "pending", map[string]any{"f_note": "after the audit"}); err != nil {
		t.Fatalf("bob: not yet: %v", err)
	}
	d, err := c.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Waiting || d.Note != "after the audit" {
		t.Errorf("ReadDecision = %+v, %v, want Waiting with the note", d, err)
	}
}

func TestReadAnswer_GivesTheAnswer(t *testing.T) {
	c := botClient(t, startSession(t))
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(key(), "q"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if err := move(t, asUser("tok-ana"), q, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	ans, err := c.ReadAnswer(testCtx(t), q)
	want := askperson.Answer{Item: q, Outcome: askperson.Answered, Text: "no"}
	if err != nil || ans != want {
		t.Errorf("ReadAnswer = %+v, %v, want %+v", ans, err, want)
	}
}

// What the client asks with: the Type's fields, from the agent's values.
func TestAskQuestion_WritesTheTypesFields(t *testing.T) {
	c := botClient(t, startSession(t))
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(key(), "q"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	res, err := asUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q}))
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	f := res.Msg.Item.Fields.AsMap()
	if f["f_question"] != "Refund order 42 in full?" || f["f_to"] != "user:ana" || f["f_recommended"] != "yes" {
		t.Errorf("fields = %v", f)
	}
	if res.Msg.Item.Type != "namespaces/acme/types/question/versions/1" {
		t.Errorf("type = %s, want question@1", res.Msg.Item.Type)
	}
}
