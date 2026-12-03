// Tests for private asks (the owner's answers at Phase A, 2026-12-03, as
// the coordinator relayed them): policy.Reads, the pure form of a Type
// version's readers.
//
//	readers: [creator, 'field:f_to']     a question
//	readers: [creator, 'role:approver']  an approval
//
// creator is judged for the principal as a whole: the person an agent
// acted for reads the Item, and so do that person's agents; a service
// reads what it created. field: and role: match people only (a user
// acting as themselves): an agent reads a private Item only as part of
// its creator, whatever it holds and whoever it acts for.
package policy_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func readersType(readers ...string) *typedef.Type {
	return &typedef.Type{ID: "rq", Version: 1, Readers: readers}
}

func TestReads(t *testing.T) {
	var (
		question = readersType("creator", "field:f_to")
		approval = readersType("creator", "role:approver")
		watched  = readersType("field:f_watchers")
		open     = readersType()

		user  = func(id string) item.Principal { return item.Principal{Actor: "user:" + id} }
		agent = func(a, forUser string) item.Principal {
			p := item.Principal{Actor: "agent:" + a, AgentSession: "s"}
			if forUser != "" {
				p.OnBehalfOf = "user:" + forUser
			}
			return p
		}
		service = func(id string) item.Principal { return item.Principal{Actor: "service:" + id} }

		// Asked by triage-bot for ana, of lea.
		byBotForAna = item.Item{CreatedBy: "agent:triage-bot", CreatedOnBehalfOf: "user:ana",
			Fields: map[string]any{"f_to": "user:lea"}}
		// Asked by ana herself, of lea.
		byAna = item.Item{CreatedBy: "user:ana", Fields: map[string]any{"f_to": "user:lea"}}
		// Asked by the service, of lea.
		byWorker = item.Item{CreatedBy: "service:ask-worker", Fields: map[string]any{"f_to": "user:lea"}}
		// Asked of an agent, and of a service: a principal field may hold either.
		ofAgent   = item.Item{CreatedBy: "user:ana", Fields: map[string]any{"f_to": "agent:assistant"}}
		ofService = item.Item{CreatedBy: "user:ana", Fields: map[string]any{"f_to": "service:other-worker"}}
		// Nobody asked yet.
		ofNobody = item.Item{CreatedBy: "user:ana", Fields: map[string]any{}}
		// Several watchers.
		several = item.Item{CreatedBy: "user:ana", Fields: map[string]any{"f_watchers": []any{"user:lea", "user:sam"}}}
	)
	approver := []string{"approver"}
	cases := []struct {
		name  string
		ty    *typedef.Type
		p     item.Principal
		roles []string
		it    item.Item
		want  bool
	}{
		// --- Negative first: who does not read ---
		{"a colleague, a question", question, user("sam"), nil, byBotForAna, false},
		{"an approver, a question he is not asked", question, user("bob"), approver, byBotForAna, false},
		{"a colleague's assistant, a question", question, agent("assistant", "sam"), nil, byBotForAna, false},
		{"the assistant of the person asked (field: matches people only)", question, agent("assistant", "lea"), nil, byBotForAna, false},
		{"the asking agent acting for someone else", question, agent("triage-bot", "sam"), nil, byBotForAna, false},
		{"the asking agent acting for nobody", question, agent("triage-bot", ""), nil, byBotForAna, false},
		{"another service, a question the service asked", question, service("other-worker"), nil, byWorker, false},
		{"a service, a question a person asked", question, service("ask-worker"), nil, byAna, false},
		{"a service the question is asked of (field: matches people only)", question, service("other-worker"), nil, ofService, false},
		{"an agent the question is asked of, acting for someone", question, agent("assistant", "sam"), nil, ofAgent, false},
		{"an agent the question is asked of, acting for nobody", question, agent("assistant", ""), nil, ofAgent, false},
		{"the person whose process the service runs is not its creator", question, user("ana"), nil, byWorker, false},
		{"a question asked of nobody, a colleague", question, user("sam"), nil, ofNobody, false},
		{"a customer", question, item.Principal{Actor: "customer:c1"}, nil, byBotForAna, false},
		{"an agent acting for a customer", question, item.Principal{Actor: "agent:portal", OnBehalfOf: "customer:c1", AgentSession: "s"}, nil, byBotForAna, false},
		{"a colleague, an approval", approval, user("sam"), nil, byBotForAna, false},
		{"the person a question would name, an approval", approval, user("lea"), nil, byBotForAna, false},
		{"a holder of another role, an approval", approval, user("sam"), []string{"auditor"}, byBotForAna, false},
		{"an approver's assistant (role: matches people only)", approval, agent("assistant", "bob"), nil, byBotForAna, false},
		{"an agent that holds approver itself, for a colleague", approval, agent("assistant", "sam"), approver, byBotForAna, false},
		{"an agent that holds approver itself, for nobody", approval, agent("assistant", ""), approver, byBotForAna, false},
		{"a service the table says holds approver", approval, service("other-worker"), approver, byBotForAna, false},
		{"someone not among the watchers", watched, user("bob"), nil, several, false},
		{"the creator, where readers does not name creator", watched, user("ana"), nil, several, false},

		// --- Who reads ---
		{"the person the agent asked for", question, user("ana"), nil, byBotForAna, true},
		{"the asking agent, for that person", question, agent("triage-bot", "ana"), nil, byBotForAna, true},
		{"another agent of that person (creator as a whole)", question, agent("assistant", "ana"), nil, byBotForAna, true},
		{"the person asked", question, user("lea"), nil, byBotForAna, true},
		{"the person who asked herself", question, user("ana"), nil, byAna, true},
		{"her agent, a question she asked herself", question, agent("assistant", "ana"), nil, byAna, true},
		{"the service that asked", question, service("ask-worker"), nil, byWorker, true},
		{"the person the service asked", question, user("lea"), nil, byWorker, true},
		{"the requester, an approval (they read the decision)", approval, user("ana"), nil, byBotForAna, true},
		{"the asking agent, an approval", approval, agent("triage-bot", "ana"), nil, byBotForAna, true},
		{"an approver, an approval", approval, user("bob"), approver, byBotForAna, true},
		{"an approver with other roles too", approval, user("bob"), []string{"auditor", "approver"}, byBotForAna, true},
		{"the service that asked, an approval", approval, service("ask-worker"), nil, byWorker, true},
		{"an approver, the service's approval", approval, user("bob"), approver, byWorker, true},
		{"one of several watchers", watched, user("sam"), nil, several, true},

		// --- A Type without the key: everyone who reads its scope ---
		{"no readers: a colleague", open, user("sam"), nil, byBotForAna, true},
		{"no readers: a colleague's assistant", open, agent("assistant", "sam"), nil, byBotForAna, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := policy.Reads(c.p, c.roles, c.it, c.ty); got != c.want {
				t.Errorf("Reads = %v, want %v", got, c.want)
			}
		})
	}
}

// The rules as the SQL reads them: one row per entry of each Type version
// that has the key, and none for the others.
func TestReaderRulesOf(t *testing.T) {
	q := readersType("creator", "field:f_to")
	a := &typedef.Type{ID: "ra", Version: 4, Readers: []string{"creator", "role:approver"}}
	plain := &typedef.Type{ID: "plain", Version: 1}
	r := policy.ReaderRulesOf([]*typedef.Type{q, plain, a})
	type row struct {
		ty      string
		version int32
		kind    string
		value   string
	}
	var got []row
	for i := range r.Types {
		got = append(got, row{r.Types[i], r.Versions[i], r.Kinds[i], r.Values[i]})
	}
	want := []row{{"rq", 1, "creator", ""}, {"rq", 1, "field", "f_to"}, {"ra", 4, "creator", ""}, {"ra", 4, "role", "approver"}}
	if len(got) != len(want) {
		t.Fatalf("rules = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("rule %d = %v, want %v", i, got[i], want[i])
		}
	}
}
