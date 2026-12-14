package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheDockWearsTheSharedBatchRow pins the dock to the SHARED component.
//
// The dock's batch keys were once written by hand: a private mode flag, a private
// ticked map and a private painter, all in shell-windows.js. They worked, and that
// is what made the mistake hard to see — the dock looked right while being the
// fourth copy of a component that exists precisely so a column's batch row cannot
// drift from its neighbours'. The drift this time was the shape of the thing: the
// dock grew a key set (dock-key, dock-toggle-count, dock-invert) that no other
// column had, so a change to the real row would reach three columns and miss it.
//
// So: the dock builds its row through createBatchBar, its keys wear the shared
// chip, and it owns no state of its own.
func TestTheDockWearsTheSharedBatchRow(t *testing.T) {
	shell := readAssetLF(t, "static/js/shell-windows.js")
	index := readAssetLF(t, "index.html")

	// It is a caller of the component, not a reimplementation.
	if !strings.Contains(shell, "createBatchBar({") {
		t.Fatal("the dock must build its batch row through createBatchBar")
	}
	for _, dead := range []string{"_dockSelectOn", "_dockTicked", "dockPaintBar", "dockToggleTick", "dockInvertTicks", "dockEnterSelect", "dockExitSelect"} {
		if strings.Contains(shell, dead) {
			t.Errorf("the dock still owns %s; the shared component owns the mode and the ticked set", dead)
		}
	}

	// Its keys are flat shared chips, in the markup, with the ids the config names.
	for _, want := range []string{
		`class="ext-key ext-key-icon" id="dock-sel-invert"`,
		/* Icon-only: it carried a "Stop" label, which made this key wider than the
		   two beside it for a word that repeats what the X already is. The tooltip
		   and aria-label still carry the full sentence. */
		`class="ext-key ext-key-icon ext-key-danger" id="dock-close-ticked"`,
		/* The count shares the archive's chip class and starts IN THE FLOW at zero:
		   a hidden readout cannot be told apart from a broken one, which is how the
		   dock's counter was reported ("always 0" — the number was right, the element
		   carrying it was `hidden` because the component's paint path returned early
		   for every alwaysOn caller, and the dock's onUpdate hid it at zero anyway). */
		`id="dock-toggle-count"`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("the dock's markup must carry %s", want)
		}
	}
	// No selection-mode switch, and no private key vocabulary of its own.
	for _, bespoke := range []string{
		`id="dock-select-toggle"`, `class="dock-key`, `id="dock-invert"`, `id="dock-exit-select"`,
	} {
		if strings.Contains(index, bespoke) {
			t.Errorf("the dock has grown %s; every tab carries its own tick, so there is no mode to switch", bespoke)
		}
	}
	if !strings.Contains(shell, "alwaysOn: true") {
		t.Error("the dock runs alwaysOn: the tick is the tab's own control, so there is no mode")
	}
}

