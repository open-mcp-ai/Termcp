package webui

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// TestExtensionPanelWearsFlatKeys pins the extension plate's controls.
//
// They are NOT the hosts column's batch row, and the difference is deliberate:
// a host card's click CONNECTS, so that column needs a switch that turns the
// click into a tick. An extension card's click opens a status window, which no
// batch needs, so there is no mode to enter — the plate carries flat keys
// instead, and the two that answer a selection simply appear when there is one.
//
// The order is the order they are reached for: import (which ADDS to the list)
// left of the keys that act on what is already in it, then invert, then the pair
// that exists only while something is ticked, and New last as the primary door.
func TestExtensionPanelWearsFlatKeys(t *testing.T) {
	index := readAssetLF(t, "index.html")
	panel := between(t, index, `<div class="workspace-panel workspace-sessions workspace-exts" id="ext-plate">`, `id="ext-grid"`)
	if panel == "" {
		t.Fatal("the extension plate is gone")
	}
	for _, want := range []string{
		/* The keys are right-aligned as one group and their order is fixed FROM
		   THE RIGHT: invert never moves, add sits left of it, and the keys that
		   answer a selection grow leftwards from there. A bar that grew at its
		   right end would slide its own controls out from under the pointer on
		   every tick — the one thing a batch control must not do. */
		`class="ext-key ext-key-danger" id="ext-batch-delete"`,
		`class="ext-key" id="ext-batch-export"`,
		`class="nethub-open-split ext-add-split" id="ext-add-split"`,
		`class="batch-open-main ext-key" id="ext-add"`,
		`class="batch-open-caret" id="ext-add-caret"`,
		`class="nethub-menu-item" id="ext-menu-import"`,
		`class="ext-key ext-key-icon" id="ext-sel-invert"`,
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("the extension plate is missing %s", want)
		}
	}
	// The mode switch, the split key and its menu must NOT come back: they were
	// the hosts column's shape copied across, and with no mode to enter they were
	// a giant control standing between the user and a clickable card.
	for _, dead := range []string{
		`id="ext-select-toggle"`, `id="ext-toggle-count"`,
		`id="ext-open-split"`, `id="ext-batch-open"`, `id="ext-open-caret"`,
		`id="ext-open-menu"`, `id="ext-menu-export"`, `id="ext-menu-delete"`,
	} {
		if strings.Contains(index, dead) {
			t.Errorf("%s is the hosts column's batch row; this plate uses flat keys", dead)
		}
	}
	// The two action keys start hidden — there is nothing to act on yet.
	for _, id := range []string{`id="ext-batch-delete"`, `id="ext-batch-export"`} {
		if !strings.Contains(panel, id) {
			t.Fatalf("%s missing", id)
		}
	}
	if !strings.Contains(panel, `id="ext-batch-delete" title="Delete selected" data-i18n-title="ext.batch.deleteTitle" aria-label="Delete selected extensions" data-i18n-aria="ext.batch.deleteAria" hidden`) {
		t.Error("the delete key must start hidden: an idle bar shows only add and invert")
	}
	if !strings.Contains(panel, `id="ext-batch-export" title="Export selected" data-i18n-title="ext.batch.exportTitle" aria-label="Export selected extensions" data-i18n-aria="ext.batch.exportTitle" hidden`) {
		t.Error("the export key must start hidden too: the pair appears together")
	}
	// The import key is a MENU ITEM now, not a bar key: creating one and importing
	// a set are the two ways an extension enters the list, so they are one split
	// control (the hosts column's .nethub-open-split) instead of two keys competing
	// for the bar's width.
	if strings.Contains(index, `id="ext-import-open"`) {
		t.Error("import is the add key's menu item now, not a key of its own")
	}
	// They ride the header bar's key cluster, not a toolbar of their own.
	if !strings.Contains(index, `class="ext-head-actions" id="ext-head-actions"`) {
		t.Error("the keys must sit in the header bar's action cluster")
	}
	// Invert is icon-only: a word there would be a label whose meaning the tick
	// already carries, and it is the key whose press changes the bar.
	if !strings.Contains(panel, `<button type="button" class="ext-key ext-key-icon" id="ext-sel-invert"`) {
		t.Error("the invert key must be icon-only")
	}
}

// TestBothColumnsWearOneBatchBar pins the shared component and the drift that
// motivated it: the extension column's copy of the host column's batch bar had
// shipped the ticked count without hiding the glyph underneath, so one 34px
// square held both, and the two toolbars had stopped behaving alike. There is one
// implementation now, instantiated once per column.
func TestBothColumnsWearOneBatchBar(t *testing.T) {
	bar := readAssetLF(t, "static/js/batch-bar.js")
	for _, want := range []string{
		// The step a copy is most likely to miss.
		"icon.style.display = showCount ? 'none' : 'block'",
		/* The mode starts from cfg.alwaysOn, because a column with flat keys has
		   no switch to enter one: the set and everything downstream are unchanged,
		   only the control that turns the mode on is absent. */
		"var state = { mode: !!cfg.alwaysOn, ids: new Set() };",
		// The switch's face, the invert key's all-checked state, the disabled verb.
		"key.setAttribute('aria-pressed', String(state.mode))",
		"invert.classList.toggle('all-checked', allSelected)",
		"split.classList.toggle('is-disabled', n === 0)",
		// Escape walks back one step — the menu, then the mode — and only for the
		// column the key belongs to (the panel holding the focus, or nowhere in
		// particular), so two bars cannot fold each other.
		"if (closeMenu()) return;",
		"setMode(false)",
		"var loose = !t || t === document || t === document.body",
		"if (b && t && !loose && !b.contains(t)) return;",
	} {
		if !strings.Contains(bar, want) {
			t.Errorf("batch-bar.js is missing %q", want)
		}
	}
	// Both columns build their bar from it, and neither keeps a copy.
	for _, f := range []string{"static/js/dialogs.js", "static/js/extensions.js"} {
		src := readAssetLF(t, f)
		if !strings.Contains(src, "createBatchBar({") {
			t.Errorf("%s must build its bar from the shared component", f)
		}
		for _, dead := range []string{"_nodeSelIds", "_extSelIds", "selectableNodeNames", "selectedExtensionNames", "updateNodeBatchBar", "updateExtBatchBar", "syncNodeCardSelection", "syncExtCardSelection"} {
			if strings.Contains(src, dead) {
				t.Errorf("%s still carries its own %q; the component owns the selection", f, dead)
			}
		}
	}
	// It must be defined before the panels that instantiate it.
	index := readAssetLF(t, "index.html")
	barAt := strings.Index(index, "static/js/batch-bar.js")
	firstCaller := strings.Index(index, "static/js/dialogs.js")
	if barAt < 0 || firstCaller < 0 || barAt > firstCaller {
		t.Error("batch-bar.js must load before the first panel that builds one")
	}
}

