// The server over stdio against a real kernel: the ori-mcp binary, built
// once, started as Claude Code starts it (a child process, JSON-RPC a line
// on stdin and stdout), talking to a real API (httptest) over a real
// Postgres (testcontainers) with the repository's Types.
//
// Who is here: ana and sam, each with the assistant (agent:assistant)
// granted read, create and transition:*; bob, an approver; triage-bot, an
// agent with its own token acting for ana.
package askmcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/testdb"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

var (
	pool   *pgxpool.Pool
	srv    *httptest.Server
	binary string
)

const ns = "acme"

var tokens = []devtoken.Token{
	{Name: "ana", Token: "tok-ana", Principal: "user:ana", Namespace: ns},
	{Name: "sam", Token: "tok-sam", Principal: "user:sam", Namespace: ns},
	{Name: "bob", Token: "tok-bob", Principal: "user:bob", Namespace: ns},
	{Name: "bot", Token: "tok-bot", Principal: "agent:triage-bot", Namespace: ns},
}

var askPowers = []string{"read", "create", "transition:*"}

var grants = []devtoken.Grant{
	{Agent: "agent:assistant", User: "user:ana", Namespace: ns, Scopes: []string{"namespaces/acme"}, Powers: askPowers},
	{Agent: "agent:assistant", User: "user:sam", Namespace: ns, Scopes: []string{"namespaces/acme"}, Powers: askPowers},
	{Agent: "agent:triage-bot", User: "user:ana", Namespace: ns, Scopes: []string{"namespaces/acme"}, Powers: askPowers},
}

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "ori-mcp")
	if err != nil {
		log.Printf("temp dir: %v", err)
		return 1
	}
	defer os.RemoveAll(dir)
	binary = filepath.Join(dir, "ori-mcp")
	if out, err := exec.Command("go", "build", "-o", binary, "../../../cmd/ori-mcp").CombinedOutput(); err != nil {
		log.Printf("build ori-mcp: %v\n%s", err, out)
		return 1
	}
	p, stop, err := testdb.Start(ctx)
	if err != nil {
		log.Printf("start database: %v", err)
		return 1
	}
	defer stop()
	pool = p
	k := itemservice.New(pool)
	if err := k.EnsureNamespace(ctx, ns); err != nil {
		log.Printf("ensure namespace: %v", err)
		return 1
	}
	types, err := typedef.ParseDir("../../../types")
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
	srv = httptest.NewServer(mux) // plain HTTP: the binary needs no test certificate
	defer srv.Close()
	return m.Run()
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// asUser is a plain API client calling as a person (or an agent's token).
func asUser(token string) kernelv1connect.ItemServiceClient {
	return kernelv1connect.NewItemServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON(),
		connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Bearer "+token)
				return next(ctx, req)
			}
		})))
}

func move(t *testing.T, token, name, to string, f map[string]any) {
	t.Helper()
	if err := moveAs(token, name, to, f); err != nil {
		t.Fatalf("%s moves %s to %s: %v", token, name, to, err)
	}
}

// moveErr is ana's move, for a goroutine (which may not call t.Fatal).
func moveErr(name, to string, f map[string]any) error { return moveAs("tok-ana", name, to, f) }

