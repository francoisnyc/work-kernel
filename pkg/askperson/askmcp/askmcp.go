// Package askmcp is "Ask a person" as an MCP server (step 3): an agent that
// speaks MCP (Claude Code and others) asks a person a question or for an
// approval, and gets the answer. It runs on the user's machine, as the
// user's assistant: it exchanges the user's own credential for a session
// (the token exchange) and asks with question@2 and action_approval@2,
// which an exchanged session may create and withdraw.
//
// Four tools: ask_person, request_approval (each creates an Item and
// returns its name at once), check_answer (reads it, waiting up to 50 s
// for someone to decide) and withdraw. Nothing answers or decides: the
// kernel keeps those to people.
//
// The protocol is the small JSON-RPC subset of MCP the server needs,
// newline-delimited over stdio, written with the standard library.
//
// Like pkg/askperson, it imports only gen/kernel/v1, connect and the
// standard library, never internal/.
package askmcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Config is how the server reaches the kernel, from its environment
// (ConfigFromEnv).
type Config struct {
	URL       string // ORI_URL: the kernel's API
	Namespace string // ORI_NAMESPACE
	Agent     string // ORI_AGENT: agent:<id>, the assistant the user granted
	// Token is the user's own credential, read from the file
	// ORI_TOKEN_FILE names; never taken inline from the environment.
	Token string
	// Instance is part of every request key (RequestKey): ORI_MCP_INSTANCE,
	// else a random one per process.
	Instance string
}

var agentName = regexp.MustCompile(`^agent:[a-z0-9][a-z0-9_-]{0,62}$`)

// ConfigFromEnv reads the Config. getenv is os.Getenv in main; a test
// passes its own. Go has no exceptions: a refusal is an error value the
// caller checks, here naming the variable to fix.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	if getenv("ORI_TOKEN") != "" {
		return Config{}, fmt.Errorf("ORI_TOKEN is not read: put the token in a file and name it in ORI_TOKEN_FILE")
	}
	cfg := Config{URL: strings.TrimRight(getenv("ORI_URL"), "/"), Namespace: getenv("ORI_NAMESPACE"),
		Agent: getenv("ORI_AGENT"), Instance: getenv("ORI_MCP_INSTANCE")}
	for _, v := range []struct{ name, value string }{
		{"ORI_URL", cfg.URL}, {"ORI_NAMESPACE", cfg.Namespace}, {"ORI_AGENT", cfg.Agent}, {"ORI_TOKEN_FILE", getenv("ORI_TOKEN_FILE")},
	} {
		if v.value == "" {
			return Config{}, fmt.Errorf("%s is required", v.name)
		}
	}
	if !agentName.MatchString(cfg.Agent) {
		return Config{}, fmt.Errorf("ORI_AGENT %q is not an agent:<id>", cfg.Agent)
	}
	data, err := os.ReadFile(getenv("ORI_TOKEN_FILE"))
	if err != nil {
		return Config{}, fmt.Errorf("ORI_TOKEN_FILE: %w", err)
	}
	if cfg.Token = strings.TrimSpace(string(data)); cfg.Token == "" {
		return Config{}, fmt.Errorf("ORI_TOKEN_FILE %s is empty", getenv("ORI_TOKEN_FILE"))
	}
	if cfg.Instance == "" {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return Config{}, fmt.Errorf("a random instance: %w", err)
		}
		cfg.Instance = hex.EncodeToString(b)
	}
	return cfg, nil
}

// RequestKey is the idempotency key of a tool call:
// mcp:<instance>:<sha256 of the tool and its arguments, canonical JSON>.
// encoding/json writes a map's keys sorted, and a number the same whether
// it came as an int or a float64, so the JSON is canonical. A retried call
// gets the same key, and so the same Item; other arguments another.
func RequestKey(instance, tool string, args map[string]any) string {
	data, err := json.Marshal(args)
	if err != nil { // only a value JSON cannot hold, which a tool call never has
		data = []byte(fmt.Sprint(args))
	}
	sum := sha256.Sum256(append([]byte(tool+"\n"), data...))
	return "mcp:" + instance + ":" + hex.EncodeToString(sum[:])
}

// Serve answers MCP requests read from in, one JSON-RPC message a line,
// writing to out, until in ends or ctx is done. It exchanges the user's
// credential for a session first (server.go).
func Serve(ctx context.Context, cfg Config, hc HTTPClient, in io.Reader, out io.Writer) error {
	s, err := newServer(ctx, cfg, hc)
	if err != nil {
		return err
	}
	return s.serve(ctx, in, out)
}