// TestExtensionPanelBatchBehaviour pins what this column's verbs do, by the calls
// they make: the export goes through the shared TOML download, the delete is the
// same comma-batch the session and profile routes use — so an extension is deleted
// exactly like a profile is — and the verb itself opens the selection's cards.
func TestExtensionPanelBatchBehaviour(t *testing.T) {
	ext := readAssetLF(t, "static/js/extensions.js")
	for _, want := range []string{
		// Export: one shared download helper, one export route.
		"return downloadTOML(path, 'termcp-extensions.toml')",
		"apiPath('/api/extensions/batch')",
		// Delete: the comma batch the other resources already share.
		"deleteResourcesBatch('extensions', names)",
		// Import: the panel's other bottom key.
		"apiPath('/api/extensions/batch'), {\n      method: 'POST'",
		"showModal('modal-ext-import')",
		/* The flat bar surfaces only export and delete. openSelectedExtensions is
		   kept as the correct meaning of an "open the selection" verb, but no key
		   runs it any more — the cards are opened one at a time by clicking them,
		   which is what people actually did. */
		"function openSelectedExtensions(names) {",
		"onExport: function (names) { exportSelectedExtensions(names); },",
		"onDelete: function (names) { deleteSelectedExtensions(names); },",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("extensions.js is missing %q", want)
		}
	}
	/* A card click OPENs; the tick has its own target.
	 *
	 * The click used to branch on `_extBatch.isOn()`, which this column — running
	 * alwaysOn — answers true to unconditionally. So the branch was a constant, the
	 * tick always won, and the open path below it was unreachable: extensions could
	 * be selected but never opened. Two targets, two meanings, no mode, exactly as
	 * the archive's rows work. */
	if strings.Contains(ext, "_extBatch.isOn()") {
		t.Error("the card must not branch on a selection mode: this plate runs alwaysOn, so the branch is a constant")
	}
	if !strings.Contains(ext, "openExtensionWindow(name, null);") {
		t.Error("a card click must open the extension's card, centred (null = the cascade, not the pointer)")
	}
	if !strings.Contains(ext, `class="ext-card-tick"`) {
		t.Error("the card needs its own tick target, or a click can only mean one of the two actions")
	}
	if !strings.Contains(ext, "_extBatch.toggleSelection(name, tile)") {
		t.Error("the tick must still go through the shared component")
	}
	// The batch key opens one card per ticked extension — the same act as clicking
	// each of them, which is what a host batch does for sessions.
	if !strings.Contains(ext, "names.forEach(function (name) { openExtensionWindow(name, null); });") {
		t.Error("the batch open key must open one card per selected extension")
	}
	if !strings.Contains(ext, "openExtensionDialog(null)") {
		t.Error("the New key must open the configuration editor")
	}
	// A removed template takes its own card with it, on the BATCH path too: the
	// single delete closes the card (deleteOneExtension's second argument), and the
	// batch used to leave one orphan window per name saying the extension is gone.
	batchStart := strings.Index(ext, "function deleteSelectedExtensions(names) {")
	if batchStart < 0 {
		t.Fatal("extensions.js no longer defines deleteSelectedExtensions")
	}
	batch := ext[batchStart:]
	if end := strings.Index(batch, "\n}\n"); end >= 0 {
		batch = batch[:end]
	}
	if !strings.Contains(batch, "var win = extWinFor(r.id);") || !strings.Contains(batch, "if (win) closeShellWindow(win);") {
		t.Error("the batch delete must close the card of each extension it removed, as the single delete does")
	}
}

// TestExtensionCardIsAWindowAndConfigIsAModal pins the two shapes apart: a card
// click opens the extension's status as a WINDOW — the kind a session opens, so
// several coexist, drag and tile together — and the gear opens the configuration
// as a modal, which is one thing at a time and one TOML document.
//
// The window is a session window with the terminal taken out, so what it must NOT
// do is as load-bearing as what it does: no session behind it means no _parentSid
// (a session frame would close it), no _placeholder (the Sessions plate would grow
// a card for it) and no _channels, and its close is its own (the shared binding
// would offer the archive/delete dialog for a session that does not exist).
func TestExtensionCardIsAWindowAndConfigIsAModal(t *testing.T) {
	index := readAssetLF(t, "index.html")
	for _, want := range []string{
		`id="ext-f-name"`,
		`id="ext-f-toml"`,
		`id="modal-ext-delete"`,
		`id="modal-ext-save"`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("the configuration modal is missing %s", want)
		}
	}
	// What the panel retired along the way: the tabs, the field form, the key that
	// raised a terminal, and the status scaffold that lived inside the modal before
	// the status became a window.
	for _, dead := range []string{
		`id="ext-tab-status"`, `id="ext-tab-edit"`, `id="ext-tabs"`,
		`id="ext-page-status"`, `id="ext-page-edit"`, `id="ext-page-config"`,
		`id="ext-form-view"`, `id="ext-config-view"`, `id="ext-toggle-view"`,
		`id="ext-status-open"`, `id="ext-status-close"`,
		`id="ext-f-kind"`, `id="ext-f-command"`, `id="ext-f-allow"`, `id="ext-f-enabled"`,
	} {
		if strings.Contains(index, dead) {
			t.Errorf("the markup still carries %s, which the panel no longer shows", dead)
		}
	}

	ext := readAssetLF(t, "static/js/extensions.js")
	win := between(t, ext, "function openExtensionWindow(name, pos) {", "\n/* paintExtensionWindow")
	for _, want := range []string{
		// ext-window is what the sizing rule hangs off: without it the card keeps the
		// shared 240px terminal floor and sits in half a window of empty glass.
		"win.className = 'shell-window ext-window'",
		"win._sid = name",
		"win._extName = name",
		"win._streamDone = true",
		"bindShellWindowMinButton(",
		"bindShellWindowMaxButton(",
		"setupShellWindowDrag(",
		"setupShellWindowResize(",
		"closeShellWindow(win)",
		// Both dimensions are the content's: placement's 640 is measured against the
		// settled width and the box is moved to the centre line the click asked for.
		// Both writes are inside the desktop branch — an inline width/height beats a
		// media query, so writing either on touch shrinks a full-screen card to its
		// content (the .win-fullscreen rule owns 100vw x 100dvh there).
		"if (!isMobileViewport()) {",
		"win.style.width = 'max-content'",
		"win.style.height = 'auto'",
		"recentreShellWindowForSize(win)",
	} {
		if !strings.Contains(win, want) {
			t.Errorf("the card window is missing %q", want)
		}
	}
	// The height write must sit after the guard, not before it: a stray
	// `win.style.height` above the branch is the regression, and it is invisible to
	// the string assertions above.
	if h := strings.Index(win, "win.style.height"); h >= 0 {
		if g := strings.Index(win, "if (!isMobileViewport())"); g < 0 || h < g {
			t.Error("the card's inline height is written outside the desktop branch; on touch it would defeat .win-fullscreen")
		}
	}
	for _, never := range []string{"_parentSid", "_placeholder", "_channels", "bindShellWindowCloseButton", "_initShellWindowUI"} {
		if strings.Contains(win, never) {
			t.Errorf("a window with no session must not carry %s", never)
		}
	}
	// The gear opens the configuration; the card opens its window.
	if !strings.Contains(ext, "openExtensionDialog(name)") || !strings.Contains(ext, `class="conn-edit-btn"`) {
		t.Error("the configuration must be reached through the gear the host cards also wear")
	}
	// Removal is the configuration's business (and the batch row's); the card
	// carries no trash key of its own.
	if strings.Contains(ext, "ext-del-btn") || !strings.Contains(ext, "deleteOneExtension") {
		t.Error("removal belongs to the configuration modal and the batch, not to the card")
	}
	// THE PAGE EDITS A DOCUMENT AND FILLS HOLES, and it never names a file. A
	// template is one document with placeholders; the values are this installation's
	// answers, saved one at a time. Neither side of that asks a person to learn that
	// the answers live in config.local.toml.
	if !strings.Contains(ext, "'?format=toml'") {
		t.Error("the configuration must read the template document, holes and all")
	}
	if !strings.Contains(ext, "query = '?name=' + encodeURIComponent(newName)") {
		t.Error("a create must carry its name, which the document itself has no place for")
	}
	if !strings.Contains(ext, "headers: { 'Content-Type': 'application/toml; charset=utf-8' }") {
		t.Error("a template is saved as the document it is")
	}
	if !strings.Contains(ext, "area.value = extTomlSeed();") {
		t.Error("a create must start from the default template")
	}
	// THE SEED IS A MENU OF COMMENTS. It used to be a live skeleton (`command = "{{command}}"`,
	// `mode = "pipe"`, a [params] block) — the shape of a template somebody publishes, handed
	// to a person who wanted a tunnel to their own host: an unfilled hole cannot run, and
	// syntax nobody has read is not an explanation. A single live `target` line was the next
	// try and was still a line somebody edits by accident into a document that does not
	// load. Now every line is a comment — inert — and the comments say what an extension can
	// be, so a person sees the four shapes and deletes four `#` characters while an agent
	// reads the same box and learns the field names. The host is absent because it is a
	// field, the tunnels because they have a button: what is left is the part with no other
	// way to be explained.
	//
	// IT IS ENGLISH IN EVERY LANGUAGE, because it is not interface copy: it is the first
	// lines of a file that gets saved, committed, opened in an editor and read by tools. A
	// non-ASCII line there arrives as mojibake in whatever locale touched it first, and the
	// keys around it - `command`, `[[forward]]`, a program's own arguments - are ASCII for
	// exactly that reason. The test below reads the seed from the module, not from a catalog,
	// so a well-meaning translation cannot put it back.
	seed := between(t, ext, "function extTomlSeed() {", "\n}")
	if strings.Contains(seed, "t('ext.modal") {
		t.Errorf("the seed must not be translated; it is the head of a saved file:\n%s", seed)
	}
	if !strings.Contains(seed, "].join(String.fromCharCode(10))") {
		t.Errorf("the seed should be a list of lines:\n%s", seed)
	}
	// THE HOLES ARE THE FORM. A value is set by hole name, never by editing a file.
	// THE FORM IS A TABLE, AND IT EXPLAINS NOTHING. A caption about saving answers a
	// question nobody asked; a row is a name, the author's note, and the answer.
	if strings.Contains(ext, "ext.holes.hint") {
		t.Error("the form must not explain itself; the table says what to fill")
	}
	// The row reads `{{name}}: what it is for` — the placeholder as the template
	// spells it, then the author's note on the same line.
	if !strings.Contains(ext, `<code>{{' + escapeHtml(h.name) + '}}</code>`) {
		t.Error("a row must name the hole the way the template writes it")
	}
	if !strings.Contains(ext, `': <span class="ext-hole-help">'`) {
		t.Error("each row must show the author's note beside the hole's name")
	}
	// THE VALUE CELL IS A PREVIEW, NOT A FIELD. It is a button that opens the editor,
	// so nothing in the table is a box to type into or a corner to drag.
	if !strings.Contains(ext, `class="ext-hole-value" data-hole=`) {
		t.Error("the answer must be a preview that opens the editor")
	}
	if !strings.Contains(ext, "function openHoleEditor(") {
		t.Error("clicking a value must open the editor for that hole")
	}
	if !strings.Contains(ext, "paintExtensionHoles(name, doc.holes || [])") {
		t.Error("the configuration must show what the template still asks for")
	}
	if !strings.Contains(ext, "body[hole] = value;") {
		t.Error("a value must be sent keyed by the hole's name")
	}
	if !strings.Contains(ext, "function previewExtensionTemplate()") || !strings.Contains(ext, "'/preview'") {
		t.Error("preview must render the edited document with installed values without saving it")
	}
	if !strings.Contains(ext, "JSON.stringify({ values: body })") {
		t.Error("values travel as the values object, not as a rewritten document")
	}
	// A value that is stored but does not render yet must NOT look like a failed save:
	// the input is the only copy of itself, and clearing the box would lose it.
	if !strings.Contains(ext, "ext.holes.notApplied") {
		t.Error("a value that is kept but does not apply must say so, not report a failed save")
	}
	// The kind label is gone from the card with the field it read.
	if strings.Contains(ext, "extKindLabel") {
		t.Error("the card must not label an extension with a kind it no longer has")
	}
}

