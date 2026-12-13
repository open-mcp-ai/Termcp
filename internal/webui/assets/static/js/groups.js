/* termcp Web UI — collapsible groups over the three flat lists.
 *
 * Extensions, hosts and the archive are flat lists. A group is a label the server
 * keeps (GET /api/groups: {extension|host|session: {name: {description, order,
 * members}}}), and this module is the one place that turns it into something on
 * screen: it buckets a list's rows, orders the buckets, puts a header in front of
 * each, and folds a bucket away when its header is pressed.
 *
 * THE GROUPS ARE VIRTUAL. A header is a sibling of the rows, never their parent:
 * the three grids are laid out by their own flex rules (one of them through
 * `display: contents`), the batch bars find cards as children of the grid, and
 * the extension grid memoises its nodes in place. Wrapping rows in a container
 * would have to be taught to all three. So a group is "the rows between this
 * header and the next", and folding it puts the `hidden` class on those rows.
 *
 * A LIST WITH NO GROUPED ROW IS LEFT EXACTLY AS IT WAS: no header, no reorder, no
 * "ungrouped" bucket. The bucket for leftovers only appears once at least one row
 * in the list belongs to a group, because only then is there something for it to
 * be the remainder of.
 *
 * Two calls per render, both cheap and both idempotent:
 *   groupsArrange(scope, rows, keyOf)            the rows, bucket by bucket
 *   groupsDecorate(grid, scope, selector, attr)  headers and fold state on the DOM
 *
 * Loaded as a plain synchronous <script> like every other module, ahead of the
 * three lists that call into it.
 */

var GROUPS_STORE_KEY = 'termcp.groups.collapsed';
/* No frame announces a group edit, so the cache is re-read on demand: at most
   once per this interval, and only while a list is actually being repainted or
   the tab comes back into view. An idle page asks nothing. */
var GROUPS_REFRESH_MS = 15000;
var GROUPS_SCOPES = ['extension', 'host', 'session'];

/* Every map here is prototype-less. The keys are names a user chose — an
   extension called `constructor` must not resolve to Object's. */
var _groupsData = groupsEmptyScopes();     // scope -> group name -> {description, order}
var _groupsIndex = groupsEmptyScopes();    // scope -> member key -> group name
var _groupsPlaced = groupsEmptyScopes();   // scope -> row key -> group name, as last arranged
var _groupsSig = '';
var _groupsFetchedAt = 0;
var _groupsLoading = false;
var _groupsListeners = [];
var _groupsCollapsed = groupsReadCollapsed();

function groupsEmptyScopes() {
  var out = Object.create(null);
  GROUPS_SCOPES.forEach(function (scope) { out[scope] = Object.create(null); });
  return out;
}

/* Host members are case-insensitive on the server (it lowercases them before it
   compares), so the index is keyed the same way or a host saved as `Pi` would
   miss its own group. */
function groupsMemberKey(scope, key) {
  var k = String(key == null ? '' : key);
  return scope === 'host' ? k.toLowerCase() : k;
}

/* ---- fold state: one flag per (scope, name), in localStorage ----------------
 * The key is `scope/name`. A group name cannot contain a slash and cannot be
 * empty, so the pair is unambiguous and `scope/` is free for the ungrouped
 * bucket. Only folded groups are stored; open is the absence of an entry. */
function groupsStateKey(scope, name) { return scope + '/' + (name || ''); }

function groupsReadCollapsed() {
  var out = Object.create(null);
  try {
    var raw = JSON.parse(localStorage.getItem(GROUPS_STORE_KEY) || '{}');
    if (raw && typeof raw === 'object') {
      Object.keys(raw).forEach(function (k) { if (raw[k]) out[k] = 1; });
    }
  } catch (e) {}
  return out;
}

function groupsIsCollapsed(scope, name) {
  return !!_groupsCollapsed[groupsStateKey(scope, name)];
}

function groupsSetCollapsed(scope, name, collapsed) {
  var k = groupsStateKey(scope, name);
  if (collapsed) _groupsCollapsed[k] = 1;
  else delete _groupsCollapsed[k];
  try { localStorage.setItem(GROUPS_STORE_KEY, JSON.stringify(_groupsCollapsed)); } catch (e) {}
}

/* ---- the server's groups ---------------------------------------------------- */

/** Repaint hook for the lists: called when a fetch brought different groups. */
function onGroupsChange(fn) { if (typeof fn === 'function') _groupsListeners.push(fn); }

