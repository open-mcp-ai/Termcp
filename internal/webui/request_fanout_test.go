package webui

import (
	"strings"
	"testing"
)

// A fan-out is a batch the server never sees.
//
// Every one of these was the same shape: a collection the person had already
// named in one gesture (a selection, a set of open windows, a saved layout) sent
// as one request per member. What that costs is not the round trips alone — it is
// that forty members are forty chances to half-succeed with no single answer to
// read, and that some of these run on EVERY sessions frame, so the cost is paid
// forever to learn that nothing moved. The guards below are about the shape of
// the request, which is exactly the thing a later edit would quietly put back.

// TestTheWorkspaceAsksForShellListsOnce pins that the per-frame tab refresh asks
// once for the whole page.
//
// This one runs on every sessions frame the socket sends — which is any change
// anywhere, including an extension reconciling — and it used to send one request
// per open window. The windows of a session share the answer because they share
// the session, so the batch both deduplicates and collapses: one request for the
// page, not one per panel.
func TestTheWorkspaceAsksForShellListsOnce(t *testing.T) {
	js := readAssetLF(t, "static/js/sessions.js")
	fn := between(t, js, "function refreshAllWindowTabs(", "\n}\n")
	if fn == "" {
		t.Fatal("refreshAllWindowTabs is gone")
	}
	if !strings.Contains(fn, "fetchShellLists(sids)") {
		t.Error("the tab refresh must ask for every session's shell list at once")
	}
	if strings.Contains(fn, "fetch(") {
		t.Error("the tab refresh must go through fetchShellLists, not build its own request per window")
	}
	if strings.Contains(fn, "refreshWindowTabs(") {
		t.Error("a per-window loop here is the fan-out itself: one request per window, on every frame")
	}

	// The helper is the one place that knows the batch shape, and it must read both
	// the batch's results array and the single id's plain shells list — a single id
	// keeps the old contract, so a caller that named one session is not forced to
	// branch, but a batch of one is still a batch.
	helper := between(t, js, "function fetchShellLists(", "\n}\n")
	if helper == "" {
		t.Fatal("fetchShellLists is gone")
	}
	if !strings.Contains(helper, "sids.map(encodeURIComponent).join(',')") {
		t.Error("the helper must join the ids with a comma: that is the batch the route reads")
	}
	if !strings.Contains(helper, ".results") {
		t.Error("the helper must read the batch's per-id results")
	}
}

// TestTheSavedLayoutAlsoAsksOnce pins the reload path, which had the same shape as
// the per-frame refresh: one request per restored panel, on every page load.
func TestTheSavedLayoutAlsoAsksOnce(t *testing.T) {
	js := readAssetLF(t, "static/js/shell-windows.js")
	fn := between(t, js, "function restorePanelLayout(", "\n}\n")
	if fn == "" {
		t.Fatal("restorePanelLayout is gone")
	}
	if !strings.Contains(fn, "fetchShellLists(saved.map(") {
		t.Error("the restore path must ask for every panel's shell list at once")
	}
	if strings.Contains(fn, "fetch(") {
		t.Error("the restore path must go through fetchShellLists, not one request per saved panel")
	}
	if strings.Contains(fn, "Promise.all(") {
		t.Error("a Promise.all over one request per panel is the fan-out: the batch needs no gathering")
	}
	// Losing the order would reshuffle the workspace across reloads, which is the
	// reason the old code gathered concurrent answers instead of appending them.
	if !strings.Contains(fn, "results = saved.map(") {
		t.Error("the panels must still be built in the saved order")
	}
}

// TestTheExportAsksForShellListsOnce pins the archive export's outer fan-out.
//
// The per-shell transcript reads stay one request per shell: each carries a
// different body, they are read in list order, and a shell's transcript is
// paginated in 512 KB windows. That is a cost proportional to the data being
// exported. The SHELL LISTS are the fan-out — the same question asked once per
// ticked session, answered before the first folder is written.
func TestTheExportAsksForShellListsOnce(t *testing.T) {
	js := readAssetLF(t, "static/js/sessions.js")
	fn := between(t, js, "function exportArchivedTranscripts(", "\n/** ")
	if fn == "" {
		t.Fatal("exportArchivedTranscripts is gone")
	}
	if !strings.Contains(fn, "fetchShellLists(sessions.map(") {
		t.Error("the export must read every session's shell list in one request")
	}
	if strings.Contains(fn, "/shells')") {
		t.Error("a per-session /shells request inside the chain is the fan-out this replaced")
	}
	// The chain must wait on the list promise, not on the request's timing: a folder
	// built before its shell list arrives is a folder with no shells in it.
	if !strings.Contains(fn, "return shellLists") {
		t.Error("the per-session step must await the shell lists, or the first folder races the request")
	}
}

