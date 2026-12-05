// Tests for incidents through the public API (docs/design.md, "Next step:
// incidents"), on ticket v4's create_invoice: Item.incidents on GetItem;
// RetryIncident and SkipIncident, their answers and refusals; the
// history's INCIDENT_RETRIED and HOOK_SKIPPED. The kernel's own writes (the hook giving up) are played
// through the internal door, as the worker plays them.
package api_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
)

const ticketV4 = "namespaces/acme/types/ticket/versions/4"

var apiIncOnce sync.Once

// apiIncSetup grants sam ops in acme. ana holds approver; anyone on staff
// (ana, bob) may move an approved ticket on, and so may retry.
func apiIncSetup(t *testing.T) {
	t.Helper()
	apiIncOnce.Do(func() {
		if _, err := pool.Exec(testCtx(t), `insert into principal_roles (namespace_id, principal, role)
			values ('acme', 'user:sam', 'ops') on conflict do nothing`); err != nil {
			t.Fatalf("grant ops: %v", err)
		}
	})
}

// gaveUpOrder walks a ticket v4 to approved (event 5, the check allowed
// through the internal door) and records that create_invoice gave up
// (event 6). It returns the ticket's name and its incident's.
func gaveUpOrder(t *testing.T) (string, string) {
	t.Helper()
	apiIncSetup(t)
	name := create(t, "ana", ticketV4, map[string]any{
		"f_title": "Onboarding", "f_customer_id": "c-1", "f_amount": 100, "f_assignee": "user-bob",
	}).Item.Name
	transition(t, "ana", name, "open")
	transition(t, "ana", name, "in_progress")
	held := transition(t, "ana", name, "approved")
	id, holdID := itemID(t, name), itemID(t, held.Hold)
	if _, err := k.Internal().ResolveHold(testCtx(t), itemservice.ResolveHoldRequest{
		IdempotencyKey: "hold:" + holdID.String(), Principal: item.Principal{Actor: "hook:ticket:erp_check"},
		ItemID: id, HoldID: holdID, Verdict: itemservice.VerdictAllow,
		Attribution: item.Attribution{OriginatingHook: "hook:ticket@v4:erp_check",
			CausationID: fmt.Sprintf("%s:%d", id, held.ItemSeq), Hop: 1},
	}); err != nil {
		t.Fatalf("allow the approval: %v", err)
	}
	if _, err := k.Internal().HookFailed(testCtx(t), itemservice.HookFailedRequest{
		IdempotencyKey: fmt.Sprintf("hook_failed:%s:5:create_invoice", id),
		Principal:      item.Principal{Actor: "hook:ticket:create_invoice"}, ItemID: id, Reason: "budget_exhausted",
		Attribution: item.Attribution{OriginatingHook: "hook:ticket@v4:create_invoice",
			CausationID: fmt.Sprintf("%s:5", id), Hop: 2},
	}); err != nil {
		t.Fatalf("HookFailed: %v", err)
	}
	it := get(t, "ana", name)
	if len(it.Incidents) != 1 {
		t.Fatalf("incidents = %v, want one", it.Incidents)
	}
	return name, it.Incidents[0].Name
}

func retryIncident(t *testing.T, who, inc, etag string) (*connect.Response[kernelv1.RetryIncidentResponse], error) {
	return as(who).RetryIncident(testCtx(t), connect.NewRequest(&kernelv1.RetryIncidentRequest{
		Name: inc, RequestId: newID(), Etag: etag,
	}))
}

func skipIncident(t *testing.T, who, inc string, reason kernelv1.SkipReason) (*connect.Response[kernelv1.SkipIncidentResponse], error) {
	return as(who).SkipIncident(testCtx(t), connect.NewRequest(&kernelv1.SkipIncidentRequest{
		Name: inc, RequestId: newID(), Reason: reason,
	}))
}

// GetItem shows the incident: its name under the Item, the hook, OPEN,
// the reason in UPPER_SNAKE, the event the action is bound to, and when.
func TestIncident_GetItemShowsIt(t *testing.T) {
	name, inc := gaveUpOrder(t)
	got := get(t, "bob", name).Incidents
	if len(got) != 1 {
		t.Fatalf("incidents = %v, want one", got)
	}
	i := got[0]
	if !strings.HasPrefix(i.Name, name+"/incidents/") || i.Name != inc || i.Hook != "create_invoice" ||
		i.Status != kernelv1.IncidentStatus_INCIDENT_STATUS_OPEN || i.Reason != "BUDGET_EXHAUSTED" ||
		i.CauseSeq != 5 || i.OpenTime == nil {
		t.Errorf("incident = %v; want %s/incidents/..., create_invoice, OPEN, BUDGET_EXHAUSTED, cause 5, an open time", i, name)
	}
}

// A retry answers the Item, its incident now RETRYING, and the write's
// sequence numbers; the history shows INCIDENT_RETRIED with the hook and
// the incident, by the caller.
func TestRetryIncident_API(t *testing.T) {
	name, inc := gaveUpOrder(t)
	res, err := retryIncident(t, "ana", inc, "")
	if err != nil {
		t.Fatalf("RetryIncident: %v", err)
	}
	m := res.Msg
	if m.ItemSeq != 7 || m.CommitSeq == 0 || m.Item.GetName() != name || len(m.Item.Incidents) != 1 ||
		m.Item.Incidents[0].Status != kernelv1.IncidentStatus_INCIDENT_STATUS_RETRYING {
		t.Errorf("RetryIncident = %v; want item_seq 7, a commit_seq, the Item with its incident RETRYING", m)
	}
	events := history(t, "ana", name)
	last := events[len(events)-1]
	if last.Kind != kernelv1.ItemEventKind_ITEM_EVENT_KIND_INCIDENT_RETRIED || last.Hook != "create_invoice" ||
		last.Incident != inc || last.Actor != "user:ana" || last.Fields != nil {
		t.Errorf("event = %v, want INCIDENT_RETRIED of create_invoice, %s, by user:ana, no fields", last, inc)
	}
}

