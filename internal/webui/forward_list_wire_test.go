package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheForwardListGroupsTunnelsUnderTheirHost pins how the extension editor shows the
// tunnels it is about to save.
//
// THE HOST IS SAID ONCE, OVER THE TUNNELS IT APPLIES TO. The document spells it once —
// `target = "pi"`, or a `[[targets]]` entry per machine — and every tunnel below belongs
// to it. Repeating the name on each row (`pi: -D 1080`, `pi: -L 5432`) says the same thing
// twice and leaves the file's own shape, one host heading a list, invisible in the thing
// the person reads before saving.
//
// BEFORE ANY HOST IS CHOSEN THERE IS NO HEADING, and that is not a bug to paper over: a
// template with no `target` has not answered the question yet, and a made-up group would
// claim it had.
//
// The probe runs the shipped module under node, because which markup comes back is a fact
// about the code that runs.
func TestTheForwardListGroupsTunnelsUnderTheirHost(t *testing.T) {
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

const listEl = stubEl('ext-fw-list');
const sandbox = {
  document: {
    body: stubEl(),
    getElementById(id) { return id === 'ext-fw-list' ? listEl : null; },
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
  /* The label is a fact about the forward, not about this list — it has its own probe.
     What is under test here is the grouping, so the label is whatever the row was given. */
  /* THE LABEL IS THE PRODUCTION ONE, host prefix and all: a stub that dropped the prefix
     would pass whether or not the row repeats the host, which is the thing under test. */
  forwardLabel: f => f.kind + ' ' + f.local_port,
  fetch() { return Promise.resolve({ ok: true, json: () => ({}) }); },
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

/* The list is drawn from the state the editor keeps; this is the state, set the way the
   server's reply sets it. */
function draw(forwards, hosts, target) {
  sandbox._extForwards = forwards;
  sandbox._extForwardHosts = hosts;
  sandbox._extTargetInDoc = target;
  vm.runInContext('renderExtForwards()', sandbox);
  return listEl.innerHTML;
}

/* ONE HOST, TWO TUNNELS: the name is a heading, not a prefix on both rows. */
let html = draw([
  { kind: 'dynamic', local_port: 1080 },
  { kind: 'local', local_port: 5432, remote_host: 'db', remote_port: 5432 },
], [], 'pi');
check('the one host is a heading',
      html.indexOf('<div class="ext-fw-host">pi</div>') >= 0, html);
check('and is said exactly once', html.split('>pi<').length - 1 === 1, html);
check('the tunnels are both listed', html.split('ext-fw-row').length - 1 === 2, html);
check('neither row repeats the host',
      html.indexOf('pi: ') < 0 && html.indexOf('>pi: ') < 0, html);

/* TWO HOSTS: one heading each, in the order the document declares them. */
html = draw([
  { kind: 'dynamic', local_port: 1080, host: 'pi' },
  { kind: 'local', local_port: 5432, remote_host: 'db', remote_port: 5432, host: 'vps' },
  { kind: 'dynamic', local_port: 1081, host: 'pi' },
], ['pi', 'vps'], '');
const piAt = html.indexOf('<div class="ext-fw-host">pi</div>');
const vpsAt = html.indexOf('<div class="ext-fw-host">vps</div>');
check('each host heads its own tunnels', piAt >= 0 && vpsAt >= 0, html);
check('in the order the document declares them', piAt < vpsAt, html);
check('and one host written twice is one heading', html.split('>pi<').length - 1 === 1, html);
check('no row repeats the host the heading already named', html.indexOf('pi: ') < 0, html);

/* A DOCUMENT THAT NAMES NO HOST: no heading, because there is nothing to head it. */
html = draw([{ kind: 'dynamic', local_port: 1080 }], [], '');
check('an unnamed host gets no heading', html.indexOf('ext-fw-host') < 0, html);
check('but the tunnel is still listed', html.indexOf('ext-fw-row') >= 0, html);

/* THE ROW'S BUTTON STILL CARRIES ITS OWN INDEX, which is what the removal asks about: the
   grouping changes what is drawn, never which tunnel a button removes. */
html = draw([
  { kind: 'dynamic', local_port: 1080, host: 'pi' },
  { kind: 'local', local_port: 5432, remote_host: 'db', remote_port: 5432, host: 'vps' },
], ['pi', 'vps'], '');
check('every row keeps the index of its own tunnel',
      html.indexOf('data-fw-index="0"') >= 0 && html.indexOf('data-fw-index="1"') >= 0, html);
check('and the second host comes after the first tunnel',
      html.indexOf('data-fw-index="1"') > piAt, html);

console.log(bad === 0 ? 'FORWARD LIST OK' : bad + ' failure(s)');
process.exit(bad === 0 ? 0 : 1);
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "extensions.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "forward_list_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("forward list probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "FORWARD LIST OK") {
		t.Fatalf("forward list probe did not pass:\n%s", out)
	}
}
