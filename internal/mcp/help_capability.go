package mcp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/capability"
)

// capabilityPage is `help capability`, GENERATED from the capability table.
//
// The vocabulary was invisible: `get ext <name>` prints `allow: [shell.input, …]`,
// `get … --op sha256` says "and the filesystem capability", `write` mentions "a session's
// paths rule" — and no page said what the names are, what the column beside them means, or
// what a refusal looks like. The list cannot be hand-written: it is the table the gates
// consult, so a copy drifts the day a capability is added (the same reason the flag list
// and the argument pages are derived).
func capabilityPage() string {
	caps := capability.All()
	ids := make([]string, 0, len(caps))
	for _, c := range caps {
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)

	var b strings.Builder
	b.WriteString("capability — the names an extension's (and a session's) gate is written in\n\n")
	b.WriteString("A capability is ONE permission, named `noun.verb`: `shell.input` is \"type into a\n")
	b.WriteString("channel\", `file.write` is \"change a file\". A gate is a set of them — an extension's\n")
	b.WriteString("`allow` in config.toml, a session's template — and everything outside the set is\n")
	b.WriteString("refused, not\n")
	b.WriteString("trimmed. This list is generated from the table the gates themselves consult.\n\n")
	fmt.Fprintf(&b, "%d capabilities\n\n", len(caps))
	// The three facts that decide what a caller does with a name: which gate it sits
	// behind, whether it needs review, and whether it touches a path.
	for _, id := range ids {
		c, _ := capability.Lookup(id)
		notes := []string{gateName(c.Gate)}
		if c.Kind != "" {
			notes = append(notes, "review kind "+string(c.Kind))
		}
		if c.Staged {
			notes = append(notes, "staged: the ending key submits")
		}
		if len(c.PathArgs) > 0 {
			notes = append(notes, "path args: "+strings.Join(c.PathArgs, ", "))
		}
		if c.Idempotent {
			notes = append(notes, "idempotent")
		}
		line := "  " + id
		if len(notes) > 0 {
			line += " — " + strings.Join(notes, "; ")
		}
		b.WriteString(line + "\n")
	}
	b.WriteString(`
WHAT A GATE IS MADE OF

  allow  = ["..."]     an extension's list — a key in config.toml, not a flag. THREE
                       SPELLINGS: absent means the narrow set the extension's shape
                       implies (see help ext --all); [] means NOTHING; a list means
                       exactly that list. See help ext.
  paths  = ["..."]     the second gate, matched against the POSIX wire path. A path
                       outside it is refused EVEN WHEN the capability is allowed: the
                       two gates are AND, not OR.

  NOT FLAGS. "create ext x --allow ..." is refused, because an extension is a document
  and its gate is written in the file; the only writers are --template, --values,
  --old-text and --new-text (--old-text/--new-text are edit's, since a create has
  nothing to match against). No directive declares --allow or --paths at all, so a line
  carrying one is refused by name rather than quietly dropped.

A REFUSAL NAMES BOTH SIDES: 403 with "Error-Code: forbidden" when the capability is not
in the set, and the body quotes the capability id and the template's list. A route that
refuses by ROLE instead — the keychain and config-at-rest routes answer 403 to
X-Termcp-Role: agent, and the key list still answers 200 to it (see help ui) — is not
in this table on purpose: a capability is a name a GATE is written in, and no template
can ever hold these keys, so there is no name to put in an allow list. A path
refusal names the pattern that did not match. Review is the other outcome: a capability
whose gate is review answers 202 with review_pending and does not run (see help review) —
that is not a refusal, and it is not a wait either: the call has returned, and the state
changes only when the person decides.
`)
	return b.String()
}

// gateName renders the one word that says what a capability's boundary is, because the
// three gates answer three different questions and a caller that confuses them reads a
// review as a refusal (or waits for a decision that was never going to come).
func gateName(g capability.Gate) string {
	switch g {
	case capability.GateReview:
		return "review: a person decides when review mode is on"
	case capability.GateDevice:
		return "device: authorised by the assignment"
	default:
		return "operator: the human's own surface, never reviewed"
	}
}
