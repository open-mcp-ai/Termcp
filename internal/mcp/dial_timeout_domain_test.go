package mcp

import (
	"strings"
	"testing"
)

func TestDialTimeoutRange(t *testing.T) {
	s := newTestServer(t)
	s.ManageSSHConfigs = true
	for _, bad := range []string{"-1", "0", "601"} {
		got := termText(t, s, map[string]any{
			"cmd": "create host slow --host 192.0.2.1 --user u --password p --dial-timeout-seconds " + bad,
		})
		if !statusLineIs(got, "400") || !strings.Contains(got, "between 1 and 600") {
			t.Errorf("timeout %s should report its bounds: %s", bad, got)
		}
	}
	for _, ok := range []string{"1", "5", "30", "120", "600"} {
		got := termText(t, s, map[string]any{
			"cmd": "create host ok" + ok + " --host 192.0.2.1 --user u --password p --dial-timeout-seconds " + ok,
		})
		if strings.HasPrefix(got, "TERM/1 4") {
			t.Errorf("a %ss dial timeout was refused:\n%s", ok, got)
		}
	}
}

// TestTheClampIsTheValidator is the one-owner check: the bound the dialler applies and the
// bound the validator refuses on have to be the same number, or a value can pass validation
// and still be replaced at dial time.
func TestTheClampIsTheValidator(t *testing.T) {
	s := newTestServer(t)
	s.ManageSSHConfigs = true
	got := termText(t, s, map[string]any{
		"cmd": "create host clamped --host 192.0.2.1 --user u --password p --dial-timeout-seconds 31",
	})
	if strings.HasPrefix(got, "TERM/1 4") {
		t.Fatalf("a value inside the clamp's range was refused:\n%s", got)
	}
	// The stored value has to be the one the caller set: a validator that accepts 31 and
	// then lets the dialler use 30 would be the same silent substitution, one step later.
	back := termText(t, s, map[string]any{"cmd": "get host clamped"})
	if !strings.Contains(back, "31") {
		t.Errorf("the stored timeout is not the one that was set: %s", back)
	}
}
