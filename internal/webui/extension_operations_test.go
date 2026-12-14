package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// TestTheExtensionPanelHasBothKindsOfOff pins the two answers a person gives about
// an extension, and pins them as SEPARATE CONTROLS.
//
// "Not now" and "not here" are different statements, and a panel with one switch
// has to throw one of them away. Stop is runtime: it closes what is running, a
// restart forgets it, and the next ask undoes it. Disable is a file: it covers
// every host and every later process. The tests in internal/extensions pin the
// behaviour; this one pins that the panel offers both, because a behaviour nobody
// can reach from the UI is a behaviour the person does not have.
func TestTheExtensionPanelHasBothKindsOfOff(t *testing.T) {
	ext := readAssetLF(t, "static/js/extensions.js")

	for _, want := range []string{
		// The card's switch: the file.
		"class=\"ext-card-switch\"",
		"setExtensionEnabled(name, sw.checked, sw)",
		// The card's one slot: the run.
		`data-ext-act="stop"`,
		"stopExtension(name, btn)",
		// The window offers the same two, painted from the frame rather than baked
		// into the markup: a window left open while the extension comes up has to
		// change its own word.
		"if (retry.getAttribute('data-ext-act') === 'stop') stopExtension(name, retry);",
		"retryBtn.setAttribute('data-ext-act', act);",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("extensions.js is missing %q", want)
		}
	}

	// THE BATCH BAR CARRIES ALL FOUR VERBS, and they are built from one table so a
	// key cannot exist without a verb or a verb without a key.
	for _, want := range []string{
		"var EXT_BATCH_VERBS = [",
		"id: 'ext-batch-stop', verb: 'stop'",
		"id: 'ext-batch-start', verb: 'retry'",
		"id: 'ext-batch-disable', verb: 'disable'",
		"id: 'ext-batch-enable', verb: 'enable'",
		"ensureExtBatchVerbKeys()",
		"extBatchVerb(names, def.verb)",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("the batch bar is missing %q", want)
		}
	}

	// AND THEY ARE ONE KEY, NOT FOUR. Four wordless glyphs was the widest thing on
	// the bar in the state that matters (a selection), and two of them — a circled
	// slash and a circled tick — read as the same dot at 14px. The failure mode is a
	// later "helpful" flattening back into a row of icons, which is silent in a
	// browser check and only visible on a narrow column.
	for _, want := range []string{
		"'ext-batch-verbs'",  // the one key on the bar
		"'ext-batch-menu'",   // the menu it drops
		"'nethub-menu-item'", // items, not bar keys
		"data-i18n=\"ext.batch.actions\"",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("the batch verbs must be items of one dropdown; extensions.js is missing %q", want)
		}
	}
	// Every item says its word: an icon-only item would rebuild the very thing the
	// dropdown was made to fix.
	if !strings.Contains(ext, "label.setAttribute('data-i18n', def.labelKey)") {
		t.Error("a batch menu item must carry its label; an icon-only item is the four-glyph bar again, one click deeper")
	}

	// THE TWO KINDS OF OFF REACH DIFFERENT DOORS, which is the whole point: one is a
	// runtime route, the other is the package's switch. Both are one request for the
	// whole selection — the batch path is comma-joined and the verb rides the path.
	for _, want := range []string{
		"req = fetch(path + '/' + verb, { method: 'POST' });",
		"body: JSON.stringify({ enabled: verb === 'enable' })",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("extensions.js is missing %q", want)
		}
	}
}

// TestStopIsOfferedOnlyWhereItMeansSomething keeps the run key from being a key
// that cannot do anything.
//
// A parked extension has no runtime to act on, so the card shows the switch and
// nothing else; an extension that is up shows Stop; one that is down shows the way
// back up. The three cases are one expression, and this test reads it because the
// failure mode — a Stop key on a parked card — is silent otherwise.
func TestStopIsOfferedOnlyWhereItMeansSomething(t *testing.T) {
	ext := readAssetLF(t, "static/js/extensions.js")
	if !strings.Contains(ext, "if (ext.enabled === false) {") {
		t.Error("a parked extension must not offer a run key: the only way up is the switch")
	}
	if !strings.Contains(ext, "} else if (running && !stopped) {") {
		t.Error("Stop must appear only when there is something running and no pause is already set")
	}
	if !strings.Contains(ext, "var running = ext.status === 'available' || (ext.instances > 0);") {
		t.Error("running must read the channels as well as the status: an on-demand extension with callers is running")
	}
}