// TestExtensionPanelIsResponsive pins the narrow behaviour the column shares with
// the connections panel — the same drawer, the same trigger, the same shared
// scrim — plus the card shape the extension cards need at that width.
func TestExtensionPanelIsResponsive(t *testing.T) {
	/* The two side columns' drawer scope is the archive's now: it is the column
	   that folds (see archive-column.js), and it carries the same breakpoint and
	   the same shared scrim the host list uses. The centre plate has no fold of
	   its own — it is the page's work, not a column you put away. */
	arch := readAssetLF(t, "static/js/archive-column.js")
	if !strings.Contains(arch, "return (window.innerWidth || 0) < 800;") {
		t.Error("the folding column must become a drawer below the same breakpoint the host list uses")
	}
	if !strings.Contains(arch, "paintDrawerScrim()") {
		t.Error("the drawer must share the page scrim with the host list")
	}
	css := readAssetLF(t, "static/css/workspace.css")
	for _, want := range []string{
		// The keys are revealed by THIS column's class, and the host row's by its
		// Only the hosts column has a selection MODE. The other three callers run
		// alwaysOn — their cards carry their own tick and a click opens — so no
		// ancestor class is ever added for them and a rule keyed on one could never
		// match. That is not a style preference: it is what made the extension cards
		// look like they had no selected state, because the paint waited for a class
		// that never arrived.
		".nethub-selecting .nethub-batch-icon {",
		".nethub-selecting .nethub-open-split {",
		".nethub-selecting .conn-tile.node-card.batch-selected,",
		// A ticked extension card reads as armed, exactly as a ticked host does —
		// and, running mode-free, without waiting for an ancestor class.
		".conn-tile.ext-card.batch-selected {",
		// The dialog's status readout folds its labels on a phone.
		".ext-status-label { flex: 0 0 68px; font-size: .56rem; }",
		"#ext-f-toml { width: 100%; min-height: 200px;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("workspace.css is missing %q", want)
		}
	}
	// Neither column overrides the split key: both carry the same two halves, so a
	// panel-scoped rule for its width or its divider is a bug waiting to happen (it
	// survived one round of the panel's open key coming and going).
	if strings.Contains(css, ".extpanel-body .nethub-open-split") ||
		strings.Contains(css, ".extpanel-body .batch-open-caret") {
		t.Error("the split key is shared; neither column re-dresses it on its own")
	}
	// The keys the rework retired: the card's own field editor (the gear opens the
	// configuration now), its trash key (removal is the configuration's business and
	// the batch row's), and a New key of its own (the column closes with the shared
	// bottom-row pair).
	//
	// Plus two shapes the rework left behind: .ext-openable dressed a cursor that no
	// element ever set (every card here opens its own readout), and .ext-status-section
	// divided a multi-extension readout that a dialog was going to list — the panel
	// opens one window per extension instead, so nothing ever wore it. .ext-check-row
	// belonged to the field form the TOML editor replaced.
	for _, dead := range []string{".ext-edit-btn", ".ext-del-btn", ".ext-add-btn", ".ext-openable", ".ext-status-section", ".ext-check-row"} {
		if strings.Contains(css, dead) {
			t.Errorf("workspace.css still dresses %s, which no element wears", dead)
		}
	}
	// The card's body inside its window, and the window's own size: both dimensions
	// are the content's — the shared 640x480 default and the 240px terminal floor
	// are a terminal's, and a five-row readout sat in half a window of empty glass.
	// The ceilings keep a long value or a long failure history inside the window,
	// where the body scrolls.
	for _, want := range []string{
		`.shell-window.ext-window:not(.win-fullscreen) {
  width: max-content; max-width: min(640px, calc(100vw - 16px));
  height: auto; min-width: 0; min-height: 0; max-height: 70vh;
}`,
		".ext-window .ext-win-body { flex: 1 1 auto; min-height: 0; overflow: auto; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("workspace.css is missing %q", want)
		}
	}
	// The cyberpunk theme ships NO workspace.css and inherits the shared sheet
	// through themes.go's fallback. That is the point of the merge: the panel's
	// chrome is corrected once, for every theme, instead of once per copy by
	// whoever remembers. The copy this used to assert had already drifted twice
	// (the batch-select animation reached only the copy; .extpanel-body lost a
	// margin the shared sheet carries), which is why the rule is now "do not
	// restate layout in a theme".
	if _, err := os.Stat(filepath.Join("assets", "themes", "cyberpunk", "assets", "static", "css", "workspace.css")); err == nil {
		t.Error("the cyberpunk theme has grown a workspace.css again: a copy of the shared sheet drifts, " +
			"and every layout fix then has to be made twice. Keep theme-specific rules in the theme's " +
			"theme.css, which the manifest loads after the shared workspace.css")
	}
	// A theme's copy would also be a copy of its dead code. The shared sheet is
	// the only place these can hide now, so that is where they are checked.
	for _, dead := range []string{".ext-openable", ".ext-status-section", ".ext-check-row"} {
		if strings.Contains(css, dead) {
			t.Errorf("workspace.css still dresses %s, which no element wears", dead)
		}
	}
}

