package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheTemplateForwardPickerOffersOnlyHostsTheDocumentHas pins which hosts the
// extension editor's forward dialog can put a tunnel on.
//
// THE ANSWER IS THE DOCUMENT'S, NOT THE INSTALLATION'S. A template that names its hosts
// has already decided where its tunnels live: [[targets]] lists them, a single `target`
// names the one it runs on. Offering the rest of ssh_config there would let a person pick
// a machine the file does not mention, and the only way to honour that pick would be to
// rewrite every tunnel in the file — which is not "add a forward".
//
// A template that names NO host is the case the picker exists for: the pick is what writes
// the host into the file, so it has to be a machine that can be reached — the ssh_config
// profiles plus `internal`, which needs no connection at all.
//
// A template whose host is a HOLE asks nothing: the host is the package user's parameter,
// and a list holding "{{target}}" would read as a machine by that name.
//
// The probe runs the shipped module under node, because which list comes back is a fact
// about the code that runs: a source scan passes on a file that merely mentions both
// names somewhere.
func TestTheTemplateForwardPickerOffersOnlyHostsTheDocumentHas(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the extension editor")
	}
	module := readAssetLF(t, "static/js/extensions.js")

	script := `
const fs = require('fs');
const vm = require('vm');

/* The module is a whole page script, so the stub is only what it touches while loading:
   nothing here is under test, and anything it reaches for that is missing would throw
   instead of answering. */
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

let fetched = [];
let connections = [];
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
  localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
  fetch(url) {
    fetched.push(url);
    return Promise.resolve({ ok: true, json: () => ({ connections: connections }) });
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

/* The module keeps the document it is editing in its own state; these are the shapes it
   can be in, set the way the editor sets them. AWAITED because the last one asks the
   server for the connections: the answer arrives in a promise, and reading the result
   before it lands would test the empty list instead of the choice. */
function choices(hosts, target) {
  sandbox._extForwardHosts = hosts;
  sandbox._extTargetInDoc = target;
  sandbox._extConnHosts = null;
  fetched = [];
  vm.runInContext('extForwardHostChoices(function (h) { _picked = h; })', sandbox);
  return new Promise(resolve => setTimeout(resolve, 20))
    .then(() => vm.runInContext('_picked', sandbox));
}

(async () => {
connections = [{ name: 'pi' }, { name: 'vps' }, { name: 'internal' }];

const multi = await choices(['pi', 'vps'], '');
check('a multi-host template offers exactly its own hosts',
      JSON.stringify(multi) === '["pi","vps"]', JSON.stringify(multi));
check('and does not go looking at the connections', fetched.length === 0, JSON.stringify(fetched));

const single = await choices([], 'vps');
check('a single-target template offers the host it runs on',
      JSON.stringify(single) === '["vps"]', JSON.stringify(single));
check('and does not go looking at the connections', fetched.length === 0, JSON.stringify(fetched));

const hole = await choices([], '{{target}}');
check('a hole is not a host to choose', JSON.stringify(hole) === '[]', JSON.stringify(hole));
check('and does not go looking at the connections', fetched.length === 0, JSON.stringify(fetched));

const bare = await choices([], '');
check('a document that names no host offers what can be reached, as the server lists it',
      JSON.stringify(bare) === '["pi","vps","internal"]', JSON.stringify(bare));
check('and asks for the connections once', fetched.length === 1 && fetched[0] === '/api/connections',
      JSON.stringify(fetched));

/* AN INSTALLATION WITH NO HOSTS AT ALL still has the loopback profile to offer, and an
   empty picker would leave the add button unable to declare anything. */
connections = [];
const none = await choices([], '');
check('an empty inventory still offers the loopback profile',
      JSON.stringify(none) === '["internal"]', JSON.stringify(none));

console.log(bad === 0 ? 'EXT FORWARD HOSTS OK' : bad + ' failure(s)');
process.exit(bad === 0 ? 0 : 1);
})();
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "extensions.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "ext_forward_hosts_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("extension host probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "EXT FORWARD HOSTS OK") {
		t.Fatalf("extension host probe did not pass:\n%s", out)
	}
}
