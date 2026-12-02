// Tests for "Ask a person", step 3: the MCP server (the owner's answers at
// Phase A, 2026-12-02).
//
//   - Four tools: ask_person{question, context?, choices?, recommended?,
//     to?} (to defaults to the user), request_approval{action, target,
//     amount, why?}, check_answer{item, wait_seconds 0..50} and
//     withdraw{item}. An ask returns at once: {item, outcome: waiting}.
//   - check_answer and withdraw touch only what this assistant asked for
//     this user (ListChanges mine); anything else is NOT_FOUND.
//   - Results come only from the kernel's answers (policy.Project), with
//     structuredContent: item, outcome (waiting, answered, approved,
//     refused, not_yet, expired, withdrawn) and, by outcome, answer,
//     approved_target, approved_amount, note, reason.
//   - The key is mcp:<instance>:<sha256(tool + canonical args)>; a withdraw
//     uses the ask's key plus :withdraw.
//   - Sign-in: ORI_TOKEN_FILE, the exchange at start, the session token in
//     memory only, a new exchange once on UNAUTHENTICATED or
//     SESSION_INVALID.
//   - Transport: stdio. initialize at 2025-11-25 (Claude Code 2.1.334 sends
//     server/discover first, for 2026-07-28, and falls back to initialize
//     when it is refused). MCP tasks: Later, unless verified end to end.
//
// Acceptance, negative first:
//
//  1. Nothing answers or decides: the four tools only.
//  2. Someone else's ask is NOT_FOUND to check_answer and withdraw.
//  3. Another user's assistant sees nothing of it.
//  4. Bad calls are refused: wait_seconds out of range, an unknown tool,
//     an ask with no question.
//  5. A token inline is refused: the process exits.
//
// And:
//
//  6. server/discover is refused, so the client falls back to initialize.
//  7. An ask returns at once; the Item is question@2 by the assistant for
//     the user, asking the user by default.
//  8. check_answer waits until someone answers; with no wait, it says
//     waiting.
//  9. An approval gives the approved values, not the proposal; "not yet"
//     and a refusal give the note and the reason.
//  10. withdraw withdraws; again, it changes nothing; after a decision, it
//     gives the decision.
//  11. A retried ask finds the same Item, in the same instance and after a
//     restart with it; another instance asks again.
//  12. A session gone is exchanged again, once.
package askmcp_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

func question() map[string]any {
	return map[string]any{"question": "Ship the hotfix tonight?", "context": "The fix is small.",
		"choices": []any{"yes", "no"}, "recommended": "yes"}
}

func approval(amount int) map[string]any {
	return map[string]any{"action": "refund", "target": "order 42", "amount": amount, "why": "Broken on arrival."}
}

// asked starts ana's server, asks, and returns the server and the Item.
func asked(t *testing.T, args map[string]any) (*mcp, string) {
	t.Helper()
	m := startAs(t, "tok-ana")
	m.initialize()
	got := ok(t, "ask_person", m.tool("ask_person", args))
	if str(got, "item") == "" {
		t.Fatalf("ask_person: no item in %v", got)
	}
	return m, str(got, "item")
}

// botAsks has triage-bot (its own token, acting for ana) ask ana.
func botAsks(t *testing.T) string {
	t.Helper()
	res, err := asUser("tok-bot").StartAgentSession(testCtx(t), connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: "namespaces/acme", ActingFor: "user:ana", Scopes: []string{"namespaces/acme"}, Powers: askPowers}))
	if err != nil {
		t.Fatalf("StartAgentSession for triage-bot: %v", err)
	}
	c := askperson.New(askperson.Dial(srv.Client(), srv.URL, "tok-bot", res.Msg.Session.Id, connect.WithProtoJSON()), ns)
	item, err := c.AskQuestion(testCtx(t), "bot-"+t.Name(), askperson.Question{Text: "Close the ticket?", To: "user:ana"})
	if err != nil {
		t.Fatalf("triage-bot asks: %v", err)
	}
	return item
}

// --- 1 to 5: negative ---