// TestExtensionToolbarHasOneTick pins the toolbar's iconography at the level it
// broke: the invert key carries both of its icons (hollow and solid) and shows one
// at a time. The rule that hides the inactive one was written against the host
// panel's id, so the extension panel's own key rendered both — two ticks in one
// key. It is scoped by the class both panels share now, which is what this pins.
func TestExtensionToolbarHasOneTick(t *testing.T) {
	for _, sheet := range []string{
		"static/css/workspace.css",
	} {
		css := readAssetLF(t, sheet)
		if !strings.Contains(css, ".nethub-batch-icon .ic-solid { display: none; }") {
			t.Errorf("%s: the invert key must show one icon per state, scoped by class", sheet)
		}
		for _, idScoped := range []string{"#nethub-sel-invert", "#nethub-batch-open", "#nethub-open-caret"} {
			if strings.Contains(css, idScoped) {
				t.Errorf("%s: %s scopes shared chrome to one panel's id; the other panel's keys miss the rule", sheet, idScoped)
			}
		}
	}
	// Both panels' keys are addressed by name, and both carry the same glyphs.
	index := readAssetLF(t, "index.html")
	// Both columns carry an open key, and they mean different things: the host
	// list's dials a session for each ticked host, this column's opens the CARDS of
	// the selection — an extension's session is already up, so its card is what
	// there is to open, and with several ticked that is one window each.
	/* The extension plate is the CENTRE region, located by its own id rather than
	   by the folding column's aside: the aside is the archive's. */
	panel := between(t, index, `<div class="workspace-panel workspace-sessions workspace-exts" id="ext-plate">`, `id="ext-grid"`)
	/* ONE column carries the shared split key now: the hosts list, whose wide
	   half dials a session per ticked host. The archive's verbs went flat (invert,
	   export, delete) because nothing in it connects and a row click already opens,
	   so it has no "open the selection" verb to put on a wide half — and the
	   extension plate never had one. A split key with no verb for its face is a
	   caret hiding a menu behind a button that does nothing. */
	if n := strings.Count(index, `class="batch-open-main"`); n != 1 {
		t.Errorf("only the hosts column opens a selection; found %d open keys", n)
	}
	/* Two carets wear the shared class: the hosts split key, and the extension add
	   key — whose caret is the same component for the same reason (one key, a
	   common verb on its face, a rarer one in a menu). */
	if n := strings.Count(index, `class="batch-open-caret"`); n != 2 {
		t.Errorf("the two split keys need the shared caret class; found %d", n)
	}
	if strings.Contains(panel, `class="batch-open-main"`) {
		t.Error("the extension plate must not carry a batch open key: it has no batch verb")
	}
	/* The INVERT key is what the columns share: the same hollow/solid check pair,
	   in all three. The mode switch is the part that differed — the plate has no
	   mode to enter — and it is gone rather than restyled. */
	host := between(t, index, `<aside class="nethub" id="nethub">`, "</aside>")
	archive := between(t, index, `<aside class="nethub extpanel" id="extpanel">`, "</aside>")
	const invertGlyph = `M5 12.4l4.6 4.6L19 7.2`
	for name, seg := range map[string]string{"extension": panel, "hosts": host, "archive": archive} {
		if !strings.Contains(seg, invertGlyph) {
			t.Errorf("the %s column's invert key must wear the shared check pair", name)
		}
	}
}

// The extension column's count rides the HEADER, not a line above the cards.
//
// It was a separate readout at first — a line labelled "Extensions:" sitting directly
// under a header that already said "Extensions", which is the same word twice, one row
// apart. The count belongs to the title, so it moved onto the header trigger, the way
// the archive's own count rides its header. The column body is left to the cards.
//
// It used to be worse than that: the count lived in the EMPTY-STATE sentence ("No
// extensions yet. An extension is a trimmed session..."), so the moment the first
// extension existed the only count in the column disappeared. That sentence is
// retired — a reader with one extension already knows what one is — and the number
// is permanent.
func TestExtensionCountRidesTheHeader(t *testing.T) {
	index := readAssetLF(t, "index.html")
	head := between(t, index, `class="nethub-btn ext-head-bar"`, `id="ext-head-actions"`)
	if head == "" {
		t.Fatal("the extension header bar is gone")
	}
	for _, want := range []string{
		`<span class="ext-head-title" id="sec-exts"`, `class="nethub-glyph"`, `id="ext-head-label"`,
		`id="ext-capacity-track"`, `<span class="ext-head-tail" id="ext-head-tail"`, `id="ext-count"`,
	} {
		if !strings.Contains(head, want) {
			t.Errorf("extension header missing %s", want)
		}
	}
	// Workspace tabs can precede the classic title and have their own tab stops.
	for _, part := range []string{
		between(t, head, `<span class="ext-head-title"`, `<span class="ext-capacity-track"`),
		between(t, head, `<span class="ext-head-tail"`, `<div class="ext-head-actions"`),
	} {
		for _, stale := range []string{"<button", `role="button"`, "aria-expanded", "tabindex=", "nethub-caret", "ext-fold-btn"} {
			if strings.Contains(part, stale) {
				t.Errorf("extension title and count are passive, found %s in %s", stale, part)
			}
		}
	}
	// Nothing may reintroduce the separate readout line.
	body := between(t, index, `id="sec-exts-body"`, "</div>")
	if strings.Contains(body, `id="ext-stat"`) {
		t.Error("the separate count line above the grid is retired: it repeated the header's own word")
	}

	ext := readAssetLF(t, "static/js/extensions.js")
	if !strings.Contains(ext, "function paintExtensionStat(") {
		t.Error("paintExtensionStat is gone: nothing would keep the count in step with the list")
	}
	if !strings.Contains(ext, `document.getElementById('ext-count')`) {
		t.Error("paintExtensionStat must write the header badge")
	}
	if !strings.Contains(ext, "paintExtensionStat(list.length,") {
		t.Error("renderExtensionGrid must call paintExtensionStat, or the count never updates")
	}

	// The retired sentence is gone from the catalog too — an unreferenced key is the
	// failure TestNoOrphanKeys exists to catch.
	cat := readAssetLF(t, "static/js/i18n-catalog.js")
	if strings.Contains(cat, "'ext.empty.text'") {
		t.Error("ext.empty.text is retired: nothing references it any more")
	}

	css := readAssetLF(t, "static/css/workspace.css")
	for _, selector := range []string{".ext-head-tail", ".ext-head-bar .ext-count-badge", ".ext-head-actions", ".archive-search.grid-search-inhead"} {
		if strings.Contains(between(t, css, selector+" {", "}"), "margin-left: auto") {
			t.Errorf("%s must leave the available space to the search field", selector)
		}
	}
}

const classicExtensionHeaderProbe = `
function checkClassicHeader() {
  const bar = get('.ext-head > .nethub-btn.ext-head-bar[role=group]');
  for (const selector of ['#workspace-tabs', '#workspace-archive-actions', '#workspace-tools']) {
    const el = get(selector);
    check(!el.getClientRects().length && ![...el.querySelectorAll('button,input')].some(c => c.getClientRects().length),
          selector + ' occupies classic layout');
  }
  const parts = [...bar.children].filter(el => !el.matches('#workspace-tabs, #workspace-archive-actions'));
  check(parts.map(el => el.id).join() === 'sec-exts,ext-capacity-track,ext-head-tail,ext-head-actions', 'header order');
  const interactive = 'button, a[href], [role=button], [role=tab], [aria-expanded], [tabindex], [onclick], .nethub-caret, .ext-fold-btn';
  for (const id of ['#sec-exts', '#ext-head-tail']) {
    const el = get(id);
    check(el.matches('span') && el.offsetWidth && !el.matches(interactive) && !el.querySelector(interactive), id + ' must be passive and visible');
  }
  const toggle = get('#ext-head-actions #ext-view-toggle');
  const r = toggle.getBoundingClientRect();
  check(r.width && r.height && !toggle.disabled && toggle.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)),
        'classic view toggle unreachable');
  return bar;
}
`

