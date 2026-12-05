// The kernel side of "Ask a person", step 2: the client against a real
// kernel. A real server (httptest, HTTP/2) over a real Postgres
// (testcontainers), the repository's Types, and generated clients, as an
// agent's worker would call it.
//
// Who is here: triage-bot, an agent with its own token, acting for ana; ana,
// whom it asks (and the person it works for); bob, an approver.
package askperson_test

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/structpb"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/internal/api"
	"github.com/francoisnyc/work-kernel/internal/devtoken"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/testdb"
	"github.com/francoisnyc/work-kernel/internal/typedef"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

var (
	pool *pgxpool.Pool
	k    *itemservice.Service
	srv  *httptest.Server
)

const ns = "acme"

var tokens = []devtoken.Token{
	{Name: "ana", Token: "tok-ana", Principal: "user:ana", Namespace: ns},
	{Name: "bob", Token: "tok-bob", Principal: "user:bob", Namespace: ns},
	{Name: "bot", Token: "tok-bot", Principal: "agent:triage-bot", Namespace: ns},
}

var grants = []devtoken.Grant{
	{Agent: "agent:triage-bot", User: "user:ana", Namespace: ns, Scopes: []string{"namespaces/acme"},
		Powers: []string{"read", "create", "edit_fields", "transition:*"}},
}

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	ctx := context.Background()
	p, stop, err := testdb.Start(ctx)
	if err != nil {
		log.Printf("start database: %v", err)
		return 1
	}
	defer stop()
	pool = p
	k = itemservice.New(pool)
	if err := k.EnsureNamespace(ctx, ns); err != nil {
		log.Printf("ensure namespace: %v", err)
		return 1
	}
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		log.Printf("parse types: %v", err)
		return 1
	}
	for _, ty := range types {
		if err := k.RegisterType(ctx, ty); err != nil {
			log.Printf("register %s v%d: %v", ty.ID, ty.Version, err)
			return 1
		}
	}
	if _, err := pool.Exec(ctx,
		`insert into principal_roles (namespace_id, principal, role) values ('acme', 'user:bob', 'approver')`); err != nil {
		log.Printf("grant role: %v", err)
		return 1
	}
	path, handler := api.NewHandler(k, api.Options{Tokens: tokens, Grants: grants})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv = httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	return m.Run()
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// asUser is a plain client calling as a user (a person in the Inbox).
func asUser(token string) kernelv1connect.ItemServiceClient {
	return kernelv1connect.NewItemServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON(),
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+token)
				return next(ctx, req)
			}
		})))
}

// startSession starts triage-bot's session acting for ana, as the worker's
// setup does once (its ID then lives in the worker's config).
func startSession(t *testing.T) string {
	t.Helper()
	res, err := asUser("tok-bot").StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", ActingFor: "user:ana", Scopes: []string{"namespaces/acme"},
		Powers: []string{"read", "create", "transition:*"},
	}))
	if err != nil {
		t.Fatalf("StartAgentSession: %v", err)
	}
	return res.Msg.Session.Id
}

// botClient is the package's client, as the worker builds it: Dial with
// the agent's token and the session's ID.
func botClient(t *testing.T, session string) *askperson.Client {
	t.Helper()
	kc := askperson.Dial(srv.Client(), srv.URL, "tok-bot", session, connect.WithProtoJSON())
	if kc == nil {
		t.Fatal("Dial returned no client")
	}
	return askperson.New(kc, ns)
}

func key() string { return "wf-" + uuid.NewString()[:8] }

func question() askperson.Question {
	return askperson.Question{Text: "Refund order 42 in full?", Context: "The customer reports damage.",
		Choices: []string{"yes", "no"}, Recommended: "yes", To: "user:ana"}
}

func approval() askperson.Approval {
	return askperson.Approval{Action: "refund", Target: "order 42", Amount: 5000, Why: "damaged on arrival"}
}

func move(t *testing.T, c kernelv1connect.ItemServiceClient, name, to string, f map[string]any) error {
	t.Helper()
	r := &kernelv1.TransitionItemRequest{Name: name, RequestId: "req-" + uuid.NewString(), ToState: to}
	if f != nil {
		s, err := structpb.NewStruct(f)
		if err != nil {
			t.Fatalf("fields %v: %v", f, err)
		}
		r.Fields = s
	}
	_, err := c.TransitionItem(testCtx(t), connect.NewRequest(r))
	return err
}

func state(t *testing.T, name string) string {
	t.Helper()
	res, err := asUser("tok-ana").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	if err != nil {
		t.Fatalf("GetItem %s: %v", name, err)
	}
	return res.Msg.Item.State
}

// expire makes the timer's move, as the kernel's workflow does when the
// Type's time is up.
func expire(t *testing.T, name, typeID, from string) {
	t.Helper()
	id, err := uuid.Parse(name[strings.LastIndex(name, "/")+1:])
	if err != nil {
		t.Fatalf("item name %q: %v", name, err)
	}
	it, err := k.Get(testCtx(t), item.Principal{Actor: "user:ana", Namespace: ns}, id)
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	if _, err := k.Internal().Transition(testCtx(t), itemservice.TransitionRequest{
		IdempotencyKey: "timer-" + uuid.NewString(), Principal: item.Principal{Actor: "system:timer", Namespace: ns},
		ItemID: id, ToState: "expired",
		Attribution: item.Attribution{OriginatingHook: fmt.Sprintf("timer:%s@v%d:%s", typeID, it.TypeVersion, from),
			CausationID: fmt.Sprintf("%s:%d", id, it.ItemSeq), Hop: 1},
	}); err != nil {
		t.Fatalf("the timer's move: %v", err)
	}
}