// TestTheBatchDeleteAndTheDockCloseAskOnce pins the two places that fan out over a
// selection with a route that already took a batch: the archive's erase key and the
// dock's close-all.
//
// Both had a comment defending the loop — the delete said "every id in parallel",
// the close said "one at a time keeps the failure report readable" — and both
// reasons are answered by the batch, which returns per-id outcomes, so N requests
// bought nothing that one request does not.
func TestTheBatchDeleteAndTheDockCloseAskOnce(t *testing.T) {
	js := readAssetLF(t, "static/js/sessions.js")
	del := between(t, js, "function deleteArchivedSessions(", "\n}\n")
	if del == "" {
		t.Fatal("deleteArchivedSessions is gone")
	}
	if !strings.Contains(del, "deleteResourcesBatch('sessions',") {
		t.Error("the archive's erase key must use the shared batch helper the hosts column uses")
	}
	if strings.Contains(del, "sessions.map(function (s) {\n      return fetch(") {
		t.Error("one DELETE per session is the fan-out: the route already takes a comma-separated list")
	}

	dock := readAssetLF(t, "static/js/shell-windows.js")
	close := between(t, dock, "function dockCloseEntries(", "\n/**")
	if close == "" {
		t.Fatal("dockCloseEntries is gone")
	}
	if !strings.Contains(close, "/terminate'") {
		t.Fatal("the dock must still terminate the sessions it closes")
	}
	if !strings.Contains(close, "toStop.map(encodeURIComponent).join(',')") {
		t.Error("the dock must terminate every session in one request")
	}
	if strings.Contains(close, "archiveSessionById(") {
		t.Error("one terminate per window is the fan-out: /terminate takes the same comma-separated batch")
	}
	if !strings.Contains(close, "r.code === 'session_not_found'") {
		t.Error("a session another tab already ended must count as stopped, not as a failure")
	}
}

// TestAKeychainSetIsOneRequestFromThePanel pins the three keychain fan-outs the
// panel had: importing a backup (one POST per key), deleting a ticked set (one
// DELETE per key), and writing a backup down (one GET per key).
//
// A keychain is a set a person has already named in one gesture, so the request
// should be one too. The per-key verdicts are what the loops were really carrying,
// and those come back in the response's results array — the loop was never the part
// that made the report honest.
func TestAKeychainSetIsOneRequestFromThePanel(t *testing.T) {
	js := readAssetLF(t, "static/js/config-storage.js")

	imp := between(t, js, "function keyImportSubmit(", "\n}\n")
	if imp == "" {
		t.Fatal("keyImportSubmit is gone")
	}
	if !strings.Contains(imp, "/api/keychain/import") {
		t.Error("an import must be one request for the whole backup")
	}
	if !strings.Contains(imp, "keys: entries.map(function (entry)") {
		t.Error("the import must send the whole list, not one key per call")
	}
	if strings.Contains(imp, "entries.forEach(function (entry) {\n    chain") {
		t.Error("a chain of one POST per key is the fan-out this replaced")
	}

	del := between(t, js, "config-storage-key-sel-delete').onclick", "\n};")
	if del == "" {
		t.Fatal("the keychain's set-delete handler is gone")
	}
	if !strings.Contains(del, "ids.map(encodeURIComponent).join(',')") {
		t.Error("deleting a ticked set must be one DELETE with a comma-separated path")
	}
	if strings.Contains(del, "ids.forEach(function (id) {") {
		t.Error("one DELETE per key is the fan-out: the route takes the set")
	}

	backup := between(t, js, "config-storage-key-backup').onclick", "\n};")
	if backup == "" {
		t.Fatal("the keychain backup handler is gone")
	}
	if !strings.Contains(backup, "plugged.map(function (key) { return encodeURIComponent(key.id); }).join(',')") {
		t.Error("writing the words down must be one GET for every inserted key")
	}
	if strings.Contains(backup, "Promise.all(plugged.map(") {
		t.Error("one mnemonic GET per key is the fan-out: the route takes the set")
	}
}
