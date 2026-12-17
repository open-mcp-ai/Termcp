package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/internal/daemon"
	"github.com/open-mcp-ai/termcp/internal/tui"
)

// runTUI implements `termcp tui`: attach to the instance at --host/--port in a
// floating-window terminal client.
//
// It is a CLIENT, not a server: the sessions it shows, the shells it types into
// and the approvals it approves are the instance's, shared with the AI's MCP
// tools and the browser UI. Quitting closes nothing but this process's
// subscriptions.
func runTUI(cfg *config.Config, noStart bool, idleTimeoutArg, langArg string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := tui.Run(ctx, tui.Options{
		Config:      cfg,
		Credential:  daemon.Credential(cfg),
		NoStart:     noStart,
		IdleTimeout: idleTimeoutArg,
		Lang:        langArg,
	})
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "tui: %v\n", err)
		os.Exit(1)
	}
}

// runTUIHelp is the detailed help behind `termcp tui --help`. Like the other
// help printers it only explains; it never connects.
func runTUIHelp(w io.Writer) {
	fmt.Fprintln(w, "termcp tui - drive the instance at --host/--port from a floating-window terminal")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Every window is a shell channel of a session ON THE INSTANCE, so what is typed")
	fmt.Fprintln(w, "here and what an agent sends over MCP reach the same shell: there is no local")
	fmt.Fprintln(w, "process. Closing a window (F4, or the title-bar X) only unsubscribes; the")
	fmt.Fprintln(w, "shell keeps running on the instance and can be reopened from the sidebar.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The client speaks the instance's UI WebSocket (/api/ui/ws) for terminal")
	fmt.Fprintln(w, "output and input, and the REST API for sessions, shells and approvals. An")
	fmt.Fprintln(w, "instance started with --headless (or built without the browser UI) has no such")
	fmt.Fprintln(w, "socket, and tui says so instead of polling.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "If nothing answers at the endpoint, tui launches a detached instance first")
	fmt.Fprintln(w, "(with no idle countdown, so it is yours rather than a helper that expires):")
	fmt.Fprintln(w, "  termcp tui                 attach, launching an instance if none answers")
	fmt.Fprintln(w, "  termcp tui --no-start      attach only; report it when nothing answers")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Parameters:")
	fmt.Fprintln(w, "  --host, --port          the instance to attach to (127.0.0.1:18765 by default).")
	fmt.Fprintln(w, "  --auth-token, --auth-hash")
	fmt.Fprintln(w, "                          credential for an instance that requires one.")
	fmt.Fprintln(w, "  --no-start              never launch an instance.")
	fmt.Fprintln(w, "  --idle-timeout          how long a launched instance may sit idle before it")
	fmt.Fprintln(w, "                          exits on its own; none by default (0 disables).")
	fmt.Fprintln(w, "  --lang                  interface language: auto, en, zh-Hans or zh-Hant")
	fmt.Fprintln(w, "                          (default auto follows the system locale). $TERMCP_LANG")
	fmt.Fprintln(w, "                          sets the same choice; --lang wins over it.")
	fmt.Fprintln(w, "  --data-dir              where a launched instance keeps its data; also where")
	fmt.Fprintln(w, "                          its log is written (<data-dir>/termcp.log).")
	fmt.Fprintln(w, "  --no-internal           (launch) do not offer the built-in loopback profile.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Keys (F1 inside the client lists them too):")
	fmt.Fprintln(w, "  F1 help · F3 new shell · F4 close window · F5 new session · F6 cycle windows")
	fmt.Fprintln(w, "  F7 sidebar · F8 approvals · F9 rename session · F10 terminate session")
	fmt.Fprintln(w, "  F12 language · Ctrl+W delete shell (asks first) · Ctrl+Q quit")
}