func TestServer_OffersOnlyTheFourTools(t *testing.T) {
	m := startAs(t, "tok-ana")
	m.initialize()
	res, rerr := m.call("tools/list", map[string]any{})
	if rerr != nil {
		t.Fatalf("tools/list: %+v", rerr)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		t.Fatalf("tools/list result: %v", err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
		if tl.Description == "" || tl.InputSchema["type"] != "object" {
			t.Errorf("%s: description %q, inputSchema %v; want both", tl.Name, tl.Description, tl.InputSchema)
		}
	}
	slices.Sort(names)
	if want := []string{"ask_person", "check_answer", "request_approval", "withdraw"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestServer_SomeoneElsesAsk_IsNotFound(t *testing.T) {
	bots := botAsks(t) // the same user, another agent
	m := startAs(t, "tok-ana")
	m.initialize()
	for _, tool := range []string{"check_answer", "withdraw"} {
		r := m.tool(tool, map[string]any{"item": bots})
		if !r.IsError || !strings.Contains(r.text(), "NOT_FOUND") {
			t.Errorf("%s on triage-bot's ask: isError %v, %q; want NOT_FOUND", tool, r.IsError, r.text())
		}
	}
	if got := get(t, bots).State; got != "asked" {
		t.Errorf("triage-bot's question is %s, want asked", got)
	}
}

func TestServer_AnotherUsersAssistant_SeesNothing(t *testing.T) {
	_, item := asked(t, map[string]any{"question": "Lunch at noon?", "to": "user:bob"})
	sams := startAs(t, "tok-sam")
	sams.initialize()
	for _, tool := range []string{"check_answer", "withdraw"} {
		r := sams.tool(tool, map[string]any{"item": item})
		if !r.IsError || !strings.Contains(r.text(), "NOT_FOUND") {
			t.Errorf("%s by sam's assistant: isError %v, %q; want NOT_FOUND", tool, r.IsError, r.text())
		}
		if strings.Contains(r.text(), "Lunch") {
			t.Errorf("%s by sam's assistant tells the question: %q", tool, r.text())
		}
	}
	if got := get(t, item).State; got != "asked" {
		t.Errorf("ana's question is %s, want asked", got)
	}
}

func TestServer_BadCalls_AreRefused(t *testing.T) {
	m, item := asked(t, question())
	for _, w := range []any{51, -1, "soon"} {
		r := m.tool("check_answer", map[string]any{"item": item, "wait_seconds": w})
		if !r.IsError {
			t.Errorf("check_answer wait_seconds %v: no error (%s)", w, r.text())
		}
	}
	if r := m.tool("ask_person", map[string]any{"context": "no question"}); !r.IsError {
		t.Errorf("ask_person with no question: no error (%s)", r.text())
	}
	if r := m.tool("request_approval", map[string]any{"action": "refund"}); !r.IsError {
		t.Errorf("request_approval with no target or amount: no error (%s)", r.text())
	}
	if _, rerr := m.call("tools/call", map[string]any{"name": "answer", "arguments": map[string]any{"item": item}}); rerr == nil ||
		rerr.Code != -32602 {
		t.Errorf("an unknown tool: error %+v, want -32602", rerr)
	}
	if _, rerr := m.call("no/such/method", map[string]any{}); rerr == nil || rerr.Code != -32601 {
		t.Errorf("an unknown method: error %+v, want -32601", rerr)
	}
}

func TestServer_ATokenInline_ExitsWithoutServing(t *testing.T) {
	m := startWith(t, []string{"ORI_URL=" + srv.URL, "ORI_NAMESPACE=" + ns, "ORI_AGENT=agent:assistant",
		"ORI_TOKEN=tok-ana"})
	done := make(chan error, 1)
	go func() { done <- m.cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("ori-mcp with ORI_TOKEN exited 0, want an error")
		}
		if !strings.Contains(m.stderr.String(), "ORI_TOKEN_FILE") {
			t.Errorf("stderr = %q, want it to name ORI_TOKEN_FILE", m.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Errorf("ori-mcp with ORI_TOKEN still runs")
	}
}

// --- 6 to 12 ---

func TestServer_DiscoverIsRefused_InitializeAnswers(t *testing.T) {
	m := startAs(t, "tok-ana")
	if _, rerr := m.call("server/discover", map[string]any{}); rerr == nil || rerr.Code != -32601 {
		t.Errorf("server/discover: error %+v, want -32601 (the client falls back to initialize)", rerr)
	}
	init := m.initialize()
	if init["protocolVersion"] != clientVersion {
		t.Errorf("protocolVersion = %v, want %s", init["protocolVersion"], clientVersion)
	}
	caps, _ := init["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Errorf("capabilities = %v, want tools", caps)
	}
	if info, _ := init["serverInfo"].(map[string]any); info["name"] != "ori-mcp" {
		t.Errorf("serverInfo = %v, want name ori-mcp", init["serverInfo"])
	}
	// A version it does not know: it answers with the one it speaks.
	m2 := startAs(t, "tok-ana")
	res, rerr := m2.call("initialize", map[string]any{"protocolVersion": "2099-01-01", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "0"}})
	var out map[string]any
	if rerr != nil || json.Unmarshal(res, &out) != nil || out["protocolVersion"] != clientVersion {
		t.Errorf("initialize 2099-01-01: %s, %+v; want protocolVersion %s", res, rerr, clientVersion)
	}
}

func TestServer_AskPerson_ReturnsAtOnce_AsksTheUser(t *testing.T) {
	start := time.Now()
	_, item := asked(t, question())
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("ask_person took %s, want it at once", d)
	}
	it := get(t, item)
	if it.Type != "namespaces/acme/types/question/versions/2" || it.State != "asked" {
		t.Errorf("Item %s is %s in %s, want question@2, asked", item, it.Type, it.State)
	}
	if it.Creator != "agent:assistant" || it.CreatorOnBehalfOf != "user:ana" {
		t.Errorf("created by %s for %s, want agent:assistant for user:ana", it.Creator, it.CreatorOnBehalfOf)
	}
	f := it.Fields.AsMap()
	if f["f_to"] != "user:ana" || f["f_question"] != "Ship the hotfix tonight?" {
		t.Errorf("fields = %v, want the question, asking user:ana", f)
	}
}

func TestServer_CheckAnswer_WaitsForTheAnswer(t *testing.T) {
	m, item := asked(t, question())
	if got := ok(t, "check_answer, no wait", m.tool("check_answer", map[string]any{"item": item})); got["outcome"] != "waiting" {
		t.Errorf("check_answer with no wait = %v, want waiting", got)
	}
	answered := make(chan error, 1)
	go func() { // t.Fatal belongs to the test's goroutine: this one only reports
		time.Sleep(2 * time.Second)
		answered <- moveErr(item, "answered", map[string]any{"f_answer": "no"})
	}()
	start := time.Now()
	got := ok(t, "check_answer, wait 30", m.tool("check_answer", map[string]any{"item": item, "wait_seconds": 30}))
	if got["outcome"] != "answered" || got["answer"] != "no" || str(got, "item") != item {
		t.Errorf("check_answer = %v, want answered no", got)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("check_answer took %s: it should return once ana answers", d)
	}
	if err := <-answered; err != nil {
		t.Errorf("ana answers: %v", err)
	}
}

func TestServer_RequestApproval_GivesTheApprovedValues(t *testing.T) {
	m := startAs(t, "tok-ana")
	m.initialize()
	item := str(ok(t, "request_approval", m.tool("request_approval", approval(5000))), "item")
	if it := get(t, item); it.Type != "namespaces/acme/types/action_approval/versions/2" {
		t.Errorf("Item type %s, want action_approval@2", it.Type)
	}
	move(t, "tok-bob", item, "approved", map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"})
	got := ok(t, "check_answer", m.tool("check_answer", map[string]any{"item": item}))
	if got["outcome"] != "approved" || got["approved_target"] != "order 42" || fmtAny(got["approved_amount"]) != "500" {
		t.Errorf("check_answer = %v, want approved, order 42, 500 (not the proposed 5000)", got)
	}
}

func TestServer_NotYetThenRefused_GiveTheNoteAndTheReason(t *testing.T) {
	m := startAs(t, "tok-ana")
	m.initialize()
	item := str(ok(t, "request_approval", m.tool("request_approval", approval(70))), "item")
	move(t, "tok-bob", item, "pending", map[string]any{"f_note": "after the audit"})
	if got := ok(t, "check_answer", m.tool("check_answer", map[string]any{"item": item})); got["outcome"] != "not_yet" ||
		got["note"] != "after the audit" {
		t.Errorf("after Not yet: %v, want not_yet with the note", got)
	}
	move(t, "tok-bob", item, "refused", map[string]any{"f_reason": "over budget"})
	if got := ok(t, "check_answer", m.tool("check_answer", map[string]any{"item": item})); got["outcome"] != "refused" ||
		got["reason"] != "over budget" {
		t.Errorf("after Refuse: %v, want refused with the reason", got)
	}
}

func TestServer_Withdraw(t *testing.T) {
	m, item := asked(t, question())
	if got := ok(t, "withdraw", m.tool("withdraw", map[string]any{"item": item})); got["outcome"] != "withdrawn" {
		t.Errorf("withdraw = %v, want withdrawn", got)
	}
	if got := get(t, item).State; got != "withdrawn" {
		t.Errorf("Item is %s, want withdrawn", got)
	}
	if got := ok(t, "withdraw again", m.tool("withdraw", map[string]any{"item": item})); got["outcome"] != "withdrawn" {
		t.Errorf("withdraw again = %v, want withdrawn", got)
	}
	// Decided first: withdraw gives the decision, and changes nothing.
	other := str(ok(t, "ask_person", m.tool("ask_person", map[string]any{"question": "Deploy Friday?"})), "item")
	move(t, "tok-ana", other, "answered", map[string]any{"f_answer": "no"})
	if got := ok(t, "withdraw after the answer", m.tool("withdraw", map[string]any{"item": other})); got["outcome"] != "answered" ||
		got["answer"] != "no" {
		t.Errorf("withdraw after the answer = %v, want answered no", got)
	}
	if got := get(t, other).State; got != "answered" {
		t.Errorf("answered question is %s after withdraw", got)
	}
}

func TestServer_ARetriedAsk_FindsTheSameItem(t *testing.T) {
	inst := "ORI_MCP_INSTANCE=laptop-" + t.Name()
	m := startAs(t, "tok-ana", inst)
	m.initialize()
	args := map[string]any{"question": "Rename the repo?", "choices": []any{"yes", "no"}}
	first := str(ok(t, "ask", m.tool("ask_person", args)), "item")
	if again := str(ok(t, "ask again", m.tool("ask_person", args)), "item"); again != first {
		t.Errorf("the same ask again: %s, want %s", again, first)
	}
	if other := str(ok(t, "another ask", m.tool("ask_person", map[string]any{"question": "Rename the repo today?"})), "item"); other == first {
		t.Errorf("another question found the first Item")
	}
	m.stop()
	restarted := startAs(t, "tok-ana", inst)
	restarted.initialize()
	if again := str(ok(t, "ask after a restart", restarted.tool("ask_person", args)), "item"); again != first {
		t.Errorf("the same ask after a restart (same instance): %s, want %s", again, first)
	}
	fresh := startAs(t, "tok-ana", "ORI_MCP_INSTANCE=elsewhere-"+t.Name())
	fresh.initialize()
	if again := str(ok(t, "ask from another instance", fresh.tool("ask_person", args)), "item"); again == first {
		t.Errorf("another instance found the first Item: it should ask again")
	}
}

func TestServer_ASessionGone_IsExchangedAgain(t *testing.T) {
	m, item := asked(t, question())
	// The kernel forgets every session of the assistant for ana.
	if _, err := pool.Exec(testCtx(t), `delete from agent_sessions where agent = 'agent:assistant' and on_behalf_of = 'user:ana'`); err != nil {
		t.Fatalf("forget the sessions: %v", err)
	}
	if got := ok(t, "check_answer after the session went", m.tool("check_answer", map[string]any{"item": item})); got["outcome"] != "waiting" {
		t.Errorf("check_answer = %v, want waiting", got)
	}
	var n int
	if err := pool.QueryRow(testCtx(t), `select count(*) from agent_sessions where agent = 'agent:assistant'
		and on_behalf_of = 'user:ana' and started_by = 'user'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d exchanged sessions after the call, want 1 (one new exchange)", n)
	}
}
