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
// on `edit` cannot be spelled here.
//
// THE OLD SPELLING IS NOT SOMETHING THIS INTERFACE KNOWS. A caller reads the pages this
// build has, so a paragraph explaining where `--apply` went spends text on a word nobody
// who reads them will type — and a refusal that teaches a retired spelling keeps it alive
// for exactly the readers it was retired for. It is refused like any other flag `edit` does
// not take, and the refusal points at nothing.
func TestAnApplyAndAnEditAreTwoCalls(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`)

	body := termText(t, s, map[string]any{"cmd": `edit ext wire --apply --description hello`})
	if !strings.Contains(body, "TERM/1 400") {
		t.Fatalf("the retired flag was accepted: %s", body)
	}
	if !strings.Contains(body, "unknown flag for edit: --apply") {
		t.Errorf("the refusal is not the ordinary one an unknown flag gets:\n%s", body)
	}
	if strings.Contains(body, "apply ext") {
		t.Errorf("the refusal still teaches what replaced the retired spelling:\n%s", body)
	}

	// AND THE VERB ITSELF TAKES NO FLAGS: a caller that carries an old combination over to
	// the new spelling is refused by name rather than half-performed.
	if body := termText(t, s, map[string]any{"cmd": `apply ext wire --description hello`}); !strings.Contains(body, "TERM/1 400") {
		t.Errorf("apply ext accepted --description, which nothing reads: %s", body)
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

// WHAT A TEMPLATE COSTS TO REMOVE, and what a waiting document looks like — both were
// prose-only or missing until a dogfood run reported them as answers the interface could
// not give: `rm ext` was in a usage line with no body under it, and `pending_change` was a
// field name no page ever showed.
func TestHelpRmSaysWhatRemovingATemplateCosts(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help rm --all"})
	for _, want := range []string{"rm ext", "rm alias", "state file"} {
		if !strings.Contains(page, want) {
			t.Errorf("help rm does not say %q:\n%s", want, page)
		}
	}
	// THE HALF A READER IS ACTUALLY ASKING: does the process keep running?
	for _, want := range []string{"channels", "stays on"} {
		if !strings.Contains(page, want) {
			t.Errorf("help rm does not answer what happens to the instance (%q):\n%s", want, page)
		}
	}

	apply := termText(t, s, map[string]any{"cmd": "help apply --all"})
	for _, want := range []string{"pending_change: true", "next:"} {
		if !strings.Contains(apply, want) {
			t.Errorf("help apply describes pending_change without showing it (%q):\n%s", want, apply)
		}
	}
}

// A DOGFOOD RUN INVENTED A 409. Asked what `rm ext live` would answer for a running
// extension, the agent transferred the rule from `rm <session>` — where a live transcript
// would go unmentioned — and warned that `--force` might be needed. It is not, and the two
// halves of `get ext` were the other thing it could not settle: nothing said which fields
// are the file and which are the process.
func TestHelpRmAndGetExtSayWhichHalfIsWhich(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help rm --all"})
	if !strings.Contains(page, "no --force") {
		t.Errorf("help rm does not rule out --force for a template:\n%s", page)
	}

	ext := termText(t, s, map[string]any{"cmd": "help ext --all"})
	for _, want := range []string{"AS STORED", "AS RUNNING"} {
		if !strings.Contains(ext, want) {
			t.Errorf("help ext does not say which half of a get ext reply is which (%q)", want)
		}
	}
}

// A DOGFOOD RUN ASKED WHETHER `rm ext live` NEEDED --force, and the interface had no
// answer — worse, it had two wrong ones. `--force` was swallowed in silence, and
// `--dry-run`, which every other path treats as a promise not to destroy, deleted the
// template outright. The `rm` page says it plainly for file removal ("a preview that
// silently deletes is worse than no preview at all") and the ext path never got the guard.
func TestRmExtRefusesTheSessionFlags(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "cat"`)

	for _, flag := range []string{"--dry-run", "--force"} {
		body := termText(t, s, map[string]any{"cmd": "rm ext wire " + flag})
		if !strings.Contains(body, "TERM/1 400") {
			t.Fatalf("rm ext accepted %s, so the caller cannot tell what it did:\n%s", flag, body)
		}
		if !strings.Contains(body, flag) {
			t.Errorf("the refusal does not name %s:\n%s", flag, body)
		}
		// THE REFUSAL IS THE WHOLE CALL: a preview that deletes is the defect, and a
		// refusal that deleted anyway would be the same defect with a message.
		if got := termText(t, s, map[string]any{"cmd": "ls ext"}); !strings.Contains(got, "wire") {
			t.Fatalf("%s removed the template it refused to touch:\n%s", flag, got)
		}
	}

	// And the plain form still is the deletion.
	if got := termText(t, s, map[string]any{"cmd": "rm ext wire"}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("rm ext without a flag was refused:\n%s", got)
	}
	if got := termText(t, s, map[string]any{"cmd": "ls ext"}); strings.Contains(got, "wire") {
		t.Errorf("rm ext did not remove the template:\n%s", got)
	}
}
