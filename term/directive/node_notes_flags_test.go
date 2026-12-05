package directive

import (
	"regexp"
	"testing"
)

// declaredFlags is every flag any verb actually accepts, keyed without the leading dashes.
func declaredFlags() map[string]bool {
	out := map[string]bool{}
	for _, op := range Ops() {
		for _, f := range op.FlagNames() {
			out[f] = true
		}
	}
	return out
}

// flagMention finds `--some-flag` in prose. The leading dashes are required, which is what
// separates a flag from an em dash or a hyphenated word.
var flagMention = regexp.MustCompile(`--[a-z][a-z0-9-]+`)

// TestNodeNotesOnlyNameFlagsThatExist pins the layer the dogfood pass reached for and the
// `--all` pages did not: `help ext` is the SHORT page, and it is the one a caller gets by
// asking the obvious question.
//
// THE NOTES TAUGHT SEVEN FLAGS THAT WERE DELETED. `--command`, `--mode pipe`,
// `--termcp-tool`, `--resident`, `--idle-timeout`, `--allow` and `--paths` were removed
// when the extension became a document, and the detail page was rewritten at the time —
// but nodeNotes is a second prose layer, and every one of those spellings is refused by
// the parser now. A caller that read this page and typed what it taught got
// `unknown flag for create: --command`, and the refusal's hint names host flags, which
// reads as "extensions cannot be created at all".
//
// The rule is mechanical on purpose: nodeNotes may describe, but a `--flag` it prints has
// to be one some verb accepts. Prose that needs to name a RETIRED flag belongs in the
// migration table (RetiredFlags), which says what replaced it.
func TestNodeNotesOnlyNameFlagsThatExist(t *testing.T) {
	known := declaredFlags()
	if len(known) < 30 {
		t.Fatalf("only %d flags were collected from Ops(), which is too few to be the real "+
			"surface — the extraction has drifted, not the notes", len(known))
	}
	for node, note := range nodeNotes {
		for _, mention := range flagMention.FindAllString(note, -1) {
			if !known[mention[2:]] {
				t.Errorf("help %s teaches %s, which no verb accepts: a caller that types it "+
					"gets `unknown flag`", node, mention)
			}
		}
	}
}

// TestSummaryKeysAreDeclaredFlags pins the other half of the same drift.
//
// A SUMMARY IS A SECOND TRUTH. sharedFlagSummaries carries one line per flag so a migrated
// verb can print a table instead of a bare name list — and it kept lines for flags that no
// verb declares any more (`--command`, `--allow`, `--resident`, …). They were unreachable
// (a table only prints the flags the verb declares), so nothing showed them, and they
// would have been copied by whoever next described the extension. A line for a flag that
// cannot be typed is a description of something that does not exist.
func TestSummaryKeysAreDeclaredFlags(t *testing.T) {
	known := declaredFlags()
	for verb, byFlag := range flagSummaries {
		var opFlags map[string]bool
		if op, ok := opNamed(verb); ok {
			opFlags = map[string]bool{}
			for _, f := range op.FlagNames() {
				opFlags[f] = true
			}
		}
		for flag := range byFlag {
			if opFlags != nil && !opFlags[flag] {
				t.Errorf("flagSummaries[%s] describes --%s, which %s does not accept", verb, flag, verb)
			}
			if !known[flag] {
				t.Errorf("flagSummaries[%s] describes --%s, which no verb accepts", verb, flag)
			}
		}
	}
	for flag := range sharedFlagSummaries {
		if !known[flag] {
			t.Errorf("sharedFlagSummaries describes --%s, which no verb accepts: a summary "+
				"of a flag that cannot be typed is a description of something that does not exist", flag)
		}
	}
}

// opNamed finds one verb's Op.
func opNamed(name string) (Op, bool) {
	for _, op := range Ops() {
		if op.Name == name {
			return op, true
		}
	}
	return Op{}, false
}
