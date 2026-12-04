// "Ask a person", step 1, over the wire: an agent that runs as a server
// (triage-bot with its own token, acting for ana) asks with CreateItem and
// waits with ListChanges (mine, skip_own, wait_seconds); a person decides
// with TransitionItem. No new call: the two Types and kernel.v1 as it is.
//
// Negative first: the agent's answer, and its approval, are
// PERMISSION_DENIED / FIELD_NOT_WRITABLE; ana, whom the agent works for,
// may not decide its approval (NOT_ALLOWED). Then the agent hears the
// answer. (The approver's own values, "Not yet" and refusals are the item
// service's tests, ask_test.go there: granting a role here would reach the
// other tests of this package, which share acme.)
package api_test

import (
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
)

const (
	questionV1       = "namespaces/acme/types/question/versions/5"
	actionApprovalV1 = "namespaces/acme/types/action_approval/versions/5"
)

// askBot is triage-bot acting for ana, over the whole of acme.
func askBot(t *testing.T) kernelv1connect.ItemServiceClient {
	t.Helper()
	return asAgent("bot", startSession(t, "bot", "user:ana", []string{"namespaces/acme"},
		"read", "create", "edit_fields", "transition:*"))
}

func askCreate(t *testing.T, c kernelv1connect.ItemServiceClient, typ string, f map[string]any) *kernelv1.Item {
	t.Helper()
	res, err := c.CreateItem(testCtx(t), connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: typ, Fields: fields(t, f)}))
	if err != nil {
		t.Fatalf("the agent asks (%s): %v", typ, err)
	}
	return res.Msg.Item
}

func askMove(t *testing.T, c kernelv1connect.ItemServiceClient, name, to string, f map[string]any) error {
	t.Helper()
	r := &kernelv1.TransitionItemRequest{Name: name, RequestId: newID(), ToState: to}
	if f != nil {
		r.Fields = fields(t, f)
	}
	_, err := c.TransitionItem(testCtx(t), connect.NewRequest(r))
	return err
}

func TestAskAPI_TheAgentAnswers_IsFieldNotWritable(t *testing.T) {
	bot := askBot(t)
	q := askCreate(t, bot, questionV1, map[string]any{"f_question": "Which day?", "f_to": "user:ana"})
	err := askMove(t, bot, q.Name, "answered", map[string]any{"f_answer": "Tuesday"})
	apiError(t, "the agent answers its own question", err, connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")
}

func TestAskAPI_TheAgentApproves_IsFieldNotWritable(t *testing.T) {
	bot := askBot(t)
	a := askCreate(t, bot, actionApprovalV1, map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": "500"})
	err := askMove(t, bot, a.Name, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	apiError(t, "the agent approves its own step", err, connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")
}

func TestAskAPI_ThePersonTheAgentWorksFor_MayNotApprove(t *testing.T) {
	bot := askBot(t) // ana holds approver in acme (main_test.go)
	a := askCreate(t, bot, actionApprovalV1, map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": "500"})
	err := askMove(t, as("ana"), a.Name, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	apiError(t, "ana approves her agent's refund", err, connect.CodePermissionDenied, "NOT_ALLOWED")
}

func TestAskAPI_TheAgentHearsTheAnswer(t *testing.T) {
	bot := askBot(t)
	ctx := testCtx(t)
	from, err := bot.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme", Mine: true, SkipOwn: true}))
	if err != nil {
		t.Fatalf("ListChanges from now: %v", err)
	}
	q := askCreate(t, bot, questionV1, map[string]any{"f_question": "Which day?", "f_to": "user:bob",
		"f_choices": []any{"Tuesday", "Thursday"}})
	if err := askMove(t, as("bob"), q.Name, "answered", map[string]any{"f_answer": "Thursday"}); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	heard, err := bot.ListChanges(ctx, connect.NewRequest(&kernelv1.ListChangesRequest{Parent: "namespaces/acme",
		After: from.Msg.Next, Mine: true, SkipOwn: true, WaitSeconds: 5}))
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	var got *kernelv1.Item
	for _, c := range heard.Msg.Changes {
		if c.Item.Name == q.Name {
			got = c.Item
		}
	}
	if got == nil {
		t.Fatalf("changes = %v, want the question", heard.Msg.Changes)
	}
	if got.State != "answered" || got.Fields.AsMap()["f_answer"] != "Thursday" {
		t.Errorf("the agent sees %s, answer %v; want answered, Thursday", got.State, got.Fields.AsMap()["f_answer"])
	}
}
