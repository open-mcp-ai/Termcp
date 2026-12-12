package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheForwardFormCanHandBackADeclaration is the Web UI half of the extension editor's
// "Add forward" button: the SAME dialog the session panel uses, asked for a declaration
// instead of a live forward.
//
// The two modes must stay one dialog. The fields, the direction rules and the naming of the
// listen address are the parts that were already got wrong once each (a remote forward's
// listen address is `local_host`, a local one's is `bind_host`), and a second dialog written
// for the extension editor would be a second place for that to drift — while this test
// would still be green, because it would be exercising the one nobody opens.
//
// What is asserted is the DECLARATION that reaches the callback, because that is what ends
// up in the template: `kind` rather than `direction`, the listen address under the name its
// direction gives it, and no `bind_host = "127.0.0.1"` for the loopback default (the
// document already means loopback when the key is absent).
func TestTheForwardFormCanHandBackADeclaration(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise the forward dialog")
	}
	module := "var _fwdSessionId = '';\nvar _fwdDeclare = null;\nvar _fwdHostSel = null;\n" + readAssetLF(t, "static/js/forward-modal.js")

	script := `
const fs = require('fs');
const vm = require('vm');

function makeEl(id) {
  const e = { style: {}, value: '', textContent: '', disabled: false,
           attributes: {}, children: [], firstElementChild: null,
           setAttribute(k, v) { this.attributes[k] = v; },
           getAttribute(k) { return this.attributes[k]; },
           addEventListener() {}, dispatchEvent() {}, focus() {},
           appendChild(c) { this.children.push(c); return c; },
           insertBefore(c) { this.children.push(c); return c; },
           remove() {} };
  // AN ELEMENT THAT HAS AN ID IS FINDABLE BY IT, which is how the shipped code gets the
  // picker back: it builds the select, gives it an id, and reads it at submit time.
  Object.defineProperty(e, 'id', {
    get() { return e._id; },
    set(v) { e._id = v; if (v) sandbox.document._els[v] = e; }
  });
  if (id) e._id = id;
  return e;
}

const sandbox = {
  document: {
    _els: {},
    created: [],
    getElementById(id) {
      if (!this._els[id]) this._els[id] = makeEl(id);
      return this._els[id];
    },
    createElement(tag) { const e = makeEl('<' + tag + '>'); this.created.push(e); return e; },
    querySelector(sel) { return this.getElementById('q:' + sel); },
    querySelectorAll() { return []; },
    addEventListener() {},
  },
  t: (k, vars) => k === 'ext.modal.forwardsAuto' ? 'auto'
       : k === 'ext.modal.forwardsVia' ? 'via ' + vars.host
       : k,
  window: {},
  sessionAPI: (id, p) => '/api/sessions/' + id + p,
  apiPath: p => p,
  encodeURIComponent: encodeURIComponent,
  Event: function (name) { this.type = name; },
  hideModal() { sandbox.hidden++; }, showModal() { sandbox.shown++; },
  loadForwards() {},
  Promise: Promise, JSON: JSON, parseInt: parseInt, console: console,
  shown: 0, hidden: 0, posted: [], declared: [],
  openExtensionDialog() {}, showCopyToast() {},
};
sandbox.fetch = function (url, opts) {
  sandbox.posted.push(url);
  return Promise.resolve({ ok: true, json: () => ({}) });
};

vm.createContext(sandbox);
// The callback is declared INSIDE the context, so it can only reach what is a global
// there — the module and the probe share one namespace, which is what makes the probe a
// caller of the shipped code rather than an inspector of it.
vm.runInContext('var declared = [];', sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);

let bad = 0;
function check(name, cond, detail) {
  if (!cond) { console.log('FAIL ' + name + ': ' + detail); bad++; }
  else console.log('PASS ' + name);
}
const el = id => sandbox.document.getElementById(id);

// Open the dialog for a DECLARATION (no session), then fill and submit the way a person
// would. Returns what the callback received.
function declare(direction, fields) {
  sandbox.declared.length = 0;
  vm.runInContext("openForwardModal(null, { onDeclare: function (d) { declared.push(d); } })", sandbox);
  const dir = el('fw-direction');
  dir.value = direction;
  el('fw-remote-host').value = fields.remoteHost || '';
  el('fw-remote-port').value = fields.remotePort || '';
  el('fw-local-host').value = fields.listenHost === undefined ? '127.0.0.1' : fields.listenHost;
  el('fw-local-port').value = fields.localPort || '0';
  el('fw-create').onclick();
  return sandbox.declared[0];
}

const local = declare('local', { remoteHost: 'db', remotePort: '5432', listenHost: '0.0.0.0', localPort: '8080' });
check('the button says it adds rather than creates', el('fw-create').getAttribute('data-i18n') === 'modal.forward.add',
      el('fw-create').getAttribute('data-i18n'));
check('the dialog opened', sandbox.shown > 0, String(sandbox.shown));
check('local carries its listen address as bind_host', local && local.bind_host === '0.0.0.0', JSON.stringify(local));
check('local carries its target', local && local.remote_host === 'db' && local.remote_port === 5432, JSON.stringify(local));
check('the declaration says kind, not direction', local && local.kind === 'local' && local.direction === undefined, JSON.stringify(local));
check('it closes the dialog and sends nothing', sandbox.hidden === 1 && sandbox.posted.length === 0,
      JSON.stringify({ hidden: sandbox.hidden, posted: sandbox.posted }));

const remote = declare('remote', { remoteHost: 'db', remotePort: '80', listenHost: '0.0.0.0', localPort: '9090' });
check('remote carries its listen address as local_host', remote && remote.local_host === '0.0.0.0' && remote.bind_host === undefined,
      JSON.stringify(remote));

// A SOCKS5 forward is loopback-only, so the dialog collects no listen address for it —
// and the declaration therefore carries none either, which the document reads as loopback.
// A typed address here would be the form promising something the server refuses.
const dynamic = declare('dynamic', { listenHost: '0.0.0.0', localPort: '1080' });
check('dynamic carries no target and no address',
      dynamic && dynamic.kind === 'dynamic' && dynamic.remote_host === undefined && dynamic.bind_host === undefined,
      JSON.stringify(dynamic));

// The loopback default is what the document means when the key is absent, so it is not
// written out: a template full of bind_host = "127.0.0.1" reads like somebody asked for
// something specific.
const loopback = declare('local', { remoteHost: 'db', remotePort: '5432', listenHost: '127.0.0.1', localPort: '8080' });
check('a loopback listen address is left out', loopback && loopback.bind_host === undefined, JSON.stringify(loopback));

// A declaration is a tunnel described, not a tunnel opened: a port of 0 stays 0 (picked
// when the extension comes up), because a declaration cannot know today's number.
const auto = declare('local', { remoteHost: 'db', remotePort: '5432', localPort: '0' });
check('port 0 stays 0', auto && auto.local_port === 0, JSON.stringify(auto));

// One label per direction, in the notation the tunnel is created with.
const label = f => vm.runInContext('forwardLabel(' + JSON.stringify(f) + ')', sandbox);
check('a local label reads -L listen -> dial',
      label({ kind: 'local', bind_host: '0.0.0.0', local_port: 18080, remote_host: 'db', remote_port: 5432 }) === '-L 0.0.0.0:18080 \u2192 db:5432',
      label({ kind: 'local', bind_host: '0.0.0.0', local_port: 18080, remote_host: 'db', remote_port: 5432 }));
check('a dynamic label has no far side',
      label({ kind: 'dynamic', local_port: 1080 }) === '-D 127.0.0.1:1080',
      label({ kind: 'dynamic', local_port: 1080 }));
check('a remote label listens on the target',
      label({ kind: 'remote', local_host: '127.0.0.1', local_port: 9090, remote_host: 'db', remote_port: 80 }) === '-R 127.0.0.1:9090 \u2192 db:80',
      label({ kind: 'remote', local_host: '127.0.0.1', local_port: 9090, remote_host: 'db', remote_port: 80 }));
check('an unpicked port reads auto',
      label({ kind: 'local', local_port: 0, remote_host: 'db', remote_port: 80 }) === '-L 127.0.0.1:auto \u2192 db:80',
      label({ kind: 'local', local_port: 0, remote_host: 'db', remote_port: 80 }));
check('a tunnel that rides another host says so',
      label({ kind: 'local', local_port: 18080, remote_host: 'db', remote_port: 5432, via: 'bastion' }) === '-L 127.0.0.1:18080 \u2192 db:5432  (via bastion)',
      label({ kind: 'local', local_port: 18080, remote_host: 'db', remote_port: 5432, via: 'bastion' }));

// A DECLARATION FOR A TEMPLATE ASKS WHICH HOST, and the answer travels with it: the
// table's place in the document is decided by the host, so a dialog that collected one
// and dropped it would file the tunnel under whichever host the server guessed.
function declareFor(hosts, selected, direction, fields) {
  sandbox.declared.length = 0;
  sandbox.document.created.length = 0;
  vm.runInContext("openForwardModal(null, { onDeclare: function (d) { declared.push(d); }, " +
                  "hosts: " + JSON.stringify(hosts) + ", host: " + JSON.stringify(selected) + " })", sandbox);
  const dir = el('fw-direction');
  dir.value = direction;
  el('fw-remote-host').value = fields.remoteHost || '';
  el('fw-remote-port').value = fields.remotePort || '';
  el('fw-local-host').value = '127.0.0.1';
  el('fw-local-port').value = fields.localPort || '0';
  el('fw-create').onclick();
  return sandbox.declared[0];
}

const twoHosts = declareFor(['pi', 'vps'], 'vps', 'local', { remoteHost: 'db', remotePort: '5432', localPort: '8080' });
check('the chosen host rides with the declaration', twoHosts && twoHosts.host === 'vps', JSON.stringify(twoHosts));
const picker = sandbox.document.created.filter(e => e.id === 'fw-host')[0];
check('the picker offers the hosts the document names',
      picker && picker.children.map(o => o.value).join(',') === 'pi,vps',
      picker ? JSON.stringify(picker.children.map(o => o.value)) : 'no picker built');
check('the picker opens on the host it was given', picker && picker.value === 'vps', picker && picker.value);

const oneHost = declareFor(['pi'], 'pi', 'local', { remoteHost: 'db', remotePort: '5432', localPort: '8080' });
check('a one-host template still says which host', oneHost && oneHost.host === 'pi', JSON.stringify(oneHost));

// THE SESSION PANEL'S DIALOG HAS NOWHERE TO PUT A HOST, so it is not asked for one: a row
// with a single meaningless answer is worse than no row, and a host key on a live forward
// is a field the server does not read.
const noHosts = declare('local', { remoteHost: 'db', remotePort: '5432', localPort: '8080' });
check('a live forward carries no host', noHosts && noHosts.host === undefined, JSON.stringify(noHosts));

console.log(bad === 0 ? 'FORWARD DECLARE WIRE OK' : bad + ' wire failure(s)');
process.exit(bad === 0 ? 0 : 1);
`
	tmp := t.TempDir()
	modulePath := filepath.Join(tmp, "forward-modal.js")
	if err := os.WriteFile(modulePath, []byte(module), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "forward_declare_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, modulePath).CombinedOutput()
	if err != nil {
		t.Fatalf("forward declare probe failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "FORWARD DECLARE WIRE OK") {
		t.Fatalf("forward declare probe did not pass:\n%s", out)
	}
}
