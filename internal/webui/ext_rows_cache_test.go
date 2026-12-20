package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestThePanelPaintsFromTheCacheAndStillAsksTheServer pins the two halves of the
// first-paint cache in extensions.js: a page load paints the rows the last load saw
// (so the column is not empty between the load and the first socket frame), and that
// cached paint does NOT count as an answer — loadExtensionsOnce must still ask the
// server, or a stale cache would become a second source of truth.
//
// It runs the shipped module under node because the state being checked (_extRows,
// _extRowsCached) only exists while the module runs; a source scan would pass on a
// file that mentions localStorage and never reads it back.
func TestThePanelPaintsFromTheCacheAndStillAsksTheServer(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the extension panel")
	}
	module := readAssetLF(t, "static/js/extensions.js")

	script := `
const fs = require('fs');
const vm = require('vm');

function stubEl() {
  const e = { style: {}, value: '', textContent: '', innerHTML: '', checked: false,
              children: [], dataset: {}, hidden: false,
              classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
              appendChild(c) { e.children.push(c); return c; },
              insertBefore(c) { e.children.push(c); return c; },
              removeChild() {}, remove() {}, focus() {}, blur() {}, click() {},
              addEventListener() {}, dispatchEvent() {},
              setAttribute() {}, getAttribute() { return null; },
              querySelector() { return null; }, querySelectorAll() { return []; } };
  return e;
}

const cacheKey = 'termcp.extensions';
const cached = [{ name: 'one', status: 'available', kind: 'mcp', target: 'internal' }];
let store = { [cacheKey]: JSON.stringify(cached) };
let fetched = [];

function makeSandbox() {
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
    createBatchBar() { return {}; },
    apiPath: p => p,
    escapeHtml: s => s,
    localStorage: {
      getItem(k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; },
      setItem(k, v) { store[k] = String(v); },
      removeItem(k) { delete store[k]; },
    },
    fetch(url) {
      fetched.push(url);
      return Promise.resolve({ ok: true, json: () => ({ extensions: [{ name: 'two' }] }) });
    },
    window: {}, Promise: Promise, JSON: JSON, String: String, Array: Array,
    Object: Object, Date: Date, Math: Math, setTimeout: setTimeout,
    encodeURIComponent: encodeURIComponent, parseInt: parseInt, Error: Error,
    console: console,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  return sandbox;
}

let bad = 0;
function check(name, cond, detail) {
  if (!cond) { console.log('FAIL ' + name + ': ' + detail); bad++; }
  else console.log('PASS ' + name);
}

const sandbox = makeSandbox();
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);

const rows = vm.runInContext('_extRows', sandbox);
check('the cached rows are on screen before any frame arrives',
      Array.isArray(rows) && rows.length === 1 && rows[0].name === 'one', JSON.stringify(rows));
check('loading the module fetched nothing', fetched.length === 0, JSON.stringify(fetched));

vm.runInContext('loadExtensionsOnce()', sandbox);
setTimeout(() => {
  check('the cached paint still asks the server', fetched.length === 1 && fetched[0] === '/api/extensions',
        JSON.stringify(fetched));
  const after = vm.runInContext('_extRows', sandbox);
  check('and the answer replaces what the cache drew',
        Array.isArray(after) && after.length === 1 && after[0].name === 'two', JSON.stringify(after));
  check('the answer is what gets cached for the next load',
        store[cacheKey] === JSON.stringify([{ name: 'two' }]), store[cacheKey]);

  vm.runInContext('loadExtensionsOnce()', sandbox);
  setTimeout(() => {
    check('a second call is a no-op once the server has answered', fetched.length === 1,
          JSON.stringify(fetched));
    console.log(bad === 0 ? 'EXT ROWS CACHE OK' : bad + ' failure(s)');
    process.exit(bad === 0 ? 0 : 1);
  }, 20);
}, 20);
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "extensions.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "ext_rows_cache_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("extension rows cache probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "EXT ROWS CACHE OK") {
		t.Fatalf("extension rows cache probe did not pass:\n%s", out)
	}
}
