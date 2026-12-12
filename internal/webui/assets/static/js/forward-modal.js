/* The add-forward form.
 *
 * The ssh profile the new forward will be labelled with is NOT a parameter any
 * more: the server derives it from the session it creates the forward on
 * (handleCreateForward reads the session's own name/endpoint), so a value
 * collected here was only ever echoed into a hidden field nobody read — state
 * that outlives the dialog with no effect on what it does. The session id is
 * the one thing the modal has to remember.
 *
 * That id is rebound on EVERY open, including the one that opens the dialog just
 * to report that it has no session: leaving the previous session bound there let
 * "Create" on a dialog saying "no session" post a forward to the session the
 * user opened the modal from last time. */
/* THE SAME FORM COLLECTS TWO DIFFERENT THINGS, which is why it takes a target rather
 * than a session. With a session it creates a forward that is live now; with `onDeclare`
 * it hands the fields to a caller that wants a DECLARATION instead — the one an extension
 * template stores and brings up with its session. Both are "a tunnel the user just
 * described", and the validation, the direction rules and the listen-address naming are
 * exactly the same; a second dialog would be a second place to get `-L` and `-D` right.
 *
 * Without either target there is nothing to create and nothing to declare, which is the
 * "no session" refusal the dialog has always shown. */
function openForwardModal(sessionId, opts) {
  _fwdSessionId = sessionId || '';
  _fwdDeclare = (opts && opts.onDeclare) || null;
  buildForwardHostPicker(opts && opts.hosts, opts && opts.host);
  var err = document.getElementById('modal-forward-err');
  if (err) { err.style.display = 'none'; err.textContent = ''; }
  if (!sessionId && !_fwdDeclare) {
    if (err) { err.textContent = t('modal.forward.err.noSession'); err.style.display = 'block'; }
    showModal('modal-forward');
    return;
  }
  document.getElementById('fw-remote-host').value = '';
  document.getElementById('fw-remote-port').value = '';
  document.getElementById('fw-local-host').value = '127.0.0.1';
  document.getElementById('fw-local-port').value = '0';
  document.getElementById('fw-direction').value = 'local';
  document.getElementById('fw-direction').dispatchEvent(new Event('change'));
  /* The button says which of the two things this dialog is about to do. The i18n marker
   * is rewritten with the label, or a language switch would relabel it "Create" — the
   * catalog scan reads the key off this line, so both branches spell theirs out. */
  var create = document.getElementById('fw-create');
  if (create) {
    if (_fwdDeclare) {
      create.setAttribute('data-i18n', 'modal.forward.add');
      create.textContent = t('modal.forward.add');
    } else {
      create.setAttribute('data-i18n', 'common.create');
      create.textContent = t('common.create');
    }
  }
  showModal('modal-forward');
}
/* THE HOST PICKER, WHICH ONLY THE EXTENSION EDITOR SHOWS.
 *
 * A live forward is created on the session the panel was opened from, so the host is
 * already decided and a second control asking for it would be a field with one value. A
 * declaration is the opposite: it goes into a config file, and where it goes IS the
 * question — the same tunnel under a different host is a different tunnel. So the row is
 * built here, on demand, and the dialog that has no hosts to offer never gets it.
 *
 * THE OPTIONS ARE THE FILE'S HOSTS, NOT THE CONNECTION LIST. A template runs on the hosts
 * it names; offering the other machines in ssh_config would let a person pick a host the
 * document does not have, and the only way to honour that would be to rewrite every
 * tunnel in it. "internal" is offered when the document names no host at all. */
function buildForwardHostPicker(hosts, selected) {
  /* THE SELECT IS REMEMBERED HERE, not found by id at submit time: the row is removed by
   * the next open that has no hosts to offer, and a stale element found by id would stamp
   * a later declaration with a host nobody chose this time. Null means this dialog has no
   * host to collect, which is every open from the session panel. */
  _fwdHostSel = null;
  /* THE ROW BELONGS TO THIS OPEN, NOT TO THE ELEMENT: it is removed before the next open
   * decides whether to build one, or a dialog opened from the session panel would still
   * show the previous template's picker — with its previous answer in it. */
  var old = document.getElementById('fw-host-row');
  if (old) old.remove();
  /* No hosts means the caller is not the template editor, and the row is not built: the
   * session panel's dialog has nowhere to write one. Asked first because this is the
   * common case and it is one comparison, not a DOM walk. */
  if (!hosts || !hosts.length) return;
  var body = document.querySelector('#modal-forward .modal-body');
  if (!body) return;
  var row = document.createElement('div');
  row.id = 'fw-host-row';
  var label = document.createElement('label');
  label.setAttribute('for', 'fw-host');
  label.textContent = t('modal.forward.host');
  var sel = document.createElement('select');
  sel.id = 'fw-host';
  hosts.forEach(function (h) {
    var o = document.createElement('option');
    o.value = h;
    o.textContent = h;
    sel.appendChild(o);
  });
  sel.value = selected && hosts.indexOf(selected) >= 0 ? selected : hosts[0];
  _fwdHostSel = sel;
  var hint = document.createElement('p');
  hint.className = 'conn-field-hint';
  hint.textContent = t('modal.forward.hostHint');
  row.appendChild(label);
  row.appendChild(sel);
  row.appendChild(hint);
  body.insertBefore(row, body.firstElementChild ? body.firstElementChild.nextSibling : null);
}

