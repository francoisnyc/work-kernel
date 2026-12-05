// Tests for gap 2 of private asks, ex-approvers, over the API, on the
// repository's Types (the owner's answers at Phase A, 2026-12-05, as the
// coordinator relayed them). action_approval@6 records who decided in
// f_decided_by (a principal only the kernel writes, set by Approve and
// Refuse to the move's effective user), and its readers name the field:
// an approver who decided and then lost the role still reads the
// approval; one who did not decide reads nothing. @6 closes @1 to @5;
// question stays at @5. No contract change.
//
// The people here are their own (user:db-*), with their own server, so no
// role granted or taken here reaches another test.
package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

const dbApprovalV6 = "namespaces/acme/types/action_approval/versions/6"

var dbTokens = []devtoken.Token{
	{Name: "sam", Token: "tok-db-sam", Principal: "user:db-sam", Namespace: "acme"},    // asks
	{Name: "hana", Token: "tok-db-hana", Principal: "user:db-hana", Namespace: "acme"}, // approver, decides, loses the role
	{Name: "ana", Token: "tok-db-ana", Principal: "user:db-ana", Namespace: "acme"},    // approver throughout
	{Name: "dana", Token: "tok-db-dana", Principal: "user:db-dana", Namespace: "acme"}, // approver, says Not yet, loses the role
	{Name: "bob", Token: "tok-db-bob", Principal: "user:db-bob", Namespace: "acme"},    // never an approver
}

var (
	dbOnce sync.Once
	dbSrv  *httptest.Server
)

func dbAs(name string) kernelv1connect.ItemServiceClient {
	dbOnce.Do(func() {
		path, handler := api.NewHandler(watched, api.Options{Tokens: dbTokens, SearchWait: searchWait})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		dbSrv = httptest.NewUnstartedServer(mux)
		dbSrv.EnableHTTP2 = true
		dbSrv.StartTLS()
	})
	return kernelv1connect.NewItemServiceClient(dbSrv.Client(), dbSrv.URL, connect.WithProtoJSON(), bearer("tok-db-"+name))
}

func dbRole(t *testing.T, who string, give bool) {
	t.Helper()
	q := `insert into principal_roles (namespace_id, principal, role) values ('acme', $1, 'approver') on conflict do nothing`
	if !give {
		q = `delete from principal_roles where namespace_id = 'acme' and principal = $1 and role = 'approver'`
	}
	if _, err := pool.Exec(testCtx(t), q, "user:db-"+who); err != nil {
		t.Fatalf("approver for %s (give %v): %v", who, give, err)
	}
}

func dbAsk(t *testing.T, word string) string {
	t.Helper()
	res, err := dbAs("sam").CreateItem(testCtx(t), connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: dbApprovalV6,
		Fields: fields(t, map[string]any{"f_action": "refund " + word, "f_target": "order 42", "f_amount": "500"})}))
	if err != nil {
		t.Fatalf("sam asks for an approval on @6: %v", err)
	}
	return res.Msg.Item.Name
}

func dbMove(t *testing.T, who, name, to string, f map[string]any) error {
	t.Helper()
	_, err := dbAs(who).TransitionItem(testCtx(t), connect.NewRequest(&kernelv1.TransitionItemRequest{
		Name: name, RequestId: newID(), ToState: to, Fields: fields(t, f)}))
	return err
}

// dbReads reports what of the Item a person finds: Get, its history, a
// search for its words, a count of them.
func dbReads(t *testing.T, who, name, word string) []string {
	t.Helper()
	ctx := testCtx(t)
	c := dbAs(who)
	var got []string
	if _, err := c.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: name})); err == nil {
		got = append(got, "Get")
	} else {
		notFound(t, who+" Gets "+name, err)
	}
	if _, err := c.ListItemEvents(ctx, connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: name})); err == nil {
		got = append(got, "ListItemEvents")
	} else {
		notFound(t, who+" reads the history of "+name, err)
	}
	if res, err := c.SearchItems(ctx, connect.NewRequest(&kernelv1.SearchItemsRequest{Parent: "namespaces/acme", Query: word})); err == nil &&
		slices.ContainsFunc(res.Msg.Items, func(it *kernelv1.Item) bool { return it.Name == name }) {
		got = append(got, "SearchItems")
	}
	if n, err := c.CountItems(ctx, connect.NewRequest(&kernelv1.CountItemsRequest{Parent: "namespaces/acme", Query: word})); err == nil && n.Msg.Count > 0 {
		got = append(got, "CountItems")
	}
	return got
}

var dbAll = []string{"Get", "ListItemEvents", "SearchItems", "CountItems"}

