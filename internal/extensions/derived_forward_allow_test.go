package extensions

import (
	"slices"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/capability"
)

// A TEMPLATE THAT DECLARES A TUNNEL MUST LET THE AGENT SEE IT AND TAKE IT DOWN
// (issue #408).
//
// The derived set used to carry forward.list alone, and the guard read the forward
// tool's own row (forward.open) for every action — so the derived capability was one
// nothing could spend: `ls <session> forward` was refused, and the only way out of a
// tunnel that listens but forwards nothing was closing it, also refused. Opening stays
// out on purpose: it would make the whitelist a way to reach a network the profile did
// not grant.
func TestAFORWARDShapeDerivesListAndCloseButNotOpen(t *testing.T) {
	for _, shape := range []func(e *Extension){
		func(e *Extension) {
			e.Forwards = []ForwardDecl{{DirectionKind: "local", RemoteHost: "127.0.0.1", RemotePort: 22}}
		},
		func(e *Extension) {
			e.Target = ""
			e.Targets = []TargetDecl{{Host: "internal", Forwards: []ForwardDecl{{DirectionKind: "local", RemoteHost: "127.0.0.1", RemotePort: 22}}}}
		},
	} {
		ext := &Extension{Name: "probe", Target: "internal"}
		shape(ext)
		ext.Normalize()
		if err := ext.Validate(); err != nil {
			t.Fatalf("the shape does not validate: %v", err)
		}
		got := DerivedAllow(ext)
		for _, want := range []string{capability.ForwardList, capability.ForwardClose} {
			if !slices.Contains(got, want) {
				t.Errorf("a forward shape derives %v, missing %q", got, want)
			}
		}
		if slices.Contains(got, capability.ForwardOpen) {
			t.Errorf("a forward shape derives %q: opening a listener is the operator's, not the template's", capability.ForwardOpen)
		}
	}
}
