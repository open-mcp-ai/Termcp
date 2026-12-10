package mcp

import (
	"strings"
	"testing"
)

// An extension is a process, and a process holds the script it started with:
// updating that script on the target changes nothing until the session is torn down.
//
// The reconciler could already do that — the MCP tool and the admin API both reach
// it — but the DSL could not, and the DSL is the only entrance an agent gets. So an
// agent that had just updated an extension had no way to say "rebuild it", which is
// the one thing it needed to say.
func TestTermExtApplyRebuildsTheSession(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`)

	// A configuration edit answers with the stored template. It is the DOCUMENT that
	// changed: an extension has no field flags, so "edit one field" is "send the file".
	if updated := termText(t, s, map[string]any{
		"cmd":  `edit ext wire --template $F`,
		"vars": map[string]any{"F": extDoc(`target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`, `description = "hello"`)},
	}); !strings.Contains(updated, "hello") {
		t.Fatalf("edit ext should answer with the template, got %q", updated)
	}

	// apply answers with the reconciler's acknowledgement instead: it stored
	// nothing, it rebuilt the session. If it were an update in disguise the body
	// would carry the template again.
	restarted := termText(t, s, map[string]any{"cmd": `apply ext wire`})
	if !strings.Contains(restarted, "success") {
		t.Errorf("apply ext should reach the retry action, got %q", restarted)
	}
}

// The verb declares no flags at all, so the combination that used to be refused by name
// on `edit` cannot be spelled here — and the old spelling says where the door went
// instead of answering "unknown flag" with a list of host flags under it.
func TestAnApplyAndAnEditAreTwoCalls(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`)

	body := termText(t, s, map[string]any{"cmd": `edit ext wire --apply --description hello`})
	if !strings.Contains(body, "TERM/1 400") {
		t.Fatalf("the retired flag was accepted: %s", body)
	}
	for _, want := range []string{"--apply", "apply ext"} {
		if !strings.Contains(body, want) {
			t.Errorf("the refusal must name %s, got %q", want, body)
		}
	}

	// AND THE VERB ITSELF TAKES NO FLAGS: a caller that carries the old combination over
	// to the new spelling is refused by name rather than half-performed.
	if body := termText(t, s, map[string]any{"cmd": `apply ext wire --description hello`}); !strings.Contains(body, "TERM/1 400") {
		t.Errorf("apply ext accepted --description, which nothing reads: %s", body)
	}
}

