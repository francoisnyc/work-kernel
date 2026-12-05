// Tests for closing the older asks, over the wire, on the repository's
// Types (the owner's answers at Phase A, 2026-12-04, as the coordinator
// relayed them). question@5 and action_approval@5 keep no older version
// open, so an ask on @1 to @4 is refused INVALID_ARGUMENT / INVALID_REQUEST
// on type, the answer of any closed version. An ask on @5 is created, and
// is read only by the people it concerns. No contract change.
package api_test

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
)

const (
	closeQuestionV5 = "namespaces/acme/types/question/versions/5"
	closeApprovalV5 = "namespaces/acme/types/action_approval/versions/6"
)

func closeAsk(t *testing.T, c kernelv1connect.ItemServiceClient, typ string) (*kernelv1.Item, error) {
	t.Helper()
	f := map[string]any{"f_question": "Which day?", "f_to": "user:bob"}
	if strings.Contains(typ, "/action_approval/") {
		f = map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": "500"}
	}
	res, err := c.CreateItem(testCtx(t), connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: typ, Fields: fields(t, f)}))
	if err != nil {
		return nil, err
	}
	return res.Msg.Item, nil
}

func TestCloseOldAsksAPI_AnAskOnAnOlderVersionIsRefusedOnType(t *testing.T) {
	bot := askBot(t)
	for _, id := range []string{"question", "action_approval"} {
		for v := 1; v <= 4; v++ {
			typ := fmt.Sprintf("namespaces/acme/types/%s/versions/%d", id, v)
			_, err := closeAsk(t, bot, typ)
			if err == nil {
				t.Errorf("the agent asks with %s@%d: created; want it closed to new Items", id, v)
				continue
			}
			invalid(t, fmt.Sprintf("the agent asks with %s@%d", id, v), err, "type")
			if text := typeViolation(t, err); !strings.Contains(text, "latest version") {
				t.Errorf("%s@%d: the violation on type reads %q; want it to say to create the latest version", id, v, text)
			}
		}
	}
}

func TestCloseOldAsksAPI_OnlyVersion5IsCreatable(t *testing.T) {
	for _, id := range []string{"question", "action_approval"} {
		for v := 1; v <= 5; v++ {
			name := fmt.Sprintf("namespaces/acme/types/%s/versions/%d", id, v)
			res, err := as("ana").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: name}))
			if err != nil {
				t.Errorf("GetType %s@%d: %v", id, v, err)
				continue
			}
			if got, want := res.Msg.Type.GetCreatable(), v == 5 && id == "question"; got != want {
				t.Errorf("GetType %s@%d: creatable = %v, want %v", id, v, got, want)
			}
		}
	}
}

// A question@5 the agent asks bob for ana is read by ana (whoever asked)
// and bob (the person asked), and by nobody else.
func TestCloseOldAsksAPI_AQuestionOn5IsPrivate(t *testing.T) {
	q, err := closeAsk(t, askBot(t), closeQuestionV5)
	if err != nil {
		t.Fatalf("the agent asks bob with question@5: %v", err)
	}
	if q.Type != closeQuestionV5 {
		t.Errorf("the question is a %s, want question@5", q.Type)
	}
	for _, who := range []string{"ana", "bob"} {
		if _, err := as(who).GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q.Name})); err != nil {
			t.Errorf("%s reads the question: %v", who, err)
		}
	}
	for _, who := range []string{"hana", "sam-acme"} {
		_, err := as(who).GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: q.Name}))
		notFound(t, who+" reads a question asked of bob for ana", err)
	}
}

// An action_approval@5 the agent asks for ana is read by ana (whoever
// asked, and an approver), and by nobody else here.
func TestCloseOldAsksAPI_AnApprovalOn5IsPrivate(t *testing.T) {
	a, err := closeAsk(t, askBot(t), closeApprovalV5)
	if err != nil {
		t.Fatalf("the agent asks for an approval with action_approval@5: %v", err)
	}
	if a.Type != closeApprovalV5 {
		t.Errorf("the approval is a %s, want action_approval@5", a.Type)
	}
	if _, err := as("ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: a.Name})); err != nil {
		t.Errorf("ana reads the approval asked for her: %v", err)
	}
	for _, who := range []string{"bob", "hana", "sam-acme"} {
		_, err := as(who).GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: a.Name}))
		notFound(t, who+", no approver, reads an approval asked for ana", err)
	}
}
