package mcp

import (
	"strings"
	"testing"
)

// TestAChannelFlagOnAFileReadIsRefused pins the refusal, not the silence.
//
// `read <s> file <path> --tail 5` answered 200 with the WHOLE file: --tail, --cursor,
// --stream, --until, --from-line, --screen and the peer flags are declared on the verb,
// so they parse, and the file path never reads them. A caller who asked for the last
// five lines got everything and no way to tell (dogfood round 9).
func TestAChannelFlagOnAFileReadIsRefused(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{
		"read s1 file /x --tail 5",
		"read s1 file /x --from-line 2",
		"read s1 file /x --cursor 5",
		"read s1 file /x --stream all",
		"read s1 file /x --until exit",
		"read s1 file /x --screen",
		"read s1 file /x --since 3",
	} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(got, "400") {
			t.Errorf("%s answered %q, want a refusal", cmd, got)
			continue
		}
		if !strings.Contains(got, "reads a FILE") {
			t.Errorf("%s refused for the wrong reason:\n%s", cmd, got)
		}
	}

	// The flags a file read DOES use are untouched.
	for _, cmd := range []string{
		"read s1 file /x --offset 5 --bytes 10",
		"read s1 file /x --mode hex",
		"read s1 file /x --lines",
	} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if strings.Contains(got, "reads a FILE") {
			t.Errorf("%s was refused a flag a file read takes:\n%s", cmd, got)
		}
	}
}
