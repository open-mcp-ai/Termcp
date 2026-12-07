package directive

import (
	"strings"
	"testing"
)

// TestAZeroChannelIndexIsToldTheIndexesStartAtOne pins the sentence that unsticks a
// caller, not just the refusal.
//
// `<session>:0` LOOKS LIKE "the first channel" TO ANYONE COUNTING FROM ZERO, and it is
// refused for a different reason — a handle whose index is 0 names the session itself.
// So the refusal used to say "needs a CHANNEL, not ..., use <session>:N", which is true
// and points at a spelling the caller believes it already wrote. A dogfood reader took
// the next step of blaming its own quoting instead.
func TestAZeroChannelIndexIsToldTheIndexesStartAtOne(t *testing.T) {
	problem := ChannelTargetProblem(Op{Name: "read"}, "a1f3:0")
	if !strings.Contains(problem, "START AT 1") {
		t.Errorf("a zero index is not told where the counting starts:\n%s", problem)
	}
	if !strings.Contains(problem, "`a1f3:1`") {
		t.Errorf("the reply does not name the channel it should have used:\n%s", problem)
	}

	// A target that is merely a session must not get the index-0 sentence: it is not the
	// mistake, and a page that explains a thing the caller did not do is noise.
	if bare := ChannelTargetProblem(Op{Name: "read"}, "a1f3"); strings.Contains(bare, "START AT 1") {
		t.Errorf("a bare session was told about channel indexes:\n%s", bare)
	}
}
