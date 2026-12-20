package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term/directive"
)

func TestEntryCapabilityHint(t *testing.T) {
	s := newTestServer(t)
	stmt := directive.Statement{Target: guardTestSession(t, s, []string{"file.read"}, nil)}
	ctx := context.Background()
	door, _ := s.refuseDoor(ctx, stmt, "cdp", stmt.Target)
	action, _ := s.refuseAction(ctx, stmt, "file.write")
	for capID, body := range map[string]string{"cdp.open": door.Body, "file.write": action.Body} {
		if !strings.Contains(body, "does not grant "+capID) || !strings.Contains(body, "get ext <name> --all") {
			t.Errorf("%s missing capability or next command: %s", capID, body)
		}
	}
}

func TestEntryVisibleHost(t *testing.T) {
	s := newTestServer(t)
	ctx := namespaceContext("blue")
	hidden := namespaceSession(t, s, "green")
	first := namespaceSession(t, s, "blue")
	run := func(cmd string) string { return termTextWithCtx(t, s, ctx, map[string]any{"cmd": cmd}) }
	if out := run("ls"); strings.Contains(out, hidden) || !strings.Contains(out, first) {
		t.Fatalf("unexpected ls: %s", out)
	}
	if out := run("get use:internal"); !statusLineIs(out, "200") || !strings.Contains(out, first) {
		t.Errorf("get missed visible session: %s", out)
	}
	if sess, bad := s.resolveTunnelSession(ctx, "use:internal"); bad != nil || sess.ID != first {
		t.Error("tunnel did not select the only visible session")
	}
	second := namespaceSession(t, s, "blue")
	out := run("open use:internal cdp http://127.0.0.1:1")
	if !statusLineIs(out, "400") || strings.Contains(out, hidden) || !strings.Contains(out, first) || !strings.Contains(out, second) {
		t.Errorf("ambiguity must list only visible ids: %s", out)
	}
}

func TestEntryCDPExample(t *testing.T) {
	s := newTestServer(t)
	sid := createTestSession(t, s, api.ModePipe)
	createTestSession(t, s, api.ModePipe)
	page := termText(t, s, map[string]any{"cmd": "help cdp"})
	for _, line := range strings.Split(page, "\n") {
		cmd, _, _ := strings.Cut(strings.TrimSpace(line), "#")
		if !strings.HasPrefix(cmd, "open ") {
			continue
		}
		cmd = strings.Replace(cmd, "<s>", sid, 1)
		file, err := directive.Parse(strings.TrimSpace(cmd))
		if err != nil || len(file.Statements) != 1 {
			t.Fatalf("invalid help example %q: %v", cmd, err)
		}
		stmt := file.Statements[0]
		if stmt.Kind != "cdp" || stmt.Key == "" {
			t.Fatalf("expected a CDP endpoint in %q: %+v", cmd, stmt)
		}
		if sess, bad := s.resolveTunnelSession(context.Background(), stmt.Target); bad != nil || sess.ID != sid {
			t.Fatalf("help example %q did not resolve to the selected session", cmd)
		}
		return
	}
	t.Fatal("missing CDP open example")
}

func TestEntryCDPRefusal(t *testing.T) {
	s := newTestServer(t)
	sid := createTestSession(t, s, api.ModePipe)
	out := termText(t, s, map[string]any{"cmd": "get " + sid + " cdp bogus"})
	if !statusLineIs(out, "400") || !strings.Contains(out, "cdp:<n> protocol") || strings.Contains(out, "cdp:<n> bogus") || !peerSubcommand("cdp", "protocol") {
		t.Fatalf("CDP refusal must suggest a valid subcommand: %s", out)
	}
}
