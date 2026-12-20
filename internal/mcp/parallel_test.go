package mcp

import (
	"strings"
	"testing"
)

// TestAmpersandRunsStatementsConcurrently pins that `&` is not decorative.
//
// It used to be: the shell parser reports `a & b` as two statements and records the
// parallelism in a Background flag that NOTHING read, so the line ran sequentially
// while reading as parallel. A silent semantic reversal is worse than a refusal.
//
// WHAT IS NOT ASSERTED HERE IS A DURATION. Two earlier versions compared timings —
// first against a fixed 70% of a sequential batch, then against 90% — and both were
// measuring the runner's mood rather than `&`: since issue #156 a pty wait ends when
// the stream goes quiet, so one statement, two sequential statements and a parallel
// batch all cost roughly the same quiet window, and the ratio moved from 0.71 to 0.94
// between an idle machine and a loaded one on unchanged code. Concurrency itself is
// pinned deterministically in term/execute_test.go, where the handler is the test's
// own and the members of a group wait at a gate for each other. What is left for this
// test is the half only the real server can show: a batch over two channels produces
// one slot per statement, in the order written, with both outputs present.
func TestAmpersandRunsStatementsConcurrently(t *testing.T) {
	s := newTestServer(t)
	h1 := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h1})
	// TWO CHANNELS, so the two statements of the batch have a stream each: two runs on
	// ONE channel are concurrent but share a stream, and a pty wait ends when ITS stream
	// goes quiet — each run would keep restarting the other's quiet clock.
	h2 := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h2})

	const window = 2.0
	// THE SHELL LINE RIDES IN args: `run` takes exactly one variable reference, and
	// the value is what the terminal reads.
	run := func(cmd string, args ...any) string {
		t.Helper()
		call := map[string]any{"cmd": cmd, "timeout": window}
		if len(args) > 0 {
			call["args"] = args
		}
		return termText(t, s, call)
	}

	seq := run("run "+h1+" $1; run "+h2+" $2", "echo ONE", "echo TWO")
	if n := strings.Count(seq, "TERM/1 "); n != 2 {
		t.Fatalf("the sequential baseline must produce 2 slots, got %d", n)
	}
	par := run("run "+h1+" $1 & run "+h2+" $2", "echo ONE", "echo TWO")
	if n := strings.Count(par, "TERM/1 "); n != 2 {
		t.Fatalf("the parallel batch must still produce one slot per statement, got %d:\n%s", n, par)
	}
	// BOTH STATEMENTS RAN: a group that silently dropped a member would still produce
	// two slots, both empty.
	for _, want := range []string{"ONE", "TWO"} {
		if !strings.Contains(par, want) {
			t.Errorf("the parallel batch lost a statement's output %q:\n%s", want, par)
		}
	}
}

// TestParallelSlotsKeepCommandOrder pins that a batch reports its slots in the order
// the caller wrote them. Slots are addressed positionally, so completion order would
// make the reply's meaning depend on which command happened to finish first.
func TestParallelSlotsKeepCommandOrder(t *testing.T) {
	s := newTestServer(t)
	h1 := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h1})
	h2 := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h2})

	out := termText(t, s, map[string]any{
		"cmd":     "run " + h1 + " $1 & run " + h2 + " $2",
		"args":    []any{"echo FIRST", "echo SECOND"},
		"timeout": float64(2),
	})
	i1 := strings.Index(out, "FIRST")
	i2 := strings.Index(out, "SECOND")
	if i1 < 0 || i2 < 0 {
		t.Fatalf("both outputs must be present:\n%s", out)
	}
	if i1 > i2 {
		t.Errorf("slots were collected by completion order, not command order:\n%s", out)
	}
}

// TestSemicolonStillSeparatesSequentially pins that `;` did not become `&`:
// the separator is not a concurrency operator.
func TestSemicolonStillSeparatesSequentially(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{
		"cmd":     "run " + h + " $1; run " + h + " $2",
		"args":    []any{"echo ONE", "echo TWO"},
		"timeout": float64(2),
	})
	if n := strings.Count(out, "TERM/1 "); n != 2 {
		t.Errorf("expected 2 slots, got %d:\n%s", n, out)
	}
	if !strings.Contains(out, "ONE") || !strings.Contains(out, "TWO") {
		t.Errorf("both statements must run:\n%s", out)
	}
}