// TestTheTwoKindsOfOffStaySeparate pins that the card offers the two keys for two
// different questions and never one standing in for the other.
//
// They are orthogonal now, so a stopped-but-enabled extension must show the START key
// beside an ON switch: the switch is what says "installed here", the key is the only
// thing that starts it. If the card hid the key because `stopped` was set, or showed
// Stop because `enabled` was true, a person who re-enabled a stopped extension would
// have no key that brings it up.
func TestTheTwoKindsOfOffStaySeparate(t *testing.T) {
	ext := readAssetLF(t, "static/js/extensions.js")
	// The switch is drawn from `enabled` alone, and the run key from `stopped` — neither
	// reads the other's field, which is what makes them orthogonal on the card too.
	if !strings.Contains(ext, "var stopped = !!ext.stopped;") {
		t.Error("the run key no longer reads `stopped`: an enabled-but-stopped card would offer Stop over nothing")
	}
	if !strings.Contains(ext, "var enabledBox = ext.enabled === false") {
		t.Error("the switch no longer reads `enabled` alone: it must not be moved by a stop")
	}
}

// TestTheStopRouteIsTheRuntimeOne pins the endpoint the card calls, so the key
// cannot drift onto the enable switch (which would make "not now" outlive a
// restart) or onto the retry route (which would make it do nothing).
func TestTheStopRouteIsTheRuntimeOne(t *testing.T) {
	h := readGoSource(t, "handler.go")
	if !strings.Contains(h, `mux.HandleFunc("POST /api/extensions/{name}/stop", h.handleStopExtension)`) {
		t.Error("the stop route is gone, or moved to another verb")
	}
	// There is no start route on purpose: an ask undoes a stop, and the retry route
	// is that ask. A second route would be a second implementation of one verb.
	if strings.Contains(h, `"/start"`) {
		t.Error("a start route is a second door for the same ask; retry already clears the pause")
	}
}

// TestTheSwitchDoesNotResumeAStoppedExtension is the bug this route had: the panel's
// switch went through the same "after an edit, ask for it" tail as a values change, and
// asking is the one thing that clears a person's Stop. So 停止 → 禁用 → 启用 came back
// running, over a decision nobody had retracted.
//
// IT GOES THROUGH THE ROUTE ON PURPOSE. The reconciler's own test proves the walk keeps
// the pause; that test passed while this route quietly undid it, because a test that
// calls the store is not the path a person's click takes.
func TestTheSwitchDoesNotResumeAStoppedExtension(t *testing.T) {
	h := extensionTestHandler(t)
	mux := http.NewServeMux()
	h.Register(mux)

	// A resident template: the only kind where "stopped" and "never asked" differ.
	ext := extensions.Extension{Mode: "pipe"}
	ext.Name = "always"
	ext.Target = "internal"
	ext.Command = "cat"
	ext.Resident = true
	saveTestExtension(t, h, &ext)

	row := func() *extensionSummary {
		return findExtension(getExtensions(t, h), "always")
	}
	waitFor(t, func() bool {
		r := row()
		return r != nil && r.Status == extensions.StatusAvailable
	})

	stop := httptest.NewRecorder()
	mux.ServeHTTP(stop, httptest.NewRequest(http.MethodPost, "/api/extensions/always/stop", nil))
	if stop.Code != http.StatusOK {
		t.Fatalf("stop = %d, want 200 (%s)", stop.Code, stop.Body.String())
	}
	waitFor(t, func() bool {
		r := row()
		return r != nil && r.Stopped && r.Status == extensions.StatusIdle
	})

	// Park it, then wake it: the switch moves, the pause stays.
	for _, enabled := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"enabled": enabled})
		req := httptest.NewRequest(http.MethodPut, "/api/extensions/always", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT enabled=%v = %d (%s)", enabled, rec.Code, rec.Body.String())
		}
		waitFor(t, func() bool {
			r := row()
			return r != nil && r.Enabled == enabled && r.Stopped
		})
	}

	// The card must say "not running", not "disabled": the switch is on again. The
	// row's switch and its status are two reads with two speeds — `enabled` is the
	// file this handler just wrote, the status is what the reconciler has made of it —
	// so waiting for the switch alone left this assertion reading a status the walk
	// had not reached yet. Wait on the state being asserted, not on a duration.
	waitFor(t, func() bool {
		r := row()
		return r != nil && r.Enabled && r.Stopped && r.Status == extensions.StatusIdle
	})
	r := row()
	if r.Status == extensions.StatusAvailable || r.Instances > 0 {
		t.Fatalf("enabling the package resumed a stopped extension: %+v", r)
	}
	if r.Status != extensions.StatusIdle {
		t.Errorf("a stopped-but-enabled extension reads as %q, want %q", r.Status, extensions.StatusIdle)
	}

	// And the ask that IS one still works, which is what makes the pause a pause and
	// not a second switch.
	retry := httptest.NewRecorder()
	mux.ServeHTTP(retry, httptest.NewRequest(http.MethodPost, "/api/extensions/always/retry", nil))
	if retry.Code != http.StatusOK {
		t.Fatalf("retry = %d (%s)", retry.Code, retry.Body.String())
	}
	waitFor(t, func() bool {
		r := row()
		return r != nil && r.Status == extensions.StatusAvailable && !r.Stopped
	})
}