func TestExtensionPlateStaysOpen(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("Chrome or Edge required for extension layout")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	const seed = `<head><script>
localStorage.setItem('termcp.workspaceLayout', 'classic');
localStorage.setItem('termcp.section.exts', 'collapsed');
window.seeded = localStorage.getItem('termcp.section.exts') === 'collapsed';
</script>`
	page := strings.Replace(readAssetLF(t, "index.html"), "<head>", seed, 1)
	const probe = `<script>
try {
  const get = selector => document.querySelector(selector);
  function check(ok, message) { if (!ok) throw Error(message); }
  check(window.seeded, 'missing legacy preference');
  renderExtensionGrid([{name:'paper', status:'idle', description:'Scan', tags:['ocr']}]);
  ` + classicExtensionHeaderProbe + `
  const bar = checkClassicHeader();
  check(get('#sec-exts > .nethub-glyph + #ext-head-label') && get('#ext-head-tail > #ext-count'), 'title or count misplaced');
  check(get('#ext-head-actions > .grid-search:first-child input'), 'search must lead actions');
  function visible(where) {
    for (const id of ['#sec-exts-body','#ext-view-toggle','#ext-grid']) {
      check(get(id).offsetHeight > 0, id + ' hidden after ' + where);
    }
    check(!get('#ext-plate.is-folded, #sec-exts-body.collapsed, #sec-exts[aria-expanded], #ext-head-tail[aria-expanded]'), 'fold state after ' + where);
  }
  visible('startup');
  for (const selector of ['#sec-exts','#ext-head-label','#ext-count','#ext-head-tail','.ext-head-bar','.ext-head','#ext-grid','#sec-exts-body','#ext-plate','.grid-search input']) {
    get(selector).click();
    visible(selector);
  }
  get('#ext-view-toggle').click();
  check(get('#ext-tagbar + #ext-list-head:not([hidden]) + #ext-grid'), 'list header order');
  check(get('#ext-list-head').offsetHeight, 'list header hidden');
  check(get('#ext-list-head > button[data-ext-sort=name][data-direction=asc]'), 'initial name sort');
  const status = get('#ext-list-head > button[data-ext-sort=status]');
  status.click();
  check(status.dataset.direction === 'asc', 'status ascending');
  status.click();
  check(status.dataset.direction === 'desc', 'status descending');
  const desc = get('#ext-grid .ext-card-desc');
  check(desc.offsetHeight && desc.textContent === 'Scan', 'list description hidden');
  const header = get('.ext-head');
  const search = get('#ext-head-actions > .grid-search');
  const rect = selector => get(selector).getBoundingClientRect();
  header.style.width = '640px';
  const width = search.offsetWidth;
  header.style.width = '810px';
  check(rect('#ext-count').left - rect('#sec-exts').right <= 12, 'count separated from title');
  const wider = search.offsetWidth;
  const input = search.querySelector('input');
  input.value = 'pap';
  input.dispatchEvent(new Event('input', {bubbles:true}));
  _extBatch.toggleSelection('paper');
  for (const px of [430, 320]) {
    header.style.width = px + 'px';
    input.focus();
    check(document.activeElement === input && input.offsetWidth >= 44 && get('#ext-count').textContent === '1/1', 'search at ' + px);
    const bounds = bar.getBoundingClientRect(), title = rect('#sec-exts');
    check(input.getBoundingClientRect().top < title.bottom, 'search left title row at ' + px);
    let wrapped = false;
    for (const el of bar.querySelectorAll('button, input')) {
      if (!el.getClientRects().length) continue;
      const r = el.getBoundingClientRect(), name = (el.id || el.type) + ' at ' + px;
      check(r.left >= bounds.left && r.right <= bounds.right && r.top >= bounds.top && r.bottom <= bounds.bottom, 'overflow ' + name);
      check(!el.disabled && el.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)), 'unreachable ' + name);
      if (el.matches('button') && r.top >= title.bottom) wrapped = true;
    }
    check(get('#ext-batch-verbs').offsetWidth && wrapped, 'missing or unwrapped batch actions at ' + px);
    check(bar.scrollWidth <= bar.clientWidth + 1, 'batch actions overflow at ' + px);
  }
  check(wider > width, 'search width at 640 and 810px: ' + width + ', ' + wider);
  document.title = 'RESULT::ok';
} catch (e) { document.title = 'RESULT::' + e.message; }
</script>`
	index := filepath.Join(dir, "index.html")
	if err := os.WriteFile(index, []byte(strings.Replace(page, "</body>", probe+"</body>", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	dom := renderedProbeDOMSized(t, chrome, index, 1600, 900)
	if !strings.Contains(dom, "<title>RESULT::ok</title>") {
		t.Fatal(between(t, dom, "<title>", "</title>"))
	}
}

// The capacity meter is the CYBERPUNK theme's readout, and the switch is CSS.
//
// Two repo rules meet here, and doing it any other way breaks one of them:
//
//   - every catalog key must carry a non-empty value in all three languages, so
//     "empty string means no capacity" is not available as a switch;
//   - a theme may only RESTYLE a column — it may not owe it structure — so the
//     cyberpunk meter cannot be the only markup that has one.
//
// So the markup always carries the track, the base sheet hides it, and
// `html[data-theme="cyberpunk"]` lays it out.
func TestTheCapacityMeterIsAThemeRestyle(t *testing.T) {
	index := readAssetLF(t, "index.html")
	head := between(t, index, `class="nethub-btn ext-head-bar"`, `id="ext-head-actions"`)

	// The structure is in the default theme's DOM, not only in the cyberpunk one.
	for _, id := range []string{`id="ext-capacity-track"`, `class="ext-capacity-fill"`} {
		if !strings.Contains(head, id) {
			t.Errorf("the capacity meter (%s) must be part of the default DOM: a theme may restyle "+
				"a column, never owe it structure", id)
		}
	}
	if i, j := strings.Index(head, `id="ext-head-label"`), strings.Index(head, `id="ext-capacity-track"`); i < 0 || j < 0 || i > j {
		t.Error("the capacity bar sits AFTER the title and BEFORE the count it explains")
	}
	if i, j := strings.Index(head, `id="ext-capacity-track"`), strings.Index(head, `id="ext-count"`); i < 0 || j < 0 || i > j {
		t.Error("the count must follow the bar: the bar is the gauge, the number is the reading")
	}
	// The bar is decoration; the number beside it is what a reader needs.
	if !strings.Contains(head, `id="ext-capacity-track" aria-hidden="true"`) {
		t.Error("the bar is decoration and must be aria-hidden; the count carries the fact")
	}

	base := readAssetLF(t, "static/css/workspace.css")
	if !strings.Contains(base, ".ext-capacity-track,\n.ext-capacity-fill { display: none; }") {
		t.Error("the base sheet must hide the bar; cyberpunk is the only theme that lays it out")
	}

	cyber := readAssetLF(t, "themes/cyberpunk/assets/static/css/theme.css")
	for _, want := range []string{".ext-capacity-track {", ".ext-capacity-fill {"} {
		if !strings.Contains(cyber, want) {
			t.Errorf("cyberpunk must lay out the bar: missing %q", want)
		}
	}
	track := between(t, cyber, ".ext-capacity-track {", "}")
	if strings.Contains(track, "flex: 1") || strings.Contains(track, "margin-left: auto") {
		t.Error("the capacity meter must keep the count beside the title")
	}
	// Segmented, not a smooth fill: that pattern IS the HUD look.
	if !strings.Contains(cyber, "repeating-linear-gradient") {
		t.Error("the cyberpunk capacity bar is segmented (repeating-linear-gradient), not a smooth fill")
	}
	// The theme renames the column, which is what turns the number into a capacity.
	strings_ := readAssetLF(t, "themes/cyberpunk/strings.json")
	if !strings.Contains(strings_, `"nav.extensions": "义体容量"`) {
		t.Error("cyberpunk must rename the column to 义体容量, or the number reads as a plain count")
	}
}

// The plate's inscription is a WATERMARK, and the panel's height is independent of it.
//
// Two requirements meet here:
//
//   - an empty column must not read as a blank rectangle (it felt bare);
//   - creating the first extension must not move anything.
//
// Copy that lives in the EMPTY STATE satisfies the first and breaks the second: it can
// only exist while the list is empty, so the column is one height before the first card
// and another after — measured, 16px empty against 77px with one card, a 61px jump.
//
// So the words moved onto the plate itself (#ext-inscription) and out of the flow:
// `position: absolute` takes no layout height. The panel's floor is what makes the
// column steady, and it comes from the plate's own section body. Measured after the
// fix: body 180px and plate 232px at 0, 1 and 2 extensions alike.
func TestThePlateInscriptionIsAWatermarkOutsideTheFlow(t *testing.T) {
	index := readAssetLF(t, "index.html")

	// It is part of the COLUMN, not of the empty state: present regardless of the list.
	body := between(t, index, `id="sec-exts-body"`, "</div>")
	if !strings.Contains(body, `id="ext-inscription"`) {
		t.Fatal("the plate needs its inscription inside the column body")
	}
	if strings.Contains(body, `id="ext-stat"`) {
		t.Error("no separate readout line may come back: the title and count live on the header")
	}
	// Decoration, so a screen reader is not read a slogan before every list.
	if !strings.Contains(body, `id="ext-inscription" aria-hidden="true"`) {
		t.Error("the inscription is decoration and must be aria-hidden: a reader told \"0 extensions\" " +
			"does not need a slogan announced before every list")
	}

	css := readAssetLF(t, "static/css/workspace.css")
	insc := between(t, css, ".ext-inscription {", "}")
	if insc == "" {
		t.Fatal("the inscription lost its rule")
	}
	/* Out of the flow is THE requirement, not a stylistic choice: an in-flow block adds
	   its own height, and the point is that the empty column and the populated one are
	   the same height. */
	if !strings.Contains(insc, "position: absolute") {
		t.Error("the inscription must be `position: absolute` — in the flow it would add height " +
			"to an empty column and reintroduce the jump this replaced")
	}
	if !strings.Contains(insc, "pointer-events: none") {
		t.Error("the inscription is a watermark: it must not intercept clicks meant for the cards")
	}
	if !strings.Contains(insc, "user-select: none") {
		t.Error("a watermark is not text to select; dragging across the plate would otherwise paint it")
	}
	// The body is the positioning context and owns the floor.
	if !strings.Contains(css, ".workspace-exts .section-body {\n  position: relative;") {
		t.Error("the column body must be the inscription's positioning context")
	}

	// The words are translated, so a sighted reader in any locale gets prose, not English.
	cat := readAssetLF(t, "static/js/i18n-catalog.js")
	for _, key := range []string{"'ext.inscription.a'", "'ext.inscription.b'"} {
		if n := strings.Count(cat, key); n != 3 {
			t.Errorf("%s must be defined in all three languages; found %d", key, n)
		}
	}

	// The empty state itself carries no copy: that is what used to make it height-depend.
	ext := readAssetLF(t, "static/js/extensions.js")
	fnStart := strings.Index(ext, "function renderExtensionEmpty()")
	if fnStart < 0 {
		t.Fatal("renderExtensionEmpty is gone")
	}
	// Its body only: from the opening brace to the matching one.
	fnBody := ext[fnStart:]
	if end := strings.Index(fnBody, "\n}\n"); end >= 0 {
		fnBody = fnBody[:end]
	}
	/* Any i18n KEY in here means copy that appears and vanishes with the list. Match the
	   key shape, not the `t('` call: `createElement('div')` contains `t('` too, which is
	   how this check first reported a false positive against a function with no copy. */
	if regexp.MustCompile(`t\('[a-z][\w-]*\.[\w.-]+'`).MatchString(fnBody) {
		t.Errorf("the empty state must not carry copy — it appears and vanishes with the list, "+
			"which changes the column's height:\n%s", fnBody)
	}

	// Cyberpunk speaks in its own voice here, like everywhere else.
	strings_ := readAssetLF(t, "themes/cyberpunk/strings.json")
	if !strings.Contains(strings_, "肉身苦弱") {
		t.Error("cyberpunk must give the plate its own inscription")
	}
	cyber := readAssetLF(t, "themes/cyberpunk/assets/static/css/theme.css")
	if !strings.Contains(cyber, ".ext-inscription {") {
		t.Error("cyberpunk must dress the inscription: a watermark in the default palette reads as " +
			"a rendering artefact on a neon plate")
	}
}

// TestTheListDoesNotMoveUnderTheHand pins the two ways this panel moved a card
// the reader had just acted on, because both were structural and both would
// come back the moment somebody found the status order appealing again.
//
// The order was by runtime status — up, then one ask away, then trying, then
// down, then parked — so pressing the switch on a running extension parked it
// and a parked card belonged at the bottom: the card left from under the
// pointer that had just pressed it. And every frame emptied the grid and rebuilt
// every card, which threw away the pressed switch's node and its focus, and
// collapsed a scrolled column to zero height for the instant the rebuild took.
//
// So: the order is the name, and a card is keyed by name and rebuilt only when
// its own row changed.
func TestTheListDoesNotMoveUnderTheHand(t *testing.T) {
	src := readAssetLF(t, "static/js/extensions.js")
	start := strings.Index(src, "function extRowOrder(a, b) {")
	if start < 0 {
		t.Fatal("extRowOrder is gone")
	}
	body := src[start:]
	if end := strings.Index(body, "\n}\n"); end >= 0 {
		body = body[:end]
	}
	// The sort key is the name and nothing else. A second key means a status can
	// reorder the list, which is exactly what the reader sees as "it jumped".
	if strings.Contains(body, "status") {
		t.Error("extRowOrder must sort by name only: any status key reorders the list when a card's " +
			"state changes, which moves the card out from under the hand that changed it")
	}
	if !strings.Contains(body, "localeCompare") {
		t.Error("extRowOrder must compare names")
	}
	if strings.Contains(src, "EXT_STATUS_ORDER") {
		t.Error("the status order is back: it is the reason pressing Disable moved a card to the bottom")
	}
	// The cards are reused. The wipe is what emptied the scroll container and
	// dropped the focused node on every frame.
	if strings.Contains(src, "grid.innerHTML = ''") {
		t.Error("the grid must not be emptied: rebuilding every card per frame drops the node the " +
			"reader is holding and collapses a scrolled column to the top")
	}
	for _, want := range []string{
		"var node = _extCards[name];",
		"node._extSig !== sig",
		"grid.insertBefore(node, want);",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the repaint must key cards by name and reorder in place; missing %q", want)
		}
	}
}

// THE SEED IS INERT, ASCII AND STRUCTURED. Three ways to get it wrong, each with its own
// failure: a live line is a document somebody breaks by reading it wrong; a translated line
// is a document that arrives as mojibake downstream (it is saved, committed and read by other
// tools, and the keys beside it are ASCII); a menu that dropped a shape is a shape the reader
// cannot find. `{{hole}}` and `[params]` stay out - those are how a template is PUBLISHED,
// and a person creating one for their own host has no installation to leave them for.
func seedLines(t *testing.T, ext string) []string {
	t.Helper()
	body := between(t, ext, "function extTomlSeed() {", "\n}")
	var lines []string
	// The literals are single-quoted JS strings, so an escaped quote is one rune of the
	// text and not the end of it: `host\'s` is part of a line, and a naive `'[^']*'` would
	// cut it in half and report the remainder as a live line.
	for _, m := range regexp.MustCompile(`'((?:[^'\\]|\\.)*)'`).FindAllStringSubmatch(body, -1) {
		lines = append(lines, strings.ReplaceAll(m[1], `\'`, `'`))
	}
	if len(lines) == 0 {
		t.Fatalf("the seed is not a list of strings:\n%s", body)
	}
	return lines
}

func TestTheSeededTemplateIsACommentMenu(t *testing.T) {
	lines := seedLines(t, readAssetLF(t, "static/js/extensions.js"))
	joined := strings.Join(lines, "\n")
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			t.Errorf("the seed has a live line %q; only a comment is inert", trimmed)
		}
		// ASCII is the point, not a nicety: this text is written to a file that tools in
		// other locales read (see the comment above extTomlSeed).
		if i := strings.IndexFunc(line, func(r rune) bool { return r > 0x7e }); i >= 0 {
			t.Errorf("the seed has a non-ASCII rune %q in %q: a saved document is data", string([]rune(line)[i]), line)
		}
	}
	for _, shape := range []string{"command", "url", "paths", "mode"} {
		if !strings.Contains(joined, shape+" = ") {
			t.Errorf("the seed no longer shows %q, so that shape has no example", shape)
		}
	}
	for _, unwanted := range []string{"{{", "[params."} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("the seed teaches %q, which is a package's concern, not a create's", unwanted)
		}
	}

	// ONE BLOCK PER SHAPE, EACH WITH ITS PREREQUISITE. A menu that lists keys answers "what
	// can I write" and not "will it work", and the four mistakes it can prevent are the ones
	// people actually make: a program that is not on the host, a url that only resolves from
	// here, a relative path, a command beside a url (both claim the same channel). Each
	// block therefore says the one thing that has to be true, in the words its failure uses.
	for key, want := range map[string]string{
		"command": "Installed on that host, on its PATH",
		"url":     "leave FROM that host",
		"paths":   "Absolute paths on that host",
		"mode":    "No program",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the %q block no longer states its prerequisite (%q)", key, want)
		}
	}
	// allow is a WHOLE whitelist, not a permission to add: naming only the new id would take
	// away the reading the file window derives, so the write example lists all four.
	if !strings.Contains(joined, `allow = ["file.read", "file.stat", "file.urls", "file.write"]`) {
		t.Error("the write example must spell the whole allow list, not just the id it adds")
	}
}

