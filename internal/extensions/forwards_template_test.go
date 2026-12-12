package extensions

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/forward"
)

// TestTemplateFromForwardsRebuildsTheTunnels is the whole promise of the panel's button:
// the template it hands back would open the same tunnels on the same host.
//
// The three directions are here because they disagree about which address means what,
// and a mapping that is right for one is wrong for the next.
func TestTemplateFromForwardsRebuildsTheTunnels(t *testing.T) {
	fwds := []forward.ForwardInfo{
		{ForwardID: "fw-local-1", Direction: forward.DirectionLocal, ListenAddr: "127.0.0.1:18080", TargetAddr: "db.internal:5432"},
		{ForwardID: "fw-dynamic-1", Direction: forward.DirectionDynamic, ListenAddr: "0.0.0.0:1080"},
		{ForwardID: "fw-remote-1", Direction: forward.DirectionRemote, ListenAddr: "127.0.0.1:19090", TargetAddr: "localhost:3000"},
	}
	text, err := TemplateFromForwards("vps", fwds)
	if err != nil {
		t.Fatal(err)
	}
	// THE TEXT IS A DOCUMENT, so it is read back the way the store reads one: a
	// generator that wrote something this build cannot parse would be worse than none.
	ext, err := Parse([]byte(text))
	if err != nil {
		t.Fatalf("the generated template does not read back: %v\n%s", err, text)
	}
	if ext.Target != "vps" {
		t.Errorf("target = %q, want the host the tunnels ride: %q", ext.Target, "vps")
	}
	if len(ext.Forwards) != 3 {
		t.Fatalf("%d forwards in the template, want 3:\n%s", len(ext.Forwards), text)
	}

	local := ext.Forwards[0]
	if local.DirectionKind != ForwardLocal || local.LocalPort != 18080 ||
		local.BindHost != "" || local.RemoteHost != "db.internal" || local.RemotePort != 5432 {
		t.Errorf("local forward = %+v, want bind_host empty (loopback), local_port 18080, db.internal:5432", local)
	}

	dynamic := ext.Forwards[1]
	if dynamic.DirectionKind != ForwardDynamic || dynamic.BindHost != "0.0.0.0" || dynamic.LocalPort != 1080 {
		t.Errorf("dynamic forward = %+v, want bind_host 0.0.0.0 and local_port 1080", dynamic)
	}
	if dynamic.RemoteHost != "" || dynamic.RemotePort != 0 {
		t.Errorf("dynamic forward has a fixed target: %+v — a SOCKS5 proxy dials what it is told", dynamic)
	}

	remote := ext.Forwards[2]
	if remote.DirectionKind != ForwardRemote || remote.LocalHost != "" || remote.LocalPort != 19090 ||
		remote.RemoteHost != "localhost" || remote.RemotePort != 3000 {
		t.Errorf("remote forward = %+v, want local_host empty (the target's loopback), local_port 19090, localhost:3000", remote)
	}
}

// TestTemplateFromForwardsRefusesAnAddressItCannotRead pins that the port is read
// rather than guessed: a value that is not host:port is a bug in the caller's input, and
// inventing a port for it would put a tunnel in a template that nobody asked for.
func TestTemplateFromForwardsRefusesAnAddressItCannotRead(t *testing.T) {
	_, err := TemplateFromForwards("vps", []forward.ForwardInfo{
		{ForwardID: "fw-local-9", Direction: forward.DirectionLocal, ListenAddr: "127.0.0.1", TargetAddr: "db.internal:5432"},
	})
	if err == nil {
		t.Fatal("a listen address with no port must be refused, not guessed at")
	}
	if !strings.Contains(err.Error(), "listen address") {
		t.Errorf("the error does not say which address is unreadable: %v", err)
	}
}

// LOOPBACK HAS FOUR SPELLINGS, and a listener bound to any of them is the default the
// template leaves out; anything else is a decision the person made and is written down.
// An IPv6 listener arrives as "[::1]:8080", which is the spelling a naive host:port cut
// gets wrong — the address alone contains a colon.
func TestTemplateFromForwardsKnowsWhichListenersAreTheDefault(t *testing.T) {
	for _, tc := range []struct {
		listen   string
		wantBind string
	}{
		{"127.0.0.1:18080", ""},
		{"[::1]:18080", ""},
		{"localhost:18080", ""},
		{":18080", ""},
		{"0.0.0.0:18080", "0.0.0.0"},
		{"[::]:18080", "::"},
		{"192.168.1.5:18080", "192.168.1.5"},
	} {
		text, err := TemplateFromForwards("vps", []forward.ForwardInfo{
			{ForwardID: "fw-1", Direction: forward.DirectionLocal, ListenAddr: tc.listen, TargetAddr: "db.internal:5432"},
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.listen, err)
		}
		ext, err := Parse([]byte(text))
		if err != nil {
			t.Fatalf("%s: the template does not read back: %v\n%s", tc.listen, err, text)
		}
		if got := ext.Forwards[0].BindHost; got != tc.wantBind {
			t.Errorf("listener %s produced bind_host %q, want %q:\n%s", tc.listen, got, tc.wantBind, text)
		}
	}
}
