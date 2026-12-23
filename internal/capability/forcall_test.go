package capability

import "testing"

// THE ACTIONS OF ONE TOOL ARE CAPABILITIES OF THEIR OWN (issue #408).
//
// `forward` is three capabilities, and a template's allow list names one of them. The
// guard asked the tool's own row, which is forward.open, so a template granted
// forward.list could list nothing and close nothing: the grant was one nothing could
// spend, and the way out of a wedged tunnel (close it) was refused for holding the
// permission to open a port.
func TestForCallReadsTheAction(t *testing.T) {
	cases := []struct {
		tool, action, want string
	}{
		{"forward", "list", ForwardList},
		{"forward", "close", ForwardClose},
		// AN ACTION THE MAP DOES NOT NAME IS THE TOOL'S ROW: the narrower reading of an
		// unknown word. Opening a port is forward.open whatever direction it takes.
		{"forward", "local", ForwardOpen},
		{"forward", "remote", ForwardOpen},
		{"forward", "", ForwardOpen},
		// A TOOL WITH ONE CAPABILITY IS UNAFFECTED BY THE MAP EXISTING.
		{"file_read", "", "file.read"},
	}
	for _, c := range cases {
		got, ok := ForCall(c.tool, c.action)
		if !ok {
			t.Errorf("ForCall(%q, %q) is not a known call", c.tool, c.action)
			continue
		}
		if got.ID != c.want {
			t.Errorf("ForCall(%q, %q) = %q, want %q", c.tool, c.action, got.ID, c.want)
		}
	}
}
