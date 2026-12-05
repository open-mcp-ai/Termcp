package directive

import (
	"strings"
	"testing"
)

// A PAGE'S PLACEHOLDER IS NOT A LINE TO SEND, and saying so is the whole fix: the usage
// lines spell the variable part `<host>`, `<channel>`, `<a>`, `<name>`, and `<` is the
// shell's input redirect. So a reader who types the page's own template verbatim was told
// "does not take a redirect, and everything after the < was cut off" — a true sentence
// about a line nobody meant to write — or, on a verb that takes a payload, "needs a
// target" while the target sat in plain sight.
//
// Three dogfood rounds reported this from three directions; it is one cause.
func TestAPlaceholderSaysWhatItIs(t *testing.T) {
	for _, line := range []string{
		"connect <host>",
		"open <session> mcp <url>",
		"create ext <name> --template @config.toml",
		"read <a> file /src | write <b> file /dst",
		"run <channel> $1",
	} {
		_, err := Parse(line)
		if err == nil {
			t.Fatalf("%q parsed; a template is not a call", line)
		}
		msg := err.Error()
		if !strings.Contains(msg, "PLACEHOLDER") {
			t.Errorf("%q: the refusal does not say the word is a placeholder:\n%s", line, msg)
		}
		// The old messages, which describe a redirect or a missing target instead.
		for _, wrong := range []string{"does not take a redirect", "needs a target"} {
			if strings.Contains(msg, wrong) {
				t.Errorf("%q: still reads as %q:\n%s", line, wrong, msg)
			}
		}
		// A refusal is only useful if it says what to do instead.
		if !strings.Contains(msg, "ls host") {
			t.Errorf("%q: the refusal does not name where a real name comes from:\n%s", line, msg)
		}
	}
}

// A REAL REDIRECT IS STILL A REAL REDIRECT. The narrow shape is what keeps the two apart:
// `<name>` is a placeholder, `a>out.txt` and `2>/dev/null` are the caller's own redirects
// and must keep the message that explains why they were cut off.
func TestARedirectIsNotMistakenForAPlaceholder(t *testing.T) {
	for _, line := range []string{`write s:1 file /x --data a>out.txt`} {
		_, err := Parse(line)
		if err == nil {
			t.Fatalf("%q parsed; this verb does not take a redirect", line)
		}
		if strings.Contains(err.Error(), "PLACEHOLDER") {
			t.Errorf("%q: a real redirect was reported as a placeholder:\n%s", line, err)
		}
	}
	for _, word := range []string{"<host>", "<a>", "<session-2>", "<target.id>"} {
		if !isPlaceholder(word) {
			t.Errorf("%q is a placeholder", word)
		}
	}
	for _, word := range []string{"a>out.txt", "2>/dev/null", "<>", "< a>", "<a b>"} {
		if isPlaceholder(word) {
			t.Errorf("%q is not a placeholder", word)
		}
	}
}
