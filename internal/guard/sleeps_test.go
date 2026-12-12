package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestTestWaitsAreStatesNotDurations refuses a sleep that no loop and no goroutine
// owns, except the three below — each of which is a producer or a fixture, not a wait.
//
// AGENTS.md says a wait is a state, not a duration, and the failures it describes are
// not hypothetical: a test that slept 2s and then looked at a subprocess was green on
// an idle laptop and red on a loaded runner, and a poll loop that treated `204 No
// Content` as "gone" passed every time it ran alone. A third one followed: a product
// test that waited `probeGrace` (700ms) before deciding a channel was up failed once in
// five runs on a busy box, because a program that does not exist still costs whatever
// the shell around it costs to start. The answer had to come from reading whether the
// program exists, not from how long everything took.
//
// Two shapes are legitimate and are not counted:
//
//   - a sleep inside a poll loop is a POLL INTERVAL: the loop returns on the first
//     observation, so a slow machine costs extra iterations and nothing else.
//   - a sleep inside a goroutine is a PRODUCER being slow on purpose, which is how a
//     test proves something settles rather than assumes it.
//
// "Inside" is decided by the braces, not by a window of nearby lines: walk up from the
// sleep to the header of the block that contains it. A window is easier to write and
// wrong in the direction that matters — an appended sleep lands within forty lines of
// the previous test's loop and would pass.
//
// What is left is the shape that was wrong: a sleep in a test body waiting for a state
// to arrive. The three that remain are here by name with the reason, so a new one
// cannot ride along unnoticed and cannot be added without writing down why.
var allowedStandalone = []struct {
	file   string
	needle string
	why    string
}{
	{
		file:   "internal/daemon/daemon_test.go",
		needle: `case "sleep":`,
		why:    "the helper child IS the long-running program under test; its sleep is the fixture",
	},
	{
		file:   "internal/mcp/ext_url_native_peer_test.go",
		needle: "handshakes.Add(1)",
		why:    "an HTTP handler holding the handshake open so every racing ask is inside the mount",
	},
	{
		file:   "internal/webui/clients_test.go",
		needle: `reg.add("10.0.0.9:1234"`,
		why:    "a gap between two records so oldest-first has an order to read",
	},
	{
		file:   "internal/task/task_test.go",
		needle: "second := m.Start(Upload",
		why:    "a gap between two records so newest-first has an order to read",
	},
	{
		file:   "internal/task/task_test.go",
		needle: "close(stop)",
		why:    "a soak window: how long the hammering runs is the subject, not a wait for a state",
	},
	{
		file:   "internal/sshclient/pool_test.go",
		needle: "dialCount.Add(1)",
		why:    "a dialer that is deliberately slow, so the single flight has something to share",
	},
	{
		file:   "internal/extensions/group_dial_test.go",
		needle: "close(d.done)",
		why:    "two callers must be parked on d.done; the subject is which dial's result wins",
	},
	{
		file:   "internal/jrpc/jrpc_test.go",
		needle: "taken <- frame",
		why:    "a Take must be parked before a call writes; the subject is what the call does to it",
	},
	{
		file:   "internal/jrpc/socket_liveness_test.go",
		needle: "done <- ok",
		why:    "a Take must be parked before Close; the subject is what Close does to it",
	},
	{
		file:   "internal/session/approval_test.go",
		needle: "done <- req",
		why:    "a Wait must be parked before the gate is switched off; the subject is what that wakes",
	},
	{
		file:   "pkg/mcpbridge/bridge_test.go",
		needle: "before := hits.Load()",
		why:    "the silence of a background ping loop can only be observed over a window",
	},
}

func TestTestWaitsAreStatesNotDurations(t *testing.T) {
	// Built from parts so this file does not count itself: the needle would otherwise
	// appear in the line that looks for it.
	needle := "time." + "Sleep("

	cmd := exec.Command("git", "ls-files", "-z", "*_test.go")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	var unowned []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(name)))
		if os.IsNotExist(err) {
			// DELETED BUT NOT YET COMMITTED: git ls-files reads the index, and a file the
			// worktree no longer has is not source to scan. Failing here would report a
			// staging state as a wait-rule violation.
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			if !strings.Contains(line, needle) {
				continue
			}
			if ownedByLoopOrGoroutine(lines, i) {
				continue
			}
			// The reason is looked for on the lines around the sleep, not on the sleep's
			// own line: a fixture writes its records after the gap, and a `case` label sits
			// above a `switch` arm.
			around := strings.Join(lines[max(0, i-8):min(len(lines), i+6)], "\n")
			if allowed(name, around) {
				continue
			}
			unowned = append(unowned, name+":"+strconv.Itoa(i+1)+" "+strings.TrimSpace(line))
		}
	}

	if len(unowned) == 0 {
		return
	}
	t.Errorf("%d sleeps in test bodies wait for a duration: a wait is a state, not a duration — poll what "+
		"you are waiting for and let the producer be slow on purpose. Only a producer or a fixture may "+
		"sleep here, and it has to say so in allowedStandalone with its reason.\nunowned: %s",
		len(unowned), strings.Join(unowned, " | "))
}

// ownedByLoopOrGoroutine reports whether the block that CONTAINS line i was opened by a
// `for` or a `go func`. Braces are counted from the sleep upwards; the first opening
// brace at depth zero is the header of the nearest enclosing block, and the walk stops
// only when a loop or a goroutine is found among the enclosing ones.
func ownedByLoopOrGoroutine(lines []string, i int) bool {
	depth := 0
	for j := i - 1; j >= 0; j-- {
		code := lines[j]
		if k := strings.Index(code, "//"); k >= 0 {
			code = code[:k]
		}
		for k := len(code) - 1; k >= 0; k-- {
			switch code[k] {
			case '}':
				depth++
			case '{':
				if depth > 0 {
					depth--
					continue
				}
				if opensLoopOrGoroutine(code[:k]) {
					return true
				}
				// Not a loop: keep walking for the next enclosing block.
			}
		}
	}
	return false
}

func opensLoopOrGoroutine(header string) bool {
	h := strings.TrimSpace(header)
	return h == "for" || strings.HasPrefix(h, "for ") || strings.HasPrefix(h, "go func")
}

func allowed(file, around string) bool {
	for _, a := range allowedStandalone {
		if a.file == file && strings.Contains(around, a.needle) {
			return true
		}
	}
	return false
}