// THE CORNER BELONGS TO THE DIALOG. A textarea is draggable by default and it was the only
// resizable thing in this dialog: the document became a ~150px column in the middle of a
// wide window, at a size that did not survive the next open. Both halves have to hold —
// a dialog that resizes over a box that does not follow, or a box that still drags inside
// a dialog the person just enlarged, are the same complaint from the other side.
func TestTheExtensionDialogIsTheResizablePart(t *testing.T) {
	css := readAssetLF(t, "static/css/workspace.css")
	rule := func(sel string) string {
		for _, block := range strings.Split(css, "}") {
			if strings.Contains(block, sel+" {") || strings.HasPrefix(strings.TrimSpace(block), sel+" {") {
				return block
			}
		}
		return ""
	}

	dialog := rule("#modal-ext .modal")
	if !strings.Contains(dialog, "resize: both") {
		t.Errorf("the dialog cannot be resized: %q", dialog)
	}
	// A cap that also caps the drag makes the corner stop silently at the size it started.
	if strings.Contains(dialog, "max-width: 560px") {
		t.Errorf("the dialog's width is capped at its starting size, so dragging right does nothing: %q", dialog)
	}
	box := rule("#ext-f-toml")
	if !strings.Contains(box, "resize: none") {
		t.Errorf("the document box is still draggable: %q", box)
	}
	if !strings.Contains(box, "flex: 1 1 auto") || !strings.Contains(box, "width: 100%") {
		t.Errorf("the box does not follow the dialog's size: %q", box)
	}
	// And the markup must not re-cap it from the inside: an inline max-width wins over
	// anything the stylesheet says about resizing.
	html := readAssetLF(t, "index.html")
	if strings.Contains(html, `class="modal" style="max-width:560px"`) {
		t.Error("index.html still caps #modal-ext at 560px inline")
	}
}

