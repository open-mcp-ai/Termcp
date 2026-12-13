// TOML shown when creating a new remote profile. Lives here because the web UI
// is its only consumer: the server never writes this to disk (saving a profile
// always goes through PUT /api/connections/{name} with user-supplied TOML).
// Every field is commented out: it is a set of hints, not values. A real value
// here gets saved verbatim by anyone who forgets to edit it, producing a profile
// that dials a host that does not exist. The server rejects an empty host, so
// the user has to fill these in, which is the point.
var _connTemplateRemote = [
  '# termcp SSH config (TOML)',
  'kind = "remote"',
  'description = ""',
  '',
  '# Required: host and user of the machine to connect to.',
  '# host = "example.com"',
  '# user = "root"',
  '# port = 22',
  '',
  '# Authentication: set at least one of password / private_key / keyboard_interactive.',
  '# The client tries them in that order; keyboard_interactive means this host asks a',
  '# question during the handshake (a one-time code), so connects to it start pending.',
  '# password = ""',
  '# private_key = """',
  '# -----BEGIN OPENSSH PRIVATE KEY-----',
  '# ...',
  '# -----END OPENSSH PRIVATE KEY-----',
  '# """',
  '# key_passphrase = ""',
  '# keyboard_interactive = true',
  '',
  '# Host key checking. trust_unknown_host accepts any key on first contact;',
  '# pin known_hosts to verify against a specific key instead.',
  '# trust_unknown_host = false',
  '# known_hosts = ""',
  '# dial_timeout_seconds = 30',
  '',
  '# Optional: tunnel SSH through a SOCKS5 proxy.',
  '# proxy = "socks5://user:pass@127.0.0.1:1080"',
  '',
  '# Optional: review every AI write by default. With this on, sessions started',
  '# from this profile begin with review mode enabled — each command waits for a',
  '# human to accept it before any byte reaches the shell.',
  '# default_approval = true',
  '',
  '# Optional: bastion / ProxyJump chain (self-contained, inline).',
  '# [jump]',
  '# host = "bastion.example"',
  '# port = 22',
  '# user = ""',
  '# password = ""',
  '# proxy = ""',
  '# trust_unknown_host = true',
  '# [jump.jump]   # deeper hop',
  '# host = "..."',
  ''
].join('\n');

