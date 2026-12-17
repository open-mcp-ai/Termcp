package tui

import (
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/core"
)

// freePort asks the OS for a port nothing is listening on, then gives it back:
// the point is an endpoint where nothing answers, which is what a "no instance
// here" refusal is about.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// TestRunRefusesWhenNothingAnswers pins --no-start: the client reports the
// endpoint and the command that would start one, and refuses to launch.
func TestRunRefusesWhenNothingAnswers(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Host, cfg.Port = "127.0.0.1", freePort(t)

	// Pin the language: the assertion below reads the zh-Hans copy, and an
	// auto choice would follow the machine's locale on CI.
	err := Run(context.Background(), Options{Config: cfg, NoStart: true, Lang: LangZhHans})
	if err == nil {
		t.Fatal("Run started an instance despite --no-start")
	}
	msg := err.Error()
	for _, want := range []string{"没有 Termcp 实例", "termcp daemon start", "--no-start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal misses %q:\n%s", want, msg)
		}
	}
	if !strings.Contains(msg, "127.0.0.1") {
		t.Errorf("refusal does not name the endpoint it probed:\n%s", msg)
	}
}

// TestRunExplainsAMissingUISocket pins the headless case: an instance that
// answers but has no /api/ui/ws is reported as such — with the reason and the
// alternative — rather than retried over REST.
func TestRunExplainsAMissingUISocket(t *testing.T) {
	if testing.Short() {
		t.Skip("starts an SSH server and a listener")
	}
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true // no browser UI, so no UI WebSocket
	srv, err := core.New(core.Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("core.Start: %v", err)
	}
	t.Cleanup(func() { srv.Close("test done") })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Point Run at that listener by host/port: it probes over HTTP, which is
	// the path a user's --host/--port takes.
	host, port, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host = host
	cfg.Port, err = strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	err = Run(context.Background(), Options{Config: cfg, NoStart: true, Lang: LangZhHans})
	if err == nil {
		t.Fatal("Run attached to an instance that has no UI WebSocket")
	}
	msg := err.Error()
	for _, want := range []string{"没有 UI WebSocket", "--headless", "termcp daemon start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("headless refusal misses %q:\n%s", want, msg)
		}
	}
}

// TestRunErrorCopyFollowsTheLanguage pins that the startup refusal is written
// in the language the client resolved, not hardcoded Chinese: the same probe
// with different Lang values yields each catalog's copy.
func TestRunErrorCopyFollowsTheLanguage(t *testing.T) {
	cases := []struct {
		lang string
		want []string
	}{
		{LangEN, []string{"No Termcp instance is answering", "termcp daemon start", "--no-start", "127.0.0.1"}},
		{LangZhHans, []string{"没有 Termcp 实例", "termcp daemon start", "--no-start"}},
		{LangZhHant, []string{"沒有 Termcp 實例", "termcp daemon start", "--no-start"}},
	}
	for _, c := range cases {
		t.Run(c.lang, func(t *testing.T) {
			t.Setenv(EnvLang, "")
			cfg := config.Default()
			cfg.DataDir = t.TempDir()
			cfg.Host, cfg.Port = "127.0.0.1", freePort(t)
			err := Run(context.Background(), Options{Config: cfg, NoStart: true, Lang: c.lang})
			if err == nil {
				t.Fatal("Run started an instance despite --no-start")
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s refusal misses %q:\n%s", c.lang, want, err.Error())
				}
			}
		})
	}
}

// TestRunLangPrecedence pins the startup resolution end to end: --lang beats
// $TERMCP_LANG, which beats the remembered tui.json, which beats auto. Each
// case is observed through the refusal's language.
func TestRunLangPrecedence(t *testing.T) {
	cases := []struct {
		name  string
		flag  string
		env   string
		store string
		want  string
	}{
		{"flag beats env and stored", LangEN, LangZhHant, LangZhHans, "No Termcp instance"},
		{"env beats stored", "", LangZhHant, LangZhHans, "沒有 Termcp 實例"},
		{"stored beats auto", "", "", LangZhHans, "没有 Termcp 实例"},
		{"auto falls back to en on a locale-less machine", "", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvLang, c.env)
			cfg := config.Default()
			cfg.DataDir = t.TempDir()
			cfg.Host, cfg.Port = "127.0.0.1", freePort(t)
			if c.store != "" {
				if err := saveLangChoice(cfg.DataDir, c.store); err != nil {
					t.Fatal(err)
				}
			}
			err := Run(context.Background(), Options{Config: cfg, NoStart: true, Lang: c.flag})
			if err == nil {
				t.Fatal("Run started an instance despite --no-start")
			}
			msg := err.Error()
			if c.want != "" {
				if !strings.Contains(msg, c.want) {
					t.Errorf("refusal is not in the expected language (%q):\n%s", c.want, msg)
				}
			} else {
				// No choice anywhere: whatever the system locale resolves to,
				// the refusal is one of the three catalogs' copy.
				found := false
				for _, s := range []string{"No Termcp instance", "没有 Termcp 实例", "沒有 Termcp 實例"} {
					if strings.Contains(msg, s) {
						found = true
					}
				}
				if !found {
					t.Errorf("refusal is in no catalog language:\n%s", msg)
				}
			}
		})
	}
}

// TestRunReadsButNeverCreatesThePrefsFile pins the attach-is-read-only rule:
// resolving the language must not leave tui.json behind when the user never
// switched the language.
func TestRunReadsButNeverCreatesThePrefsFile(t *testing.T) {
	t.Setenv(EnvLang, "")
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Host, cfg.Port = "127.0.0.1", freePort(t)
	_ = Run(context.Background(), Options{Config: cfg, NoStart: true, Lang: LangEN})
	if _, err := os.Stat(filepath.Join(cfg.DataDir, prefsFileName)); !os.IsNotExist(err) {
		t.Errorf("Run created %s without a language switch (err = %v)", prefsFileName, err)
	}
}