// SHRINKING THE DIALOG HIDES ITS OWN BUTTONS, SO IT SAYS SO. The corner lets the height go
// down to 280px while the body needs over 500, which puts the action row below the fold; a
// wheel scrolls it but a wheel is not a signpost. theme.css hides every scrollbar on the page
// layer on purpose, so this one dialog has to opt back in - and `scrollbar-width` is the
// property that does it, because Chromium ignores ::-webkit-scrollbar the moment that property
// is set to anything but auto. Asserting the property is what keeps the visible bar from
// silently regressing to the invisible one.
func TestTheResizableDialogKeepsItsScrollbar(t *testing.T) {
	css := readAssetLF(t, "static/css/workspace.css")
	body := ""
	for _, block := range strings.Split(css, "}") {
		if strings.Contains(block, "#modal-ext .modal-body {") {
			body = block
			break
		}
	}
	if body == "" {
		t.Fatal("the dialog body has no rule of its own")
	}
	if !strings.Contains(body, "overflow: auto") {
		t.Errorf("the body does not scroll when the dialog shrinks: %q", body)
	}
	if !strings.Contains(body, "scrollbar-width: thin") {
		t.Errorf("the body inherits the page's hidden scrollbar, so a shrunken dialog hides its buttons with no sign of more: %q", body)
	}
}