// TestTheBatchMenuIsWideEnoughAndDropsTheKeyThatOpensIt pins the two ways the
// dropdown can be silently wrong in a browser, neither of which a Go test would
// otherwise see.
//
// WIDTH: the shared .nethub-open-menu sets `min-width: 100%` — the width of the key
// it drops from. That is right for the hosts column, where the menu drops from a
// wide key, and wrong here, where the key is 61px and the items are words: the menu
// came out 81px wide and sliced every label in half. A bare class cannot fix it,
// because the shared rule is later in the file and same-specificity — the id is what
// makes the width survive, so the id is what this test pins.
//
// ESCAPE: the shared batch bar claims Escape whenever `state.mode` is on, and an
// alwaysOn column's mode is pinned on and can never be left. So the handler closed
// nothing, called setMode(false) — which alwaysOn overrode straight back — and had
// already run stopImmediatePropagation, killing Escape for the whole page. Measured:
// the menu stayed open. The early return is the fix and the guard.
func TestTheBatchMenuIsWideEnoughAndDropsTheKeyThatOpensIt(t *testing.T) {
	css := readAssetLF(t, "static/css/workspace.css")
	if !strings.Contains(css, "#ext-batch-menu { right: 0; left: auto; min-width: 176px; }") {
		t.Error("the verbs menu must set its width on an id: a class loses to the shared `.nethub-open-menu { min-width: 100% }` on file order, and the items wrap")
	}
	if !strings.Contains(css, ".ext-verb-menu-wrap { position: relative; flex: 0 0 auto; display: inline-flex; }") {
		t.Error("the menu needs a wrapper for its positioning context: as a child of the key, the key's clip-path slices it")
	}

	bar := readAssetLF(t, "static/js/batch-bar.js")
	if !strings.Contains(bar, "if (!menu && (cfg.alwaysOn || !state.mode)) return;") {
		t.Error("the batch bar must not swallow Escape when it has nothing to close: an alwaysOn column has no mode to leave, and stopImmediatePropagation kills the key for every other handler on the page")
	}

	// NARROW: the bar has to fit the plate. Six keys plus a fixed 170px filter did not
	// (636px of content in a 430px plate, the overflow clipped), and the four wordless
	// verb glyphs were the largest part of it. The rules below are what makes the rest
	// fit; each one is here because the bar stops fitting without it.
	if !strings.Contains(between(t, css, ".ext-head {", "}"), "container: ext-head / inline-size;") {
		t.Error(".ext-head must register the ext-head container so the bar responds to its available width")
	}
	narrow := between(t, css, "@container ext-head (max-width: 820px)", "@container ext-head (max-width: 620px)")
	for _, want := range []string{
		".ext-head-actions #ext-batch-delete span",
		".ext-head-actions #ext-add span { display: none; }",
		".archive-search.grid-search-inhead { flex: 1 1 60px; width: auto; min-width: 60px; }",
		".ext-head-actions { flex: 0 1 auto; min-width: 0; }",
	} {
		if !strings.Contains(narrow, want) {
			t.Errorf("the narrow bar is missing %q; without it the keys are clipped off the right edge", want)
		}
	}
	stacked := between(t, css, "@container ext-head (max-width: 620px)", "@container ext-head (max-width: 479px)")
	headBar := between(t, stacked, ".ext-head .ext-head-bar.nethub-btn {", "}")
	actions := between(t, stacked, ".ext-head .ext-head-bar .ext-head-actions {", "}")
	if !strings.Contains(headBar, "flex-wrap: wrap;") || !strings.Contains(actions, "flex: 1 1 100%;") {
		t.Error("at 620px or narrower the bar must wrap and reserve a full second row for batch actions")
	}
	phone := between(t, css, "@container ext-head (max-width: 479px)", "@container ext-head (max-width: 350px)")
	for _, want := range []string{
		".ext-head-actions { gap: 6px; }",
		".ext-head-actions #ext-batch-verbs > span[data-i18n] { display: none; }",
		".archive-search.grid-search-inhead { min-width: 44px; }",
	} {
		if !strings.Contains(phone, want) {
			t.Errorf("the phone-width bar is missing %q", want)
		}
	}
	compact := between(t, css, "@container ext-head (max-width: 350px)", "\n}")
	if !strings.Contains(between(t, compact, ".ext-head-actions {", "}"), "flex-wrap: wrap;") {
		t.Error("at 350px or narrower the actions must wrap so the search field can move to its own row")
	}
	if !strings.Contains(between(t, compact, ".archive-search.grid-search-inhead {", "}"), "flex-basis: 100%;") {
		t.Error("at 350px or narrower the search field must take a full row to leave room for the action buttons")
	}
}

