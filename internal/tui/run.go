package tui

import (
	"context"
	"errors"
	"fmt"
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
	base := daemon.BaseURL(cfg.Host, cfg.Port)

	rep := daemon.InspectEndpoint(ctx, cfg.Host, cfg.Port, opts.Credential)
	switch {
	case rep.Unauthorized:
		return fmt.Errorf("实例 %s 需要认证：用 --auth-token 或 --auth-hash 提供凭据（与实例启动时的一致）", base)
	case !rep.Termcp && opts.NoStart:
		return fmt.Errorf("没有 Termcp 实例在 %s 应答：先运行 `termcp daemon start`，或去掉 --no-start 让 tui 自己拉起一个", base)
	case !rep.Termcp:
		spawnIdle := opts.IdleTimeout
		if spawnIdle == "" {
			// No countdown by default: an instance launched here is the user's,
			// not a helper that expires under them.
			spawnIdle = "0"
		}
		res, err := daemon.Ensure(ctx, cfg, spawnIdle)
		if err != nil {
			return fmt.Errorf("拉起实例失败：%w", err)
		}
		if res.Unauthorized {
			return fmt.Errorf("实例 %s 需要认证：用 --auth-token 或 --auth-hash 提供凭据", base)
		}
	}

	client := NewClient(base, opts.Credential)
	ws, err := client.DialWS(ctx)
	if err != nil {
		if errors.Is(err, ErrNoUIWebSocket) {
			return fmt.Errorf("实例 %s 没有 UI WebSocket（/api/ui/ws）：它可能是用 --headless 启动的，或者这个构建不含浏览器 UI。\ntui 需要实例的 UI 通道来订阅 shell 输出；请改用 `termcp daemon start`（不带 --headless），或直接用浏览器打开 %s", base, base)
		}
		return fmt.Errorf("连接 %s 失败：%w", base, err)
	}
	defer ws.Close()

	label := strings.TrimPrefix(base, "http://")

	m := newModel(client, ws, ws.Events(), label)
	p := tea.NewProgram(m,
		tea.WithAltScreen(),
		tea.WithMouseAllMotion(), // 拖动、缩放、滚轮、按钮命中都需要全量鼠标事件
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
