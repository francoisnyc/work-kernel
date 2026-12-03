// Tests for "Ask a person", step 4: a service (service:<id>) in the
// dev-token file. It signs in with its token alone: no grant, no session.
// It never holds a role (as a customer never does); it may carry a
// display_name for screens, as an agent does.
package devtoken_test

import (
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/devtoken"
)

func TestParse_AService(t *testing.T) {
	toks, err := devtoken.Parse([]byte(`tokens:
  - {name: ask-worker, token: dev-ask-worker, principal: "service:ask-worker", namespace: acme, display_name: Ask worker}
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := devtoken.Token{Name: "ask-worker", Token: "dev-ask-worker", Principal: "service:ask-worker",
		Namespace: "acme", DisplayName: "Ask worker"}
	if len(toks) != 1 || toks[0].Name != want.Name || toks[0].Principal != want.Principal ||
		toks[0].DisplayName != want.DisplayName || len(toks[0].Roles) != 0 {
		t.Errorf("Parse = %+v, want [%+v]", toks, want)
	}
}

func TestParse_AServiceNeverHoldsARole(t *testing.T) {
	_, err := devtoken.Parse([]byte(`tokens:
  - {name: ask-worker, token: dev-ask-worker, principal: "service:ask-worker", namespace: acme, roles: [approver]}
`))
	if err == nil || !strings.Contains(err.Error(), "service") || !strings.Contains(err.Error(), "role") {
		t.Errorf("a service with a role: err = %v, want a refusal naming the service and the role", err)
	}
}

// A grant is what a user lets an agent do; a service has none, as the
// agent or as the user.
func TestParseGrants_NoGrantForAService(t *testing.T) {
	for _, g := range []string{
		`{agent: "service:ask-worker", user: "user:ana", namespace: acme, scopes: [namespaces/acme], powers: [read]}`,
		`{agent: "agent:triage-bot", user: "service:ask-worker", namespace: acme, scopes: [namespaces/acme], powers: [read]}`,
	} {
		if _, err := devtoken.ParseGrants([]byte("tokens: []\ngrants:\n  - " + g + "\n")); err == nil {
			t.Errorf("a grant naming a service was accepted: %s", g)
		}
	}
}

// The repository's example file runs the dev stack's service: ask-worker
// in acme, named "Ask worker" on screens, with no role.
func TestLoad_TheExampleFilesService(t *testing.T) {
	toks, err := devtoken.Load("../../dev-tokens.example.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, tok := range toks {
		if tok.Principal != "service:ask-worker" {
			continue
		}
		if tok.Name != "ask-worker" || tok.Namespace != "acme" || tok.DisplayName != "Ask worker" || len(tok.Roles) != 0 {
			t.Errorf("the example file's service = %+v, want ask-worker in acme, \"Ask worker\", no roles", tok)
		}
		return
	}
	t.Error("the example file has no service:ask-worker")
}
