package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestKeepForwardsAsExtensionHandsTheDocumentToTheDialog is the Web UI half of
// GET /api/sessions/{id}/forwards/ext.
//
// WHAT IS ASSERTED IS THE HANDOFF, because that is where this can be wrong while every
// piece around it is right: the route can answer with the perfect document and the panel
// can throw it away, and a person would see a dialog that opens with an empty body — or,
// worse, with the seed text of a brand-new template, which looks like a successful
// generation. So the probe runs the shipped module under node with a stub DOM and reads
// what actually reached the fields.
//
// The empty-session path is here too, and it is not a failure: the same button is how a
// person starts a forward extension without opening a tunnel in the session first. What
// has to reach the dialog then is the server's document with the session's host in it —
// if the panel reopened the seed text of a new template instead, the tunnel would be
// bound to whatever host that seed names.
func TestKeepForwardsAsExtensionHandsTheDocumentToTheDialog(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the forwards panel")
	}
	module := "var _fwdSessionId = '';\nvar _fwdHostSel = null;\n" + readAssetLF(t, "static/js/forward-modal.js")

	script := `
const fs = require('fs');
const vm = require('vm');

function makeEl(id) {
  return { id: id, style: {}, value: '', textContent: '', disabled: false,
           attributes: {}, focused: false,
           setAttribute(k, v) { this.attributes[k] = v; },
           getAttribute(k) { return this.attributes[k]; },
           remove() {},
           addEventListener() {}, dispatchEvent() {}, focus() { this.focused = true; } };
}

const sandbox = {
  document: {
    _els: {},
    getElementById(id) {
      if (!this._els[id]) this._els[id] = makeEl(id);
      return this._els[id];
    },
    querySelectorAll() { return []; },
    addEventListener() {},
  },
  /* t() renders the placeholder the way the catalog does, so the assertion is about the
     message that reaches the toast, not about a key name. */
  t: (k, vars) => vars && vars.msg ? k + ': ' + vars.msg : k,
  window: {},
  sessionAPI: (id, p) => '/api/sessions/' + id + p,
  apiPath: p => p,
  encodeURIComponent: encodeURIComponent,
  Event: function (name) { this.type = name; },
  hideModal() {}, showModal() {}, loadForwards() {},
  Promise: Promise, JSON: JSON, parseInt: parseInt, console: console,
  dialogs: [], toasts: [], urls: [],
};
sandbox.openExtensionDialog = function (name) { sandbox.dialogs.push(name); };
// The dialog's own forward list is drawn from the document it holds; that is the dialog's
// business, and this probe is about what reaches its two fields.
sandbox.refreshExtForwards = function () {};
sandbox.showCopyToast = function (msg) { sandbox.toasts.push(msg); };

let response = { ok: true, body: {} };
sandbox.fetch = function (url) {
  sandbox.urls.push(url);
  const r = response;
  return Promise.resolve({
    ok: r.ok,
    status: r.ok ? 200 : 409,
    json: () => Promise.resolve(r.body),
  });
};

vm.createContext(sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);

let bad = 0;
function check(name, cond, detail) {
  if (!cond) { console.log('FAIL ' + name + ': ' + detail); bad++; }
  else console.log('PASS ' + name);
}

(async () => {
  const TOML = 'target = "vps"\n\n[[forward]]\n  kind = "local"\n  local_port = 18080\n  remote_host = "db.internal"\n  remote_port = 5432\n';
  response = { ok: true, body: { name: 'vps-forwards', target: 'vps', count: 1, template: TOML } };
  await vm.runInContext("keepForwardsAsExtension('sid-1')", sandbox);

  check('it asks for this session\'s forwards as a template',
        sandbox.urls[0] === '/api/sessions/sid-1/forwards/ext', sandbox.urls[0]);
  check('the dialog opens as a create', sandbox.dialogs.length === 1 && sandbox.dialogs[0] === null,
        JSON.stringify(sandbox.dialogs));
  const nameEl = sandbox.document.getElementById('ext-f-name');
  check('the suggested name reaches the name field', nameEl.value === 'vps-forwards', nameEl.value);
  const area = sandbox.document.getElementById('ext-f-toml');
  check('the generated document reaches the body', area.value === TOML, JSON.stringify(area.value));
  check('a successful generation says nothing', sandbox.toasts.length === 0, JSON.stringify(sandbox.toasts));

  // A second keep from the same host: the server's suggestion is -2, and the panel must
  // not add anything to it — the name is the server's to propose and the person's to edit.
  sandbox.dialogs.length = 0;
  response = { ok: true, body: { name: 'vps-forwards-2', target: 'vps', count: 1, template: TOML } };
  await vm.runInContext("keepForwardsAsExtension('sid-1')", sandbox);
  check('the second suggestion is used as given', nameEl.value === 'vps-forwards-2', nameEl.value);

  // NOTHING OPEN IN THE SESSION: the same button is the way to start one, so the dialog
  // opens with the host as the document and the person adds tunnels in the editor.
  sandbox.dialogs.length = 0;
  sandbox.toasts.length = 0;
  sandbox.document.getElementById('ext-f-name').value = 'stale';
  const EMPTY = 'target = "vps"\n';
  response = { ok: true, body: { name: 'vps-forwards', target: 'vps', count: 0, template: EMPTY } };
  await vm.runInContext("keepForwardsAsExtension('sid-1')", sandbox);
  check('an empty session still opens the dialog', sandbox.dialogs.length === 1 && sandbox.dialogs[0] === null,
        JSON.stringify(sandbox.dialogs));
  check('the empty document is the server\'s, not the seed text', area.value === EMPTY, JSON.stringify(area.value));
  check('starting one says nothing', sandbox.toasts.length === 0, JSON.stringify(sandbox.toasts));

  console.log(bad === 0 ? 'FORWARDS EXT WIRE OK' : bad + ' wire failure(s)');
  process.exit(bad === 0 ? 0 : 1);
})();
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "forward-modal.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "forwards_ext_wire_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("forwards-as-extension wire probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "FORWARDS EXT WIRE OK") {
		t.Fatalf("forwards-as-extension wire probe did not pass:\n%s", out)
	}
}