// The refusals: who may not, what is not there, what is malformed, an
// incident not open, an old etag.
func TestRetryIncident_API_Refusals(t *testing.T) {
	name, inc := gaveUpOrder(t)
	other, _ := gaveUpOrder(t)
	bot := asAgent("bot", startSession(t, "bot", "user:ana", []string{"namespaces/acme"}, "read", "transition:*"))
	_, err := bot.RetryIncident(testCtx(t), connect.NewRequest(&kernelv1.RetryIncidentRequest{Name: inc, RequestId: newID()}))
	apiError(t, "an agent for ana", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	_, err = retryIncident(t, "ana", other+"/incidents/"+strings.TrimPrefix(inc, name+"/incidents/"), "")
	apiError(t, "the incident under another Item", err, connect.CodeNotFound, "NOT_FOUND")
	_, err = retryIncident(t, "ana", name+"/incidents/0193a1b2-0000-7000-8000-00000000ffff", "")
	apiError(t, "an unknown incident", err, connect.CodeNotFound, "NOT_FOUND")
	_, err = retryIncident(t, "bea", strings.Replace(inc, "namespaces/acme/", "namespaces/globex/", 1), "")
	apiError(t, "another namespace", err, connect.CodeNotFound, "NOT_FOUND")
	for what, bad := range map[string]string{"an Item's name": name, "a hold's name": name + "/holds/x", "nonsense": "incidents"} {
		_, err = retryIncident(t, "ana", bad, "")
		if ce := apiError(t, what, err, connect.CodeInvalidArgument, "INVALID_REQUEST"); ce != nil {
			if v := violations(t, ce); len(v) != 1 || v[0] != "name" {
				t.Errorf("%s: violations %v, want [name]", what, v)
			}
		}
	}
	_, err = as("ana").RetryIncident(testCtx(t), connect.NewRequest(&kernelv1.RetryIncidentRequest{Name: inc}))
	if ce := apiError(t, "no request_id", err, connect.CodeInvalidArgument, "INVALID_REQUEST"); ce != nil {
		if v := violations(t, ce); len(v) != 1 || v[0] != "request_id" {
			t.Errorf("no request_id: violations %v, want [request_id]", v)
		}
	}
	etag := get(t, "ana", name).Etag
	if _, err := as("ana").UpdateItem(testCtx(t), connect.NewRequest(&kernelv1.UpdateItemRequest{
		Name: name, RequestId: newID(), Fields: fields(t, map[string]any{"f_title": "renamed"}),
	})); err != nil {
		t.Fatalf("update: %v", err)
	}
	_, err = retryIncident(t, "ana", inc, etag)
	apiError(t, "an old etag", err, connect.CodeAborted, "STALE")

	if _, err := retryIncident(t, "sam-acme", inc, ""); err != nil {
		t.Fatalf("ops retries: %v", err)
	}
	_, err = retryIncident(t, "ana", inc, "")
	apiError(t, "a retry while one runs", err, connect.CodeFailedPrecondition, "INCIDENT_NOT_OPEN")
	if msg, ok := api.ReasonMessage("INCIDENT_NOT_OPEN"); !ok || msg == "" {
		t.Errorf("INCIDENT_NOT_OPEN has no message")
	}
}

// Ops skips with a reason: the incident is gone from the Item, and the
// history shows HOOK_SKIPPED with the hook, the incident and the reason.
// Nobody else skips; a skip needs a reason.
func TestSkipIncident_API(t *testing.T) {
	name, inc := gaveUpOrder(t)
	_, err := skipIncident(t, "ana", inc, kernelv1.SkipReason_SKIP_REASON_DONE_BY_HAND)
	apiError(t, "staff who may retry skip", err, connect.CodePermissionDenied, "NOT_ALLOWED")
	_, err = skipIncident(t, "sam-acme", inc, kernelv1.SkipReason_SKIP_REASON_UNSPECIFIED)
	if ce := apiError(t, "no reason", err, connect.CodeInvalidArgument, "INVALID_REQUEST"); ce != nil {
		if v := violations(t, ce); len(v) != 1 || v[0] != "reason" {
			t.Errorf("no reason: violations %v, want [reason]", v)
		}
	}
	res, err := skipIncident(t, "sam-acme", inc, kernelv1.SkipReason_SKIP_REASON_DONE_BY_HAND)
	if err != nil {
		t.Fatalf("SkipIncident: %v", err)
	}
	if res.Msg.ItemSeq != 7 || len(res.Msg.Item.Incidents) != 0 {
		t.Errorf("SkipIncident = %v; want item_seq 7 and no incident left", res.Msg)
	}
	events := history(t, "ana", name)
	last := events[len(events)-1]
	if last.Kind != kernelv1.ItemEventKind_ITEM_EVENT_KIND_HOOK_SKIPPED || last.Hook != "create_invoice" ||
		last.Incident != inc || last.Reason != "DONE_BY_HAND" || last.Actor != "user:sam" {
		t.Errorf("event = %v, want HOOK_SKIPPED of create_invoice, %s, DONE_BY_HAND, by user:sam", last, inc)
	}
	_, err = skipIncident(t, "sam-acme", inc, kernelv1.SkipReason_SKIP_REASON_NOT_NEEDED)
	apiError(t, "a second skip", err, connect.CodeFailedPrecondition, "INCIDENT_NOT_OPEN")
}
