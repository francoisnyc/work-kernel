// Tests for the agent write rule and a Type's readers, over the API (the
// owner's answers at Phase A, 2026-12-04): an agent that read a private
// ask in an open scope, then writes elsewhere, is answered NEEDS_APPROVAL
// in the shape it has always had (scope and audience in metadata), and
// the session's user approves with ApproveWiden as before. No contract
// change.
package api_test

import (
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

func TestAgentPrivateReadsAPI_NeedsApprovalAsBefore(t *testing.T) {
	ctx := testCtx(t)
	session := startSession(t, "bot", "user:ana", []string{"namespaces/acme"}, "read", "create")
	bot := asAgent("bot", session)
	q, err := bot.CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: paQuestionV4,
		Fields: fields(t, map[string]any{"f_question": "Ship the hotfix tonight?", "f_to": "user:bob"})}))
	if err != nil {
		t.Fatalf("the bot asks bob for ana: %v", err)
	}
	name := q.Msg.Item.Name
	if _, err := as("bob").TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{Name: name,
		RequestId: newID(), ToState: "answered", Fields: fields(t, map[string]any{"f_answer": "yes"})})); err != nil {
		t.Fatalf("bob answers: %v", err)
	}
	createAtTop := func() error {
		_, err := bot.CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
			Parent: "namespaces/acme", RequestId: newID(), Type: ticketV1,
		}))
		return err
	}
	if err := createAtTop(); err != nil {
		t.Fatalf("a ticket before the bot read the answer: %v", err)
	}
	if _, err := bot.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: name})); err != nil {
		t.Fatalf("the bot reads the answer: %v", err)
	}

	ce := apiError(t, "a ticket after reading the answer", createAtTop(), connect.CodePermissionDenied, "NEEDS_APPROVAL")
	if md := errorInfo(t, ce).GetMetadata(); md["scope"] != "namespaces/acme" || md["audience"] != "namespace" {
		t.Errorf("metadata %v, want scope namespaces/acme, audience namespace", md)
	}
	if _, err := as("ana").ApproveWiden(ctx, connect.NewRequest(&kernelv1.ApproveWidenRequest{RequestId: newID(),
		Parent: "namespaces/acme", Session: session, Scope: "namespaces/acme", ExpectedAudience: "namespace",
	})); err != nil {
		t.Fatalf("ana approves the top level: %v", err)
	}
	if err := createAtTop(); err != nil {
		t.Errorf("a ticket after ana's approval: %v", err)
	}
}