// TestTheDockIsOneRowWideAndTwoRowsNarrow pins where the second row is allowed.
//
// One row could not hold a readable tab strip plus the keys that answer a
// selection plus the window controls on a phone: measured at 390px the tabs were
// down to 106px between them, narrower than the labels they carry, while the two
// key groups held 190px. So the narrow layout wraps: the strip takes a full line
// and the keys sit under it.
//
// The mistake this pins against is making that unconditional. Wrapping on a
// desktop costs 24px of terminal height at every width to hold a second row whose
// only content is a batch group that is EMPTY until something is ticked — the dock
// doubled in height, permanently, for keys nobody could see. The second row is a
// width problem, so it is scoped to the width block; the wide layout is one row
// with the strip absorbing the slack.
func TestTheDockIsOneRowWideAndTwoRowsNarrow(t *testing.T) {
	index := readAssetLF(t, "index.html")
	css := readAssetLF(t, "static/css/workspace.css")

	// Markup order is the fallback layout and the wrap order: strip, then the
	// batch group, then the window controls.
	dock := between(t, index, `class="sessdock" id="sessdock"`, `<div id="modal-forward"`)
	tabs := strings.Index(dock, `id="session-tabs-scroll"`)
	batch := strings.Index(dock, `id="dock-batch"`)
	actions := strings.Index(dock, `id="session-tabbar-actions"`)
	if tabs < 0 || batch < 0 || actions < 0 {
		t.Fatalf("the dock is missing a zone: tabs=%d batch=%d actions=%d", tabs, batch, actions)
	}
	if !(tabs < batch && batch < actions) {
		t.Errorf("the dock's zones must be ordered tabs < batch < actions (got %d, %d, %d)", tabs, batch, actions)
	}

	// The WIDE layout: one row, no wrap, and the strip is what flexes. The batch
	// group is ordered to the left end by CSS, so it can sit after the strip in
	// the markup and still lead the row.
	bar := between(t, css, ".sessdock-bar {", "}")
	if strings.Contains(bar, "flex-wrap: wrap") {
		t.Error("the base bar must not wrap: the second row belongs to the narrow block")
	}
	strip := between(t, css, ".sessdock-tabs {", "}")
	if !strings.Contains(strip, "flex: 1 1 auto") {
		t.Error("on a wide screen the strip is the flexible middle: `flex: 1 1 auto` is what absorbs the slack")
	}
	if strings.Contains(strip, "100%") {
		t.Error("`flex-basis: 100%` in the base rule would force the wrap at every width")
	}
	batchRule := between(t, css, ".sessdock-batch {", "}")
	if !strings.Contains(batchRule, "order: -1") {
		t.Error("the batch group leads the row by CSS order: it must not be the first child in the markup")
	}
	// The cap follows the shape: one row wide, plus whatever the phone's gesture
	// bar needs. The inset is added rather than left to eat the row — the dock is
	// the page's last row, so a bare cap would clip its keys to pay for it.
	dockRule := between(t, css, ".sessdock {", "}")
	if !strings.Contains(dockRule, "max-height: calc(42px + env(safe-area-inset-bottom, 0px))") {
		t.Error("the wide dock is ONE row: its cap must be the one-row height (26px tab + padding), " +
			"with the safe-area inset added on top")
	}
	/* The dock is the page's LAST row, which is where a phone draws the home
	   indicator. The bar is the element whose keys sit there, so the inset belongs
	   on it — the cap on .sessdock only has to stop clipping it. */
	if !strings.Contains(dockRule, "padding-bottom: env(safe-area-inset-bottom, 0px)") {
		t.Error("the dock must lift itself clear of the home indicator: the last row of the page is " +
			"exactly where a notched phone draws it")
	}

	// The NARROW layout: the wrap, the two-row cap, and the right-pinned controls.
	// Anchored on the block's own comment rather than on the media query: there are
	// two narrow blocks on this page and only one of them is about the dock.
	narrow := between(t, css, "/* The dock goes to TWO rows here, and only here.", "\n}")
	if narrow == "" {
		t.Fatal("the dock's narrow block is gone")
	}
	if !strings.Contains(narrow, ".sessdock-bar { flex-wrap: wrap") {
		t.Error("the narrow block is what turns the dock into two rows")
	}
	if !strings.Contains(narrow, ".sessdock { max-height: calc(70px + env(safe-area-inset-bottom, 0px)); }") {
		t.Error("two rows need the taller cap (plus the safe-area inset), and only the narrow block may raise it")
	}
	if !strings.Contains(narrow, ".sessdock-actions { margin-left: auto; }") {
		t.Error("with the strip on its own line, the window controls need the auto margin to reach the right edge")
	}
	/* The bar must not rely on the MIDDLE of the row to push the controls right.
	 *
	 * The empty note used to be that middle: it was the flexible element, so deleting
	 * it slid the window controls left, next to the batch keys. The pinning is now a
	 * property of the controls themselves, at both widths — the base rule carries the
	 * auto margin too, and the note is not drawn at all. */
	wide := between(t, css, ".sessdock-actions {", "}")
	if !strings.Contains(wide, "margin-left: auto") {
		t.Error("the wide layout must pin its window controls with the auto margin, not with whatever the strip leaves over")
	}
	if !strings.Contains(css, ".sessdock-empty {\n  display: none;") {
		t.Error("the empty note is suppressed: a sentence across the dock said nothing the empty strip does not")
	}
}

// TestTheDockTickIsATabControl pins the monitor glyph as the tick target.
//
// The tab does two things and needs two targets: the glyph ticks (for a batch
// close) and the rest of the tab opens its window. That split is what lets this
// bar have no selection mode at all — the same arrangement the archive's rows use.
// The glyph must therefore be a real button (keyboard and screen readers), and a
// click on the tab body must never tick.
func TestTheDockTickIsATabControl(t *testing.T) {
	shell := readAssetLF(t, "static/js/shell-windows.js")
	start := strings.Index(shell, "function refreshSessionTabbar(")
	if start < 0 {
		t.Fatal("refreshSessionTabbar is gone")
	}
	fn := shell[start : start+strings.Index(shell[start:], "\n}\n")]
	if !strings.Contains(fn, `'<button type="button" class="session-tab-tick"`) {
		t.Error("the tab's tick must be a real <button>: it is the only tick target on the row")
	}
	if !strings.Contains(fn, "e.target.closest('.session-tab-tick')") {
		t.Error("a click on the glyph must tick, and only that click")
	}
	// The tab body opens what it stands for — with no mode to consult.
	if !strings.Contains(fn, "focusShellWindow(cur.win);") {
		t.Error("a tab click must still raise its window")
	}
	if strings.Contains(fn, "_dockBatch.isOn()") {
		t.Error("the tab must not branch on a selection mode: this bar has none")
	}
}

// TestTheDockListsEveryRunningSession pins what the bar is a list OF.
//
// It used to be a list of open WINDOWS, built from allShellWins() alone. Every
// other way a session can start — an agent over MCP (`pty`, `session_start`), a
// script through POST /api/sessions, a connect whose window was closed here —
// produced a live session the page could not see, address or stop. A session you
// cannot see is a session you cannot take back, so the list is now the union:
// open windows, then running sessions with no window.
//
// The three boundaries matter as much as the union:
//   - a DEAD session belongs to the archive column, not to this bar;
//   - a subsystem's own connection (an extension's `ext:` session) belongs to the
//     extension column, and is the same rule the plates apply;
//   - the snapshot comes from a Go map, so its order is random — an unsorted list
//     would reshuffle the tabs on every frame.
func TestTheDockListsEveryRunningSession(t *testing.T) {
	shell := readAssetLF(t, "static/js/shell-windows.js")
	fn := between(t, shell, "function dockEntries() {", "\n}\n")
	if fn == "" {
		t.Fatal("dockEntries is gone: the dock has no data source of its own")
	}
	for _, want := range []string{
		"allShellWins()",               // the windows the page already holds
		"window._lastSessionsSnapshot", // …plus the sessions it does not
		"s.status !== 'running'",       // over sessions are the archive's
		"isHiddenSession(",             // a subsystem's own connection is not a user session
		"covered[",                     // a window and its session are one tab, never two
		".sort(",                       // ListAll order is random; the bar must not jump
	} {
		if !strings.Contains(fn, want) {
			t.Errorf("dockEntries must use %s", want)
		}
	}
	// The predicate is asked for by name: sessions.js loads after this file, and the
	// page's first paint runs before it.
	if !strings.Contains(fn, "typeof isHiddenSession === 'function'") {
		t.Error("isHiddenSession must be feature-detected: sessions.js is not loaded yet on the first paint")
	}
	// And the refresh must actually use it, or the union is dead code.
	refresh := between(t, shell, "function refreshSessionTabbar() {", "\n}\n")
	if !strings.Contains(refresh, "dockEntries()") {
		t.Error("refreshSessionTabbar must render dockEntries(), not allShellWins()")
	}
	if strings.Contains(refresh, "paintSessdockEmpty(wins.length === 0)") {
		t.Error("the empty note must follow the ENTRY count: a page with no windows but a live session is not empty")
	}
}

