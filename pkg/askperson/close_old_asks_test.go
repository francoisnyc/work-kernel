// Closing the older asks, through the client (the owner's answers at
// Phase A, 2026-12-04, as the coordinator relayed them): New asks with
// question@5 and action_approval@5 unless WithVersions says otherwise, so
// a worker that names no version asks privately.
package askperson_test

import (
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

// New, without a kernel: the Types it asks with by default.
func TestNew_AsksWithVersion5ByDefault(t *testing.T) {
	c := askperson.New(nil, "acme")
	got := []string{c.QuestionType, c.ApprovalType}
	want := []string{"namespaces/acme/types/question/versions/5", "namespaces/acme/types/action_approval/versions/6"}
	if got[0] != want[0] || got[1] != want[1] {
		t.Errorf("New(...) asks with %v, want %v", got, want)
	}
}

// triage-bot, acting for ana, asks ana a question with the default
// client: ana reads it and answers; bob, who is neither, finds nothing.
func TestNew_AQuestionAskedByDefaultIsPrivate(t *testing.T) {
	c := botClient(t, startSession(t))
	q, err := c.AskQuestion(testCtx(t), askperson.RequestID(key(), "private"), question())
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	_, err = asUser("tok-bob").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("bob, who is not asked, reads the question: err %v, want not_found", err)
	}
	res, err := asUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q}))
	if err != nil || res.Msg.Item.Type != "namespaces/acme/types/question/versions/5" {
		t.Fatalf("ana reads the question: type %s, err %v; want question@5", res.Msg.GetItem().GetType(), err)
	}
	if err := move(t, asUser("tok-ana"), q, "answered", map[string]any{"f_answer": "no"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	a, err := c.ReadAnswer(testCtx(t), q)
	if err != nil || a.Outcome != askperson.Answered || a.Text != "no" {
		t.Errorf("ReadAnswer = %+v, %v; want Answered no", a, err)
	}
}

// An approval asked by default is read by bob, an approver, who decides it.
func TestNew_AnApprovalAskedByDefaultIsReadByTheApprover(t *testing.T) {
	c := botClient(t, startSession(t))
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "refund"), approval())
	if err != nil {
		t.Fatalf("ask approval: %v", err)
	}
	res, err := asUser("tok-bob").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: a}))
	if err != nil || res.Msg.Item.Type != "namespaces/acme/types/action_approval/versions/6" {
		t.Fatalf("bob, an approver, reads the approval: type %s, err %v; want action_approval@6", res.Msg.GetItem().GetType(), err)
	}
}