func moveAs(token, name, to string, f map[string]any) error {
	r := &kernelv1.TransitionItemRequest{Name: name, RequestId: "req-" + uuid.NewString(), ToState: to}
	if f != nil {
		s, err := structpb.NewStruct(f)
		if err != nil {
			return err
		}
		r.Fields = s
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := asUser(token).TransitionItem(ctx, connect.NewRequest(r))
	return err
}

// get reads an Item as bob, who sees everything in acme.
func get(t *testing.T, name string) *kernelv1.Item {
	t.Helper()
	res, err := asUser("tok-bob").GetItem(testCtx(t), connect.NewRequest(&kernelv1.GetItemRequest{Name: name}))
	if err != nil {
		t.Fatalf("GetItem %s: %v", name, err)
	}
	return res.Msg.Item
}

// --- An MCP client over the binary's stdio ---

type mcp struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     io.WriteCloser
	lines  chan string
	stderr *strings.Builder
	next   int
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// toolResult is a tools/call result.
type toolResult struct {
	IsError    bool             `json:"isError"`
	Content    []map[string]any `json:"content"`
	Structured map[string]any   `json:"structuredContent"`
}

func (r toolResult) text() string {
	var b strings.Builder
	for _, c := range r.Content {
		if s, ok := c["text"].(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

// startAs starts ori-mcp for the user whose token the file holds, with
// extra environment (KEY=VALUE).
func startAs(t *testing.T, token string, extra ...string) *mcp {
	t.Helper()
	f := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(f, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append([]string{"ORI_URL=" + srv.URL, "ORI_NAMESPACE=" + ns, "ORI_AGENT=agent:assistant",
		"ORI_TOKEN_FILE=" + f, "PATH=" + os.Getenv("PATH")}, extra...)
	return startWith(t, env)
}

func startWith(t *testing.T, env []string) *mcp {
	t.Helper()
	cmd := exec.Command(binary)
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start ori-mcp: %v", err)
	}
	m := &mcp{t: t, cmd: cmd, in: in, lines: make(chan string, 16), stderr: &stderr}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			m.lines <- sc.Text()
		}
		close(m.lines)
	}()
	t.Cleanup(m.stop)
	return m
}

func (m *mcp) stop() {
	m.in.Close()
	done := make(chan struct{})
	go func() { m.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		m.cmd.Process.Kill()
		<-done
	}
}

func (m *mcp) send(msg map[string]any) {
	m.t.Helper()
	msg["jsonrpc"] = "2.0"
	data, err := json.Marshal(msg)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := m.in.Write(append(data, '\n')); err != nil {
		m.t.Fatalf("write to ori-mcp: %v (stderr: %s)", err, m.stderr)
	}
}

// call sends a request and waits for its answer (notifications the server
// sends meanwhile are skipped).
func (m *mcp) call(method string, params any) (json.RawMessage, *rpcError) {
	m.t.Helper()
	m.next++
	id := m.next
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	m.send(msg)
	deadline := time.After(80 * time.Second)
	for {
		select {
		case line, ok := <-m.lines:
			if !ok {
				m.t.Fatalf("%s: ori-mcp closed its output (stderr: %s)", method, m.stderr)
			}
			var res struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if err := json.Unmarshal([]byte(line), &res); err != nil {
				m.t.Fatalf("%s: not JSON on stdout: %q", method, line)
			}
			if res.ID == nil || *res.ID != id {
				continue
			}
			return res.Result, res.Error
		case <-deadline:
			m.t.Fatalf("%s: no answer (stderr: %s)", method, m.stderr)
		}
	}
}

const clientVersion = "2025-11-25" // what Claude Code 2.1.334 sends to initialize

func (m *mcp) initialize() map[string]any {
	m.t.Helper()
	res, rerr := m.call("initialize", map[string]any{"protocolVersion": clientVersion,
		"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "0"}})
	if rerr != nil {
		m.t.Fatalf("initialize: %+v", rerr)
	}
	m.send(map[string]any{"method": "notifications/initialized"})
	var out map[string]any
	if err := json.Unmarshal(res, &out); err != nil {
		m.t.Fatalf("initialize result: %v", err)
	}
	return out
}

func (m *mcp) tool(name string, args map[string]any) toolResult {
	m.t.Helper()
	res, rerr := m.call("tools/call", map[string]any{"name": name, "arguments": args})
	if rerr != nil {
		m.t.Fatalf("tools/call %s: %+v", name, rerr)
	}
	var tr toolResult
	if err := json.Unmarshal(res, &tr); err != nil {
		m.t.Fatalf("tools/call %s result: %v", name, err)
	}
	return tr
}

// ok fails unless the call succeeded, and returns its structured content.
func ok(t *testing.T, what string, r toolResult) map[string]any {
	t.Helper()
	if r.IsError {
		t.Fatalf("%s: isError: %s", what, r.text())
	}
	if r.Structured == nil {
		t.Fatalf("%s: no structuredContent (%s)", what, r.text())
	}
	return r.Structured
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func fmtAny(v any) string { return fmt.Sprint(v) }