// TestAWindowlessTabOpensTheSessionItStandsFor pins the click of a tab that has
// no window behind it.
//
// The old rule was "the tab owns its window, so raise it directly" — correct for
// a window, and impossible for a session this page never opened. Resolving a
// session is right only on that path, so the branch is what the test pins: a tab
// WITH a window must not go through the lookup (a status card's `_sid` is the
// extension's NAME, and a dial has no id at all), and a tab WITHOUT one must.
func TestAWindowlessTabOpensTheSessionItStandsFor(t *testing.T) {
	shell := readAssetLF(t, "static/js/shell-windows.js")
	fn := between(t, shell, "function refreshSessionTabbar() {", "\n}\n")
	if !strings.Contains(fn, "if (!cur || !cur.win) {") {
		t.Fatal("the tab click must branch on whether it has a window")
	}
	windowless := between(t, fn, "if (!cur || !cur.win) {", "focusShellWindow(cur.win);")
	if !strings.Contains(windowless, "focusSessionWindow(") {
		t.Error("a tab for a session with no window must open one through focusSessionWindow")
	}
	if !strings.Contains(windowless, "cur.session.id") {
		t.Error("the window it opens must be for THAT session")
	}
}

// TestTheDockBatchCloseArchivesAndDoesNotDelete pins what the batch's verb does.
//
// The dock is the only list of sessions, so its close key is the page's main way
// to end several at once. It must STOP AND ARCHIVE: POST /terminate keeps the
// transcript, DELETE erases it, and the page no longer offers to erase a session
// from anywhere but the archive column.
func TestTheDockBatchCloseArchivesAndDoesNotDelete(t *testing.T) {
	shell := readAssetLF(t, "static/js/shell-windows.js")
	start := strings.Index(shell, "function dockCloseEntries(")
	if start < 0 {
		t.Fatal("shell-windows.js no longer defines dockCloseEntries")
	}
	end := strings.Index(shell[start:], "\n}\n")
	if end < 0 {
		t.Fatal("could not delimit dockCloseEntries")
	}
	body := shell[start : start+end]
	if !strings.Contains(body, "/terminate") {
		t.Error("the batch close must archive through the terminate route (POST /terminate keeps the transcript)")
	}
	if !strings.Contains(body, "toStop.map(encodeURIComponent).join(',')") {
		t.Error("the batch close must terminate the whole selection in one request")
	}
	if strings.Contains(body, "deleteSessionById(") {
		t.Error("the batch close must not delete: the archive column is where erasing lives")
	}
	// An entry with no session behind it (a connecting window, a status card) must
	// not reach the archive endpoint at all.
	if !strings.Contains(body, "entry.sid") || !strings.Contains(body, "_extName") {
		t.Error("a placeholder or a status card must be closed, not archived: they carry no session id")
	}
	// A window-less entry has no DOM node to drop, and the close path must not try.
	if !strings.Contains(body, "if (w) closeShellWindow(w)") {
		t.Error("the close must tolerate an entry with no window: stopping the session is the whole effect")
	}
}

// TestTheCloseDialogCountsEveryEntryItWillClose pins the number.
//
// The count and the action have to use the SAME predicate, and they did not. The
// action stopped every window carrying a session id; the count additionally excluded
// `_placeholder`, i.e. every window still dialling. With four windows mid-connect and
// two up, ticking all six and pressing close announced "stop and archive 2 running
// sessions" and then stopped six — and a confirmation whose number is wrong is worse
// than no number, because that number is read as the scope of what is being confirmed.
//
// `_placeholder` is the wrong test on its own anyway: a placeholder starts with
// `_sid = null` and gains the id when the dial succeeds, so a window can be a
// placeholder AND own a session. The id is the only thing that says whether there is
// something to stop.
func TestTheCloseDialogCountsEveryEntryItWillClose(t *testing.T) {
	js := readAssetLF(t, "static/js/shell-windows.js")
	fn := between(t, js, "function dockCloseEntries(keys) {", "\n}\n")
	if fn == "" {
		t.Fatal("dockCloseEntries is gone")
	}
	// The count: a session id and not an extension card.
	countPred := between(t, fn, "var stopping = entries.filter(function (e) {", "});")
	if countPred == "" {
		t.Fatal("the dialog's count predicate is gone")
	}
	if strings.Contains(countPred, "_placeholder") {
		t.Error("the count excludes placeholder windows while the action stops their sessions: the number in the dialog would be too small")
	}
	if !strings.Contains(countPred, "e.sid") {
		t.Error("the count must key on the session id — it is the only proof there is something to stop")
	}
	// The action: the same test, so the two can never drift again.
	act := between(t, fn, "entries.forEach(function (entry) {", "/* No session behind it")
	if act == "" {
		t.Fatal("the close action is gone")
	}
	/* The slice includes the comment above the branch, which mentions
	   `_placeholder` by name while explaining why it is gone. Only the CODE matters,
	   so the condition line is what gets checked. */
	cond := between(t, act, "if (entry.sid", ";")
	if cond == "" {
		t.Fatal("the close action's condition is gone")
	}
	if strings.Contains(cond, "_placeholder") {
		t.Error("the close action skips placeholder windows that already own a session, leaving an orphan running on the server")
	}
	// And the dialog counts ENTRIES: the question it asks is "how many of these am I
	// closing", which is the size of the selection the user made.
	if !strings.Contains(fn, "count: entries.length") {
		t.Error("the message must report the number of tabs being closed, not a subset of them")
	}
}

