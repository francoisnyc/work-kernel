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
	"errors"
	"io"

	"connectrpc.com/connect"
)

// ErrNotBuilt is what the Phase B stubs answer.
var ErrNotBuilt = errors.New("askmcp: not built yet")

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

// ConfigFromEnv reads the Config. getenv is os.Getenv in main; a test
// passes its own.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	return Config{}, ErrNotBuilt
}

// RequestKey is the idempotency key of a tool call:
// mcp:<instance>:<sha256 of the tool and its arguments, canonical JSON>.
// A retried call gets the same key, and so the same Item; other arguments
// another.
func RequestKey(instance, tool string, args map[string]any) string {
	return ""
}

// Serve answers MCP requests read from in, one JSON-RPC message a line,
// writing to out, until in ends or ctx is done. It exchanges the user's
// credential for a session first.
func Serve(ctx context.Context, cfg Config, hc connect.HTTPClient, in io.Reader, out io.Writer) error {
	return ErrNotBuilt
}
