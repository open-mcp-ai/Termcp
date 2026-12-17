package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/internal/daemon"
)

// Options is what the `tui` subcommand hands to Run.
type Options struct {
	// Config carries the endpoint (--host/--port) and the data dir used if an
	// instance has to be launched. Only those fields are read.
	Config *config.Config
	// Credential is the token (or hash) the instance expects; empty means the
	// instance accepts unauthenticated calls.
	Credential string
	// NoStart refuses to launch an instance: when nothing answers, Run reports
	// it instead of starting one.
	NoStart bool
	// IdleTimeout is the literal --idle-timeout handed to an instance this
	// call launches; empty means "0" (no countdown), so an instance launched by
	// tui is the user's and does not expire under them.
	IdleTimeout string
	// Lang is the --lang value (auto, en, zh-Hans, zh-Hant); empty means the
	// flag was not given. $TERMCP_LANG and the choice F12 remembers fill in
	// below it (see initialLangChoice).
	Lang string
}

// Run connects to the instance at Config's endpoint and runs the desktop until
// the caller quits. It ensures an instance first unless NoStart is set.
//
// The instance is shared, not owned: this process drives the same sessions the
// AI drives over MCP, so quitting leaves every shell running on the server.
func Run(ctx context.Context, opts Options) error {
	cfg := opts.Config
	if cfg == nil {
		return errors.New("tui: no configuration")
	}
	// Startup errors are the first thing a user reads when the client cannot
	// attach, so they are written in the resolved language already.
	// Precedence: --lang, then $TERMCP_LANG, then the remembered choice, then auto.
	choice := initialLangChoice(opts.Lang, os.Getenv(EnvLang), loadLangChoice(cfg.DataDir))
	lang := resolveLang(choice)
	base := daemon.BaseURL(cfg.Host, cfg.Port)

	rep := daemon.InspectEndpoint(ctx, cfg.Host, cfg.Port, opts.Credential)
	switch {
	case rep.Unauthorized:
		return errors.New(T(lang, "tui.err.unauthorized", map[string]string{"url": base}))
	case !rep.Termcp && opts.NoStart:
		return errors.New(T(lang, "tui.err.noInstance", map[string]string{"url": base}))
	case !rep.Termcp:
		spawnIdle := opts.IdleTimeout
		if spawnIdle == "" {
			// No countdown by default: an instance launched here is the user's,
			// not a helper that expires under them.
			spawnIdle = "0"
		}
		res, err := daemon.Ensure(ctx, cfg, spawnIdle)
		if err != nil {
			return fmt.Errorf("%s: %w", T(lang, "tui.err.launchFailed", nil), err)
		}
		if res.Unauthorized {
			return errors.New(T(lang, "tui.err.unauthorized.launched", map[string]string{"url": base}))
		}
	}

	client := NewClient(base, opts.Credential)
	ws, err := client.DialWS(ctx)
	if err != nil {
		if errors.Is(err, ErrNoUIWebSocket) {
			return errors.New(T(lang, "tui.err.noUISocket", map[string]string{"url": base}))
		}
		return fmt.Errorf("%s: %w", T(lang, "tui.err.connectFailed", map[string]string{"url": base}), err)
	}
	defer ws.Close()

	label := strings.TrimPrefix(base, "http://")

	// If an instance had to be launched, the stored choice belongs to the
	// instance the data dir describes; attach-mode otherwise keeps the file
	// as it is (loadLangChoice never creates it).
	m := newModel(client, ws, ws.Events(), label, choice)
	// F12 remembers the language under the data dir; attaching itself writes
	// nothing (loadLangChoice only reads).
	m.dataDir = cfg.DataDir
	p := tea.NewProgram(m,
		tea.WithAltScreen(),
		tea.WithMouseAllMotion(), // dragging, resizing, wheel and button hits all need full mouse events
		tea.WithContext(ctx),
	)
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("tui: %w", err)
	}
	// 退出时只取消订阅，不动服务端的 shell：它们属于实例，不属于这个客户端。
	for _, w := range m.wins {
		if w.term != nil {
			w.term.Close()
		}
		m.watchRemove(w.shellID)
	}
	return nil
}