/* A declaration is the same tunnel written in the document's own words (`kind`, not
 * `direction`; the listen address under the name the DIRECTION gives it). The one
 * difference worth keeping is the loopback default: a template that leaves `bind_host`
 * out already means loopback, and writing "127.0.0.1" there would make every generated
 * table look like somebody had asked for something specific. */
function declarationFrom(body) {
  var decl = { kind: body.direction, local_port: body.local_port || 0 };
  var host = body.bind_host !== undefined ? body.bind_host : body.local_host;
  if (host && !isLoopbackHost(host)) {
    if (body.direction === 'remote') { decl.local_host = host; } else { decl.bind_host = host; }
  }
  if (body.remote_host) { decl.remote_host = body.remote_host; decl.remote_port = body.remote_port; }
  return decl;
}

/* A tunnel written the way it is created and the way it is stored: `-L`/`-R`/`-D`, the
 * listen side first (that is the side a port conflict shows up on), then the far side.
 * It lives in this module because everything that knows which address means what lives
 * here: the dialog that collects them, the declaration it hands out, and this. The card
 * has its own `extForwardLabel`, which names the DIRECTION in words — that is the
 * extension's vocabulary, not the tunnel's. */
function forwardAddress(host, port) {
  return (host || '127.0.0.1') + ':' + (port ? port : t('ext.modal.forwardsAuto'));
}

function forwardLabel(f) {
  var via = f.via ? '  (' + t('ext.modal.forwardsVia', { host: f.via }) + ')' : '';
  if (f.kind === 'dynamic') {
    return '-D ' + forwardAddress(f.bind_host, f.local_port) + via;
  }
  var listen = f.kind === 'remote'
    ? forwardAddress(f.local_host, f.local_port)
    : forwardAddress(f.bind_host, f.local_port);
  var dial = forwardAddress(f.remote_host, f.remote_port);
  return '-' + (f.kind === 'remote' ? 'R' : 'L') + ' ' + listen + ' → ' + dial + via;
}

function isLoopbackHost(host) {
  return host === '127.0.0.1' || host === '::1' || host === 'localhost';
}

function createForward(body) {
  if (!_fwdSessionId) {
    return Promise.reject(new Error(t('modal.forward.err.noSession')));
  }
  return fetch(sessionAPI(_fwdSessionId, '/forwards'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  }).then(function (r) {
    if (!r.ok) return r.json().then(function (j) { throw new Error(j.error || r.status); });
    return r.json();
  });
}
/* Keep this session's forwards as an extension.
 *
 * THE SERVER WRITES THE DOCUMENT and the dialog shows it. A template's meaning lives in
 * the addresses the tunnels were BOUND to, and turning those back into forward
 * declarations is the server's job — doing it here would be a second implementation of
 * that mapping, and the one that drifts is always the one nobody runs.
 *
 * WHAT COMES BACK IS A STARTING POINT, not a decision: the name and the text are editable
 * in the extension dialog and nothing is stored until Save, which is why a failure here
 * has nothing to undo and only has to say what happened.
 */
function keepForwardsAsExtension(sessionId) {
  if (!sessionId) {
    showCopyToast(t('modal.forward.err.noSession'));
    return Promise.resolve();
  }
  return fetch(sessionAPI(sessionId, '/forwards/ext'))
    .then(function (r) {
      if (!r.ok) {
        return r.json().then(function (j) { throw new Error(j.error || r.status); },
                             function () { throw new Error(r.status); });
      }
      return r.json();
    })
    .then(function (data) {
      openExtensionDialog(null);
      var nameEl = document.getElementById('ext-f-name');
      if (nameEl) { nameEl.value = data.name || ''; nameEl.focus(); }
      var area = document.getElementById('ext-f-toml');
      if (area) { area.value = data.template || ''; }
      /* The dialog is already open, so its forward list was drawn from the document
       * that was there BEFORE this template replaced it. The server reads the list back
       * out of the text — including the rows it just wrote — so the section above the
       * box shows what the box says. */
      refreshExtForwards();
    })
    .catch(function (err) {
      showCopyToast(t('fw.asExt.failed', { msg: (err && err.message) || err }));
    });
}