function groupsIngest(j) {
  var data = groupsEmptyScopes();
  var index = groupsEmptyScopes();
  GROUPS_SCOPES.forEach(function (scope) {
    var src = (j && j[scope]) || {};
    Object.keys(src).forEach(function (name) {
      var g = src[name] || {};
      data[scope][name] = { description: String(g.description || ''), order: Number(g.order) || 0 };
      (g.members || []).forEach(function (m) { index[scope][groupsMemberKey(scope, m)] = name; });
    });
  });
  _groupsData = data;
  _groupsIndex = index;
}

/* A failed read keeps what the page already had: a list that was flat stays flat
   and a grouped one keeps its headers, rather than the grouping flickering away
   on one bad request. */
function groupsLoad() {
  if (_groupsLoading || typeof fetch !== 'function' || typeof apiPath !== 'function') return;
  _groupsLoading = true;
  _groupsFetchedAt = Date.now();
  fetch(apiPath('/api/groups'))
    .then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.json();
    })
    .then(function (j) {
      var sig = JSON.stringify(j);
      if (sig === _groupsSig) return;
      _groupsSig = sig;
      groupsIngest(j);
      _groupsListeners.forEach(function (fn) {
        try { fn(); } catch (e) { console.error(e); }
      });
    })
    .catch(function () {})
    .then(function () { _groupsLoading = false; });
}

function groupsRefreshSoon() {
  if (Date.now() - _groupsFetchedAt > GROUPS_REFRESH_MS) groupsLoad();
}

/* The row's own `group` field wins when it is there (the REST lists stamp it);
   the socket's rows do not carry it, so the member index answers for those. */
function groupsOfRow(scope, row, key) {
  if (row && typeof row.group === 'string' && row.group) return row.group;
  var g = _groupsIndex[scope] && _groupsIndex[scope][groupsMemberKey(scope, key)];
  return typeof g === 'string' ? g : '';
}

/** The rows, bucket by bucket: groups by `order` then name (the server's own
 *  ordering), the ungrouped rest last. Inside a bucket the caller's order is
 *  kept, so each list still sorts its rows its own way.
 *
 *  Returns `rows` itself, untouched, when none of them is grouped. */
function groupsArrange(scope, rows, keyOf) {
  rows = rows || [];
  groupsRefreshSoon();
  var placed = Object.create(null);
  var any = false;
  var tagged = rows.map(function (row, i) {
    var key = String(keyOf(row) || '');
    var g = groupsOfRow(scope, row, key);
    if (g) any = true;
    placed[key] = g;
    return { row: row, g: g, i: i };
  });
  _groupsPlaced[scope] = placed;
  if (!any) return rows;
  var meta = _groupsData[scope] || {};
  tagged.sort(function (a, b) {
    if (a.g === b.g) return a.i - b.i;
    if (!a.g) return 1;
    if (!b.g) return -1;
    var oa = meta[a.g] ? meta[a.g].order : 0;
    var ob = meta[b.g] ? meta[b.g].order : 0;
    if (oa !== ob) return oa - ob;
    return a.g < b.g ? -1 : 1;
  });
  return tagged.map(function (x) { return x.row; });
}

/* ---- headers ---------------------------------------------------------------- */

function groupsBuildHeader(scope, name) {
  var header = document.createElement('div');
  header.className = 'group-header';
  header.setAttribute('role', 'button');
  header.setAttribute('tabindex', '0');
  header.setAttribute('data-group-scope', scope);
  header.setAttribute('data-group', name || '');

  var caret = document.createElement('span');
  caret.className = 'group-header-caret';
  caret.setAttribute('aria-hidden', 'true');
  var ns = 'http://www.w3.org/2000/svg';
  var svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 12 8');
  svg.setAttribute('width', '10');
  svg.setAttribute('height', '10');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.7');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  var path = document.createElementNS(ns, 'path');
  path.setAttribute('d', 'M1 2l5 4 5-4');
  svg.appendChild(path);
  caret.appendChild(svg);

  var label = document.createElement('span');
  label.className = 'group-header-name';
  var count = document.createElement('span');
  count.className = 'group-header-count';

  header.appendChild(caret);
  header.appendChild(label);
  header.appendChild(count);

  header.addEventListener('click', function () { groupsToggle(header); });
  header.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    e.preventDefault();
    groupsToggle(header);
  });
  return header;
}