// A DIALOG THAT RESIZES CANNOT ALSO CLOSE ON A CLICK SOMEWHERE ELSE. The backdrop is the
// dialog's own full-screen element, so a resize drag that ends outside the panel finishes
// with a click ON the backdrop — the same event the close-on-outside listener was waiting
// for. The two gestures are indistinguishable at that point, and the one that wins is the
// one the user did not mean: the dialog vanished mid-drag, taking the document with it.
//
// SO THE DOOR IS THE X, and the header, Cancel and Escape all reach it. What is asserted is
// that no listener closes these dialogs from a click that is not on a control: an X that
// exists and a backdrop that also closes is one door too many when a drag can reach it.
func TestTheExtensionDialogsCloseOnTheirOwnControlsOnly(t *testing.T) {
	js := readAssetLF(t, "static/js/extensions.js")
	// The X and Cancel are the extension editor's doors, and they must still be wired.
	for _, want := range []string{
		`extModalEl('modal-ext-close').addEventListener('click', closeExtensionDialog)`,
		`extModalEl('modal-ext-cancel').addEventListener('click', closeExtensionDialog)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the dialog lost an explicit close control: %s", want)
		}
	}
	// The click that arrives on the backdrop — the tail of a resize drag, or a click meant to
	// deselect — must reach nothing. `e.target === modal` is exactly that listener.
	for _, dead := range []string{
		"if (e.target === modal) closeExtensionDialog();",
		"if (e.target === box) close();",
		"if (e.target === box || e.target.closest('[data-preview-close]'))",
	} {
		if strings.Contains(js, dead) {
			t.Errorf("a click anywhere on the backdrop closes the dialog again (%s): a resize "+
				"drag ends on the backdrop and would dismiss it", dead)
		}
	}
}

// A NEW KEY IN THE TEMPLATE IS A NEW FEATURE, AND THE BOX IS WHERE A PERSON FINDS OUT.
//
// The seed is the only place a create explains what a template can say. When a field was
// added to Extension and nobody touched it, the feature existed and the one document a
// person starts from never named it — port forwards were exactly that: a whole section in
// the dialog, a TOML table the store accepts, and not one line in the menu. Nothing failed,
// because nothing was comparing the store's vocabulary with what the menu teaches.
//
// SO THE COMPARISON IS MECHANICAL: the keys come from the struct tags, not from a list kept
// here, and every one must either appear in the seed or be named below with the reason the
// menu does not teach it. The reason is the point — "not in the menu" is a decision somebody
// writes down once, not something a field can drift into by being added in a hurry.
func TestEveryTemplateKeyIsInTheMenuOrExplained(t *testing.T) {
	seed := strings.Join(seedLines(t, readAssetLF(t, "static/js/extensions.js")), "\n")
	// WHY THE MENU DOES NOT TEACH THIS ONE. Every entry says where a person WOULD find it,
	// because "not in the menu" is only honest when the answer exists somewhere else.
	notInTheMenu := map[string]string{
		"targets":      "the multi-host form, which replaces target; the seed teaches the one-host case a create starts from",
		"enabled":      "this installation's switch, kept in state.toml — a package that shipped it would lose it on the next pull",
		"rows":         "the window owns its size; a pty template does not choose one",
		"cols":         "the window owns its size; a pty template does not choose one",
		"channel":      "the several-processes spelling; the keys right above it are the one-process case the menu teaches",
		"idle_timeout": "collection policy for an on-demand template; the default (never collected) is right for a new one",
		"resident":     "staying up without a forward — a template that carries a tunnel is resident already",
		"headers":      "belongs beside url when the endpoint wants a credential",
		"termcp_tool":  "says a downstream speaks TERM/1; a routing fact about a server, not a shape of template",
		"alias":        "the template's own verb list, read from `ls alias` — a menu of commands, not of keys",
		"expose":       "publishes this instance's own HTTP surface on the target; a separate decision from what the template runs",
		"local_host":   "what a REMOTE tunnel listens on in the target; the menu's example is the local direction",
		"via":          "carries a tunnel on another host's connection (issue #330); a shape for a template that already works",
	}
	// Nested tables are checked through the parent key that is in the seed, so only the
	// structs whose keys a seed block actually spells out are walked.
	for _, typ := range []reflect.Type{
		reflect.TypeOf(extensions.Extension{}),
		reflect.TypeOf(extensions.ForwardDecl{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			tag := typ.Field(i).Tag.Get("toml")
			key := strings.Split(tag, ",")[0]
			if key == "" || key == "-" {
				continue
			}
			if strings.Contains(seed, key+" = ") || strings.Contains(seed, "[["+key+"]]") {
				continue
			}
			why, ok := notInTheMenu[key]
			if !ok {
				t.Errorf("`%s` is a key the store accepts and the seed never shows: add a block to extTomlSeed, "+
					"or add it to notInTheMenu with where a person does learn it", key)
				continue
			}
			if strings.TrimSpace(why) == "" {
				t.Errorf("`%s` is excused from the menu with no reason", key)
			}
		}
	}
	// The exemptions must not outlive the keys they excuse: a stale entry reads as a
	// decision about a field that no longer exists.
	for key := range notInTheMenu {
		found := false
		for _, typ := range []reflect.Type{reflect.TypeOf(extensions.Extension{}), reflect.TypeOf(extensions.ForwardDecl{})} {
			for i := 0; i < typ.NumField(); i++ {
				if strings.Split(typ.Field(i).Tag.Get("toml"), ",")[0] == key {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("notInTheMenu explains `%s`, which no template field declares any more", key)
		}
	}
}

// EVERY EXAMPLE IN THE SEED IS A DOCUMENT THAT LOADS. A menu of commented lines is only a
// menu if deleting one `#` produces a template - an example with a typo teaches the typo, and
// the person finds out at save time, when the error is about a document they just copied out
// of the product. Each block is uncommented on its own, over the host the field supplies, and
// then read and checked by the same code the store uses.
//
// THE PREREQUISITE LINES ARE PART OF THAT: the file window's block carries an `allow` list,
// and a list that dropped the ids reading derives would be a menu teaching people to close
// the window they just opened.
func TestEveryShapeInTheSeedIsATemplateWhenUncommented(t *testing.T) {
	body := strings.Join(seedLines(t, readAssetLF(t, "static/js/extensions.js")), "\n")

	// What each block shows, uncommented one block at a time; the rest stays comments.
	shapes := []struct {
		key   string
		lines []string
	}{
		{"command", []string{`command = "my-server"`, `args = ["--stdio"]`}},
		{"url", []string{`url = "http://127.0.0.1:8080/mcp"`}},
		{"paths", []string{`paths = ["C:/work"]`, `allow = ["file.read", "file.stat", "file.urls", "file.write"]`}},
		{"mode", []string{`mode = "pty"`}},
		// A tunnel is the shape whose keys a person is least likely to guess: a listener
		// that lives on the extension rather than on a session, with a direction that
		// decides which of the address keys mean anything.
		{"forward", []string{
			`[[forward]]`,
			`kind = "local"`,
			`bind_host = "127.0.0.1"`,
			`local_port = 18080`,
			`remote_host = "127.0.0.1"`,
			`remote_port = 5432`,
		}},
	}

	for _, shape := range shapes {
		doc := body
		for _, line := range shape.lines {
			commented := "#   " + line
			if !strings.Contains(doc, commented) {
				t.Fatalf("the seed no longer shows %q (looked for %q)", line, commented)
			}
			doc = strings.Replace(doc, commented, line, 1)
		}
		doc = `target = "internal"` + "\n" + doc
		ext, err := extensions.Parse([]byte(doc))
		if err != nil {
			t.Errorf("uncommenting %q does not parse: %v\n%s", shape.key, err, doc)
			continue
		}
		ext.Name = "from-the-menu" // the name comes from the field, not the document
		extensions.ApplyDefaults(ext)
		if err := ext.Validate(); err != nil {
			t.Errorf("uncommenting %q is refused by the store: %v\n%s", shape.key, err, doc)
			continue
		}
		// A block that names its own `allow` must still be able to do what its own text
		// says it does: the write example is checked for the read ids it has to keep.
		if shape.key == "paths" {
			allowed := strings.Join(ext.Allow, " ")
			for _, id := range []string{"file.read", "file.stat", "file.urls", "file.write"} {
				if !strings.Contains(allowed, id) {
					t.Errorf("the file window's example drops %s from allow: %v", id, ext.Allow)
				}
			}
		}
	}
}

// WHAT THE MENU PROMISES IS WHAT THE STORE DOES. Every prerequisite in the seed is a claim
// about the product - the program is looked up, the two channel keys exclude each other, a
// file window reads unless told otherwise, `allow` is a whole whitelist, a shell needs no
// program, and a template is started on demand unless a tunnel keeps it up. A claim that
// stopped being true would be worse than a missing one: the person follows the menu, the
// save fails, and the message is about a rule they were just told did not apply.
func TestTheMenusPrerequisitesAreTheStoresRules(t *testing.T) {
	read := func(doc string) *extensions.Extension {
		t.Helper()
		ext, err := extensions.Parse([]byte("target = \"internal\"\n" + doc))
		if err != nil {
			t.Fatalf("%q does not parse: %v", doc, err)
		}
		ext.Name = "from-the-menu"
		extensions.ApplyDefaults(ext)
		return ext
	}
	refusal := func(doc string) string {
		t.Helper()
		err := read(doc).Validate()
		if err == nil {
			return ""
		}
		return err.Error()
	}

	// "A command and a url exclude each other."
	if got := refusal("command = \"x\"\nurl = \"http://127.0.0.1:1/mcp\"\n"); !strings.Contains(got, "alternatives") {
		t.Errorf("command and url are accepted together now: %q", got)
	}
	// "Nothing runs for this" (a file window), "read-only", "writing is a separate decision".
	window := read("paths = [\"C:/work\"]\n")
	if err := window.Validate(); err != nil {
		t.Errorf("a file window alone is refused: %v", err)
	}
	derived := strings.Join(window.Allow, " ")
	for _, id := range []string{"file.read", "file.stat", "file.urls"} {
		if !strings.Contains(derived, id) {
			t.Errorf("a file window no longer derives %s: %v", id, window.Allow)
		}
	}
	if strings.Contains(derived, "file.write") {
		t.Errorf("reading now implies writing, so the menu's warning is wrong: %v", window.Allow)
	}
	// "allow is a whole whitelist - a write window lists all four."
	narrow := read("paths = [\"C:/work\"]\nallow = [\"file.write\"]\n")
	if err := narrow.Validate(); err != nil {
		t.Fatalf("an explicit allow is refused: %v", err)
	}
	if strings.Contains(strings.Join(narrow.Allow, " "), "file.read") {
		t.Error("an explicit allow is merged with the derived set, so listing one id would be enough")
	}
	// "No program needed" for a shell, and a shell is a capability on its own.
	if got := refusal("mode = \"pty\"\n"); got != "" {
		t.Errorf("a shell alone is refused: %q", got)
	}
	// "It starts when something asks for it - unless this extension also carries a tunnel
	// above, which keeps it up from boot."
	if !read("command = \"x\"\n").Lazy() {
		t.Error("a program alone is no longer started on demand, so the menu overstates it")
	}
	withTunnel := read("command = \"x\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 1080\n")
	if err := withTunnel.Validate(); err != nil {
		t.Fatalf("the menu's own tunnel example does not load: %v", err)
	}
	if withTunnel.Lazy() {
		t.Error("a template with a tunnel is still lazy, so the menu's exception is wrong")
	}
}