func TestDecidedByAPI_OnlyVersion6IsCreatable(t *testing.T) {
	for v := 1; v <= 6; v++ {
		name := fmt.Sprintf("namespaces/acme/types/action_approval/versions/%d", v)
		res, err := as("ana").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: name}))
		if err != nil {
			t.Errorf("GetType action_approval@%d: %v", v, err)
			continue
		}
		if got, want := res.Msg.Type.GetCreatable(), v == 6; got != want {
			t.Errorf("GetType action_approval@%d: creatable = %v, want %v", v, got, want)
		}
	}
	res, err := as("ana").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: "namespaces/acme/types/question/versions/5"}))
	if err != nil || !res.Msg.Type.GetCreatable() {
		t.Errorf("question@5: creatable %v, err %v; want question to stay at @5", res.Msg.GetType().GetCreatable(), err)
	}
}

// @6 lists the decider as a principal only the kernel writes.
func TestDecidedByAPI_TheTypeShowsTheDecider(t *testing.T) {
	res, err := as("ana").GetType(testCtx(t), connect.NewRequest(&kernelv1.GetTypeRequest{Name: dbApprovalV6}))
	if err != nil {
		t.Fatalf("GetType action_approval@6: %v", err)
	}
	for _, f := range res.Msg.Type.Fields {
		if f.Id == "f_decided_by" {
			if f.Type != kernelv1.FieldType_FIELD_TYPE_PRINCIPAL || f.WritableBy != kernelv1.FieldWriter_FIELD_WRITER_KERNEL {
				t.Errorf("f_decided_by = %v, want PRINCIPAL, writable by the kernel", f)
			}
			return
		}
	}
	t.Errorf("action_approval@6 has no f_decided_by")
}

func TestDecidedByAPI_AnExApproverReadsWhatTheyDecided(t *testing.T) {
	for _, c := range []struct {
		to string
		f  map[string]any
	}{
		{"approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"}},
		{"refused", map[string]any{"f_reason": "not this month"}},
	} {
		t.Run(c.to, func(t *testing.T) {
			word := "dbword" + newID()[:8]
			dbRole(t, "hana", true)
			dbRole(t, "ana", true)
			name := dbAsk(t, word)
			if err := dbMove(t, "hana", name, c.to, c.f); err != nil {
				t.Fatalf("hana, an approver, moves it to %s: %v", c.to, err)
			}
			it, err := dbAs("sam").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
			if err != nil || it.Msg.Item.Fields.AsMap()["f_decided_by"] != "user:db-hana" {
				t.Fatalf("sam reads f_decided_by %v (err %v), want user:db-hana", it.Msg.GetItem().GetFields().AsMap()["f_decided_by"], err)
			}

			dbRole(t, "hana", false)
			if got := dbReads(t, "hana", name, word); !slices.Equal(got, dbAll) {
				t.Errorf("hana, who decided and lost approver, finds it on %v; want %v", got, dbAll)
			}
			if got := dbReads(t, "ana", name, word); !slices.Equal(got, dbAll) {
				t.Errorf("ana, an approver, finds it on %v; want %v", got, dbAll)
			}
			if got := dbReads(t, "bob", name, word); len(got) > 0 {
				t.Errorf("bob, never an approver, finds it on %v; want nothing", got)
			}
		})
	}
}

// "Not yet" records nobody: dana, who said it and then lost the role,
// reads nothing.
func TestDecidedByAPI_NotYetRecordsNobody(t *testing.T) {
	word := "dbword" + newID()[:8]
	dbRole(t, "dana", true)
	name := dbAsk(t, word)
	if err := dbMove(t, "dana", name, "pending", map[string]any{"f_note": "ask me Monday"}); err != nil {
		t.Fatalf("dana says not yet: %v", err)
	}
	it, err := dbAs("sam").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	if err != nil {
		t.Fatalf("sam reads the approval: %v", err)
	}
	if v, ok := it.Msg.Item.Fields.AsMap()["f_decided_by"]; ok {
		t.Errorf("after Not yet, f_decided_by = %v; want unset", v)
	}
	dbRole(t, "dana", false)
	if got := dbReads(t, "dana", name, word); len(got) > 0 {
		t.Errorf("dana, who said Not yet and lost approver, finds it on %v; want nothing", got)
	}
}

// Nobody names the decider: not the asker on create, not the approver in
// the move.
func TestDecidedByAPI_NobodyWritesTheDecider(t *testing.T) {
	_, err := dbAs("sam").CreateItem(testCtx(t), connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: dbApprovalV6,
		Fields: fields(t, map[string]any{"f_action": "refund", "f_target": "order 42", "f_amount": "500", "f_decided_by": "user:db-bob"})}))
	apiError(t, "sam names bob the decider on create", err, connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")

	dbRole(t, "ana", true)
	name := dbAsk(t, "dbword"+newID()[:8])
	err = dbMove(t, "ana", name, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500",
		"f_decided_by": "user:db-bob"})
	apiError(t, "ana approves naming bob the decider", err, connect.CodePermissionDenied, "FIELD_NOT_WRITABLE")
	_, err = dbAs("bob").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	notFound(t, "bob reads it", err)
}
