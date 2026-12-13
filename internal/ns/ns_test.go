package ns

import (
	"strings"
	"testing"
)

// mcpInvalidSentinel mirrors internal/mcp.invalidNamespace. internal/mcp installs
// it as the caller namespace when an X-Termcp-Namespace header fails
// ValidCallerName, and relies on Reachable/Listable treating it as an ordinary
// non-empty caller namespace that matches no resource. The constant is
// unexported in internal/mcp, so it is copied here; if the two drift, the
// isolation test below still pins the property for any value of this shape.
var mcpInvalidSentinel = "ns:" + string(rune(0)) + "invalid"

// access reports the pair of answers a consumer gets for one resource/caller
// pair: guard.go and term_directives.go ask Reachable, handlers.go asks Listable.
func access(namespace, callerNS string) (reachable, listable bool) {
	return Reachable(namespace, callerNS), Listable(namespace, callerNS)
}

func TestForExtensionsAppendsTheTargetOrFallsBackToTheRoot(t *testing.T) {
	cases := []struct {
		target, want string
	}{
		{"build-host", "ext:build-host"},
		{"  build-host  ", "ext:build-host"},
		{"user@10.0.0.5:22", "ext:user@10.0.0.5:22"},
		{"", "ext"},
		{"   ", "ext"},
	}
	for _, tc := range cases {
		if got := ForExtensions(tc.target); got != tc.want {
			t.Errorf("ForExtensions(%q) = %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestIsExtensionsMatchesTheRootAndItsChildrenOnly(t *testing.T) {
	cases := []struct {
		namespace string
		want      bool
	}{
		{"ext", true},
		{"ext:build-host", true},
		{"ext:", true},
		{ForExtensions("x"), true},
		{"", false},
		{"extra", false},    // shares the letters, not the root
		{"ext-host", false}, // no separator
		{"EXT", false},      // case-sensitive
		{" ext", false},     // not trimmed: the stored value is compared as-is
		{"ns:ext", false},   // a caller that named itself "ext"
		{ForCaller("alice"), false},
	}
	for _, tc := range cases {
		if got := IsExtensions(tc.namespace); got != tc.want {
			t.Errorf("IsExtensions(%q) = %v, want %v", tc.namespace, got, tc.want)
		}
	}
}

func TestHiddenCoversInfrastructureButNeverCallersOrTheDefault(t *testing.T) {
	cases := []struct {
		namespace string
		want      bool
	}{
		{"ext", true},
		{"ext:build-host", true},
		{"", false},
		{ForCaller("alice"), false},
		{mcpInvalidSentinel, false},
	}
	for _, tc := range cases {
		if got := Hidden(tc.namespace); got != tc.want {
			t.Errorf("Hidden(%q) = %v, want %v", tc.namespace, got, tc.want)
		}
	}
}

func TestForCallerPrefixesTheNameAndLeavesBlankAsTheDefault(t *testing.T) {
	cases := []struct {
		name, want string
	}{
		{"alice", "ns:alice"},
		{"  alice\t", "ns:alice"},
		{"ext", "ns:ext"}, // a caller cannot claim the extension root
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := ForCaller(tc.name); got != tc.want {
			t.Errorf("ForCaller(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCallerOfReversesForCallerAndRejectsEverythingElse(t *testing.T) {
	cases := []struct {
		namespace string
		wantName  string
		wantOK    bool
	}{
		{ForCaller("alice"), "alice", true},
		{"ns:build-agent-2", "build-agent-2", true},
		{"ns:", "", false},
		{"ns", "", false},
		{"", "", false},
		{"ext", "", false},
		{ForExtensions("build-host"), "", false},
		{"NS:alice", "", false},
		{"xns:alice", "", false},
	}
	for _, tc := range cases {
		name, ok := CallerOf(tc.namespace)
		if name != tc.wantName || ok != tc.wantOK {
			t.Errorf("CallerOf(%q) = (%q, %v), want (%q, %v)", tc.namespace, name, ok, tc.wantName, tc.wantOK)
		}
	}
}

func TestValidCallerNameAcceptsTheNarrowCharsetAndBlank(t *testing.T) {
	for _, name := range []string{
		"alice", "Build-Agent_2", "a.b.c", "0", "  alice  ", "", "   ",
		strings.Repeat("a", 64),
	} {
		if err := ValidCallerName(name); err != nil {
			t.Errorf("ValidCallerName(%q) = %v, want nil", name, err)
		}
	}
}

func TestValidCallerNameRefusesLongNamesAndForeignCharacters(t *testing.T) {
	cases := []struct {
		name    string
		wantMsg string // empty means the name must be accepted
	}{
		{strings.Repeat("a", 65), "longer than 64"},
		{strings.Repeat("é", 33), "longer than 64"}, // 66 bytes: the limit counts bytes
		{"bad/name", "may only contain"},
		{"ns:alice", "may only contain"}, // a caller cannot pre-spell a namespace
		{"a b", "may only contain"},
		{"café", "may only contain"},
		{"\x00invalid", "may only contain"},
		{"alice\n", ""}, // trailing newline is trimmed, so this one is valid
	}
	for _, tc := range cases {
		err := ValidCallerName(tc.name)
		if tc.wantMsg == "" {
			if err != nil {
				t.Errorf("ValidCallerName(%q) = %v, want nil", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("ValidCallerName(%q) = nil, want an error containing %q", tc.name, tc.wantMsg)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("ValidCallerName(%q) = %q, want it to contain %q", tc.name, err, tc.wantMsg)
		}
	}
}

func TestOperatorReachesEverythingButListsOnlyNonInfrastructure(t *testing.T) {
	cases := []struct {
		namespace     string
		reach, listed bool
	}{
		{"", true, true},
		{ForCaller("alice"), true, true},
		{ForCaller("bob"), true, true},
		{"ext", true, false},
		{ForExtensions("build-host"), true, false},
	}
	for _, operator := range []string{"", "   "} {
		for _, tc := range cases {
			r, l := access(tc.namespace, operator)
			if r != tc.reach || l != tc.listed {
				t.Errorf("caller %q on %q: reachable=%v listable=%v, want %v/%v",
					operator, tc.namespace, r, l, tc.reach, tc.listed)
			}
		}
	}
}

func TestNamespacedCallerReachesAndListsOnlyItsOwnExactNamespace(t *testing.T) {
	alice := ForCaller("alice")
	cases := []struct {
		namespace string
		want      bool
	}{
		{alice, true},
		{"  " + alice + " ", true}, // the stored value is trimmed before comparing
		{ForCaller("bob"), false},
		{ForCaller("alic"), false},   // no prefix match
		{ForCaller("alice2"), false}, // no prefix match the other way
		{"", false},                  // the shared default is not the caller's
		{"ext", false},
		{ForExtensions("build-host"), false},
	}
	for _, tc := range cases {
		r, l := access(tc.namespace, alice)
		if r != tc.want || l != tc.want {
			t.Errorf("caller %q on %q: reachable=%v listable=%v, want %v",
				alice, tc.namespace, r, l, tc.want)
		}
	}
}

func TestCallerNamedExtCannotReachTheExtensionLayer(t *testing.T) {
	caller := ForCaller("ext")
	for _, target := range []string{"ext", ForExtensions("build-host")} {
		if r, l := access(target, caller); r || l {
			t.Errorf("caller %q on %q: reachable=%v listable=%v, want both false", caller, target, r, l)
		}
	}
}

// TestForgedNamespaceIsIsolatedNotWidened pins the property internal/mcp's
// sentinel depends on. withCallerNamespace maps a header that fails
// ValidCallerName to "ns:" + NUL + "invalid" instead of "", because "" is the
// operator and would widen access to every session. For that to isolate, ns
// must treat the sentinel as a non-empty caller namespace that equals no
// resource a valid name can produce.
func TestForgedNamespaceIsIsolatedNotWidened(t *testing.T) {
	// The forged names that internal/mcp maps to the sentinel are all refused
	// here, which is the trigger for the sentinel in the first place.
	for _, forged := range []string{"bad/name", "ns:alice", "../alice", strings.Repeat("a", 65), "\x00invalid"} {
		if ValidCallerName(forged) == nil {
			t.Errorf("ValidCallerName(%q) = nil; a forged name must be refused so the sentinel is installed", forged)
		}
	}

	// The sentinel's own suffix is not a valid caller name, so no honoured
	// header can produce a resource tagged with it.
	suffix := strings.TrimPrefix(mcpInvalidSentinel, Callers+":")
	if ValidCallerName(suffix) == nil {
		t.Fatalf("sentinel suffix %q passes ValidCallerName; a real caller could own the sentinel", suffix)
	}

	// Whatever the sentinel is compared against, it reaches and lists nothing.
	for _, target := range []string{
		"",
		ForCaller("alice"),
		ForCaller("invalid"),
		"ext",
		ForExtensions("build-host"),
	} {
		if r, l := access(target, mcpInvalidSentinel); r || l {
			t.Errorf("sentinel caller on %q: reachable=%v listable=%v, want both false (isolated)", target, r, l)
		}
	}

	// Contrast: the empty caller is the operator. That is the widening the
	// sentinel exists to prevent, so the test pins it too; if "" stopped
	// meaning operator, the reason for the sentinel would be gone and this
	// test should be revisited.
	if r, _ := access(ForCaller("alice"), ""); !r {
		t.Errorf("empty caller on %q: reachable=false; the empty caller is the operator", ForCaller("alice"))
	}
}

func TestForbiddenForeignNamesTheCallerAndNothingElse(t *testing.T) {
	cases := []struct {
		callerNS, wantName string
	}{
		{ForCaller("alice"), "namespace alice:"},
		{"ext", "namespace ext:"}, // not a caller namespace: echoed as-is
	}
	for _, tc := range cases {
		msg := ForbiddenForeign(tc.callerNS)
		if !strings.Contains(msg, tc.wantName) {
			t.Errorf("ForbiddenForeign(%q) = %q, want it to contain %q", tc.callerNS, msg, tc.wantName)
		}
		if !strings.Contains(msg, "session_start") {
			t.Errorf("ForbiddenForeign(%q) = %q, want it to point at session_start", tc.callerNS, msg)
		}
	}
	if msg := ForbiddenForeign(ForCaller("alice")); strings.Contains(msg, "ns:alice") {
		t.Errorf("ForbiddenForeign shows the raw namespace; it should show the caller name")
	}
}
