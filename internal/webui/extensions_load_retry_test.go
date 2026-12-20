package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAFailedExtensionReadIsRetriedOnTheNextSocketOpen pins the one-shot list read
// against its own failure path.
//
// The panel has two painters: the socket frame, which carries `extensions` only while
// a reconciler is running, and this read, which fills the gap for an instance that
// sends none. The guard that keeps the read to one attempt used to be `if (_extRows)
// return`, and `[]` is truthy in JavaScript: the first failed fetch painted an empty
// column, wrote that empty array into `_extRows`, and from then on refused every
// attempt. The column then stayed blank until an unrelated sessions frame happened to
// carry the key — which is exactly the reported symptom: seven extensions on the
// server, an empty column, and a list that appeared only when a client connected.
//
// A failed read must therefore leave the panel UNLOADED and UNPAINTED, so the next
// socket open (a reconnect) asks again on its own — no timer, no polling. The probe
// runs the shipped module because this is a fact about what the code does with a
// rejected promise, which a source scan cannot see.
func TestAFailedExtensionReadIsRetriedOnTheNextSocketOpen(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the extension panel's list read")
	}
	module := readAssetLF(t, "static/js/extensions.js")

	script := `
const fs = require('fs');
const vm = require('vm');

function stubEl() {
  const e = { style: {}, value: '', textContent: '', innerHTML: '', checked: false,
              children: [], dataset: {},
              classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
              appendChild(c) { e.children.push(c); return c; },
              insertBefore(c) { e.children.push(c); return c; },
              removeChild() {}, remove() {}, focus() {}, blur() {}, click() {},
              addEventListener() {}, dispatchEvent() {},
              setAttribute() {}, getAttribute() { return null; },
              querySelector() { return stubEl(); }, querySelectorAll() { return []; } };
  return e;
}

/* Nothing here is under test: the grid is absent, so the renderer records the rows it
   was handed and stops — which is all this probe reads back. */
let fetched = [];
let answer = { ok: false, status: 503 };
const sandbox = {
  document: {
    body: stubEl(),
    getElementById() { return null; },
    createElement() { return stubEl(); },
    querySelector() { return null; },
    querySelectorAll() { return []; },
    addEventListener() {},
  },
  t: k => k,
  onLangChange() {},
  createBatchBar() {
    return { syncCards() {}, update() {}, has() { return false; }, clear() {},
             repaint() {}, toggleSelection() {}, deselect() {}, selected() { return []; } };
  },
  apiPath: p => p,
  escapeHtml: s => s,
  localStorage: { getItem() { return null; }, setItem() {} },
  fetch(url) {
    fetched.push(url);
    if (answer.ok) return Promise.resolve({ ok: true, status: 200,
      json: () => ({ extensions: [{ name: 'docs', status: 'available' }] }) });
    return Promise.resolve({ ok: false, status: answer.status,
      json: () => { throw new Error('not json'); } });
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
const state = () => vm.runInContext(
  'JSON.stringify({loaded: _extLoaded, pending: _extLoadPending, rows: _extRows})', sandbox);

/* SETTLE: a promise chain has to run before the read has an answer at all. */
const settle = () => new Promise(resolve => setTimeout(resolve, 20));

(async () => {
/* THE FAILED READ, as a 503 from a server that is up but has no reconciler. */
vm.runInContext('loadExtensionsOnce()', sandbox);
await settle();
let s = JSON.parse(state());
check('a failed read is not an answer', s.loaded === false, state());
check('and it paints nothing, so the column is not a claim of "no extensions"',
      s.rows === null, state());
check('and it asks once', fetched.length === 1 && fetched[0] === '/api/extensions',
      JSON.stringify(fetched));

/* THE NEXT SOCKET OPEN must ask again: this is the retry, and the only one there is. */
answer = { ok: true, status: 200 };
vm.runInContext('loadExtensionsOnce()', sandbox);
await settle();
s = JSON.parse(state());
check('the next open asks again', fetched.length === 2, JSON.stringify(fetched));
check('and the rows land', s.rows && s.rows.length === 1 && s.rows[0].name === 'docs', state());
check('and now the list is loaded', s.loaded === true, state());

/* ONCE MEANS ONCE: a third open is a no-op, which is what keeps a reconnect loop from
   becoming a request storm. */
vm.runInContext('loadExtensionsOnce()', sandbox);
await settle();
check('a loaded list is not asked for again', fetched.length === 2, JSON.stringify(fetched));

/* AN EMPTY LIST FROM THE SERVER IS AN ANSWER, unlike a failed read: no further asks. */
vm.runInContext('_extLoaded = false; _extRows = null;', sandbox);
sandbox.fetch = function (url) {
  fetched.push(url);
  return Promise.resolve({ ok: true, status: 200, json: () => ({ extensions: [] }) });
};
const before = fetched.length;
vm.runInContext('loadExtensionsOnce()', sandbox);
await settle();
s = JSON.parse(state());
check('an empty list counts as loaded', s.loaded === true, state());
check('and it was asked for once', fetched.length === before + 1, JSON.stringify(fetched));
vm.runInContext('loadExtensionsOnce()', sandbox);
await settle();
check('so an empty list is not polled either', fetched.length === before + 1, JSON.stringify(fetched));

console.log(bad === 0 ? 'EXT LOAD RETRY OK' : bad + ' failure(s)');
process.exit(bad === 0 ? 0 : 1);
})();
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "extensions.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "ext_load_retry_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("extension list probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "EXT LOAD RETRY OK") {
		t.Fatalf("extension list probe did not pass:\n%s", out)
	}
}
