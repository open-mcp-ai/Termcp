package mcp

// `vars` ACCEPTS THE SAME VALUES `args` DOES — AND `secrets` DOES NOT.
//
// The two named tables are one substitution mechanism with two records: vars is
// logged, secrets is not. Their VALUES were the one place they disagreed with `args`,
// and the disagreement was invisible until a caller hit it: `vars: {"F": {json}}` was
// refused with "must be a string" while `args: {"F": {json}}` was accepted, so the same
// frame in the same slot worked under one name and not the other.
//
// The asymmetry that remains is deliberate: a credential is text. Accepting an object
// in `secrets` would accept a shape nothing needs, and the failure mode of getting it
// wrong is a log line where a value should be.

import (
	"strings"
	"testing"
)

// TestVarsTakesAnObjectWhereSecretsTakesAString pins both halves in one place, because
// they are one decision: vars follows args, secrets does not.
func TestVarsTakesAnObjectWhereSecretsTakesAString(t *testing.T) {
	s := newTestServer(t)

	// vars: an object value becomes its compact JSON, exactly as in args.
	got := termText(t, s, map[string]any{
		"cmd":     "call s:1 cdp:1 $FRAME",
		"vars":    map[string]any{"FRAME": map[string]any{"method": "Page.navigate"}},
		"dry_run": true,
	})
	if want := `{"method":"Page.navigate"}`; !strings.Contains(got, want) {
		t.Fatalf("vars did not expand an object value to its JSON text:\n%s", got)
	}

	// vars: a string is still verbatim — the object form did not become a JSON encoder
	// for everything, which would have changed how `$NAME` expands for every caller.
	if got := termText(t, s, map[string]any{
		"cmd":     "run use:internal $LINE",
		"vars":    map[string]any{"LINE": "echo hi"},
		"dry_run": true,
	}); !strings.Contains(got, "echo hi") {
		t.Fatalf("a string value is no longer verbatim:\n%s", got)
	}

	// secrets: an object is still refused, and the refusal names the entry.
	if _, err := parseTermArgs(map[string]any{
		"cmd":     "run use:internal $TOKEN",
		"secrets": map[string]any{"TOKEN": map[string]any{"a": 1}},
	}); err == nil || !strings.Contains(err.Msg, "secrets[TOKEN] must be a string") {
		t.Fatalf("secrets accepted a non-string value: %v", err)
	}
}
