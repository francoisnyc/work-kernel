// Ex-approvers (gap 2 of private asks), through the client (the owner's
// answers at Phase A, 2026-12-05, as the coordinator relayed them): New
// asks for approval with action_approval@6, which records who decided,
// and still asks questions with question@5. The client needs nothing
// else: it reads the decision as before.
package askperson_test

import (
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

// New, without a kernel: approval@6, question@5.
func TestNew_AsksForApprovalWithVersion6ByDefault(t *testing.T) {
	c := askperson.New(nil, "acme")
	if want := "namespaces/acme/types/action_approval/versions/6"; c.ApprovalType != want {
		t.Errorf("New(...).ApprovalType = %s, want %s", c.ApprovalType, want)
	}
	if want := "namespaces/acme/types/question/versions/5"; c.QuestionType != want {
		t.Errorf("New(...).QuestionType = %s, want %s", c.QuestionType, want)
	}
}

// An approval asked by default, approved by bob, records bob as its
// decider; the client reads the decision as before.
func TestNew_AnApprovalAskedByDefaultRecordsItsDecider(t *testing.T) {
	c := botClient(t, startSession(t))
	a, err := c.AskApproval(testCtx(t), askperson.RequestID(key(), "decider"), approval())
	if err != nil {
		t.Fatalf("ask approval: %v", err)
	}
	if err := move(t, asUser("tok-bob"), a, "approved",
		map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"}); err != nil {
		t.Fatalf("bob approves: %v", err)
	}
	res, err := asUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: a}))
	if err != nil {
		t.Fatalf("ana reads the approval asked for her: %v", err)
	}
	if res.Msg.Item.Type != "namespaces/acme/types/action_approval/versions/6" {
		t.Errorf("the approval is a %s, want action_approval@6", res.Msg.Item.Type)
	}
	if by := res.Msg.Item.Fields.AsMap()["f_decided_by"]; by != "user:bob" {
		t.Errorf("f_decided_by = %v, want user:bob", by)
	}
	d, err := c.ReadDecision(testCtx(t), a)
	if err != nil || d.Outcome != askperson.Approved {
		t.Errorf("ReadDecision = %+v, %v; want Approved", d, err)
	}
}