// TestDockCloseEntriesActsOnWhatItCounted runs the real dockCloseEntries under
// node against a real confirmDialog stub.
//
// The count in the confirmation is the scope of the action, so the two must be the
// same predicate — and the previous version of this file pinned that with
// `strings.Contains(fn, "count: entries.length")`, which fails on any rename and
// passes on any lie. This drives the function instead: what it announces, what it
// posts, and what it closes are read back from the run.
//
// The four entry kinds are covered because they are the four ways the count can be
// wrong while the code looks right:
//
//	window + live session   stopped, window dropped
//	window-less live session stopped, nothing dropped
//	extension status card   dropped only, never POSTed (its _sid is a NAME)
//	connecting window       POSTed if it already owns a session, dropped otherwise
func TestDockCloseEntriesActsOnWhatItCounted(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the batch close")
	}
	js := readAssetLF(t, "static/js/shell-windows.js")
	var code strings.Builder
	// The whole close path, taken from the shipped file: the count, the confirm, the
	// per-entry action and the toast are one unit under test.
	for _, fn := range []string{"dockEntryByKey", "dockCloseEntries", "closeSessionPanels", "archiveSessionById"} {
		start := strings.Index(js, "function "+fn+"(")
		if start < 0 {
			t.Fatalf("shell-windows.js no longer defines %s", fn)
		}
		end := strings.Index(js[start:], "\n}\n")
		if end < 0 {
			t.Fatalf("could not delimit %s", fn)
		}
		code.WriteString(js[start : start+end+3])
		code.WriteString("\n")
	}
	// isDeadSession is sessions.js's predicate and decides whether an entry counts
	// as "stopping" anything. Spliced, not restated.
	sessions := readAssetLF(t, "static/js/sessions.js")
	ds := strings.Index(sessions, "function isDeadSession(")
	if ds < 0 {
		t.Fatal("sessions.js no longer defines isDeadSession")
	}
	code.WriteString(sessions[ds : ds+strings.Index(sessions[ds:], "\n}\n")+3])
	code.WriteString("\n")
	// isSessionDeadInWindows lives beside the close path and is what the count reads.
	start := strings.Index(js, "function isSessionDeadInWindows(")
	if start < 0 {
		t.Fatal("isSessionDeadInWindows is gone")
	}
	code.WriteString(js[start : start+strings.Index(js[start:], "\n}\n")+3])

	script := `
const fs = require('fs');
const vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');
const sandbox = {
  console,
  __tabs: [],
  window: { _lastSessionsSnapshot: [] },
  document: {
    getElementById(id) {
      if (id !== 'session-tabs-scroll') return null;
      return { children: sandbox.__tabs };
    },
  },
  t: k => k,
  tCount: (one, other, p) => (p.count === 1 ? one : other) + '#' + p.count,
  apiPath: p => p,
  stripSessionPrefix: s => s,
  __confirm: null,      // { count, danger } captured from the dialog
  __archived: [],       // session ids POSTed to /terminate
  __requests: [],       // one entry per HTTP request, so the batch can be counted
  __closed: [],         // windows dropped
  __toasts: [],
  showCopyToast(m) { sandbox.__toasts.push(m); },
  setLoadBanner() {},
  confirmDialog(opts) {
    sandbox.__confirm = { message: opts.message, danger: opts.danger, title: opts.title };
    return Promise.resolve(true);
  },
  closeShellWindow(w) { sandbox.__closed.push(w.id || w._sid || 'anon'); },
  /* A session's panels are every window carrying its id: closing the session must
     drop all of them, not only the one the tab happened to point at. */
  sessionPanelWindows(sid) {
    return sandbox.__tabs
      .map(t => t && t._entry && t._entry.win)
      .filter(w => w && !w._extName && w._sid === sid);
  },
  _dockBatch: { setMode() {} },
  fetch: (url) => {
    const raw = String(url).split('/api/sessions/')[1].replace('/terminate', '');
    const ids = decodeURIComponent(raw).split(',');
    sandbox.__requests.push(String(url));
    ids.forEach(id => sandbox.__archived.push(id));
    return Promise.resolve({
      ok: true, status: 200,
      json: () => Promise.resolve({ results: ids.map(id => ({ id, ok: true })) }),
      text: () => Promise.resolve(''),
    });
  },
};
vm.createContext(sandbox);
vm.runInContext(src, sandbox);

// A tab whose _entry is the entry under test, keyed the way the dock keys it.
function tab(key, entry) {
  return { _entry: entry, getAttribute: a => (a === 'data-win-id' ? key : null) };
}
function windowEntry(key, sid, extra) {
  const w = Object.assign({ id: 'w-' + key, _sid: sid, _extName: null }, extra || {});
  return { key, win: w, sid: sid || '', session: null };
}
function liveSnap(ids) {
  sandbox.window._lastSessionsSnapshot = ids.map(id => ({ id, status: 'running' }));
}
function deadSnap(ids) {
  sandbox.window._lastSessionsSnapshot = ids.map(id => ({ id, status: 'exited' }));
}

let bad = 0;
function check(name, got, want) {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { console.log('FAIL ' + name + ': got ' + g + ' want ' + w); bad++; }
  else console.log('PASS ' + name);
}

async function run(name, tabs, snap) {
  sandbox.__tabs = tabs;
  sandbox.__confirm = null;
  sandbox.__archived = [];
  sandbox.__requests = [];
  sandbox.__closed = [];
  sandbox.__toasts = [];
  snap();
  const keys = tabs.map(t => t.getAttribute('data-win-id'));
  vm.runInContext('dockCloseEntries', sandbox)(keys);
  // The action runs on a promise chain; let it settle.
  await new Promise(r => setTimeout(r, 50));
  return {
    requests: sandbox.__requests.length,
    announced: sandbox.__confirm && sandbox.__confirm.message,
    danger: sandbox.__confirm && sandbox.__confirm.danger,
    archived: sandbox.__archived.map(u => u.replace('/api/sessions/', '').replace('/terminate', '')),
    closed: sandbox.__closed,
    toasts: sandbox.__toasts,
  };
}

(async () => {
  // Two live sessions: both stopped, both windows dropped, count is 2.
  let r = await run('live', [
    tab('sess:a', windowEntry('sess:a', 'a')),
    tab('sess:b', windowEntry('sess:b', 'b')),
  ], () => liveSnap(['a', 'b']));
  check('two live windows: stops both', r.archived, ['a', 'b']);
  check('two live windows: in ONE request', r.requests, 1);
  check('two live windows: drops both', r.closed, ['w-sess:a', 'w-sess:b']);
  check('two live windows: announces the window count', r.announced, 'dock.close.msg.live.other#2');
  check('two live windows: the dialog is marked destructive', r.danger, true);

  // A window-less session: stopped, nothing closed. This is the case the dock could
  // not express at all before it started listing sessions.
  r = await run('windowless', [
    tab('sess:c', { key: 'sess:c', win: null, sid: 'c', session: { id: 'c', name: 'agent', status: 'running' } }),
  ], () => liveSnap(['c']));
  check('window-less session: is stopped', r.archived, ['c']);
  check('window-less session: drops no window', r.closed, []);
  check('window-less session: still warned about', r.danger, true);

  // An extension status card: its _sid is the extension NAME, so it must never be
  // posted to /terminate.
  r = await run('ext', [
    tab('win:1', { key: 'win:1', win: { id: 'w-ext', _sid: 'hub', _extName: 'hub' }, sid: '', session: null }),
  ], () => liveSnap([]));
  check('status card: never posted', r.archived, []);
  check('status card: window dropped', r.closed, ['w-ext']);
  check('status card: not counted as stopping a session', r.announced, 'dock.close.msg.window.one#1');
  check('status card: dialog is not destructive', r.danger, false);

  // A connecting window that already owns a session: the session is stopped (that
  // was the orphan bug) and the window goes with it.
  r = await run('pending', [
    tab('sess:d', windowEntry('sess:d', 'd', { _placeholder: true })),
  ], () => liveSnap(['d']));
  check('connecting window with an id: session stopped', r.archived, ['d']);
  check('connecting window with an id: window dropped', r.closed, ['w-sess:d']);

  /* A BATCH of connecting windows that all own sessions. The count is the tab
     count either way, so the only thing that can go wrong here is 'danger':
     excluding '_placeholder' from the STOPPING predicate (the historical bug) makes
     this dialog read as "just closing windows" while it is about to stop N running
     sessions. A mixed batch cannot show it — one non-placeholder entry masks it —
     which is why the all-placeholder case is the one worth asserting. */
  r = await run('pending-batch', [
    tab('sess:p1', windowEntry('sess:p1', 'p1', { _placeholder: true })),
    tab('sess:p2', windowEntry('sess:p2', 'p2', { _placeholder: true })),
  ], () => liveSnap(['p1', 'p2']));
  check('connecting batch: both stopped', r.archived, ['p1', 'p2']);
  check('connecting batch: in ONE request', r.requests, 1);
  check('connecting batch: the dialog warns about stopping sessions', r.danger, true);
  check('connecting batch: announces the tab count', r.announced, 'dock.close.msg.live.other#2');

  // A connecting window with no id yet: nothing to stop, window dropped.
  r = await run('pending-noid', [
    tab('win:2', { key: 'win:2', win: { id: 'w-pending', _sid: null, _placeholder: true }, sid: '', session: null }),
  ], () => liveSnap([]));
  check('connecting window with no id: nothing posted', r.archived, []);
  check('connecting window with no id: window dropped', r.closed, ['w-pending']);

  // Already over: the count must not claim it is "stopping" anything.
  r = await run('dead', [
    tab('sess:e', windowEntry('sess:e', 'e')),
  ], () => deadSnap(['e']));
  check('over session: not counted as stopping', r.announced, 'dock.close.msg.window.one#1');

  console.log(bad === 0 ? 'DOCK CLOSE OK' : bad + ' dock-close failure(s)');
  process.exit(bad === 0 ? 0 : 1);
})();
`
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "spliced.js")
	if err := os.WriteFile(srcPath, []byte(code.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "probe.js")
	if err := os.WriteFile(probe, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, probe, srcPath).CombinedOutput()
	if err != nil {
		t.Fatalf("dock close probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "DOCK CLOSE OK") {
		t.Fatalf("dock close probe did not pass:\n%s", out)
	}
}

// TestTheNarrowPageScrollsUnderTheDock pins the two halves of one bug reported on
// a phone: the extension list would not scroll, and the dock was nowhere to be
// found once the list was expanded.
//
// Both came from the narrow block's `body { height: auto }`, which makes the PAGE
// the scroller. Measured at 390x844 with 30 extensions: the document was 2849px
// tall and #sessdock sat at top 2813 — 2000px below the fold, so the sessions and
// the way back to them were simply gone. And the plate's body still carried the
// desktop rule's `overflow-y: auto` with `overscroll-behavior: contain`: sized to
// its content it had nothing to scroll (scrollHeight == clientHeight), but it
// still swallowed the swipe, so the page never received the gesture either. The
// list read as frozen and the dock as missing; there was one cause.
//
// The assertions are on the declarations, because the two elements involved are in
// different files and the failure mode is them disagreeing about who scrolls.
func TestTheNarrowPageScrollsUnderTheDock(t *testing.T) {
	css := readAssetLF(t, "static/css/workspace.css")

	// Anchor on the narrow block's own comment: there are two narrow blocks on
	// this page and only one of them is about the stacked layout.
	narrow := between(t, css, "/* ONE COLUMN, STACKED, SO THE PAGE SCROLLS AGAIN.", "\n  /* The centre plate takes")
	if !strings.Contains(narrow, "body { height: auto; }") {
		t.Fatal("the narrow layout is the one that makes the page its own scroller; without it the plate has no room")
	}

	// The plate's body must not compete for the axis. `overflow-y: visible` is the
	// fix; `contain` is what made the competing claim unobservable.
	if !strings.Contains(narrow, ".workspace-exts .section-body { overflow-y: visible; overscroll-behavior: auto; }") {
		t.Error("the plate's body must not be a scroll container on narrow screens: the page is. " +
			"Left as a scroller it has nothing to scroll but still eats the swipe (overscroll-behavior: contain)")
	}

	// And the dock has to stay at the bottom of the viewport, not the bottom of the
	// document. `sticky` is what keeps it reachable without covering anything: its
	// normal position is the end of the document, so at the end of the scroll it is
	// exactly where it always was.
	if !strings.Contains(narrow, ".sessdock { position: sticky; bottom: 0; }") {
		t.Error("on a page that scrolls, the dock must stick to the bottom of the VIEWPORT: " +
			"as the document's last row it ends up 2000px below the fold with the list expanded")
	}
}

// TestTheBuildStringTruncatesBeforeItDisappears pins the header's version label
// across the narrow breakpoint.
//
// It used to be retired outright at 768px, on the grounds that at 40 characters it
// is the widest thing in the wordmark. Measured at 390x844 that reasoning cost more
// than it bought: the label is 247px of text in a 60px h1, but the row is the
// wordmark, a 12px gap and three 32px keys — so a CAPPED label fits beside them all
// the way down to 300px. Retiring it took the one item on this bar that says which
// build is running, on the platform where "is this the version with the fix" is
// hardest to answer any other way.
//
// The cap is what makes it affordable, and it has to be on the label rather than
// left to the flex row: h1 is a flex item with the default `min-width: auto`, so an
// uncapped label GROWS the header instead of truncating, and `flex-wrap: wrap` then
// spends a second row on the nav — 57px of chrome becoming ~91px on the one screen
// with no height to spare. Both halves are asserted because either alone breaks it.
func TestTheBuildStringTruncatesBeforeItDisappears(t *testing.T) {
	css := readAssetLF(t, "static/css/workspace.css")

	narrow := between(t, css, "@media (max-width: 768px) {", "\n}\n")
	if !strings.Contains(narrow, "max-width: min(96px, 24vw)") {
		t.Error("the build string must keep a cap of its own: h1 is `min-width: auto`, so an " +
			"uncapped label grows the header and wraps the nav onto a second row")
	}
	if !strings.Contains(narrow, "text-overflow: ellipsis") || !strings.Contains(narrow, "white-space: nowrap") {
		t.Error("a capped label needs ellipsis and nowrap, or the build string is cut mid-glyph instead of truncated")
	}
	if strings.Contains(narrow, ".app-version { display: none; }") {
		t.Error("the build string must not be retired at 768px: capped, it fits beside the wordmark " +
			"and the three keys down to 300px")
	}

	/* And it is retired at the ONE width where it no longer fits. Measured: the
	   header starts wrapping onto a second row under 287px. 299 is the round number
	   below it, so 320 (the narrowest phone in the wild) keeps the label. */
	retired := between(t, css, "@media (max-width: 299px) {", "\n}\n")
	if !strings.Contains(retired, ".app-version { display: none; }") {
		t.Error("below 300px the header has no room for the build string; that is the only width that retires it")
	}

	// Read base.css once, before either header assertion needs it.
	base := readAssetLF(t, "static/css/base.css")

	// AND THE TWO HALVES OF THE HEADER SHARE ONE BASELINE, which is what "centred" means
	// for runs of two sizes. Not `align-items: center`: that centres the BOXES, and a
	// 17.6px line box and an 11.52px one do not carry their ink symmetrically — measured
	// with canvas ink metrics, box-centring floated the label 2px high, and `flex-end`
	// hung it 1px low, against 0.5px for the baseline.
	wordmark := between(t, base, ".app-header h1 {", "}")
	if !strings.Contains(wordmark, "display: flex; align-items: baseline;") {
		t.Error("the wordmark and the build string sit on one baseline; with align-items:center " +
			"the boxes are centred instead and the smaller label floats 2px above the wordmark")
	}
	// The label must NOT redeclare its own display: as a flex item it is already
	// blockified, and `inline-block` gave it a formatting context whose baseline is the
	// box's bottom edge — the exact 2.5px drop the row is there to prevent.
	labelRule := between(t, base, ".app-header .app-version {", "}")
	if strings.Contains(labelRule, "display:") {
		t.Error("the label is a flex item; declaring a display on it reintroduces the baseline shift")
	}

	// The wide header is untouched: no cap, no ellipsis, the whole string. Compared
	// against the label's OWN rule — base.css uses both properties elsewhere, so asking
	// the sheet at large would answer about some other element.
	for _, unwanted := range []string{"max-width", "text-overflow", "overflow"} {
		if strings.Contains(labelRule, unwanted) {
			t.Errorf("the wide header has room for the whole build string; %q belongs to the narrow block", unwanted)
		}
	}
}

// THE DOCK CAP IS MEASURED, NOT ASSUMED. `env(safe-area-inset-bottom)` is 0 on
// every desktop browser, so the string assertions above can only prove the calc()
// is spelled right. Emulation.setSafeAreaInsetsOverride makes the browser report a
// phone's insets, and then the question becomes answerable: does the cap actually
// grow by the inset instead of clipping the keys to pay for it?
//
// 34px is a real iPhone home indicator. Under it the one-row cap must read 42+34=76
// and the padding 34, which is the whole point of "add the inset to the cap": a bare
// 42px cap would have left 8px for a 26px key.
func TestTheDockCapGrowsWithTheSafeAreaInsteadOfEatingTheKeys(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("no browser to measure the dock's rendered height")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	index := filepath.Join(dir, "index.html")
	// WAITS FOR THE STYLESHEET TO APPLY, NOT FOR A DURATION. Six ticks of 80ms was the
	// first version and it was a delay wearing a state's clothes: on a loaded runner the
	// sheets can still be arriving when the sixth tick fires, and the reading is then
	// `max-height: none` — a failure about the machine, not about the calc(). The state
	// that actually matters is "the cap has resolved to a length", so that is what is
	// polled, with a deadline that is only a hang detector. On timeout it records what it
	// has and lets the assertion fail with the real numbers.
	script := `
(function () {
  var deadline = Date.now() + 20000;
  function px(v) { return typeof v === 'string' && /px$/.test(v); }
  function sample() {
    var d = document.querySelector('.sessdock');
    var bar = document.querySelector('.sessdock-bar');
    // The dock only renders in tile mode; that is where it is the page's last row.
    return {
      dockCap: d ? getComputedStyle(d).maxHeight : null,
      dockPadBottom: d ? getComputedStyle(d).paddingBottom : null,
      barPadLeft: bar ? getComputedStyle(bar).paddingLeft : null,
      barPadRight: bar ? getComputedStyle(bar).paddingRight : null
    };
  }
  var tick = setInterval(function () {
    var got = sample();
    if (!px(got.dockCap) && Date.now() < deadline) return;
    clearInterval(tick);
    document.title = 'RESULT::' + JSON.stringify([got]);
  }, 40);
})();
`
	if err := os.WriteFile(filepath.Join(dir, "sa.js"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	page, _ := os.ReadFile(index)
	page = []byte(strings.Replace(string(page), "</body>", `<script src="sa.js"></script></body>`, 1))
	if err := os.WriteFile(index, page, 0o600); err != nil {
		t.Fatal(err)
	}

	// BOTH caps, because the inset is added to whichever one applies: 42px is the
	// one-row cap on a wide screen, 70px the two-row cap in the narrow block. A test
	// that only measured one would pass while the other ate the indicator.
	for _, tc := range []struct {
		width int
		cap   string
		rows  string
	}{
		{1400, "76px", "one row (42px)"},
		{390, "104px", "two rows (70px)"},
	} {
		dom := renderedProbeDOMInsets(t, chrome, index, tc.width, 844, &safeArea{Bottom: 34})
		got := probeFirstJSON(t, dom)
		if got["dockCap"] != tc.cap {
			t.Errorf("%dpx wide: the %s cap must grow with the home indicator, not be eaten by "+
				"it: got max-height %v, want %s", tc.width, tc.rows, got["dockCap"], tc.cap)
		}
		if got["dockPadBottom"] != "34px" {
			t.Errorf("%dpx wide: padding-bottom is what lifts the keys clear of the indicator: "+
				"got %v, want 34px", tc.width, got["dockPadBottom"])
		}
	}
}

// probeFirstJSON pulls the first object out of a probe page's RESULT:: document
// title. Every browser-backed test here ends the same way; this keeps the parse in
// one place instead of seven.
func probeFirstJSON(t *testing.T, dom string) map[string]any {
	t.Helper()
	const marker = "RESULT::"
	i := strings.Index(dom, marker)
	if i < 0 {
		t.Fatal("the probe page produced no RESULT:: marker")
	}
	rest := dom[i+len(marker):]
	end := strings.Index(rest, "</title>")
	var out []map[string]any
	if err := json.Unmarshal([]byte(htmlUnescape(rest[:end])), &out); err != nil {
		t.Fatalf("decode probe result: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("the probe page produced no result rows")
	}
	return out[0]
}

// THE API PAGE IS A PAGE ON A PHONE TOO, and it was broken in three ways that a
// desktop browser cannot show: the header stopped 115px short of the content
// because a 420px unbreakable table set the wrap's min-content, the theme key had
// twelve characters crammed into 32px because its spans had lost the class names
// the shared stylesheet targets, and the page was letterboxed inside the safe area
// because its viewport meta never opted into `viewport-fit=cover`.
//
// The geometry is asserted by rendering, because every one of these is a computed
// result: `width: 100%` is only correct in combination with `margin: 0 auto` inside a
// column flex container, and that combination is not readable off the sheet.
func TestTheAPIPageFitsAPhoneAndItsHeaderSpansIt(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("no browser to measure the API page's layout")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	page := filepath.Join(dir, "api.html")
	raw, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	script := `
(function () {
  var deadline = Date.now() + 20000;
  function ready() {
    var h = document.querySelector('.app-header');
    return h && h.getBoundingClientRect().width > 0;
  }
  var tick = setInterval(function () {
    if (!ready() && Date.now() < deadline) return;
    clearInterval(tick);
    var vw = document.documentElement.clientWidth;
    var h = document.querySelector('.app-header');
    var wrap = document.querySelector('.wrap');
    var btn = document.querySelector('.theme-btn');
    var label = document.querySelector('.theme-label');
    var table = document.querySelector('table');
    document.title = 'RESULT::' + JSON.stringify([{
      vw: vw,
      docW: document.documentElement.scrollWidth,
      headerW: Math.round(h.getBoundingClientRect().width),
      wrapW: Math.round(wrap.getBoundingClientRect().width),
      btnW: Math.round(btn.getBoundingClientRect().width),
      labelDisplay: label ? getComputedStyle(label).display : '(missing)',
      tableOverflowX: table ? getComputedStyle(table).overflowX : '(none)'
    }]);
  }, 40);
})();
`
	if err := os.WriteFile(filepath.Join(dir, "api_probe.js"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), "</body>", `<script src="api_probe.js"></script></body>`, 1))
	if err := os.WriteFile(page, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// A phone width, and a desktop width for the other side of the same rules.
	for _, tc := range []struct {
		width int
		phone bool
	}{{1400, false}, {390, true}} {
		got := probeFirstJSON(t, renderedProbeDOMSized(t, chrome, page, tc.width, 844))
		if got["docW"] != got["vw"] {
			t.Errorf("%vpx: the page scrolls sideways (%v wide in a %v viewport); the API table's "+
				"unbreakable paths must not set the page's width", tc.width, got["docW"], got["vw"])
		}
		// ONLY ON THE PHONE: a desktop header is the full window while the wrap is
		// centred at 860px, and that difference is the design. The bug was that the
		// wrap could EXCEED the header, which is only reachable below 860px.
		if tc.phone {
			if hw, _ := got["headerW"].(float64); hw > 0 {
				if ww, _ := got["wrapW"].(float64); ww > hw {
					t.Errorf("%vpx: the content reaches %v while the header ends at %v — the wrap is a "+
						"flex item whose `margin: 0 auto` cancelled the stretch, so it fell back to "+
						"fit-content and min-content (a 420px table) won", tc.width, ww, hw)
				}
			}
		}
		if got["tableOverflowX"] != "auto" {
			t.Errorf("%vpx: the API table needs its own horizontal scroller; got overflow-x %v",
				tc.width, got["tableOverflowX"])
		}
		if !tc.phone {
			continue
		}
		// The shared narrow block retires these words; api.html's spans have to carry
		// the class names it targets or the 32px key keeps all twelve characters.
		if got["labelDisplay"] != "none" {
			t.Errorf("the theme label must be retired on a phone (its class is what the narrow block "+
				"hides); got display %v", got["labelDisplay"])
		}
		if w, _ := got["btnW"].(float64); w > 40 {
			t.Errorf("the theme key is a glyph on a phone, not a 119px label: got %vpx", w)
		}
	}
}

// And the meta is the pair to that geometry: `viewport-fit=cover` is the only way
// the browser reports a non-zero inset, so without it the env() padding above is
// dead code and the page is letterboxed inside the safe area instead.
func TestTheAPIPageOptsIntoTheSafeArea(t *testing.T) {
	page := readAssetLF(t, "api.html")
	if !strings.Contains(page, "viewport-fit=cover") {
		t.Error("api.html needs viewport-fit=cover: without it env(safe-area-inset-*) is 0 on a " +
			"notched phone and the page is squeezed inside the safe area instead")
	}
	css := readAssetLF(t, "static/css/docs.css")
	header := between(t, css, ".app-header {", "}")
	if !strings.Contains(header, "env(safe-area-inset-top, 0px)") {
		t.Error("with viewport-fit=cover the header starts at y=0, so it has to inset itself")
	}
	wrap := between(t, css, ".wrap {", "}")
	if !strings.Contains(wrap, "env(safe-area-inset-bottom, 0px)") {
		t.Error("the page's last line has to clear the home indicator")
	}
	// width: 100% is the half that restores the flex stretch; max-width alone leaves
	// fit-content in charge, which is how the header ended up 115px short.
	if !strings.Contains(wrap, "width: 100%") {
		t.Error("the wrap needs `width: 100%`: `margin: 0 auto` cancels the flex stretch, and " +
			"fit-content never goes below the table's min-content width")
	}
}
