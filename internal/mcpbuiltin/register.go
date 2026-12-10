// Package mcpbuiltin wires the mcpbridge relay into termcp's internal SSH
// server, so a session that execs BuiltinCommand is served in-process.
//
// It lives under internal/ because that wiring is termcp's own: it needs the
// SSH server, and it takes a *sshserver.Server — a type no program outside this
// module can name. The relay it registers (pkg/mcpbridge) has no such
// dependency, so an embedder that only wants the stdio bridge never compiles an
// SSH server.
package mcpbuiltin

import (
	"context"

	"github.com/charmbracelet/ssh"

	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/pkg/mcpbridge"
)

// Register teaches s to serve mcpbridge.BuiltinCommand: a session that asks for
// it is handed to the relay, and the relay's own stdin/stdout/stderr are the
// SSH channel's. No process is spawned and no PATH is consulted, which is the
// whole reason an extension can reach an HTTP MCP server without a second
// binary to install.
//
// via gives `--via <profile>` its meaning. A nil via refuses the flag rather than
// ignoring it: silently dialling from this machine when the caller asked to dial
// from there is how a template ends up talking to the wrong server.
func Register(s *sshserver.Server, via mcpbridge.ViaDialer) {
	if s == nil {
		return
	}
	s.RegisterCommand(mcpbridge.BuiltinCommand, func(ctx context.Context, sess ssh.Session, args []string) int {
		return mcpbridge.CommandHandler(ctx, sess, sess, sess.Stderr(), args, via)
	})
}
