package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSavingATemplateClosesTheDialog pins what the Save key does when the server says yes.
//
// IT CLOSES, WHETHER THE TEMPLATE WAS CREATED OR EDITED. A create used to stay open on the
// theory that the holes it declared still needed filling, and the effect was a person who
// had already saved pressing Save a second time to make the dialog go away — the second
// press sending the same document again. A create is an edit from the moment it lands: the
// card is where a template's needs are read (`ext.card.needs`) and where the result of any
// save is read, and a dialog left open says the save did not happen.
//
// The probe runs the shipped module under node: which call came back and what the dialog
// did about it is a fact about the code that runs, and a source scan would pass on a file
// that merely mentions both names.
func TestSavingATemplateClosesTheDialog(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the extension editor")
	}
	module := readAssetLF(t, "static/js/extensions.js")

	script := `
const fs = require('fs');
const vm = require('vm');

function stubEl(id) {
  const e = { id: id || '', style: {}, value: '', textContent: '', innerHTML: '', checked: false,
              hidden: false, readOnly: false, disabled: false, children: [], dataset: {},
              classList: { _h: false, add(c) { if (c === 'hidden') e.classList._h = true; },
                           remove(c) { if (c === 'hidden') e.classList._h = false; },
                           toggle() {}, contains(c) { return c === 'hidden' && e.classList._h; } },
              appendChild(c) { e.children.push(c); return c; },
              insertBefore(c) { e.children.push(c); return c; },
              removeChild() {}, remove() {}, focus() {}, blur() {}, click() {},
              addEventListener() {}, dispatchEvent() {},
              setAttribute() {}, getAttribute() { return null; },
              querySelector() { return stubEl(); }, querySelectorAll() { return []; } };
  return e;
}

const els = {};
['modal-ext', 'modal-ext-title', 'modal-ext-save', 'modal-ext-close', 'modal-ext-cancel',
 'modal-ext-delete', 'modal-ext-preview', 'modal-ext-err', 'ext-f-name', 'ext-f-toml'].forEach(id => {
  els[id] = stubEl(id);
});
/* The forwards section is built into the document next to the box, so the box needs a
   parent to be inserted beside — this dialog is not what is under test here. */
els['ext-f-toml'].parentNode = stubEl('ext-fw-host');
els['modal-ext'].classList._h = true;
els['ext-f-toml'].value = 'target = "internal"\nmode = "pty"\n';

let calls = [];
const sandbox = {
  document: {
    body: stubEl(),
    getElementById(id) { return els[id] || null; },
    createElement() { return stubEl(); },
    querySelector() { return null; },
    querySelectorAll() { return []; },
    addEventListener() {},
  },
  t: k => k,
  onLangChange() {},
  createBatchBar() { return {}; },
  apiPath: p => p,
  escapeHtml: s => String(s),
  forwardLabel: f => f.kind,
  hideModal() {},
  fetch(url, opt) {
    calls.push({ url: url, method: (opt && opt.method) || 'GET' });
    return Promise.resolve({ ok: true, status: 200,
                             text: () => 'target = "internal"\nmode = "pty"\n',
                             json: () => ({ holes: [] }) });
  },
  window: {}, Promise: Promise, JSON: JSON, String: String, Array: Array,
  Object: Object, Date: Date, Math: Math, setTimeout: setTimeout,
  encodeURIComponent: encodeURIComponent, parseInt: parseInt, Error: Error,
  console: console,
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);

let bad = 0;
function check(name, cond, detail) {
  if (!cond) { console.log('FAIL ' + name + ': ' + detail); bad++; }
  else console.log('PASS ' + name);
}
const settled = () => new Promise(r => setTimeout(r, 60));
/* The editor also talks to the forwards route while it opens; a save is the one call whose
   body is the document, and that is what these assertions are about. */
const saves = () => calls.filter(c => c.url.indexOf('/template/forwards') < 0 &&
                                      (c.method === 'POST' || c.method === 'PUT'));

(async () => {
/* A CREATE: the dialog is open, the name field is filled, Save is pressed. */
sandbox.openExtensionDialog(null);
els['ext-f-name'].value = 'fresh';
sandbox.extSaveTemplate();
await settled();
check('a create posts the document',
      saves().length === 1 && saves()[0].method === 'POST' &&
      saves()[0].url === '/api/extensions?name=fresh',
      JSON.stringify(saves()));
check('and the dialog is closed when the server says yes',
      els['modal-ext'].classList.contains('hidden'), 'still open');

/* AN EDIT: the same key, the other request, and the same end. */
calls = [];
els['modal-ext'].classList.remove('hidden');
sandbox.openExtensionDialog('fresh');
calls = [];
els['ext-f-toml'].value = 'target = "internal"\nmode = "pty"\n# edited\n';
sandbox.extSaveTemplate();
await settled();
check('an edit puts the document',
      saves().length === 1 && saves()[0].method === 'PUT' &&
      saves()[0].url === '/api/extensions/fresh',
      JSON.stringify(saves()));
check('and the dialog is closed here too',
      els['modal-ext'].classList.contains('hidden'), 'still open');

/* A NO: the dialog stays, because there is a message in it to read. */
calls = [];
els['modal-ext'].classList.remove('hidden');
sandbox.openExtensionDialog('fresh');
calls = [];
sandbox.fetch = function (url, opt) {
  calls.push({ url: url, method: (opt && opt.method) || 'GET' });
  /* Only the save is refused: the editor's other reads still answer, or the refusal being
     asserted would be a different one (the forwards route erroring on open). */
  if (url.indexOf('/template/forwards') >= 0 || ((opt && opt.method) || 'GET') === 'GET') {
    return Promise.resolve({ ok: true, status: 200,
                             text: () => 'target = "internal"\nmode = "pty"\n',
                             json: () => ({ toml: 'target = "internal"\nmode = "pty"\n',
                                            holes: [], forwards: [], hosts: [], target: 'internal' }) });
  }
  return Promise.resolve({ ok: false, status: 400,
                           text: () => Promise.resolve('extension declares no capability'),
                           json: () => ({}) });
};
/* The editor clears the box and re-reads the document when it opens, so let that land
   before pressing Save or the refusal under test would be "the box is empty". */
await settled();
sandbox.extSaveTemplate();
await settled();
check('a refusal keeps the dialog open with the reason',
      !els['modal-ext'].classList.contains('hidden') &&
      els['modal-ext-err'].textContent.indexOf('extension declares no capability') >= 0,
      els['modal-ext-err'].textContent);
check('and the save key is usable again', els['modal-ext-save'].disabled === false,
      String(els['modal-ext-save'].disabled));

console.log(bad === 0 ? 'SAVE CLOSES OK' : bad + ' failure(s)');
process.exit(bad === 0 ? 0 : 1);
})();
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "extensions.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "save_closes_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("save probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "SAVE CLOSES OK") {
		t.Fatalf("save probe did not pass:\n%s", out)
	}
}
