// Command ori-mcp is "Ask a person" as an MCP server over stdio
// (pkg/askperson/askmcp). Claude Code starts it from .mcp.json:
//
//	{"mcpServers": {"ori": {"command": "ori-mcp", "env": {
//	  "ORI_URL": "http://localhost:8080", "ORI_NAMESPACE": "acme",
//	  "ORI_AGENT": "agent:assistant", "ORI_TOKEN_FILE": "/path/to/token"}}}}
//
// stdout carries the protocol only; messages for people go to stderr.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"

	"github.com/francoisnyc/work-kernel/pkg/askperson/askmcp"
)

func main() {
	cfg, err := askmcp.ConfigFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ori-mcp:", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := askmcp.Serve(ctx, cfg, http.DefaultClient, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ori-mcp:", err)
		os.Exit(1)
	}
}
