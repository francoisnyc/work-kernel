// Private asks, through the client (the owner's answers at Phase A,
// 2026-12-03, as the coordinator relayed them): a worker that asks with
// WithVersions(4, 4) asks privately. question@4 is read by whoever asked
// and the person asked; action_approval@4 by whoever asked and the
// approvers. The client needs nothing new: it reads only what it asked.
package askperson_test

import (
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

// privateWorker is the service's worker asking with the @4 versions.
func privateWorker(t *testing.T) *askperson.Client {
	t.Helper()
	s := svcServer()
	return askperson.New(askperson.Dial(s.Client(), s.URL, "tok-ask-worker", "", connect.WithProtoJSON()), ns,
		askperson.WithVersions(4, 4))
}

func TestPrivate_AQuestionIsReadByTheWorkerAndThePersonAsked(t *testing.T) {
	w := privateWorker(t)
	q, err := w.AskQuestion(testCtx(t), askperson.RequestID(key(), "ship"), question())
	if err != nil {
		t.Fatalf("the service asks ana with question@4: %v", err)
	}
	// bob is not asked: the question is not there for him.
	_, err = svcUser("tok-bob").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("bob, who is not asked, reads the question: err %v, want not_found", err)
	}
	if err := move(t, svcUser("tok-bob"), q, "answered", map[string]any{"f_answer": "yes"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("bob answers a question he cannot read: err %v, want not_found", err)
	}
	// ana is asked: she reads it and answers; the worker reads the answer.
	res, err := svcUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q}))
	if err != nil || res.Msg.Item.Type != "namespaces/acme/types/question/versions/4" {
		t.Fatalf("ana reads the question she is asked: type %s, err %v", res.Msg.GetItem().GetType(), err)
	}
	if err := move(t, svcUser("tok-ana"), q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
		t.Fatalf("ana answers: %v", err)
	}
	a, err := w.ReadAnswer(testCtx(t), q)
	if err != nil || a.Outcome != askperson.Answered || a.Text != "yes" {
		t.Errorf("ReadAnswer = %+v, %v; want Answered yes", a, err)
	}
}

func TestPrivate_TheWorkerWithdrawsWhatItAsked(t *testing.T) {
	w := privateWorker(t)
	id := askperson.RequestID(key(), "refund")
	a, err := w.AskApproval(testCtx(t), id, approval())
	if err != nil {
		t.Fatalf("the service asks for an approval with action_approval@4: %v", err)
	}
	// ana holds no approver role and did not ask: it is not there for her.
	_, err = svcUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: a}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("ana, no approver, reads the service's approval: err %v, want not_found", err)
	}
	if err := w.Withdraw(testCtx(t), id+":withdraw", a); err != nil {
		t.Fatalf("the service withdraws its approval: %v", err)
	}
	d, err := w.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Withdrawn {
		t.Errorf("ReadDecision = %+v, %v; want Withdrawn", d, err)
	}
}
