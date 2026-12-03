// Tests for private asks, over the API (the owner's answers at Phase A,
// 2026-12-03, as the coordinator relayed them): a question@4 is read by
// whoever asked and the person asked. Anyone else is answered NOT_FOUND,
// byte for byte as for an Item that does not exist, and finds it in no
// search, list or count. No contract change: the codes are the API's own.
package api_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

const paQuestionV4 = "namespaces/acme/types/question/versions/4"

var paTokens = []devtoken.Token{
	{Name: "ana", Token: "tok-pa-ana", Principal: "user:pa-ana", Namespace: "acme"},
	{Name: "lea", Token: "tok-pa-lea", Principal: "user:pa-lea", Namespace: "acme"},
	{Name: "sam", Token: "tok-pa-sam", Principal: "user:pa-sam", Namespace: "acme"},
}

var (
	paOnce sync.Once
	paSrv  *httptest.Server
)

func paAs(token string) kernelv1connect.ItemServiceClient {
	paOnce.Do(func() {
		path, handler := api.NewHandler(watched, api.Options{Tokens: paTokens, SearchWait: searchWait})
		mux := http.NewServeMux()
		mux.Handle(path, handler)
		paSrv = httptest.NewUnstartedServer(mux)
		paSrv.EnableHTTP2 = true
		paSrv.StartTLS()
	})
	return kernelv1connect.NewItemServiceClient(paSrv.Client(), paSrv.URL, connect.WithProtoJSON(), bearer(token))
}

func TestPrivateAskAPI_AnOutsiderIsToldNotFoundAndFindsNothing(t *testing.T) {
	ctx := testCtx(t)
	word := "paword" + newID()[:8]
	q, err := paAs("tok-pa-ana").CreateItem(ctx, connect.NewRequest(&kernelv1.CreateItemRequest{
		Parent: "namespaces/acme", RequestId: newID(), Type: paQuestionV4,
		Fields: fields(t, map[string]any{"f_question": "Ship " + word + " tonight?", "f_to": "user:pa-lea"})}))
	if err != nil {
		t.Fatalf("ana asks lea: %v", err)
	}
	name := q.Msg.Item.Name
	sam := paAs("tok-pa-sam")

	_, err = sam.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	notFound(t, "sam reads ana's question to lea", err)
	_, err = sam.ListItemEvents(ctx, connect.NewRequest(&kernelv1.ListItemEventsRequest{Parent: name}))
	notFound(t, "sam reads its history", err)
	_, err = sam.UpdateItem(ctx, connect.NewRequest(&kernelv1.UpdateItemRequest{Name: name, RequestId: newID(),
		Fields: fields(t, map[string]any{"f_answer": "planted"})}))
	notFound(t, "sam plants an answer", err)
	_, err = sam.TransitionItem(ctx, connect.NewRequest(&kernelv1.TransitionItemRequest{Name: name, RequestId: newID(), ToState: "withdrawn"}))
	notFound(t, "sam withdraws it", err)

	found, err := sam.SearchItems(ctx, connect.NewRequest(&kernelv1.SearchItemsRequest{Parent: "namespaces/acme", Query: word}))
	if err != nil || len(found.Msg.Items) != 0 {
		t.Errorf("sam searches for its words: %d Items, err %v; want none", len(found.Msg.GetItems()), err)
	}
	n, err := sam.CountItems(ctx, connect.NewRequest(&kernelv1.CountItemsRequest{Parent: "namespaces/acme", Query: word}))
	if err != nil || n.Msg.Count != 0 || n.Msg.Capped {
		t.Errorf("sam counts its words: %d (capped %v), err %v; want 0", n.Msg.GetCount(), n.Msg.GetCapped(), err)
	}

	// The two people it concerns read it, find it and count it.
	for _, tok := range []string{"tok-pa-ana", "tok-pa-lea"} {
		c := paAs(tok)
		if _, err := c.GetItem(ctx, connect.NewRequest(&kernelv1.GetItemRequest{Name: name})); err != nil {
			t.Errorf("%s reads the question: %v", tok, err)
		}
		found, err := c.SearchItems(ctx, connect.NewRequest(&kernelv1.SearchItemsRequest{Parent: "namespaces/acme", Query: word}))
		if err != nil || len(found.Msg.Items) != 1 {
			t.Errorf("%s searches for its words: %d Items, err %v; want 1", tok, len(found.Msg.GetItems()), err)
		}
		n, err := c.CountItems(ctx, connect.NewRequest(&kernelv1.CountItemsRequest{Parent: "namespaces/acme", Query: word}))
		if err != nil || n.Msg.Count != 1 {
			t.Errorf("%s counts its words: %d, err %v; want 1", tok, n.Msg.GetCount(), err)
		}
	}
}