/* Painted on every pass, not only when built: the extension grid keeps its
   header nodes across frames, so the count, the fold state and the language all
   have to be rewritten here. The name is a user's string and goes in as text. */
function groupsPaintHeader(header, scope, name, count, collapsed) {
  var meta = name && _groupsData[scope] ? _groupsData[scope][name] : null;
  var tip = collapsed ? t('groups.expand') : t('groups.collapse');
  header.classList.toggle('is-ungrouped', !name);
  header.classList.toggle('is-collapsed', collapsed);
  header.setAttribute('aria-expanded', String(!collapsed));
  header.title = meta && meta.description ? meta.description + ' · ' + tip : tip;
  header.querySelector('.group-header-name').textContent = name || t('groups.ungrouped');
  header.querySelector('.group-header-count').textContent = String(count);
}

/** Put a header in front of each bucket of `grid`'s rows and apply the fold.
 *
 *  It reads the DOM the renderer just produced, so it works the same for a grid
 *  that is rebuilt from scratch and for one that keeps its nodes: an existing
 *  header is reused and only moved when it is not already where it belongs.
 *  With no grouped row it removes every header and every `hidden` it set. */
function groupsDecorate(grid, scope, rowSelector, keyAttr) {
  if (!grid) return;
  grid._groupsCtx = { scope: scope, rowSelector: rowSelector, keyAttr: keyAttr };
  var placed = _groupsPlaced[scope] || {};
  var pool = Object.create(null);
  var rows = [];
  var any = false;
  Array.prototype.forEach.call(grid.children, function (el) {
    if (el.classList.contains('group-header')) {
      var k = el.getAttribute('data-group') || '';
      (pool[k] = pool[k] || []).push(el);
      return;
    }
    if (!el.matches(rowSelector)) return;
    var g = placed[el.getAttribute(keyAttr) || ''];
    g = typeof g === 'string' ? g : '';
    if (g) any = true;
    rows.push({ el: el, g: g });
  });
  var runs = [];
  if (any) {
    rows.forEach(function (r) {
      var last = runs[runs.length - 1];
      if (last && last.g === r.g) last.els.push(r.el);
      else runs.push({ g: r.g, els: [r.el] });
    });
  } else {
    rows.forEach(function (r) { r.el.classList.remove('hidden'); });
  }
  runs.forEach(function (run) {
    var header = (pool[run.g] && pool[run.g].shift()) || groupsBuildHeader(scope, run.g);
    var collapsed = groupsIsCollapsed(scope, run.g);
    groupsPaintHeader(header, scope, run.g, run.els.length, collapsed);
    if (header.parentNode !== grid || header.nextElementSibling !== run.els[0]) {
      grid.insertBefore(header, run.els[0]);
    }
    run.els.forEach(function (el) { el.classList.toggle('hidden', collapsed); });
  });
  Object.keys(pool).forEach(function (k) {
    pool[k].forEach(function (h) { if (h.parentNode) h.parentNode.removeChild(h); });
  });
}

/* A press folds or opens in place: the rows are already on screen, so the grid
   is re-decorated rather than re-rendered and the header keeps its focus. */
function groupsToggle(header) {
  var grid = header.parentNode;
  var ctx = grid && grid._groupsCtx;
  if (!ctx) return;
  var name = header.getAttribute('data-group') || '';
  groupsSetCollapsed(ctx.scope, name, !groupsIsCollapsed(ctx.scope, name));
  groupsDecorate(grid, ctx.scope, ctx.rowSelector, ctx.keyAttr);
}

/** Open the group a row sits in, for a caller about to scroll that row into
 *  view: a row inside a folded group has no box to scroll to. */
function groupsReveal(row) {
  var grid = row && row.parentNode;
  var ctx = grid && grid._groupsCtx;
  if (!ctx || !row.classList.contains('hidden')) return;
  var g = (_groupsPlaced[ctx.scope] || {})[row.getAttribute(ctx.keyAttr) || ''];
  g = typeof g === 'string' ? g : '';
  groupsSetCollapsed(ctx.scope, g, false);
  groupsDecorate(grid, ctx.scope, ctx.rowSelector, ctx.keyAttr);
}

if (typeof document !== 'undefined' && document.addEventListener) {
  document.addEventListener('visibilitychange', function () {
    if (!document.hidden) groupsRefreshSoon();
  });
}

groupsLoad();