// TestTheEnableSwitchWorksOnATemplateThatDoesNotLoad pins the card a person most
// wants to park.
//
// A package this build cannot read — no capability, no target, a key from a later
// version — has no extension to load, and its switch lives in state.toml, which is
// not the file that failed. Routed through Load, both halves were wrong at once: the
// row reported the switch as off whatever the files said, and pressing it answered
// 404. So the one card whose switch mattered was the one card it did nothing on.
func TestTheEnableSwitchWorksOnATemplateThatDoesNotLoad(t *testing.T) {
	h := extensionTestHandler(t)
	h.Register(http.NewServeMux())
	// `webview` is not a key this build models, and there is no command, url, path,
	// forward or pty — so Load fails with "declares no capability", exactly like the
	// code-mode package that reported this.
	writeTemplateBehindTheStore(t, h, "broken", "target = \"internal\"\nwebview = \"ui/index.html\"\n")

	row := func() *extensionSummary {
		for _, e := range getExtensions(t, h) {
			if e.Name == "broken" {
				e := e
				return &e
			}
		}
		return nil
	}
	// The package says nothing about `enabled`, so it is on — the documented default.
	// Reporting off was the lie that hid the bug.
	if r := row(); r == nil || !r.Enabled {
		t.Fatalf("a template that says nothing about enabled reads as off: %+v", r)
	}

	put := func(on bool) int {
		body := strings.NewReader(fmt.Sprintf(`{"enabled":%v}`, on))
		rec := httptest.NewRecorder()
		mux := http.NewServeMux()
		h.Register(mux)
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/extensions/broken", body))
		return rec.Code
	}
	if code := put(false); code != http.StatusOK {
		t.Fatalf("parking an unloadable template = %d, want 200: the switch is state.toml, not the template", code)
	}
	if h.Extensions.Store().EnabledState("broken") {
		t.Error("the switch did not reach state.toml")
	}
	if r := row(); r == nil || r.Enabled {
		t.Errorf("the row still reports the switch as on after it was parked: %+v", r)
	}
	if code := put(true); code != http.StatusOK {
		t.Fatalf("unparking an unloadable template = %d, want 200", code)
	}
	if !h.Extensions.Store().EnabledState("broken") {
		t.Error("unparking did not reach state.toml")
	}
}