// TestApplyExtWalksEveryTemplate pins the scope that names nobody.
//
// A CHANGED TEMPLATE HAS NO OTHER DOOR: a read brings in a name it has never seen and
// never re-reads one it already knows, so a git pull that moved three documents left the
// runtime on the old ones until somebody named each of them by hand. A DELETED one had no
// door at all — the store stops listing a name it does not have, so nothing ever passed
// over it and its process kept running.
func TestApplyExtWalksEveryTemplate(t *testing.T) {
	s := newExtensionTestServer(t)
	for _, name := range []string{"kept", "moved", "gone"} {
		createExtFromDoc(t, s, name, `target = "internal"`, `mode = "pipe"`, `command = "cat"`)
	}

	// TWO CHANGES THAT NEVER WENT THROUGH THE STORE: one document edited under it, one
	// removed entirely. Neither raises the event the reconciler listens for.
	edited := extDoc(`target = "internal"`, `mode = "pipe"`, `command = "cat"`, `description = "moved on"`)
	if got := termText(t, s, map[string]any{
		"cmd":  `write internal file ext:moved/config.toml --data $D`,
		"vars": map[string]any{"D": edited},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("the file write was refused: %s", got)
	}
	if got := termText(t, s, map[string]any{"cmd": `rm internal file ext:gone/config.toml`}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("the file removal was refused: %s", got)
	}

	body := termText(t, s, map[string]any{"cmd": "apply ext"})
	for _, want := range []string{"rebuilt", "moved", "unchanged", "kept", "removed", "gone", "success"} {
		if !strings.Contains(body, want) {
			t.Errorf("apply ext does not report %q:\n%s", want, body)
		}
	}

	// THE TEMPLATE THAT LEFT THE DISK IS NOT THERE TO BE LISTED, and that is the half a
	// reader cannot check from the status: the row disappears on its own, so the process it
	// left behind had nothing left to mention it.
	if got := termText(t, s, map[string]any{"cmd": "ls ext"}); strings.Contains(got, "gone") {
		t.Errorf("a template whose file is gone is still listed:\n%s", got)
	}
}

// AN EMPTY STORE IS NOT THE SAME ANSWER AS "everything already matched", and the reply
// says which: a caller reading "nothing was rebuilt" would look for the defect in the
// wrong place.
func TestApplyExtOnAnEmptyStore(t *testing.T) {
	s := newExtensionTestServer(t)
	if body := termText(t, s, map[string]any{"cmd": "apply ext"}); !strings.Contains(body, "no extension templates on disk") {
		t.Errorf("apply ext over nothing does not say so:\n%s", body)
	}
}

// The word is in the table the parser and the help page both read, so `help edit` points
// at it without a second list to keep in step.
func TestHelpEditPointsAtApply(t *testing.T) {
	s := newTestServer(t)
	// THE SHORT PAGE IS THE FLAG TABLE, so the pointer lives on the full one — and that is
	// the page an agent reads after `edit ext <name> --apply` was refused by name.
	got := termText(t, s, map[string]any{"cmd": "help edit --all"})
	if !strings.Contains(got, "apply ext") {
		t.Errorf("help edit does not say where re-reading the document went: %q", got)
	}

	// AND THE VERB IT POINTS AT IS A PAGE OF ITS OWN, with both forms on it: the one case
	// a reader has to tell apart is every template versus one.
	applyPage := termText(t, s, map[string]any{"cmd": "help apply --all"})
	for _, want := range []string{"apply ext", "every template", "retried"} {
		if !strings.Contains(applyPage, want) {
			t.Errorf("help apply is missing %q:\n%s", want, applyPage)
		}
	}
}

// `help ext` listed five verbs, none of which could rebuild an extension, so an
// agent that had just updated one had nothing to ask. The verbs stay derived; the
// capability they cannot express is the one line this adds.
func TestHelpExtSaysAnExtensionCanBeRebuilt(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help ext"})

	// "torn down" WAS THE WORD for what applying does to the session. The page says what
	// the CALLER gets — the new code running — because "torn down" described the mechanism
	// to a reader who wanted the outcome. What must survive is the grammar hint, the line
	// that rebuilds, and the reason it exists.
	for _, want := range []string{"is a node, not a verb", "apply ext", "git pull"} {
		if !strings.Contains(got, want) {
			t.Errorf("help ext is missing %q:\n%s", want, got)
		}
	}
	// The derived half must still be there: the note is an addition, not a
	// replacement for the lines that come from the table.
	if !strings.Contains(got, "edit host|ext|alias <name>") {
		t.Errorf("help ext lost its derived verb lines:\n%s", got)
	}
}

// A SCRIPT IS NOT IN THE DOCUMENT, and that is the case the verb exists for: a git pull
// replaces the file beside config.toml, the command line in it stays identical, and the
// process goes on running the code it started with. While only the document was compared,
// `apply ext <name>` answered "config.toml already said what this extension is doing" and
// the new code never ran.
func TestApplyExtPicksUpAFileBesideTheTemplate(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "scripted", `target = "internal"`, `mode = "pipe"`, `command = "sh"`)

	// WRITTEN THROUGH THE SAME DOOR AN AUTHOR HAS, so the file is really on disk beside the
	// document rather than in some fixture the reconciler would never look at.
	if got := termText(t, s, map[string]any{
		"cmd":  `write internal file ext:scripted/run.sh --data $D`,
		"vars": map[string]any{"D": "echo one\n"},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("the script could not be written: %s", got)
	}
	// THE PHRASE HAS TO BE THE POSITIVE ONE. "nothing it can see had changed" contains
	// "had changed" as a substring, so the weak assertion passed against a walk that never
	// looked at the directory at all.
	first := termText(t, s, map[string]any{"cmd": `apply ext scripted`})
	if !strings.Contains(first, "something had changed") {
		t.Fatalf("the first apply did not bring the extension up: %s", first)
	}

	// The document is untouched from here on. Only the script moves, and it is a different
	// size as well as a different mtime so the test does not lean on clock granularity.
	if got := termText(t, s, map[string]any{
		"cmd":  `write internal file ext:scripted/run.sh --data $D`,
		"vars": map[string]any{"D": "echo two, and a longer line\n"},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("the script could not be rewritten: %s", got)
	}
	applied := termText(t, s, map[string]any{"cmd": `apply ext scripted`})
	if !strings.Contains(applied, "something had changed") {
		t.Errorf("a rewritten script was not applied — the process still runs the old one:\n%s", applied)
	}
}