function deleteForward(forwardId) {
  return fetch(apiPath('/api/forwards/') + encodeURIComponent(forwardId), { method: 'DELETE' })
    .then(function (r) {
      if (!r.ok) return r.json().then(function (j) { throw new Error(j.error || r.status); });
      return r.json();
    })
    .then(function () { return loadForwards(); });
}
var _fwClose = document.getElementById('modal-forward-close');
if (_fwClose) _fwClose.addEventListener('click', function() { hideModal('modal-forward'); });
var _fwCreate = document.getElementById('fw-create');
if (_fwCreate) _fwCreate.onclick = function () {
  var err = document.getElementById('modal-forward-err');
  err.style.display = 'none';
  var dir = document.getElementById('fw-direction').value;
  var remoteHost = document.getElementById('fw-remote-host').value.trim();
  var remotePort = parseInt(document.getElementById('fw-remote-port').value) || 0;
  if (dir !== 'dynamic' && (!remoteHost || !remotePort)) { err.textContent = t('modal.forward.err.required'); err.style.display = 'block'; return; }
  var body = {
    direction: dir,
    local_port: parseInt(document.getElementById('fw-local-port').value) || 0
  };
  /* A SOCKS5 forward has no fixed target, so the hidden target fields are not sent
   * with it: leaving them in would post a destination the direction cannot carry,
   * and the server refuses that rather than dropping it on the floor. */
  if (dir !== 'dynamic') {
    body.remote_host = remoteHost;
    body.remote_port = remotePort;
  }
  /* THE LISTEN ADDRESS HAS TWO NAMES BECAUSE IT NAMES TWO MACHINES. For -L (and
   * for -D, which can only be loopback) the listener is on THIS host and the field
   * is bind_host; for -R the listener is on the TARGET and the field is local_host.
   * Sending local_host for every direction is what made this dialog's Listen host
   * do nothing at all for a local forward: the server reads bind_host there, so the
   * address was dropped and the tunnel came up on 127.0.0.1. */
  var listenHost = document.getElementById('fw-local-host').value.trim();
  if (dir === 'remote') {
    body.local_host = listenHost || '127.0.0.1';
  } else if (dir === 'local') {
    body.bind_host = listenHost || '127.0.0.1';
  }
  if (_fwdDeclare) {
    var declare = _fwdDeclare;
    _fwdDeclare = null;
    hideModal('modal-forward');
    var decl = declarationFrom(body);
    /* THE PICKED HOST IS PART OF THE DECLARATION: it is what decides which host's tunnels
     * the table goes under, and dropping it here would file the tunnel under whichever
     * host the server happened to pick. */
    if (_fwdHostSel && _fwdHostSel.value) decl.host = _fwdHostSel.value;
    declare(decl);
    return;
  }
  createForward(body)
    .then(function () { hideModal('modal-forward'); loadForwards(); })
    .catch(function (e) { err.textContent = String(e.message || e); err.style.display = 'block'; });
};
document.getElementById('fw-direction').onchange = function () {
  var v = this.value;
  document.getElementById('fw-dir-hint-local').style.display = v === 'local' ? '' : 'none';
  document.getElementById('fw-dir-hint-remote').style.display = v === 'remote' ? '' : 'none';
  document.getElementById('fw-dir-hint-dynamic').style.display = v === 'dynamic' ? '' : 'none';
  var isDynamic = v === 'dynamic';
  var tf = document.getElementById('fw-target-fields-modal');
  if (tf) tf.style.display = isDynamic ? 'none' : '';
  var lh = document.getElementById('fw-local-host');
  /* THE LABEL NAMES THE MACHINE, because the field does: the same box is "this
   * host" for a local forward and "the target" for a remote one. "Listen host"
   * named neither, which is how an address meant for the local side was read as the
   * remote side's (and then dropped) more than once. */
  var lhl = document.getElementById('fw-local-host-label');
  if (lhl) {
    /* BOTH BRANCHES SPELL THE KEY OUT. The catalog scan reads keys off the source
     * (data-i18n markers and t() arguments), so a key held in a variable is an
     * orphan to it — and the marker has to be rewritten here anyway, or a language
     * switch would relabel the box with whatever the direction was at load time. */
    if (v === 'remote') {
      lhl.setAttribute('data-i18n', 'modal.forward.listenHostTarget');
      lhl.textContent = t('modal.forward.listenHostTarget');
    } else {
      lhl.setAttribute('data-i18n', 'modal.forward.listenHostHere');
      lhl.textContent = t('modal.forward.listenHostHere');
    }
    lhl.style.display = isDynamic ? 'none' : '';
  }
  if (lh) lh.style.display = isDynamic ? 'none' : '';
  var pl = document.getElementById('fw-local-port-label');
  if (pl) pl.textContent = isDynamic ? t('modal.forward.socksPort') : t('modal.forward.listenPort');
};

function forwardMatchesConfig(f, sshConfig) {
  if (!sshConfig) return true;
  var cfg = f.ssh_config || '';
  return cfg === sshConfig || cfg.indexOf(sshConfig) >= 0 || sshConfig.indexOf(cfg) >= 0;
}