// TestABatchVerbIsOneRequest pins the shape of the four batch verbs.
//
// They are ONE request for the whole selection, on the comma-separated path the
// delete and session routes already take, answering per-name outcomes. The failure
// mode this guards is the one that shipped first: a fetch per name from the browser,
// which is N chances to half-succeed, N frames for one press, and no one place the
// server can see "this was a batch".
func TestABatchVerbIsOneRequest(t *testing.T) {
	h := extensionTestHandler(t)
	mux := http.NewServeMux()
	h.Register(mux)
	for _, n := range []string{"one", "two", "three"} {
		writeTemplateBehindTheStore(t, h, n, "target = \"internal\"\nmode = \"pty\"\ncommand = \"true\"\nenabled = false\n")
	}
	do := func(method, path, body string) (*httptest.ResponseRecorder, []map[string]any) {
		rec := httptest.NewRecorder()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, reader))
		var out struct {
			Results []map[string]any `json:"results"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out.Results
	}

	rec, results := do(http.MethodPut, "/api/extensions/one,two,three", `{"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch enable = %d (%s)", rec.Code, rec.Body.String())
	}
	if len(results) != 3 {
		t.Fatalf("a three-name batch answered %d results, want 3: %s", len(results), rec.Body.String())
	}
	for _, row := range results {
		if ok, _ := row["ok"].(bool); !ok {
			t.Errorf("batch enable refused %v: %v", row["id"], row["error"])
		}
	}
	// And it reached the files: a batch that answers ok without writing is the same
	// silence the loop produced, one layer up.
	for _, n := range []string{"one", "two", "three"} {
		if !h.Extensions.Store().EnabledState(n) {
			t.Errorf("batch enable did not reach %s's state.toml", n)
		}
	}

	// A body that is not the switch cannot be a batch: every other field describes one
	// template, and there is no such thing as setting it on five names.
	if rec, _ := do(http.MethodPut, "/api/extensions/one,two", `{"enabled":true,"notes":"x"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a batch with a non-switch field = %d, want 400", rec.Code)
	}

	// Stop and retry take the same shape.
	if rec, results := do(http.MethodPost, "/api/extensions/one,two/stop", ""); rec.Code != http.StatusOK || len(results) != 2 {
		t.Errorf("batch stop = %d with %d results: %s", rec.Code, len(results), rec.Body.String())
	}
	if rec, results := do(http.MethodPost, "/api/extensions/one,two/retry", ""); rec.Code != http.StatusOK || len(results) != 2 {
		t.Errorf("batch retry = %d with %d results: %s", rec.Code, len(results), rec.Body.String())
	}

	// And the browser must send it as one request. `jobs = names.map(...)` was the loop;
	// one comma-joined path is the shape.
	js := readAssetLF(t, "static/js/extensions.js")
	body := between(t, js, "function extBatchVerb(names, verb) {", "/* Delete the ticked templates.")
	for _, want := range []string{
		"names.map(encodeURIComponent).join(',')",
		"method: 'PUT'",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("extBatchVerb must send one request for the whole selection; missing %q", want)
		}
	}
	if strings.Contains(body, "jobs = names.map") || strings.Contains(body, "Promise.all(jobs)") {
		t.Error("extBatchVerb fans out one request per name again: a batch the server never sees")
	}
}

// TestASwitchIsNotAWayToCreateAnExtension pins that the enable route does not mint
// directories.
//
// SetEnabled writes state.toml and creates the directory it needs, so a switch aimed
// at a name that is not there would leave an extension directory holding nothing but
// a state file — and the panel lists directories, so the ghost would stay. The route
// that used to Load first could not do this; the one that skips the template has to
// say so itself.
func TestASwitchIsNotAWayToCreateAnExtension(t *testing.T) {
	h := extensionTestHandler(t)
	mux := http.NewServeMux()
	h.Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/extensions/ghost",
		strings.NewReader(`{"enabled":true}`)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("enabling a name that is not there = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if h.Extensions.Store().Exists("ghost") {
		t.Error("the enable route created an extension directory")
	}

	// The batch answers per name instead of failing whole, and calls the missing one
	// what the delete route calls it.
	writeTemplateBehindTheStore(t, h, "real", "target = \"internal\"\nmode = \"pty\"\ncommand = \"true\"\n")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/extensions/real,ghost",
		strings.NewReader(`{"enabled":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("mixed batch = %d (%s)", rec.Code, rec.Body.String())
	}
	var out struct {
		Results []struct {
			ID   string `json:"id"`
			OK   bool   `json:"ok"`
			Code string `json:"code"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 2 || !out.Results[0].OK || out.Results[1].OK || out.Results[1].Code != "extension_not_found" {
		t.Errorf("a mixed batch must answer per name, the missing one as extension_not_found: %s", rec.Body.String())
	}
	if h.Extensions.Store().Exists("ghost") {
		t.Error("the batch route created an extension directory")
	}
}
