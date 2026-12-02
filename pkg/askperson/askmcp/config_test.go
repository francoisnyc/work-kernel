// Tests for the server's configuration and its request keys (no kernel).
//
// Configuration (the owner's answers at Phase A, 2026-12-02): the user's
// credential comes from the file ORI_TOKEN_FILE names, never inline from
// the environment; ORI_URL, ORI_NAMESPACE and ORI_AGENT (agent:<id>) are
// required; ORI_MCP_INSTANCE is optional, a random one per process
// otherwise.
//
// Keys: mcp:<instance>:<sha256 hex of the tool and its arguments as
// canonical JSON>. The same call gets the same key, so a retry finds the
// same Item; any other argument, tool or instance gets another.
package askmcp_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/pkg/askperson/askmcp"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func goodEnv(t *testing.T) map[string]string {
	return map[string]string{"ORI_URL": "http://localhost:8080", "ORI_NAMESPACE": "acme",
		"ORI_AGENT": "agent:assistant", "ORI_TOKEN_FILE": tokenFile(t, "dev-ana-not-a-secret\n")}
}

func TestConfig_ReadsTheTokenFromItsFile(t *testing.T) {
	cfg, err := askmcp.ConfigFromEnv(envOf(goodEnv(t)))
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Token != "dev-ana-not-a-secret" || cfg.URL != "http://localhost:8080" || cfg.Namespace != "acme" ||
		cfg.Agent != "agent:assistant" {
		t.Errorf("cfg = %+v, want the file's token (trimmed) and the environment's values", cfg)
	}
}

func TestConfig_ATokenInline_IsRefused(t *testing.T) {
	env := goodEnv(t)
	env["ORI_TOKEN"] = "dev-ana-not-a-secret"
	_, err := askmcp.ConfigFromEnv(envOf(env))
	if err == nil || !strings.Contains(err.Error(), "ORI_TOKEN_FILE") {
		t.Errorf("ORI_TOKEN set: err = %v, want a refusal naming ORI_TOKEN_FILE", err)
	}
	delete(env, "ORI_TOKEN_FILE")
	if _, err := askmcp.ConfigFromEnv(envOf(env)); err == nil {
		t.Errorf("ORI_TOKEN alone: no error")
	}
}

func TestConfig_Refusals(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(map[string]string)
		want string
	}{
		{"no URL", func(e map[string]string) { delete(e, "ORI_URL") }, "ORI_URL"},
		{"no namespace", func(e map[string]string) { delete(e, "ORI_NAMESPACE") }, "ORI_NAMESPACE"},
		{"no agent", func(e map[string]string) { delete(e, "ORI_AGENT") }, "ORI_AGENT"},
		{"an agent that is not one", func(e map[string]string) { e["ORI_AGENT"] = "user:ana" }, "ORI_AGENT"},
		{"no token file", func(e map[string]string) { delete(e, "ORI_TOKEN_FILE") }, "ORI_TOKEN_FILE"},
		{"a token file that is not there", func(e map[string]string) { e["ORI_TOKEN_FILE"] = "/nonexistent/token" }, "ORI_TOKEN_FILE"},
		{"an empty token file", func(e map[string]string) { e["ORI_TOKEN_FILE"] = tokenFile(t, " \n") }, "ORI_TOKEN_FILE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := goodEnv(t)
			c.edit(env)
			_, err := askmcp.ConfigFromEnv(envOf(env))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want a refusal naming %s", err, c.want)
			}
		})
	}
}

func TestConfig_TheInstance(t *testing.T) {
	env := goodEnv(t)
	a, errA := askmcp.ConfigFromEnv(envOf(env))
	b, errB := askmcp.ConfigFromEnv(envOf(env))
	if errA != nil || errB != nil {
		t.Fatalf("ConfigFromEnv: %v, %v", errA, errB)
	}
	if a.Instance == "" || a.Instance == b.Instance {
		t.Errorf("instances %q and %q: want a random one per process", a.Instance, b.Instance)
	}
	env["ORI_MCP_INSTANCE"] = "laptop-1"
	c, err := askmcp.ConfigFromEnv(envOf(env))
	if err != nil || c.Instance != "laptop-1" {
		t.Errorf("ORI_MCP_INSTANCE: instance %q, err %v; want laptop-1", c.Instance, err)
	}
}

var keyShape = regexp.MustCompile(`^mcp:laptop-1:[0-9a-f]{64}$`)

func TestRequestKey(t *testing.T) {
	args := func() map[string]any {
		return map[string]any{"question": "Ship tonight?", "choices": []any{"yes", "no"}, "context": "small fix"}
	}
	k := askmcp.RequestKey("laptop-1", "ask_person", args())
	if !keyShape.MatchString(k) {
		t.Fatalf("key = %q, want mcp:laptop-1:<64 hex>", k)
	}
	// The same call, its arguments built in another order: the same key.
	other := map[string]any{"context": "small fix", "choices": []any{"yes", "no"}}
	other["question"] = "Ship tonight?"
	if got := askmcp.RequestKey("laptop-1", "ask_person", other); got != k {
		t.Errorf("same arguments: key %q, want %q", got, k)
	}
	// A number read from JSON (a float64) and an int: the same key.
	n1 := askmcp.RequestKey("laptop-1", "request_approval", map[string]any{"amount": float64(5000)})
	n2 := askmcp.RequestKey("laptop-1", "request_approval", map[string]any{"amount": 5000})
	if n1 != n2 {
		t.Errorf("5000 as a float and as an int: keys %q and %q, want one", n1, n2)
	}
	// Anything else: another key.
	changed := args()
	changed["choices"] = []any{"no", "yes"}
	for name, got := range map[string]string{
		"another tool":             askmcp.RequestKey("laptop-1", "request_approval", args()),
		"another instance":         askmcp.RequestKey("laptop-2", "ask_person", args()),
		"another order of choices": askmcp.RequestKey("laptop-1", "ask_person", changed),
		"one argument fewer":       askmcp.RequestKey("laptop-1", "ask_person", map[string]any{"question": "Ship tonight?"}),
	} {
		if got == k || got == "" {
			t.Errorf("%s: key %q, want another than %q", name, got, k)
		}
	}
}