function _tomlEscape(v) { return v.replace(/\\/g,'\\\\').replace(/"/g,'\\"'); }
function _tomlVal(s) { return s ? ('"'+_tomlEscape(s)+'"') : '""'; }
function _hesc(s) { return String(s == null ? '' : s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;').replace(/'/g,'&#39;'); }

// section-aware TOML-ish parser: returns {root:{}, sections:{"jump":{}, "jump.jump":{}}}
function _parseConnTOML(toml) {
  var root = {}, sections = {}, cur = root;
  var lines = String(toml).replace(/\r/g,'').split('\n');
  var i = 0;
  while (i < lines.length) {
    var line = lines[i++].trim();
    if (line === '' || line.charAt(0) === '#') continue;
    var sec = line.match(/^\[([^\]]+)\]$/);
    if (sec) { cur = sections[sec[1].trim()] || (sections[sec[1].trim()] = {}); continue; }
    var kv = line.match(/^(\w+)\s*=\s*(.*)$/);
    if (!kv) continue;
    var key = kv[1], raw = kv[2];
    if (raw.charAt(0) === '"' && raw.charAt(1) === '"' && raw.charAt(2) === '"') {
      var body = raw.substring(3);
      if (body.indexOf('"""') >= 0) { cur[key] = body.replace(/""".*$/,'').replace(/\\"/g,'"'); continue; }
      var parts = [body];
      while (i < lines.length) {
        var l = lines[i++]; var idx = l.indexOf('"""');
        if (idx >= 0) { parts.push(l.substring(0, idx)); break; }
        parts.push(l);
      }
      cur[key] = parts.join('\n').replace(/\\"/g,'"').trim();
      continue;
    }
    var v = raw.trim();
    if (v === 'true') cur[key] = true;
    else if (v === 'false') cur[key] = false;
    else if (/^-?\d+$/.test(v)) cur[key] = parseInt(v, 10);
    else cur[key] = v.replace(/^"(.*)"$/,'$1').replace(/\\"/g,'"');
  }
  return { root: root, sections: sections };
}

function _newJumpCard() {
  return { host:'', port:22, user:'', pw:true, key:false, password:'', pem:'', passphrase:'', proxy:'' };
}
function _sectionToJump(s) {
  return {
    host: s.host || '', port: s.port || 22, user: s.user || '',
    pw: !!s.password, key: !!s.private_key,
    password: s.password || '', pem: s.private_key || '',
    passphrase: s.key_passphrase || '', proxy: s.proxy || ''
  };
}
function _jumpsFromSections(sections) {
  var arr = [], name = 'jump';
  while (sections[name]) { arr.push(_sectionToJump(sections[name])); name += '.jump'; }
  return arr;
}

var jumpCards = [];
var jumpEditingIdx = -1; // index of the jump currently expanded in editor mode; -1 = none
var jumpEditingNew = false; // the editing jump is a brand-new, unsaved one (cancel removes it)
var connEntries = null;

function renderJumps() {
  var box = document.getElementById('conn-jumps');
  box.innerHTML = '';
  jumpCards.forEach(function(c, idx) {
    var card = document.createElement('div');
    card.className = 'jump-card';
    card.setAttribute('data-idx', idx);
    if (idx === jumpEditingIdx) {
      var authIsKey = c.key;
      card.innerHTML =
        '<div class="jump-card-h"><span>' + escapeHtml(t('jump.label', { n: idx+1 })) + '</span>' +
          '<span class="jump-card-actions">' +
            '<button type="button" class="btn jump-save" style="font-size:0.72rem;padding:2px 8px" data-i18n="jump.save">save</button>' +
            '<button type="button" class="btn jump-cancel" style="font-size:0.72rem;padding:2px 8px" data-i18n="jump.cancel">cancel</button>' +
          '</span></div>' +
        '<div class="conn-field"><label data-i18n="jump.import">Import from host</label><select class="jump-import"><option value="" data-i18n="jump.import.select">— select entry —</option></select></div>' +
        '<div class="conn-row">' +
          '<div class="conn-field"><label data-i18n="modal.conn.field.host">Host</label><input type="text" data-f="host" value="' + _hesc(c.host) + '"></div>' +
          '<div class="conn-field"><label data-i18n="modal.conn.field.port">Port</label><input type="number" data-f="port" value="' + _hesc(c.port||22) + '"></div>' +
          '<div class="conn-field"><label data-i18n="modal.conn.field.user">User</label><input type="text" data-f="user" value="' + _hesc(c.user) + '"></div>' +
        '</div>' +
        '<div class="conn-field conn-field-check"><span data-i18n="modal.conn.field.auth">' + _hesc(t('modal.conn.field.auth')) + '</span>' +
          '<label class="conn-check" for="j-pw-' + idx + '"><input type="checkbox" id="j-pw-' + idx + '" data-f="pw"' + (c.pw?' checked':'') + '><span data-i18n="modal.conn.field.password">Password</span></label>' +
          '<label class="conn-check" for="j-key-' + idx + '"><input type="checkbox" id="j-key-' + idx + '" data-f="key"' + (authIsKey?' checked':'') + '><span data-i18n="modal.conn.field.privateKey">Private Key</span></label></div>' +
        '<div class="conn-field j-pw" style="' + (c.pw?'':'display:none') + '"><label data-i18n="modal.conn.field.password">Password</label><input type="password" data-f="password" value="' + _hesc(c.password) + '"></div>' +
        '<div class="conn-field j-pem" style="' + (authIsKey?'':'display:none') + '"><label data-i18n="modal.conn.field.privateKey">Private Key</label><textarea data-f="pem" rows="3">' + _hesc(c.pem) + '</textarea></div>' +
        '<div class="conn-field j-passphrase" style="' + (authIsKey?'':'display:none') + '"><label data-i18n="modal.conn.field.passphrase">Key Passphrase (optional)</label><input type="password" data-f="passphrase" value="' + _hesc(c.passphrase) + '"></div>' +
        '<div class="conn-field"><label data-i18n="jump.proxy">Proxy (optional)</label><input type="text" data-f="proxy" placeholder="socks5://..." value="' + _hesc(c.proxy) + '"></div>';
    } else {
      var host = c.host || t('jump.empty');
      var info = (c.user ? c.user + '@' : '') + host + (c.port && c.port !== 22 ? ':' + c.port : '');
      var tag = (c.key ? 'key' : '') + (c.pw && c.key ? '+' : '') + (c.pw ? 'pwd' : '');
      card.className = 'jump-card jump-summary';
      card.setAttribute('title', t('jump.editTip'));
      card.innerHTML =
        '<span class="jump-summary-idx">' + (idx+1) + '</span>' +
        '<span class="jump-summary-info">' + _hesc(info) + (tag ? ' <em>' + tag + '</em>' : '') + '</span>' +
        '<button type="button" class="btn jump-rm" style="font-size:0.72rem;padding:2px 8px" title="remove" data-i18n-title="jump.remove">remove</button>';
    }
    box.appendChild(card);
  });
  // Fill the data-i18n* markers baked into the cards above.
  applyI18n(box);
  _populateJumpImports();
}

function _populateJumpImports() {
  function fill() {
    document.querySelectorAll('.jump-import').forEach(function(sel) {
      var opts = '<option value="" data-i18n="jump.import.select">— select entry —</option>';
      (connEntries || []).forEach(function(c) {
        if (!c || c.kind !== 'remote') return;
        opts += '<option value="' + _hesc(c.name) + '">' + _hesc(c.name) + '</option>';
      });
      sel.innerHTML = opts;
      applyI18n(sel);
    });
  }
  if (connEntries) { fill(); return; }
  fetch(apiPath('/api/connections')).then(function(r){ return r.json(); }).then(function(j) {
    connEntries = j.connections || [];
    fill();
  }).catch(function(){});
}

function _jumpToLines(c, depth) {
  var sec = '', i;
  for (i = 0; i < depth; i++) { if (i) sec += '.'; sec += 'jump'; }
  var lines = ['[' + sec + ']'];
  lines.push('host = ' + _tomlVal(c.host));
  var p = parseInt(c.port, 10) || 22; if (p !== 22) lines.push('port = ' + p);
  lines.push('user = ' + _tomlVal(c.user));
  if (c.pw) lines.push('password = ' + _tomlVal(c.password));
  if (c.key && c.pem && c.pem.trim()) lines.push('private_key = """\n' + c.pem + '\n"""');
  if (c.passphrase) lines.push('key_passphrase = ' + _tomlVal(c.passphrase));
  if (c.proxy) lines.push('proxy = ' + _tomlVal(c.proxy));
  return lines;
}

/* AUTH IS A LIST, NOT A CHOICE.

   password, private_key and keyboard-interactive are three METHODS the SSH client
   offers in that order, so a profile may declare any combination and must declare at
   least one — which is why these are three checkboxes rather than the single select
   that used to sit here (it wrote one key and silently dropped the other).

   THE TOGGLE LIVES IN THE FIELD'S OWN LABEL, and only the INPUT is hidden. A checkbox
   in a separate block above left the reader matching "密码 ☑" to an input three rows
   down, with the two out of order and nothing saying which belonged to which — the
   checkbox IS this method's heading, and the thing it turns on sits under it.

   Built in JS rather than in index.html: that page carries a byte budget
   (assetsplit_test.go). */
function _connMethodLabel(fieldId, boxId, labelKey) {
  var input = document.getElementById(fieldId);
  if (!input) return false;
  /* THE LABEL BELONGS TO THE FIELD, NOT TO THE INPUT'S PARENT. The password input sits
     inside .psw-wrap (the eye button needs a positioning context), so "the label beside
     the input" is two levels up — reaching for input.parentNode silently found nothing
     and the two checkboxes were never built at all. */
  var field = input.closest('.conn-field');
  var label = field && field.querySelector('label');
  if (!label) return false;
  /* The `for` is dropped: the checkbox is now INSIDE the label, so a click on the
     words already toggles it, and pointing `for` at the input as well would toggle
     the box and focus a field on the same click. */
  label.removeAttribute('for');
  /* AND SO IS data-i18n, WHICH IS NOT COSMETIC. applyI18n() writes `textContent` for
     every element carrying that attribute, so leaving it here made the next pass
     overwrite the label's children — the checkbox that had just been inserted into it
     vanished, and the row came back as plain text. The span below carries the key. */
  label.removeAttribute('data-i18n');
  label.className = 'conn-check';
  /* The shared checkbox styling is scoped under this class (approval.css), and it also
     gives the label-to-input gap the rest of the form uses. */
  field.classList.add('conn-field-check');
  /* THE KEY IS SET AS AN ATTRIBUTE, NOT WRITTEN INTO THE TEMPLATE. The i18n scan
     reads the data-i18n attribute literals out of the source to find orphan keys, so a
     concatenated one looks like a key named `' + labelKey + '`. Setting it on the
     node keeps applyI18n() able to retranslate on a language switch, and keeps the
     scan reading only real literals. */
  label.innerHTML = '<input type="checkbox" class="conn-method-box" id="' + boxId + '">' +
    '<span>' + _hesc(t(labelKey)) + '</span>';
  var span = label.querySelector('span');
  if (span) span.setAttribute('data-i18n', labelKey);
  return true;
}

function ensureConnAuthChecks() {
  if (document.getElementById('conn-f-auth-password')) return;
  _connMethodLabel('conn-f-password', 'conn-f-auth-password', 'modal.conn.field.password');
  _connMethodLabel('conn-f-pem', 'conn-f-auth-key', 'modal.conn.field.privateKey');
  /* keyboard-interactive has no input of its own — the answer is typed when the host
     asks — so its row follows the key group rather than heading one. */
  var after = document.getElementById('conn-f-passphrase-wrap');
  if (after) {
    after.insertAdjacentHTML('afterend',
      '<div class="conn-field conn-field-check"><label class="conn-check" for="conn-f-auth-ki">' +
      '<input type="checkbox" id="conn-f-auth-ki"><span data-i18n="modal.conn.field.keyboardInteractive">' +
      _hesc(t('modal.conn.field.keyboardInteractive')) + '</span></label>' +
      '<div class="conn-check-hint" data-i18n="modal.conn.field.authHint">' +
      _hesc(t('modal.conn.field.authHint')) + '</div></div>');
  }
  /* The text is written with t() as well as through the attributes: this markup appears
     after the page's single i18n pass has already run, so an attribute alone would leave
     it in English until the language is switched again. */
  applyI18n(document.getElementById('conn-f-password').closest('.conn-field'));
  applyI18n(document.getElementById('conn-f-pem').closest('.conn-field'));
  var ki = document.getElementById('conn-f-auth-ki');
  if (ki) applyI18n(ki.closest('.conn-field'));
  ['conn-f-auth-password', 'conn-f-auth-key', 'conn-f-auth-ki'].forEach(function (id) {
    var el = document.getElementById(id);
    if (el) el.onchange = _connAuthChange;
  });
}

function _connAuthBox(key) {
  var suffix = key === 'password' ? 'password' : (key === 'private_key' ? 'key' : 'ki');
  return document.getElementById('conn-f-auth-' + suffix);
}
function _connAuthChecked(key) {
  var el = _connAuthBox(key);
  return !!(el && el.checked);
}

function _connFormToTOML() {
  // The internal profile's override carries only the settings it actually uses.
  // Emitting host/credentials for it would either be ignored on load (confusing)
  // or, worse, make a loopback profile look like it dials somewhere.
  var isInternal = editingConnName === 'internal';
  var lines = [isInternal ? 'kind = "internal"' : 'kind = "remote"'];
  if (!isInternal) {
    var h = document.getElementById('conn-f-host').value.trim(); lines.push('host = ' + _tomlVal(h));
    var p = parseInt(document.getElementById('conn-f-port').value, 10) || 22;
    if (p !== 22) lines.push('port = ' + p);
    lines.push('user = ' + _tomlVal(document.getElementById('conn-f-user').value.trim()));
    var pw = document.getElementById('conn-f-password').value;
    if (_connAuthChecked('password') && pw) lines.push('password = ' + _tomlVal(pw));
    var pem = document.getElementById('conn-f-pem').value;
    if (_connAuthChecked('private_key') && pem) lines.push('private_key = """\n' + pem + '\n"""');
    var pp = document.getElementById('conn-f-passphrase').value;
    if (pp) lines.push('key_passphrase = ' + _tomlVal(pp));
    if (_connAuthChecked('keyboard_interactive')) lines.push('keyboard_interactive = true');
  }
  var sh = document.getElementById('conn-f-shell').value.trim();
  if (sh) lines.push('default_shell = ' + _tomlVal(sh));
  // Written only when on: `default_approval = false` is the default, and a line
  // stating the default is noise in a file a human is meant to read.
  if (document.getElementById('conn-f-approval').checked) lines.push('default_approval = true');
  if (!isInternal) {
    var px = document.getElementById('conn-f-proxy').value.trim();
    if (px) lines.push('proxy = ' + _tomlVal(px));
  }
  lines.push('trust_unknown_host = true');
  for (var j = 0; j < jumpCards.length; j++) {
    lines = lines.concat(_jumpToLines(jumpCards[j], j + 1));
  }
  return lines.join('\n') + '\n';
}
function _connTOMLToForm(toml) {
  var parsed = _parseConnTOML(toml);
  var o = parsed.root;
  document.getElementById('conn-f-host').value = o.host || '';
  document.getElementById('conn-f-port').value = o.port || 22;
  document.getElementById('conn-f-user').value = o.user || '';
  document.getElementById('conn-f-password').value = o.password || '';
  document.getElementById('conn-f-pem').value = o.private_key || '';
  document.getElementById('conn-f-passphrase').value = o.key_passphrase || '';
  document.getElementById('conn-f-shell').value = o.default_shell || '';
  document.getElementById('conn-f-approval').checked = o.default_approval === true;
  document.getElementById('conn-f-proxy').value = o.proxy || '';
  document.getElementById('conn-f-auth-password').checked = !!o.password;
  document.getElementById('conn-f-auth-key').checked = !!o.private_key;
  document.getElementById('conn-f-auth-ki').checked = o.keyboard_interactive === true;
  _connAuthChange();
  jumpCards = _jumpsFromSections(parsed.sections);
  jumpEditingIdx = -1; jumpEditingNew = false;
  renderJumps();
}
function _connAuthChange() {
  /* THE TOGGLE STAYS, ITS INPUT GOES. Hiding the whole field would hide the checkbox
     that lives in its label, so an unchecked method could never be turned back on:
     the control for "use a password" would disappear with the password box. What is
     hidden is the thing you would type into — and the passphrase, which belongs to the
     key rather than to a method of its own. */
  var pw = _connAuthChecked('password');
  var key = _connAuthChecked('private_key');
  var pwBox = document.querySelector('#conn-f-password-wrap .psw-wrap');
  if (pwBox) pwBox.style.display = pw ? '' : 'none';
  var pem = document.getElementById('conn-f-pem');
  if (pem) pem.style.display = key ? '' : 'none';
  var pp = document.querySelector('#conn-f-passphrase-wrap .psw-wrap');
  if (pp) pp.style.display = key ? '' : 'none';
}
function _connToggleView() {
  var formView = document.getElementById('conn-form-view');
  var tomlView = document.getElementById('conn-config-view');
  var btn = document.getElementById('conn-toggle-view');
  var iconForm = btn.querySelector('.toggle-icon-form');
  var iconToml = btn.querySelector('.toggle-icon-toml');
  if (tomlView.style.display === 'none') {
    document.getElementById('conn-config').value = _connFormToTOML();
    formView.style.display = 'none';
    tomlView.style.display = '';
    iconForm.style.display = 'none';
    iconToml.style.display = '';
  } else {
    _connTOMLToForm(document.getElementById('conn-config').value);
    tomlView.style.display = 'none';
    formView.style.display = '';
    iconToml.style.display = 'none';
    iconForm.style.display = '';
  }
}
function _connGetBody() {
  if (document.getElementById('conn-config-view').style.display === 'none') {
    return _connFormToTOML();
  }
  return document.getElementById('conn-config').value;
}

function openConnModal(edit, name, kind) {
  /* Whether THIS profile is encrypted belongs to this profile, so the control
     sits in the form that creates it — not in a global preference. Built here
     rather than in index.html: the page has a hard size budget and this is one
     modal's markup. */
  if (!document.getElementById('conn-encrypt-wrap')) {
    var temporaryWrap = document.getElementById('conn-temporary-wrap');
    if (temporaryWrap) {
      temporaryWrap.insertAdjacentHTML('afterend',
        '<div class="conn-field conn-field-check" id="conn-encrypt-wrap">' +
        '<label class="conn-check" for="conn-encrypt"><input type="checkbox" id="conn-encrypt" checked>' +
        '<span data-i18n="conn.encrypt">' + _hesc(t('conn.encrypt')) + '</span></label>' +
        '<div class="conn-check-hint" data-i18n="conn.encrypt.hint">' + _hesc(t('conn.encrypt.hint')) + '</div>' +
        /* Which key seals this host is a property of this host, so the choice sits
           in the form that creates it. The options are the real keychain, so a
           key that does not exist cannot be picked. */
        '<div class="conn-field" id="conn-key-row"><label for="conn-key" data-i18n="conn.key">Key</label>' +
        '<select id="conn-key"></select></div></div>');
      /* The text is built with t() rather than left to the attributes: this markup
         appears after the page's single i18n pass has already run, so a data-i18n
         attribute alone would leave the row in English until the language is
         switched again. The attributes stay for that later switch. */
      applyI18n(document.getElementById('conn-encrypt-wrap'));
    }
  }

  // The internal profile is editable too: its settings are stored as an
  // override over the built-in defaults, which is how the loopback connection
  // gets a review default. It cannot be renamed or deleted (the name is how the
  // built-in connection is addressed), and the form hides those two controls
  // for it below.
  editingConnName = edit ? name : '';
  connEntries = null; // refresh import dropdown options
  /* The dialog is ONE singleton element reused by every open, so anything it
     carries that the next open does not overwrite is residue the user reads as
     belonging to the profile now on screen. The generation counter is bumped
     here and read by every asynchronous writer, so a slow request started for
     this open cannot paint over a later one. */
  var seq = bumpConnModalSeq();
  /* The three auth checkboxes are built once, on the first open: the profile form owns
     them and the dialog is a singleton, so a later open finds them already there. Before
     any writer fills the form, because _connTOMLToForm sets their .checked. */
  ensureConnAuthChecks();
  var errEl = document.getElementById('modal-conn-err');
  errEl.style.display = 'none';
  errEl.textContent = '';
  resetConnTestResult();
  var isInternal = edit && kind === 'internal';
	var temporaryEl = document.getElementById('conn-temporary');
	var current = (window._lastConnections || []).find(function(c) { return c.name === name; });
	temporaryEl.checked = !!(edit && current && current.temporary);
	document.getElementById('conn-temporary-wrap').style.display = isInternal ? 'none' : '';
  /* 加密勾选 follows the profile being edited: encrypted shows checked, plaintext
     unchecked, and a brand-new host defaults to checked whenever a key exists.
     Builtin and temporary profiles persist nothing, so it is hidden for them. */
  var encWrap = document.getElementById('conn-encrypt-wrap');
  var encBox = document.getElementById('conn-encrypt');
  if (encWrap && encBox) {
    var temporaryNow = document.getElementById('conn-temporary').checked;
    encWrap.style.display = (isInternal || temporaryNow) ? 'none' : '';
    var keyReady = !!(window._configStorageState && window._configStorageState.initialized);
    encBox.checked = (edit && current) ? current.storage === 'encrypted' : keyReady;
    /* Which key seals this host is a property of THIS host, so the choice lives in
       this form and nothing is preselected: there is no default key any more, and a
       preselected one would be an implicit choice the model does not have (§8.2).
       A key that is not inserted is listed but not selectable — saving through it
       would fail, and a choice that cannot work is not a choice. */
    var keySelect = document.getElementById('conn-key');
    if (keySelect && encBox) {
      var keyList = (typeof _configStorageKeys !== 'undefined' && _configStorageKeys) || [];
      /* WHICH KEY SEALS THIS HOST COMES FROM THE KEYCHAIN'S OWN PAYLOAD.
         /api/connections carries no `key_id` (see connectionSummary), so reading it
         from `current` silently selected nothing — and the save then sent no key at
         all, which the server refuses with key_required. */
      var wanted = '';
      if (edit && current && current.storage === 'encrypted') {
        var hostState = ((typeof _configStorageState !== 'undefined' && _configStorageState)
          ? (_configStorageState.hosts || []) : []);
        for (var i = 0; i < hostState.length; i++) {
          if (hostState[i].name === current.name) { wanted = hostState[i].key_id || ''; break; }
        }
      }
      keySelect.innerHTML = '';
      if (keyList.length) {
        var placeholder = document.createElement('option');
        placeholder.value = '';
        placeholder.textContent = t('storage.keyChoose');
        keySelect.appendChild(placeholder);
      }
      keyList.forEach(function (key) {
        var option = document.createElement('option');
        option.value = key.id;
        /* The name is how the keychain panel names these keys; a hex id here would be
           a second name for the same thing, and the person never chose it. */
        option.textContent = key.label || key.id.slice(0, 8);
        option.disabled = !key.plugged;
        keySelect.appendChild(option);
      });
      if (wanted && keyList.some(function (k) { return k.id === wanted; })) keySelect.value = wanted;
      keySelect.disabled = !keyList.length;
      /* The key choice only means something while the host is encrypted. */
      var syncKeyRow = function () {
        document.getElementById('conn-key-row').style.display = encBox.checked ? '' : 'none';
      };
      encBox.onchange = syncKeyRow;
      syncKeyRow();
    }
  }
  document.getElementById('modal-conn-title').textContent = edit ? t('modal.conn.titleEdit') : t('modal.conn.titleAdd');
  document.getElementById('conn-delete').style.display = (edit && !isInternal) ? 'inline-block' : 'none';
  document.getElementById('conn-duplicate').style.display = (edit && !isInternal) ? 'inline-block' : 'none';
  var nameEl = document.getElementById('conn-name');
  nameEl.value = edit ? name : '';
  // Only the internal profile is pinned. Its name is the sole way to address the
  // built-in loopback connection, so renaming it would orphan every caller that
  // says ssh_config="internal"; the host/user/auth fields below are hidden for it
  // too, since the loopback dial ignores them. Every other profile CAN be
  // renamed — the name is the id used in `/api/connections/{name}`, and the save
  // handler below passes the old one as ?from= so the store moves the profile and
  // the sessions already holding it follow (see handler_conn.go and
  // TestRenamingAProfileFollowsLiveSessions). Left as isInternal, not !!edit:
  // pinning every edit is what removed renaming from the dialog.
  nameEl.readOnly = isInternal;
  var loopbackOnly = document.getElementById('conn-f-loopback-only');
  if (loopbackOnly) loopbackOnly.style.display = isInternal ? '' : 'none';
  var remoteFields = document.getElementById('conn-f-remote-fields');
  if (remoteFields) remoteFields.style.display = isInternal ? 'none' : '';
  // Proxy and the jump chain are the dial path; loopback dials this machine, so it
  // hides them too — but it keeps 默认 Shell / 默认审核, which are its own settings.
  var remoteExtra = document.getElementById('conn-f-remote-extra');
  if (remoteExtra) remoteExtra.style.display = isInternal ? 'none' : '';
  // Start in form view — and put the toggle's icon pair back with it, since the
  // icon is what tells the user which view they are looking at and it is written
  // by _connToggleView. A dialog reopened after a TOML session would otherwise
  // show the TOML glyph over a form.
  document.getElementById('conn-form-view').style.display = '';
  document.getElementById('conn-config-view').style.display = 'none';
  var iconForm = document.getElementById('conn-icon-form');
  var iconToml = document.getElementById('conn-icon-toml');
  if (iconForm) iconForm.style.display = '';
  if (iconToml) iconToml.style.display = 'none';
  if (edit) {
    fetch(apiPath('/api/connections/') + encodeURIComponent(name)).then(function (r) {
      if (!r.ok) return connFailureText(r).then(function (message) { throw new Error(message); });
      return r.text();
    }).then(function (t) {
      /* The profile the user is looking at now is the newer open's; a slow read
         of the previous one must not repaint the form under it. */
      if (connModalSeq() !== seq) return;
      document.getElementById('conn-config').value = t;
      _connTOMLToForm(t);
    }).catch(function (err) {
      if (connModalSeq() !== seq) return;
      document.getElementById('modal-conn-err').textContent = String(err.message || err);
      document.getElementById('modal-conn-err').style.display = 'block';
    });
  } else {
    document.getElementById('conn-config').value = _connTemplateRemote;
    _connTOMLToForm(_connTemplateRemote);
  }
  resetConnPasswordVisibility();
  showModal('modal-conn');
}

/** The connection dialog's open generation.
 *
 *  One singleton element serves every open, which makes it the wrong home for
 *  state that outlives an open — and it also means a request started for one
 *  open can land while a later one is on screen. The counter is the single
 *  answer to both: openConnModal bumps it, every asynchronous writer records the
 *  value it started under and drops its result once the dialog has moved on. */
function bumpConnModalSeq() {
  var el = document.getElementById('modal-conn');
  if (!el) return 0;
  el._termcpOpenSeq = (el._termcpOpenSeq || 0) + 1;
  return el._termcpOpenSeq;
}
function connModalSeq() {
  var el = document.getElementById('modal-conn');
  return el ? (el._termcpOpenSeq || 0) : 0;
}

/** Put the Test readout back to "nothing has been tested".
 *
 *  It is the one field in the dialog the user cannot clear by editing: the
 *  verdict stands until the next Test. Left across opens it reads as a result
 *  for the profile now on screen — "✓ Connected in 12 ms" under a host that was
 *  never dialled. The button is reset with it, because a verdict is reachable
 *  only through that button: one stuck disabled on "Testing…" would leave the
 *  dialog looking permanently busy. */
function resetConnTestResult() {
  var out = document.getElementById('conn-test-result');
  if (out) {
    out.style.display = 'none';
    out.textContent = '';
    out.style.color = '';
  }
  var btn = document.getElementById('conn-test');
  if (btn) {
    btn.disabled = false;
    btn.textContent = t('common.test');
  }
}

/** Show the Test verdict and bring it into view.
 *
 *  The verdict shares the action row with the button that produced it, so it
 *  appears where the user is already looking instead of under the fold of a
 *  scrolling dialog. A failure carries the API's hint, which is several lines
 *  tall: the row grows downwards, and the dialog has to follow it or the lines
 *  that say what to check next are the ones cut off. `block: 'nearest'` scrolls
 *  the least amount that shows the whole verdict, so the buttons stay in view
 *  above it. */
function showConnTestResult(text, color) {
  var out = document.getElementById('conn-test-result');
  if (!out) return;
  out.style.color = color;
  /* Shown BEFORE the text is written, so the text lands in a live region that is
     already on screen: a role="status" that appears with its content in the same
     frame is the case assistive tech is allowed to miss. */
  out.style.display = 'block';
  out.textContent = text;
  if (typeof out.scrollIntoView === 'function') {
    try { out.scrollIntoView({ block: 'nearest' }); } catch (e) { out.scrollIntoView(false); }
  }
}

document.getElementById('conn-toggle-view').onclick = _connToggleView;

// ---- jump chain events ----
document.getElementById('conn-add-jump').onclick = function () {
  jumpCards.push(_newJumpCard());
  jumpEditingIdx = jumpCards.length - 1;
  jumpEditingNew = true;
  renderJumps();
};
var _jumpsBox = document.getElementById('conn-jumps');
_jumpsBox.addEventListener('input', function (e) {
  var t = e.target, f = t.getAttribute && t.getAttribute('data-f');
  if (!f) return;
  var card = t.closest('.jump-card');
  if (!card) return;
  var idx = parseInt(card.getAttribute('data-idx'), 10);
  if (isNaN(idx) || !jumpCards[idx]) return;
  var c = jumpCards[idx];
  if (t.type === 'checkbox') c[f] = t.checked;
  else c[f] = t.value;
  if (f === 'pw') {
    card.querySelector('.j-pw').style.display = t.checked ? '' : 'none';
  }
  if (f === 'key') {
    card.querySelector('.j-pem').style.display = t.checked ? '' : 'none';
    card.querySelector('.j-passphrase').style.display = t.checked ? '' : 'none';
  }
});
_jumpsBox.addEventListener('change', function (e) {
  if (!e.target.classList.contains('jump-import')) return;
  var name = e.target.value;
  e.target.value = '';
  if (!name) return;
  var card = e.target.closest('.jump-card');
  var idx = card ? parseInt(card.getAttribute('data-idx'), 10) : NaN;
  if (isNaN(idx)) return;
  fetch(apiPath('/api/connections/') + encodeURIComponent(name)).then(function (r) {
    if (!r.ok) return connFailureText(r).then(function (message) { throw new Error(message); });
    return r.text();
  }).then(function (t) {
    var parsed = _parseConnTOML(t);
    var root = _sectionToJump(parsed.root);
    var chain = _jumpsFromSections(parsed.sections);
    jumpCards = jumpCards.slice(0, idx).concat([root], chain, jumpCards.slice(idx + 1));
    jumpEditingIdx = idx; // keep editor open on the imported hop
    jumpEditingNew = false;
    renderJumps();
  }).catch(function (err) {
    var e2 = document.getElementById('modal-conn-err');
    e2.textContent = String(err.message || err);
    e2.style.display = 'block';
  });
});
_jumpsBox.addEventListener('click', function (e) {
  var card = e.target.closest('.jump-card');
  var idx = card ? parseInt(card.getAttribute('data-idx'), 10) : NaN;
  if (isNaN(idx)) return;
  if (e.target.classList.contains('jump-rm')) {
    jumpCards.splice(idx, 1);
    if (jumpEditingIdx === idx) { jumpEditingIdx = -1; jumpEditingNew = false; }
    else if (jumpEditingIdx > idx) { jumpEditingIdx -= 1; }
    renderJumps();
    return;
  }
  if (e.target.classList.contains('jump-save')) {
    jumpEditingIdx = -1; jumpEditingNew = false;
    renderJumps();
    return;
  }
  if (e.target.classList.contains('jump-cancel')) {
    if (jumpEditingNew && jumpEditingIdx === idx) {
      jumpCards.splice(idx, 1);
    }
    jumpEditingIdx = -1; jumpEditingNew = false;
    renderJumps();
    return;
  }
  // click on a summary card (not on a button) → expand editor
  if (card.classList.contains('jump-summary') && jumpEditingIdx !== idx) {
    jumpEditingIdx = idx; jumpEditingNew = false;
    renderJumps();
  }
});

function _toggleEye(btn) {
  var inp = btn.parentElement.querySelector('input');
  var show = inp && inp.type === 'password';
  if (inp) inp.type = show ? 'text' : 'password';
  var openEl = btn.querySelector('.eye-open');
  var closedEl = btn.querySelector('.eye-closed');
  if (openEl) openEl.style.display = show ? 'none' : '';
  if (closedEl) closedEl.style.display = show ? '' : 'none';
}

/** 重置连接对话框内所有密码输入框为默认隐藏状态。
 *  眼睛按钮切换的是 input.type 与图标 display，这些状态保存在常驻 DOM 上；
 *  若不在重新打开对话框时复位，上次“显示明文”的选择会残留到下次打开。 */
function resetConnPasswordVisibility() {
  var modal = document.getElementById('modal-conn');
  if (!modal) return;
  modal.querySelectorAll('.psw-eye').forEach(function (btn) {
    var inp = btn.parentElement.querySelector('input');
    if (inp) inp.type = 'password';
    var openEl = btn.querySelector('.eye-open');
    var closedEl = btn.querySelector('.eye-closed');
    if (openEl) openEl.style.display = '';
    if (closedEl) closedEl.style.display = 'none';
  });
}
document.querySelectorAll('.psw-eye').forEach(function(btn) {
  btn.onclick = function() { _toggleEye(this); };
});

document.getElementById('modal-conn-close').onclick = function () {
  /* Closing invalidates in-flight work for this open: a verdict that lands after
     the user has left belongs to nothing on screen. */
  bumpConnModalSeq();
  hideModal('modal-conn');
};
document.getElementById('conn-test').onclick = function () {
  var err = document.getElementById('modal-conn-err');
  var out = document.getElementById('conn-test-result');
  err.style.display = 'none';
  out.style.display = 'none';
  var seq = connModalSeq();
  var btn = this;
  var body = _connGetBody();
  btn.disabled = true;
  btn.textContent = t('test.testing');
  fetch(apiPath('/api/connections/test'), { method: 'POST', headers: { 'Content-Type': 'text/plain; charset=utf-8' }, body: body })
    .then(function (r) {
      if (!r.ok) return connFailureText(r).then(function (text) { throw new Error(text); });
      return r.json();
    })
    .then(function (j) {
      /* A dial can take seconds, and the user can reopen the dialog (or a
         different profile) inside that window. The verdict is about the body
         that was submitted, so it is dropped once the dialog has moved on. */
      if (connModalSeq() !== seq) return;
      if (j.ok) {
        showConnTestResult(t('test.ok', { ms: j.duration_ms || 0 }), 'var(--success)');
      } else {
        showConnTestResult(t('test.failed', { msg: j.error || t('test.connectionFailed') }), 'var(--danger)');
      }
    })
    .catch(function (e) {
      if (connModalSeq() !== seq) return;
      showConnTestResult(t('test.failed', { msg: String(e.message || e) }), 'var(--danger)');
    })
    .finally(function () {
      if (connModalSeq() !== seq) return;
      btn.disabled = false;
      btn.textContent = t('common.test');
    });
};
/* A ticked "encrypt" with no key is not a validation error to bounce: the save
   point is where the operator can act, so it offers the two real exits — go set
   up the key, or save this profile as plaintext. */
var _connSaveAfterUncheck = false;
function connEncryptGate() {
  var box = document.getElementById('conn-encrypt');
  if (_connSaveAfterUncheck || !box || box.style.display === 'none' || !box.checked) return true;
  if (window._configStorageState && window._configStorageState.initialized) return true;
  confirmDialog({
    title: t('conn.encrypt.needed.title'),
    message: t('conn.encrypt.needed.msg'),
    okText: t('conn.encrypt.needed.setup'),
    cancelText: t('conn.encrypt.needed.plain')
  }).then(function (go) {
    if (go) {
      hideModal('modal-conn');
      showModal('modal-config-storage');
      return;
    }
    _connSaveAfterUncheck = true;
    box.checked = false;
    document.getElementById('conn-save').click();
    _connSaveAfterUncheck = false;
  });
  return false;
}
document.getElementById('conn-save').onclick = function () {
  if (!connEncryptGate()) return;
  var err = document.getElementById('modal-conn-err');
  err.style.display = 'none';
  var name = document.getElementById('conn-name').value.trim();
  var body = _connGetBody();
  if (!name) { err.textContent = t('err.name.required'); err.style.display = 'block'; return; }
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/.test(name)) {
    err.textContent = t('err.name.invalid');
    err.style.display = 'block';
    return;
  }
  /* AT LEAST ONE METHOD, and it is checked HERE rather than only in the server for the
     reason the name rules above are: the answer is about the form the user is looking
     at. The three checkboxes are a LIST, so "none" is the only invalid combination —
     any one of them on is a connection this client can attempt. Only the FORM view is
     checked; the TOML view is the caller's own document and the server validates it. */
  if (document.getElementById('conn-config-view').style.display === 'none' &&
      !_connAuthChecked('password') && !_connAuthChecked('private_key') &&
      !_connAuthChecked('keyboard_interactive')) {
    err.textContent = t('err.auth.required');
    err.style.display = 'block';
    return;
  }
  // Check for duplicate; when editing, exclude the original name.
  var tiles = document.querySelectorAll('.conn-tile');
  for (var i = 0; i < tiles.length; i++) {
    var n = tiles[i].getAttribute('data-conn-name');
    if (n && n.toLowerCase() === name.toLowerCase() && n.toLowerCase() !== editingConnName.toLowerCase()) {
      err.textContent = t('err.name.exists', { name: name });
      err.style.display = 'block';
      return;
    }
  }
  var url = apiPath('/api/connections/') + encodeURIComponent(name);
  var params = new URLSearchParams();
  params.set('temporary', document.getElementById('conn-temporary').checked ? 'true' : 'false');
  var encryptBox = document.getElementById('conn-encrypt');
  if (encryptBox && encryptBox.style.display !== 'none') {
    params.set('encrypt', encryptBox.checked ? 'true' : 'false');
    var keySelect = document.getElementById('conn-key');
    if (encryptBox.checked && keySelect && keySelect.value) params.set('key', keySelect.value);
  }
  if (editingConnName && editingConnName !== name) params.set('from', editingConnName);
  url += '?' + params.toString();
  fetch(url, { method: 'PUT', headers: { 'Content-Type': 'text/plain; charset=utf-8' }, body: body })
    .then(function (r) {
      if (!r.ok) return connFailureText(r).then(function (text) { throw new Error(text); });
      hideModal('modal-conn');
      loadConnections();
    })
    .catch(function (e) { err.textContent = String(e.message || e); err.style.display = 'block'; });
};
document.getElementById('conn-delete').onclick = function () {
  var name = document.getElementById('conn-name').value.trim();
  if (!name) return;
  confirmDialog({
    title: t('dialog.conn.delete.title'),
    message: t('dialog.conn.delete.msg', { name: name }),
    okText: t('common.delete'),
    danger: true
  }).then(function (ok) {
    if (!ok) return;
    doDeleteConnection(name);
  });
};
/* Deleting a connection fails for two states the user can act on — locked, or a
   profile whose key is gone — and both answer with a code, not prose. Translate
   here so the dialog never shows raw JSON or an English sentence in a Chinese
   UI; anything unknown falls back to the shared localized failure text. */
function describeConnDeleteFailure(body, status) {
  var payload = null;
  try { payload = JSON.parse(body); } catch (e) { payload = null; }
  if (payload && payload.code) {
    if (typeof describeStorageError === 'function') return describeStorageError(payload);
    return payload.error || body || String(status);
  }
  return body || String(status);
}

/* Same translation for every connection request that can fail on a state the
   user can act on: 409 bodies carry a code, and r.statusText is "Conflict" —
   which is what "Not Found" used to be: English, and not the reason. */
function connFailureText(response) {
  return response.text().then(function (body) {
    if (body) return describeConnDeleteFailure(body, response.status);
    return response.statusText || ('HTTP ' + response.status);
  });
}

function doDeleteConnection(name) {
  fetch(apiPath('/api/connections/') + encodeURIComponent(name), { method: 'DELETE' })
    .then(function (r) {
    if (!r.ok) return r.text().then(function (body) { throw new Error(describeConnDeleteFailure(body, r.status)); });
      hideModal('modal-conn');
      loadConnections();
    })
    .catch(function (e) {
      var err = document.getElementById('modal-conn-err');
    err.textContent = String(e.message || e);
    err.style.display = 'block';
  });
};
document.getElementById('conn-duplicate').onclick = function () {
  var nameEl = document.getElementById('conn-name');
  // Switch into create mode while keeping the current form/TOML values.
  editingConnName = '';
  nameEl.value = '';
  nameEl.readOnly = false;
  document.getElementById('modal-conn-title').textContent = t('modal.conn.titleAdd');
  document.getElementById('conn-delete').style.display = 'none';
  document.getElementById('conn-duplicate').style.display = 'none';
  var err = document.getElementById('modal-conn-err');
  if (err) { err.style.display = 'none'; err.textContent = ''; }
  try { nameEl.focus(); } catch (e) {}
};

/* The optional passphrase for a sealed import, built here rather than in index.html
   because that page has a markup budget and this field belongs to this dialog's own
   logic: empty means plain TOML, filled means the backend opens the envelope before
   the TOML parser sees it. One dialog for both kinds, so nobody has to classify
   their own file before importing it. */
document.getElementById('conn-import-file').parentNode.insertAdjacentHTML('afterend',
  '<div class="conn-field"><label for="conn-import-pass" data-i18n="conn.batch.passLabel">Passphrase</label>' +
  '<input type="password" id="conn-import-pass" autocomplete="off" spellcheck="false">' +
  '<div class="conn-check-hint" data-i18n="conn.batch.passHint">Only for a sealed file. Leave it empty for plain TOML.</div></div>');
if (typeof applyI18n === 'function') applyI18n(document.getElementById('conn-import-pass').parentNode);

document.getElementById('conn-import-open').onclick = function (e) {
  e.stopPropagation();
  /* The dialog is a singleton and an import can take a while, so a second open
     must not inherit the previous run's readout or its half-finished button. */
  var btn = document.getElementById('conn-import-run');
  if (btn) btn.disabled = false;
  document.getElementById('conn-import-file').value = '';
  document.getElementById('conn-import-pass').value = '';
  document.getElementById('conn-import-temporary').checked = false;
  document.getElementById('conn-import-err').style.display = 'none';
  document.getElementById('conn-import-err').textContent = '';
  document.getElementById('conn-import-result').style.display = 'none';
  document.getElementById('conn-import-result').textContent = '';
  showModal('modal-conn-import');
};
document.getElementById('conn-import-close').onclick = function () { hideModal('modal-conn-import'); };
document.getElementById('conn-import-run').onclick = function () {
  var file = document.getElementById('conn-import-file').files[0];
  var err = document.getElementById('conn-import-err');
  err.style.display = 'none';
  document.getElementById('conn-import-result').style.display = 'none';
  if (!file) { err.textContent = t('conn.batch.selectFile'); err.style.display = 'block'; return; }
  var btn = this;
  btn.disabled = true;
  var temporary = document.getElementById('conn-import-temporary').checked;
  /* Optional, and it is the only way to open a sealed .enc file. A plain TOML
     document ignores it, so one dialog covers both kinds without asking the
     person to first classify their own file. */
  var password = String(document.getElementById('conn-import-pass').value || '');
  // The file is opaque to the UI; the backend parses and validates its TOML.
  var headers = { 'Content-Type': 'application/toml' };
  if (password) headers['X-Termcp-Password'] = password;
  fetch(apiPath('/api/connections/batch?temporary=') + temporary, {
    method: 'POST', headers: headers, body: file
  }).then(function (r) {
    if (!r.ok) return r.text().then(function (message) { throw new Error(message || String(r.status)); });
    return r.json();
  }).then(function (result) {
    loadConnections();
    if (result.renamed && result.renamed.length) {
      var lines = [t('conn.batch.imported', { count: result.imported })];
      result.renamed.forEach(function (entry) {
        lines.push(t('conn.batch.renamed', { from: entry.from, to: entry.to }));
      });
      var output = document.getElementById('conn-import-result');
      output.textContent = lines.join('\n');
      output.style.display = 'block';
      document.getElementById('conn-import-file').value = '';
    } else {
      hideModal('modal-conn-import');
      showCopyToast(t('conn.batch.imported', { count: result.imported }));
    }
  }).catch(function (e) {
    err.textContent = String(e.message || e);
    err.style.display = 'block';
  }).finally(function () { btn.disabled = false; });
};
/* The connections export, over the shared TOML download: the backend composes
   the document either way (names filter or all), so the browser stays a pipe
   for opaque bytes.

   One route serves both protections. Without a password it is the plain TOML
   file this export has always produced; with one, the same bytes come back
   sealed (TERMCP-ENC 1) and named .enc, because a file that needs termcp should
   not look like a TOML editor's. The password rides a header for the reason the
   route documents: a URL is logged. */
function downloadConnectionsToml(names, password) {
  var path = apiPath('/api/connections/batch');
  if (names && names.length) path += '?names=' + names.map(encodeURIComponent).join(',');
  if (!password) return downloadTOML(path, 'termcp-connections.toml');
  return downloadTOML(path, 'termcp-connections.enc', { 'X-Termcp-Password': password });
}

/* ---- NetHub selection actions ---------------------------------------------
 * The toolbar's switch (nethub-select-toggle) re-aims the node cards: off, a
 * card click connects; on, it ticks the card and the batch bar appears. With a
 * selection, three actions exist — open a session per host, export exactly the
 * selected profiles (the same TOML shape as export-all, so it imports back),
 * and a comma-batch delete with per-name results. The selection state itself
 * lives in dialogs.js; this block binds the controls and does the work. */

function openSelectedNodes(names) {
  if (!names || !names.length) return;
  /* In drawer mode the windows open under the panel, so the panel leaves the
     way a single card click's does — staying up would cover exactly what just
     launched. */
  if (netHubIsDrawer()) setNetHubCollapsed(true, false);
  var settled = 0;
  var failed = [];
  names.forEach(function (name, i) {
    /* Staggered, not simultaneous: each dial opens a window, and a bunch that
       lands in the same instant piles into one unusable heap. 150ms is a
       cascade, not a queue. */
    setTimeout(function () {
      startSessionAndOpenShell(name, null)
        .catch(function (err) {
          if (err && err.name === 'AbortError') return;
          console.error(err);
          failed.push(name);
        })
        .finally(function () {
          settled++;
          if (settled !== names.length) return;
          // The ticks are spent: clear the selection, keep the mode on so
          // another batch can be picked without reaching for the switch.
          _nodeBatch.clear();
          _nodeBatch.repaint();
          if (failed.length) showCopyToast(t('nethub.batch.openFailed', { count: failed.length, msg: failed[0] }));
        });
    }, i * 150);
  });
}

/* The built-in profile rides along in any selection (open works for it), but
   export, share and delete have nothing to do with it — the server refuses all
   three, so the buttons refuse first and say why instead of shipping a request
   that can only partly succeed. */
function selectionHasInternal(names) {
  for (var i = 0; i < names.length; i++) {
    if (String(names[i]).toLowerCase() === 'internal') return true;
  }
  return false;
}

// One request for every id (comma-separated path, like the session routes):
// the server reports per-id outcomes, and <resource>_not_found counts as
// cleared here — another client already got there. Sessions and connections
// share the shape, so they share the helper; only the resource segment differs.
function deleteResourcesBatch(resource, ids) {
  var path = apiPath('/api/') + resource + '/' + ids.map(encodeURIComponent).join(',');
  return fetch(path, { method: 'DELETE' }).then(function (r) {
    if (r.ok && r.status !== 204) {
      return r.json().then(function (j) { return (j && j.results) || []; });
    }
    if (r.status === 204 || r.status === 404) {
      return ids.map(function (id) { return { id: id, ok: true }; });
    }
    return r.text().then(function (body) { throw new Error(describeConnDeleteFailure(body, r.status)); });
  });
}

function deleteSelectedNodes(names) {
  if (!names || !names.length) return;
  if (selectionHasInternal(names)) {
    showCopyToast(t('nethub.batch.deleteInternal'));
    return;
  }
  // Deleting a profile never closes the sessions dialed from it — a session
  // owns its already-open connection — so the dialog says so when the
  // selection carries any.
  var withSessions = 0;
  names.forEach(function (n) { if (runningSessionsForNode(n).length > 0) withSessions++; });
  var message = tCount('nethub.batch.deleteMsg.one', 'nethub.batch.deleteMsg.other', { count: names.length });
  if (withSessions > 0) message += ' ' + t('nethub.batch.deleteSessionsHint', { count: withSessions });
  confirmDialog({
    title: t('nethub.batch.deleteTitle'),
    message: message,
    okText: t('batch.del.ok', { count: names.length }),
    danger: true
  }).then(function (ok) {
    if (!ok) return;
    deleteResourcesBatch('connections', names).then(function (results) {
      var failed = [];
      (results || []).forEach(function (r) {
        if (r.ok || r.code === 'connection_not_found') {
          _nodeBatch.deselect(r.id);
        } else {
          failed.push(r.id + ': ' + (r.error || r.code || 'failed'));
        }
      });
      // loadConnections refetches, re-renders, prunes the selection and syncs
      // the batch bar — one refresh path, the same one every other editor
      // action already uses.
      loadConnections();
      if (failed.length) showCopyToast(t('toast.delete.failed', { msg: failed.join('; ') }));
    }).catch(function (err) {
      showCopyToast(t('toast.delete.failed', { msg: String(err.message || err) }));
    });
  });
}

/* The host list's launch-options dialog. Its entry point is a host card, so the
   window it starts is centred like the card's own click — see dialogs.js. The
   dialog outlives the click that opened it, so a pointer position captured here
   would only ever be a stale coordinate from behind a modal backdrop. */
/* THE KEYBOARD-INTERACTIVE OPT-IN IS GONE FROM THIS DIALOG, on purpose. It used to be
   a checkbox here ("this host asks for a code"), which made every caller answer a
   question about the host that only the host's profile can answer — and a session
   started from the card list, where there is no dialog at all, could not answer it.
   The method now lives on the profile (`keyboard_interactive = true`), and the create
   route reads it: 202 with the question, or 200 with the shell. */
function openStartModal(connName) {
  document.getElementById('modal-start-err').style.display = 'none';
  /* The dialog outlives the click that opened it and carries its target in a
     hidden field, so leaving it out here (or leaving the previous profile's name
     in it) launches a session against whatever the last open was aimed at. */
  var targetEl = document.getElementById('start-ssh-config');
  if (targetEl) targetEl.value = connName || '';
  var startNameEl = document.getElementById('start-name');
  if (startNameEl) startNameEl.value = connName || '';
  document.getElementById('start-title').textContent = t('modal.start.titleConnect', { name: connName });
  document.getElementById('start-cmd').value = '';
  document.getElementById('start-mode').value = 'pty';
  showModal('modal-start');
}
document.getElementById('modal-start-close').onclick = function () { hideModal('modal-start'); };
document.getElementById('start-run').onclick = function () {
  var err = document.getElementById('modal-start-err');
  err.style.display = 'none';
  var cmd = document.getElementById('start-cmd').value.trim();
  var sname = document.getElementById('start-name').value.trim();
  // Close immediately on submit: the pending terminal window already shows
  // connection progress (spinner). On failure the dialog reopens with the
  // error so inputs stay editable for a retry.
  hideModal('modal-start');
  startSessionAndOpenShell(document.getElementById('start-ssh-config').value, null, {
    command: cmd,
    mode: document.getElementById('start-mode').value,
    name: sname || undefined
  })
    .catch(function (e) {
      err.textContent = String(e.message || e);
      err.style.display = 'block';
      showModal('modal-start');
    });
};

// Closes the terminal windows and drops the selection of every id that is gone,
// then hands (clearedCount, failedEntries) to onDone. failedEntries carry
// {id, error} for the failure toast.
function settleSessionDeletes(results, banner, onDone) {
  var failed = [];
  (results || []).forEach(function (r) {
    if (r.ok || r.code === 'session_not_found') {
      var w = getShellWindowBySid(r.id);
      if (w) closeShellWindow(w);
      _sessionRegions.forEach(function (region) { region.ids.delete(r.id); });
    } else {
      failed.push(r);
    }
  });
  if (banner) setLoadBanner(banner, '');
  onDone((results || []).length - failed.length, failed);
}

function sessionFailuresText(failed) {
  return failed.map(function (r) { return r.id + (r.error ? ': ' + r.error : ''); }).join('; ');
}

/** Stop one plate's selected work.
 *
 *  Two kinds of selection are possible and they end differently:
 *
 *    - a dial in progress has no session yet, so the only thing that can stop it
 *      is aborting the request that made it (see cancelPendingConn);
 *    - a running session is ended with POST /terminate, which leaves it in the
 *      registry as a DEAD entry so its output stays readable — disconnecting is
 *      not deleting, and the two are separate actions on purpose.
 *
 *  Both happen in one gesture: the user selected "what is running" and expects
 *  all of it to stop, not the half the server happens to know about.
 */
function disconnectSelectedInRegion(region) {
  var targets = sessionsForRegion(region, sessionsWithPending()).filter(function (s) { return region.ids.has(s.id); });
  if (!targets.length) {
    showCopyToast(t('toast.sessions.none'));
    return;
  }
  var pendingTargets = targets.filter(function (s) { return s._pending; });
  var liveIds = targets.filter(function (s) { return !s._pending; }).map(function (s) { return s.id; });
  var msg = tCount('batch.disconnect.msg.one', 'batch.disconnect.msg.other', { count: targets.length });
  if (pendingTargets.length) msg += ' ' + tCount('batch.disconnect.pendingHint.one', 'batch.disconnect.pendingHint.other', { count: pendingTargets.length });
  confirmDialog({
    title: t('batch.disconnect.dialog'),
    message: msg,
    okText: t('batch.disconnect.ok', { count: targets.length })
  }).then(function (ok) {
    if (!ok) return;
    // Dials first: they are cancelled locally and instantly, so the cards that
    // are not waiting on any round trip disappear before the request below.
    cancelAllPendingConns();
    if (!liveIds.length) {
      _sessionRegions.forEach(function (r) { pendingTargets.forEach(function (s) { r.ids.delete(s.id); }); });
      showCopyToast(tCount('toast.session.stopped.one', 'toast.session.stopped.other', { count: pendingTargets.length }));
      renderSessionGrid('');
      return;
    }
    var banner = document.getElementById('session-load-banner');
    if (banner) setLoadBanner(banner, tCount('banner.stopping.one', 'banner.stopping.other', { count: liveIds.length }));
    // apiPath, not a bare literal: the page can be mounted under a reverse-proxy
    // sub-path, and a root-absolute URL would resolve against the parent site.
    var path = apiPath('/api/sessions/' + liveIds.map(encodeURIComponent).join(',') + '/terminate');
    fetch(path, { method: 'POST' }).then(function (r) {
      if (r.ok && r.status !== 204) {
        return r.json().then(function (j) { return (j && j.results) || []; });
      }
      if (r.status === 204 || r.status === 404) {
        return liveIds.map(function (id) { return { id: id, ok: true }; });
      }
      return r.text().then(function (txt) { throw new Error(txt || ('HTTP ' + r.status)); });
    }).then(function (results) {
      var failed = [];
      (results || []).forEach(function (r) {
        if (r.ok || r.code === 'session_not_found') {
          // The session stays in the registry as a DEAD entry, so its window is
          // NOT closed here: the server's next frame locks it read-only, which is
          // what makes the output still reachable. Dropping the selection is all
          // this side has to do.
          _sessionRegions.forEach(function (rg) { rg.ids.delete(r.id); });
        } else {
          failed.push(r);
        }
      });
      if (banner) setLoadBanner(banner, '');
      var stopped = (results || []).length - failed.length + pendingTargets.length;
      if (failed.length) showCopyToast(t('toast.stop.failed', { msg: sessionFailuresText(failed) }));
      else showCopyToast(tCount('toast.session.stopped.one', 'toast.session.stopped.other', { count: stopped }));
      renderSessionGrid('');
    }).catch(function (err) {
      if (banner) setLoadBanner(banner, t('toast.stop.failed', { msg: String(err.message || err) }));
      renderSessionGrid('');
    });
  });
}

/** Delete one plate's selected sessions after confirming.
 *
 *  Both plates share this: the only difference is which ids they own, and the
 *  wording of the dialog is the same operation either way. Taking the ids from
 *  the caller (rather than from a global selection) is what keeps the two
 *  regions independent.
 */
function deleteSelectedInRegion(region) {
  var snapshot = sessionsWithPending();
  var targets = sessionsForRegion(region, snapshot).filter(function (s) { return region.ids.has(s.id); });
  if (!targets.length) {
    showCopyToast(t('toast.sessions.none'));
    return;
  }
  /* A dial in progress cannot be deleted — there is no session directory yet, and
     DELETE would 404 on a synthetic id. Cancelling is the whole effect the user
     is asking for there, and it is the same thing the disconnect action does;
     so the delete path handles it the same way instead of failing on it. */
  var pendingTargets = targets.filter(function (s) { return s._pending; });
  var liveIds = targets.filter(function (s) { return !s._pending; }).map(function (s) { return s.id; });
  var msg = tCount('batch.del.msg.one', 'batch.del.msg.other', { count: targets.length });
  if (pendingTargets.length) msg += ' ' + tCount('batch.disconnect.pendingHint.one', 'batch.disconnect.pendingHint.other', { count: pendingTargets.length });
  confirmDialog({
    title: t('batch.del.dialog'),
    message: msg,
    okText: t('batch.del.ok', { count: targets.length }),
    danger: true
  }).then(function (ok) {
    if (!ok) return;
    cancelAllPendingConns();
    _sessionRegions.forEach(function (r) { pendingTargets.forEach(function (s) { r.ids.delete(s.id); }); });
    if (!liveIds.length) {
      showCopyToast(tCount('toast.session.stopped.one', 'toast.session.stopped.other', { count: pendingTargets.length }));
      renderSessionGrid('');
      return;
    }
    var banner = document.getElementById('session-load-banner');
    if (banner) setLoadBanner(banner, tCount('banner.deleting.one', 'banner.deleting.other', { count: liveIds.length }));
    return deleteResourcesBatch('sessions', liveIds).then(function (results) {
      settleSessionDeletes(results, banner, function (cleared, failed) {
        if (failed.length) showCopyToast(t('toast.delete.failed', { msg: sessionFailuresText(failed) }));
        else showCopyToast(tCount('toast.session.deleted.one', 'toast.session.deleted.other', { count: cleared + pendingTargets.length }));
        loadForwards();
        startUIWebSocket();
        renderSessionGrid('');
      });
    }).catch(function (err) {
      if (banner) setLoadBanner(banner, t('toast.delete.failed', { msg: String(err.message || err) }));
      renderSessionGrid('');
    });
  });
}

// Each plate's trash, stop key and select-all act on that plate's own selection.
_sessionRegions.forEach(function (region) {
  var delBtn = document.getElementById(region.delId);
  if (delBtn) {
    delBtn.onclick = function (e) {
      e.stopPropagation();
      deleteSelectedInRegion(region);
    };
  }
  var stopBtn = document.getElementById(region.stopId);
  if (stopBtn) {
    stopBtn.onclick = function (e) {
      e.stopPropagation();
      disconnectSelectedInRegion(region);
    };
  }
  var selAllBtn = document.getElementById(region.selAllId);
  if (selAllBtn) {
    selAllBtn.onclick = function (e) {
      e.stopPropagation();
      /* Membership comes from the composed list, so select-all reaches the dials
         still in progress as well as the sessions the server knows about — which
         is what makes "select everything that is running, then stop it" one
         gesture instead of two. */
      var members = sessionsForRegion(region, sessionsWithPending());
      var allSelected = members.length > 0 && members.every(function (s) { return region.ids.has(s.id); });
      if (allSelected) members.forEach(function (s) { region.ids.delete(s.id); });
      else members.forEach(function (s) { region.ids.add(s.id); });
      renderSessionGrid('');
    };
  }
});

// Collapse/expand each section with localStorage persistence. Only the two
// columns that ARE sections are listed: the archive is a folded column of its own
// (archive-column.js owns that state), and the centre plate's header folds its
// own body — so listing them here would give one region two owners.
/* `foldTarget`, when given, is the element that carries the folded STATE class.
 *
 *  The centre plate needs one: its batch keys sit on the header bar rather than in
 *  the body, so hiding only the body would leave a bar full of controls acting on
 *  a list that is not on screen. The class goes on the plate, which contains both,
 *  and CSS decides what each part does while folded. The hosts column keeps the
 *  body as its target — its toolbar is inside the body, so hiding the body already
 *  hides the keys. */
[
  { key: 'entries', foldTarget: null },
  { key: 'exts', foldTarget: 'ext-plate' }
].forEach(function (reg) {
  var key = reg.key;
  var header = document.getElementById('sec-' + key);
  var body = document.getElementById('sec-' + key + '-body');
  if (!header || !body) return;
  var target = reg.foldTarget ? document.getElementById(reg.foldTarget) : body;
  var expandAttr = header.getAttribute('aria-expanded');
  var stored = localStorage.getItem('termcp.section.' + key);
  var collapsed = stored
    ? stored === 'collapsed'
    : expandAttr !== null && expandAttr !== 'true';
  header.setAttribute('aria-expanded', String(!collapsed));
  body.classList.toggle('collapsed', collapsed);
  if (target && target !== body) target.classList.toggle('is-folded', collapsed);
  var fold = function (e) {
    if (e && e.target && e.target.closest && e.target.closest('.icon-btn')) return;
    var collapsed = header.getAttribute('aria-expanded') === 'false';
    header.setAttribute('aria-expanded', String(collapsed));  // toggle: now expanded
    body.classList.toggle('collapsed', !collapsed);
    if (target && target !== body) target.classList.toggle('is-folded', !collapsed);
    localStorage.setItem('termcp.section.' + key, collapsed ? 'expanded' : 'collapsed');
  };
  header.addEventListener('click', fold);
  /* The extensions bar carries more than the trigger now: the filter box and the
     count tail are siblings of the button inside .ext-head-bar, so clicks in the
     bar's free space used to fall between handlers and do nothing — the fold had
     stopped working everywhere except the title word. The bar is the fold surface,
     exactly as it was while the trigger filled it. Two clicks must not stack on
     one press: the bar ignores clicks that the trigger or the tail have already
     handled (both bubble through it), and the filter box and the action keys stop
     propagation themselves, so typing and batch keys stay out of the toggle. */
  var bar = header.parentElement;
  if (bar && bar.classList.contains('ext-head-bar')) {
    bar.addEventListener('click', function (e) {
      if (e.target.closest && e.target.closest('#sec-exts, #ext-head-tail')) return;
      fold(e);
    });
  }
  /* The extension trigger is a real <button>, so Enter and Space already click it;
     the hosts trigger is a plain element and needs the shim. */
  if (header.tagName !== 'BUTTON') {
    header.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); header.click(); }
    });
  }
});

