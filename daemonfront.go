package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/internal/daemon"
	mcpmod "github.com/open-mcp-ai/termcp/internal/mcp"
	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/pkg/mcpbridge"
)

// runDaemonFront implements `daemon start`, `daemon stdio` and the stdio
// subcommand: ensure the background instance if asked, then optionally relay
// stdio to it. In the bridge forms all status lines go to stderr, because
// stdout carries MCP messages only.
func runDaemonFront(cfg *config.Config, ensureDaemon, stdio bool, idleTimeoutArg string, idleTimeout time.Duration, target bridgeTarget, namespace string) {
	out := io.Writer(os.Stdout)
	if stdio {
		out = os.Stderr
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The two launcher actions differ in lifecycle: the stdio action's instance
	// belongs to the bridge session and gets the default countdown (the bridge keeps
	// it alive while attached), while a `daemon start` instance is meant to run until
	// stopped — or until an explicit --idle-timeout says otherwise.
	spawnIdle := idleTimeoutArg
	if spawnIdle == "" {
		spawnIdle = "0"
		if stdio {
			spawnIdle = daemon.DefaultIdleTimeout.String()
		}
	}

	if ensureDaemon {
		res, err := daemon.Ensure(ctx, cfg, spawnIdle)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "daemon: %v\n", err)
			os.Exit(1)
		}
		verb := "already running"
		if res.Spawned {
			verb = "started"
		}
		if res.Info.PID > 0 {
			fmt.Fprintf(out, "termcp daemon %s (pid %d)\n", verb, res.Info.PID)
		} else {
			fmt.Fprintf(out, "termcp daemon %s\n", verb)
		}
		fmt.Fprintf(out, "  url:  %s\n", daemon.BaseURL(cfg.Host, cfg.Port))
		switch {
		case res.Spawned:
			fmt.Fprintf(out, "  log:  %s\n", daemon.LogPath(cfg.DataDir))
			fmt.Fprintf(out, "  %s\n", daemonIdleHint(stdio, idleTimeoutArg, idleTimeout))
		case res.Unauthorized:
			if stdio {
				// The bridge would 401 on every message; say why before it starts.
				fmt.Fprintln(os.Stderr, bridgeAuthHint(cfg))
				os.Exit(1)
			}
			fmt.Fprintln(out, "  note: authentication is required for details (pass --auth-token or --auth-hash)")
		case !res.Info.Daemon && res.Info.PID > 0:
			fmt.Fprintln(out, "  note: the instance was started manually, so it has no idle countdown; stop it where it was started")
		case res.Info.Log != "":
			fmt.Fprintf(out, "  log:  %s\n", res.Info.Log)
		}
	}

	if stdio {
		// The instance's *actual* countdown decides how often the bridge must
		// ping to count as activity. Ask it (GET /api/daemon reports the
		// effective value) instead of assuming the default: a pre-existing
		// instance started with --idle-timeout 6s would otherwise die under a
		// bridge that pings every 10s. A manually started instance reports 0 (no
		// countdown): keepAliveFor still answers the default interval, because the
		// ping is also how the bridge notices an instance that has gone.
		keepAlive := bridgeKeepAlive(ensureDaemon, idleTimeoutArg, idleTimeout)
		if targetOnLocalInstance(cfg, target.URL) {
			rep := daemon.InspectEndpoint(ctx, cfg.Host, cfg.Port, daemon.Credential(cfg))
			if !ensureDaemon {
				// The bridge never starts anything on its own: say so plainly when
				// nothing answers, instead of failing mid-handshake. A custom
				// remote endpoint is the bridge's own failure to report.
				if !rep.Termcp {
					fmt.Fprintf(os.Stderr, "stdio bridge: no Termcp instance answers at %s; start one first: termcp daemon start\n", daemon.BaseURL(cfg.Host, cfg.Port))
					os.Exit(1)
				}
			}
			if rep.Unauthorized {
				fmt.Fprintln(os.Stderr, bridgeAuthHint(cfg))
				os.Exit(1)
			}
			if rep.Termcp {
				keepAlive = keepAliveFor(rep.Info.IdleTimeout())
			}
		}
		if err := stdioBridge(ctx, cfg, target, keepAlive, namespace); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "stdio bridge: %v\n", err)
			os.Exit(1)
		}
	}
}

// stdioBridge relays the process's stdio MCP stream to the target endpoint,
// presenting whichever credential the configuration holds (see
// daemon.Credential).
//
// namespace, when set, is the caller namespace the bridge claims on every
// request: it is what makes two bridges to one instance separate agents rather
// than two callers of the same global view. An invalid name is refused here, at
// startup, rather than left for the instance to reject one request at a time — a
// bridge that fails on its first call is much harder to diagnose than a flag.
//
// THE BRIDGE ENDS WHEN ITS INSTANCE DOES. It does not restart one: a bridge that
// stayed on would hold the binary it runs from (the same file as the instance's,
// locked on Windows) while relaying into a port nobody listens on. Exiting
// non-zero is the signal the MCP host needs to relaunch `daemon stdio`, which then
// starts a new instance from whatever binary is on disk.
func stdioBridge(ctx context.Context, cfg *config.Config, target bridgeTarget, keepAlive time.Duration, namespace string) error {
	nsName := strings.TrimSpace(namespace)
	if err := ns.ValidCallerName(nsName); err != nil {
		return fmt.Errorf("--namespace: %w", err)
	}
	var headers map[string]string
	if nsName != "" {
		headers = map[string]string{mcpmod.NamespaceHeader: nsName}
	}
	return mcpbridge.Run(ctx, mcpbridge.Config{
		URL:       target.URL,
		SSE:       target.SSE,
		Token:     daemon.Credential(cfg),
		Headers:   headers,
		KeepAlive: keepAlive,
		In:        os.Stdin,
		Out:       os.Stdout,
		Err:       os.Stderr,
	})
}