function reasonLabel(r) {
  if (!r) return '';
  switch (String(r)) {
    case 'explicit': return t('reason.explicit');
    case 'crash': return t('reason.crash');
    case 'exited': return t('reason.exited');
    case 'shutdown': return t('reason.shutdown');
    default: return String(r);
  }
}

loadForwards();
loadConnections();
startUIWebSocket();

// The header labels the build (the string `termcp -version` prints first). The
// page is static, so the number is fetched once; a failure just leaves it blank.
// The update check rides the same fetch: it needs the version, and a separate
// request for a number this build already has would be a second source of truth
// that could disagree with the label.
fetch(apiPath('/api/version'))
  .then(function (r) { return r.ok ? r.json() : null; })
  .then(function (j) {
    var version = j && j.version ? j.version : '';
    var el = document.getElementById('app-version');
    if (el && version) el.textContent = version;
  })
  .catch(function () {});

// ---- NetHub wiring -------------------------------------------------------
// The resource sidebar is a layout column on desktop and the same left overlay
// it always was on a phone; both states are one boolean in dialogs.js
// (setNetHubCollapsed), so this block only binds the controls. Nothing here
// decides a width, and no click opens a modal: collapsing is a layout state.
(function () {
  var trigger = document.getElementById('open-host-drawer');
  var body = document.getElementById('sec-entries-body');
  var add = document.getElementById('conn-add');
  if (!trigger || !body) return;

  var scrim = document.createElement('div');
  scrim.className = 'drawer-scrim';
  scrim.setAttribute('aria-hidden', 'true');
  document.body.appendChild(scrim);
  /* The scrim is created here, after dialogs.js applied the initial state at
     load (it cannot exist before this expression runs). Re-apply that state so
     a narrow first paint with a stored desktop preference shows the overlay
     AND its scrim together — otherwise the body opens behind a scrim that
     never learns it is open. The initial state is the drawer-aware one: below
     the breakpoint the panel arrives closed, and re-applying the raw stored
     preference here would open it again anyway. */
  setNetHubCollapsed(initialNetHubCollapsed(), false);

  /* The header button and the rail's expand key run the same toggle, so the
     control is one decision with two doors. Capture phase keeps a click from
     leaking into a shared section listener. */
  trigger.addEventListener('click', function (e) {
    e.stopImmediatePropagation();
    e.preventDefault();
    toggleNetHub();
  }, true);
  trigger.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    e.stopImmediatePropagation();
    e.preventDefault();
    toggleNetHub();
  }, true);

  /* The scrim and Escape belong to the overlay state only; on desktop neither
     element is in the layout, so they cannot close a sidebar the user wants. */
  scrim.addEventListener('click', function () { setNetHubCollapsed(true, false); });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    /* The batch bar folds its own menu and mode first, and only for the column
       the key was pressed in (batch-bar.js); what is left here is the drawer:
       closing the panel would also take the batch keys out of sight while their
       selection is still being picked. */
    if (_nodeBatch.isOn()) return;
    if (netHubIsDrawer() && !netHubCollapsed()) setNetHubCollapsed(true, false);
  });
  /* Choosing a node from the overlay should reveal what it opened rather than
     leave the panel covering the page it just put a window on. A tick is not a
     choice of a window: in selection mode the panel stays up so several hosts
     can be ticked in one look. */
  body.addEventListener('click', function (e) {
    if (!e.target.closest('.conn-tile') || !netHubIsDrawer()) return;
    if (_nodeBatch.isOn()) return;
    setNetHubCollapsed(true, false);
  });
  if (add) {
    add.setAttribute('aria-label', t('conn.aria.add'));
    add.title = t('conn.aria.add');
    add.addEventListener('click', function () { openConnModal(false, ''); });
    add.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openConnModal(false, ''); }
    });
  }

  /* The terminal header's switcher button opens the panel too, so a full-screen
     terminal can reach another node without going home first. */
  window.termcpToggleEntriesDrawer = function (forceOpen) {
    setNetHubCollapsed(forceOpen === undefined ? !netHubCollapsed() : !forceOpen, false);
    return true;
  };

  /* A node's state is read from the session list and the pending windows, so the
     cards have to be repainted when either changes. The session frame is the
     shared wake signal for both (see ui-socket.js), and this is the hook that
     keeps a card from claiming "offline" under a running session. */
  window.renderNodeStates = function () {
    renderConnGrid(window._lastConnections || [], connBannerText());
  };
})();
