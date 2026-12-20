/* termcp Web UI — the extension panel.
 *
 * The right-hand column is the connections panel's other side. NetHub lists the
 * machines Termcp can dial; this lists the trimmed sessions Termcp keeps warm
 * for whoever is driving it (an agent over MCP, mostly). A row is a template's
 * runtime verdict — up, trying, down with a reason — plus the one handle an up
 * extension is driven through.
 *
 * The panel owns no state of its own. The socket delivers the whole list on
 * every change, because the reconciler broadcasts after each state transition,
 * so renderExtensionGrid is a full repaint with nothing to reconcile against.
 * An empty list keeps the column: it is where a new extension is created from,
 * and a panel that vanishes when it is empty is a panel the author cannot open
 * to author with.
 *
 * Its chrome is the connections panel's, twice over: the same batch row on top
 * (select, invert, open, export, delete) and the same pair of bottom keys
 * (author one, import a set). Where NetHub's controls dial and delete hosts,
 * these open the terminal an extension is served by and delete templates.
 *
 * Authoring goes through the same store the extension MCP tool writes to — the
 * REST routes are that store's other caller — so a template saved here and one
 * saved by an agent are indistinguishable, and the two surfaces cannot drift
 * apart on what a valid template is. The dialog has two pages: Status is what a
 * card click opens (the verdict, the handles, the failure history, and the
 * actions that follow from them), Edit is the template itself, as fields or as
 * the TOML file the store holds.
 *
 * Loaded as a plain synchronous <script> like every other module: the
 * declarations land in the shared global scope, and the socket's frame handler
 * is what calls into it.
 */

// Reuse the last frame for local view, sort, filter and language changes.
var _extRows = null;

// The cards the last frame drew, keyed by name, so a repaint can update the ones
// that changed and leave the rest alone. See renderExtensionGrid.
var _extCards = {};

// The lamp class is keyed on the status, so a status the panel has never seen
// falls back to the down lamp rather than to no dot at all.
var EXT_LAMP_CLASSES = {
  available: 'is-online',
  /* On demand and nothing asked: not broken and not running, so neither the
     online lamp (which would claim a process) nor the offline one (which would
     claim a fault). The faint lamp is the honest one, and the word beside it
     says why. */
  idle: 'is-disabled',
  probing: 'is-connecting',
  unavailable: 'is-offline',
  disabled: 'is-disabled'
};

var SVG_EXT_RETRY = '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M13.5 6a5.7 5.7 0 1 0 0 4M13.5 2v4h-4"/></svg>';
var SVG_EXT_STOP = '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" fill="currentColor"><rect x="3.5" y="3.5" width="9" height="9" rx="1.5"/></svg>';
var SVG_EXT_RUN = '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" fill="currentColor"><path d="M5 3.2l8 4.8-8 4.8z"/></svg>';

var _extSortKey = 'name';
var _extSortDirection = 'asc';

function setExtensionView(view) {
  var grid = document.getElementById('ext-grid');
  var key = document.getElementById('ext-view-toggle');
  if (!grid || !key) return;
  closeExtTagPopover(document.getElementById('ext-tagbar'));
  view = view === 'list' ? 'list' : 'grid';

  // Keep the first visible card in place when the number of columns changes.
  var body = document.getElementById('sec-exts-body');
  var anchor, offset;
  if (body && body.scrollTop > 0) {
    var top = body.getBoundingClientRect().top;
    anchor = Array.prototype.find.call(grid.querySelectorAll('.ext-card'), function (card) {
      return card.getBoundingClientRect().bottom > top;
    });
    // A shorter row could disappear above the panel if we kept a negative offset.
    if (anchor) offset = Math.max(top, anchor.getBoundingClientRect().top);
  }
  grid.setAttribute('data-ext-view', view);
  var plate = document.getElementById('ext-plate');
  if (plate) plate.setAttribute('data-view', view);
  if (_extRows && document.getElementById('ext-list-head')) renderExtensionGrid(_extRows);
  if (anchor) {
    var shift = anchor.getBoundingClientRect().top - offset;
    body.scrollTop += shift;
  }

  var label = view === 'list' ? 'ext.view.grid' : 'ext.view.list';
  key.setAttribute('data-i18n-title', label);
  key.setAttribute('data-i18n-aria', label);
  key.title = view === 'list' ? t('ext.view.grid') : t('ext.view.list');
  key.setAttribute('aria-label', key.title);
  key.innerHTML = '<svg viewBox="0 0 16 16" width="15" height="15" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round">' +
    (view === 'list' ? '<path d="M1.5 1.5h5v5h-5zM9.5 1.5h5v5h-5zM1.5 9.5h5v5h-5zM9.5 9.5h5v5h-5z"/>'
      : '<path d="M1 3h2m2 0h10M1 8h2m2 0h10M1 13h2m2 0h10"/>') + '</svg>';
  try { localStorage.setItem('termcp.extView', view); } catch (_) {}
}

(function () {
  var key = document.getElementById('ext-view-toggle');
  if (!key) return;
  var view;
  try { view = localStorage.getItem('termcp.extView'); } catch (_) {}
  setExtensionView(view);
  key.addEventListener('click', function (e) {
    e.stopPropagation();
    var grid = document.getElementById('ext-grid');
    setExtensionView(grid.getAttribute('data-ext-view') === 'list' ? 'grid' : 'list');
  });
})();

function extLampClass(status) {
  return EXT_LAMP_CLASSES[status] || 'is-offline';
}

/* The catalog keys are spelt out in the switches rather than concatenated
   (`t('ext.status.' + status)`) so a reader grepping for a string finds the
   panel, and so a status the panel has never seen falls back to the word for
   "unavailable" instead of a raw key on screen. */
function extStatusLabel(status) {
  switch (status) {
    case 'available': return t('ext.status.available');
    case 'idle': return t('ext.status.idle');
    case 'probing': return t('ext.status.probing');
    case 'disabled': return t('ext.status.disabled');
    /* THERE IS NO SEPARATE WORD FOR "a person stopped it". A stopped extension and one
       nobody has asked for are the same observable state — nothing is running, and the
       key beside the card starts it either way — so one word covers both. The previous
       split said "on demand" for the second, which reads as a POLICY ("this starts
       itself when asked") in a slot that answers a FACT ("is it running"), and a reader
       who had just pressed Stop had no way to see it was the same situation. */
    default: return t('ext.status.unavailable');
  }
}

// The forward modal already names the three directions; reusing those strings
// keeps one vocabulary for one concept, and an unknown kind still has a label.
function extForwardLabel(kind) {
  var key = 'modal.forward.dir.' + kind;
  var s = t(key);
  return (s === key) ? (kind || '') : s;
}

// The grid, tag catalog and batch selection keep their name order.
function extRowOrder(a, b) {
  return String(a.name || '').localeCompare(String(b.name || ''));
}

// Unknown states use the same unavailable fallback as the status label.
function extStatusRank(status) {
  switch (status) {
    case 'probing': return 1;
    case 'available': return 2;
    case 'idle': return 3;
    case 'disabled': return 4;
    default: return 0;
  }
}

function extListOrder(a, b) {
  var sign = _extSortDirection === 'asc' ? 1 : -1;
  if (_extSortKey === 'status') {
    var diff = extStatusRank(a.status) - extStatusRank(b.status);
    return diff ? sign * diff : extRowOrder(a, b);
  }
  return sign * extRowOrder(a, b);
}

(function () {
  var head = document.getElementById('ext-list-head');
  if (!head) return;
  var buttons = head.querySelectorAll('[data-ext-sort]');
  buttons.forEach(function (button) {
    button.addEventListener('click', function () {
      var key = button.getAttribute('data-ext-sort');
      _extSortDirection = key === _extSortKey && _extSortDirection === 'asc' ? 'desc' : 'asc';
      _extSortKey = key;
      buttons.forEach(function (item) {
        item.setAttribute('aria-pressed', String(item === button));
        item.setAttribute('data-direction', item === button ? _extSortDirection : '');
      });
      renderExtensionGrid(_extRows || []);
    });
  });
})();

/* ---- Tag filter ---
 * A template may carry `tags = ["media", "OCR"]`. The panel turns them into one row
 * of chips above the grid (.ext-tagbar): All, the selection, then the most
 * common tags and finally Untagged. More opens the entire catalog. One chip is pressed at a time; pressing the pressed tag
 * again returns to All.
 *
 * The selection is a mode plus a key rather than one string, so no tag a template
 * could spell can collide with the two fixed chips. */
var _extTagMode = 'all'; // 'all' | 'tag' | 'none'
var _extTagKey = '';

/** The row's tags, trimmed at both ends and deduplicated without regard to case.
 *  Whitespace INSIDE a tag is kept exactly as written, to match the backend: a
 *  panel that collapsed it would merge two tags the store keeps apart. `key` is
 *  what is compared, `label` is the first spelling seen and is only ever written
 *  with textContent. */
function extTagsOf(ext) {
  var raw = ext ? ext.tags : null;
  if (typeof raw === 'string') raw = [raw];
  if (!raw || typeof raw.forEach !== 'function') return [];
  var seen = Object.create(null);
  var out = [];
  raw.forEach(function (v) {
    if (v === null || v === undefined) return;
    var label = String(v).trim();
    if (!label) return;
    var key = label.toLowerCase();
    if (seen[key]) return;
    seen[key] = true;
    out.push({ key: key, label: label });
  });
  return out;
}

function extSearchTerms(needle) {
  return Array.from(new Set(String(needle || '').toLowerCase().match(/\S+/g) || []));
}

// Each term must match, but not necessarily in the same field. Keywords are
// search aliases only: they never become chips, card text or a sort key.
function extMatchesNeedle(ext, needle, tags) {
  var terms = Array.isArray(needle) ? needle : extSearchTerms(needle);
  if (!terms.length) return true;
  var facts = [ext.name, ext.status, extStatusLabel(ext.status), ext.target, ext.description]
    .concat(ext.needs || [], ext.keywords || []);
  (ext.targets || []).forEach(function (row) {
    facts.push(row && typeof row === 'object' ? row.target : row);
  });
  (tags || extTagsOf(ext)).forEach(function (tag) { facts.push(tag.key); });
  var text = facts.join('\n').toLowerCase();
  return terms.every(function (term) { return text.indexOf(term) >= 0; });
}

/** Does the row answer the pressed chip? */
function extMatchesTag(ext) {
  if (_extTagMode === 'all') return true;
  var tags = extTagsOf(ext);
  if (_extTagMode === 'none') return tags.length === 0;
  return tags.some(function (tag) { return tag.key === _extTagKey; });
}

/** The rows the grid is showing: the last frame, through the filter box AND the
 *  pressed chip. One function, so the cards and the batch keys cannot disagree:
 *  the painter calls it too, handing over the needle it has already read, and a
 *  caller with none lets it read the box itself. */
function extVisibleRows(needle) {
  if (needle === undefined) {
    var grid = document.getElementById('ext-grid');
    needle = grid ? gridSearchNeedle(grid) : '';
  }
  var terms = extSearchTerms(needle);
  return (_extRows || []).slice().sort(extRowOrder).filter(function (ext) {
    return extMatchesNeedle(ext, terms) && extMatchesTag(ext);
  });
}

/** What the batch keys may act on: only what is on screen. A card hidden by the
 *  filter box or by a chip is not counted, not inverted, and not sent with a verb;
 *  the component's prune drops its tick on the next repaint. */
function visibleExtensionNames() {
  return extVisibleRows().map(function (e) { return e.name; })
    .filter(function (n) { return !!n; });
}

/** Every tag in the frame, with how many rows it would leave under the current
 *  filter box. The SET of chips comes from all rows, so typing does not make chips
 *  come and go; the COUNT follows the box, so the number is what a press yields. */
function extTagCatalog(rows, needle) {
  var byKey = Object.create(null);
  var tags = [];
  var info = { tags: tags, byKey: byKey, hits: 0, untagged: 0, untaggedHits: 0 };
  var terms = extSearchTerms(needle);
  (rows || []).slice().sort(extRowOrder).forEach(function (ext) {
    var own = extTagsOf(ext);
    var match = extMatchesNeedle(ext, terms, own);
    if (match) info.hits++;
    if (!own.length) {
      info.untagged++;
      if (match) info.untaggedHits++;
      return;
    }
    own.forEach(function (tag) {
      var slot = byKey[tag.key];
      if (!slot) {
        slot = byKey[tag.key] = { key: tag.key, label: tag.label, total: 0, count: 0 };
        tags.push(slot);
      }
      slot.total++;
      if (match) slot.count++;
    });
  });
  tags.sort(function (a, b) { return b.total - a.total || a.key.localeCompare(b.key); });
  return info;
}

function extSelectTag(kind, key) {
  if (kind === 'all' || (kind === _extTagMode && (kind !== 'tag' || key === _extTagKey))) {
    _extTagMode = 'all';
    _extTagKey = '';
  } else {
    _extTagMode = kind;
    _extTagKey = kind === 'tag' ? key : '';
  }
  renderExtensionGrid(_extRows || []);
}

function extSearchInput() {
  return document.querySelector('.grid-search[data-grid-search-for="ext-grid"] input');
}

/** Drop the pressed chip and empty the filter box: the way out of a filter that
 *  matches nothing. The box is cleared through its own input event so whoever owns
 *  its state hears about it. */
function extClearFilters() {
  _extTagMode = 'all';
  _extTagKey = '';
  var input = extSearchInput();
  if (input) input.focus({ preventScroll: true });
  if (input && input.value.trim()) {
    input.value = '';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    return;
  }
  if (input) input.value = '';
  renderExtensionGrid(_extRows || []);
}

function extFocusChip(bar, chip) {
  var previous = bar.querySelector('[tabindex="0"]');
  if (previous && previous !== chip) previous.tabIndex = -1;
  chip.tabIndex = 0;
  if (document.activeElement !== chip) chip.focus({ preventScroll: true });
}

function extTagKeydown(event) {
  if (event.defaultPrevented || event.isComposing || event.keyCode === 229 ||
      event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  var bar = event.currentTarget;
  var chip = event.target;
  if (chip.parentNode !== bar) return;
  var next;
  switch (event.key) {
    case 'ArrowDown':
      if (chip !== bar._more) return;
      break;
    case 'ArrowLeft': next = chip.previousElementSibling; break;
    case 'ArrowRight': next = chip.nextElementSibling; break;
    case 'Home': next = bar.firstElementChild; break;
    case 'End': next = bar.lastElementChild; break;
    default: return;
  }
  event.preventDefault();
  event.stopPropagation();
  if (event.key === 'ArrowDown') openExtTagPopover(bar);
  else extFocusChip(bar, next || chip);
}

// A count update must not replace a focus target. Both surfaces use the same
// keys and only ever insert the author's spelling as text.
function extTagButton(bar, item, option) {
  var button = document.createElement('button');
  button.type = 'button';
  button.className = option ? 'ext-tag-option' : 'ext-tag-chip';
  button.setAttribute('data-ext-tag-kind', item.kind);
  if (item.kind === 'tag') button.setAttribute('data-ext-tag', item.key);
  var label = document.createElement('span');
  label.className = option ? 'ext-tag-label' : 'ext-tag-name';
  button.appendChild(label);
  var count = document.createElement('span');
  count.className = 'ext-tag-count';
  button.appendChild(count);
  button.addEventListener('click', function () {
    closeExtTagPopover(bar);
    extSelectTag(item.kind, item.key);
    extFocusChip(bar, bar._selected.chip);
  });
  return button;
}

function updateExtTagButton(button, item, count) {
  if (button.title !== item.label) {
    button.title = item.label;
    button.firstChild.textContent = item.label;
  }
  if (button.lastElementChild.textContent !== String(count)) button.lastElementChild.textContent = String(count);
  if (button.getAttribute('aria-pressed') !== String(item.pressed)) button.setAttribute('aria-pressed', String(item.pressed));
}

function extTagOrder(parent, nodes) {
  var next = parent.firstChild;
  nodes.forEach(function (node) {
    if (node !== next) parent.insertBefore(node, next || null);
    else next = next.nextElementSibling;
  });
  while (next) {
    var stale = next;
    next = next.nextElementSibling;
    parent.removeChild(stale);
  }
}

function closeExtTagPopover(bar, restore) {
  if (!bar || !bar._popup || bar._popup.hidden) return;
  bar._popup.hidden = true;
  bar._more.setAttribute('aria-expanded', 'false');
  if (bar._dismiss) bar._dismiss();
  if (restore) extFocusChip(bar, bar._more);
}

function positionExtTagPopover(bar) {
  var popup = bar._popup;
  if (!popup || popup.hidden) return;
  var anchor = bar._more.getBoundingClientRect();
  var viewport = window.visualViewport;
  var x = viewport ? viewport.offsetLeft : 0;
  var y = viewport ? viewport.offsetTop : 0;
  var width = viewport ? viewport.width : document.documentElement.clientWidth;
  var height = viewport ? viewport.height : window.innerHeight;
  if (!anchor.width || anchor.bottom < y || anchor.top > y + height) {
    closeExtTagPopover(bar, anchor.width > 0 && popup.contains(document.activeElement));
    return;
  }
  var below = y + height - anchor.bottom - 18;
  var above = anchor.top - y - 18;
  var up = below < 250 && above > below;
  popup.style.maxHeight = Math.max(0, up ? above : below) + 'px';
  popup.style.maxWidth = Math.max(0, width - 24) + 'px';
  var rect = popup.getBoundingClientRect();
  popup.style.left = Math.max(x + 12, Math.min(anchor.right - rect.width, x + width - 12 - rect.width)) + 'px';
  popup.style.top = (up ? anchor.top - 6 - rect.height : anchor.bottom + 6) + 'px';
}

function paintExtTagOptions(bar) {
  var popup = bar._popup;
  if (!popup || popup.hidden) return;
  var held = document.activeElement;
  var focused = bar._options.contains(held);
  var terms = extSearchTerms(bar._query);
  var buttons = [];
  bar._items.forEach(function (item) {
    var label = item.label.toLowerCase();
    if (!terms.every(function (term) { return label.indexOf(term) >= 0; })) return;
    var button = item.option || (item.option = extTagButton(bar, item, true));
    updateExtTagButton(button, item, item.count);
    buttons.push(button);
  });
  bar._search.placeholder = t('ext.tags.search');
  bar._search.setAttribute('aria-label', bar._search.placeholder);
  popup.setAttribute('aria-label', t('ext.tags.aria'));
  bar._empty.textContent = t('ext.tags.empty');
  extTagOrder(bar._options, buttons.length ? buttons : [bar._empty]);
  if (focused && document.activeElement !== held) {
    (buttons.indexOf(held) >= 0 ? held : bar._search).focus({ preventScroll: true });
  }
  positionExtTagPopover(bar);
}

function createExtTagPopover(bar) {
  var popup = bar._popup = document.createElement('div');
  popup.id = 'ext-tag-popover';
  popup.hidden = true;
  popup.setAttribute('role', 'dialog');
  var input = bar._search = document.createElement('input');
  input.id = 'ext-tag-search';
  input.type = 'search';
  input.autocomplete = 'off';
  input.setAttribute('aria-controls', 'ext-tag-options');
  var list = bar._options = document.createElement('div');
  list.id = 'ext-tag-options';
  bar._empty = document.createElement('div');
  bar._empty.className = 'ext-tag-empty';
  bar._empty.setAttribute('role', 'status');
  popup.appendChild(input);
  popup.appendChild(list);
  document.body.appendChild(popup);
  function search(event) {
    if (bar._composing || event.isComposing || input.value === bar._query) return;
    bar._query = input.value;
    list.scrollTop = 0;
    paintExtTagOptions(bar);
  }
  input.addEventListener('compositionstart', function () { bar._composing = true; });
  input.addEventListener('compositionend', function (event) { bar._composing = false; search(event); });
  input.addEventListener('input', search);
  popup.addEventListener('keydown', function (event) {
    if (bar._composing || event.isComposing || event.keyCode === 229 || event.defaultPrevented ||
        event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    var current = event.target;
    var first = list.firstChild !== bar._empty && list.firstChild;
    var next;
    switch (event.key) {
      case 'Escape': closeExtTagPopover(bar, true); break;
      case 'Enter':
        if (current !== input) return; // Native button activation.
        if (first) first.click();
        break;
      case 'ArrowDown': next = current === input ? first : current.nextElementSibling || input; break;
      case 'ArrowUp': next = current === input ? first && list.lastElementChild : current.previousElementSibling || input; break;
      case 'Home': case 'End':
        if (current === input) return;
        next = event.key === 'Home' ? first : list.lastElementChild;
        break;
      default: return;
    }
    event.preventDefault();
    event.stopPropagation();
    if (next) {
      next.focus({ preventScroll: true });
      if (next !== input) next.scrollIntoView({ block: 'nearest' });
    }
  });
}

function openExtTagPopover(bar) {
  var popup = bar._popup;
  if (!popup.hidden) return;
  bar._query = bar._search.value = '';
  bar._composing = false;
  popup.hidden = false;
  bar._more.setAttribute('aria-expanded', 'true');
  paintExtTagOptions(bar);
  if (popup.hidden) return;
  bar._options.scrollTop = 0;
  bar._search.focus({ preventScroll: true });
  function outside(event) {
    if (!popup.contains(event.target) && !bar._more.contains(event.target)) closeExtTagPopover(bar);
  }
  function reposition(event) {
    if (event.target !== bar._options) positionExtTagPopover(bar);
  }
  var events = ['pointerdown', 'focusin', 'click'];
  events.forEach(function (name) { document.addEventListener(name, outside, true); });
  window.addEventListener('scroll', reposition, true);
  if (window.visualViewport) {
    window.visualViewport.addEventListener('resize', reposition);
    window.visualViewport.addEventListener('scroll', reposition);
  }
  var observer = new MutationObserver(function () { closeExtTagPopover(bar, true); });
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-workspace-layout', 'data-workspace-tab'] });
  bar._dismiss = function () {
    events.forEach(function (name) { document.removeEventListener(name, outside, true); });
    window.removeEventListener('scroll', reposition, true);
    if (window.visualViewport) {
      window.visualViewport.removeEventListener('resize', reposition);
      window.visualViewport.removeEventListener('scroll', reposition);
    }
    observer.disconnect();
    bar._dismiss = null;
  };
}

// Measure with full-catalog counts, then keep these widths when the main
// search narrows the counts. Only a prefix plus the selection can fit.
function fitExtTagBar(bar) {
  var items = bar._items;
  var more = bar._more;
  var held = document.activeElement;
  var inBar = bar.contains(held);
  var css = typeof getComputedStyle === 'function' && getComputedStyle(bar);
  var room = css ? bar.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight) : Infinity;
  if (room <= 0) {
    closeExtTagPopover(bar);
    return; // Hidden behind Archive. ResizeObserver retries on reveal.
  }
  var gap = parseFloat(css.columnGap) || 0;
  var required = bar._selected === items[0] ? 1 : 2;
  // Even compact chips have 16px of padding plus two borders.
  var limit = Math.ceil(room / (18 + gap)) + 1;
  var candidates = items.slice(0, limit);
  if (candidates.indexOf(bar._selected) < 0) candidates.push(bar._selected);
  var nodes = candidates.map(function (item) {
    var chip = item.chip || (item.chip = extTagButton(bar, item, false));
    if (css) {
      chip.style.flexShrink = '0'; // Never measure the selection squeezed by the entire candidate row.
      chip.style.width = '';
      chip.style.paddingInline = '';
      chip.lastElementChild.hidden = false;
    }
    updateExtTagButton(chip, item, item.total);
    return chip;
  });
  var moreLabel = t('ext.tags.more') + ' ';
  more.textContent = moreLabel + (items.length - required);
  if (css) nodes.push(more);
  extTagOrder(bar, nodes);
  var full = gap * (items.length - 1);
  var pinned = 0;
  // Computed border-box widths, unlike viewport rectangles, are in the same
  // local CSS pixels as the bar's padding and gap even under a zoomed parent.
  candidates.forEach(function (item) {
    item.width = css ? parseFloat(getComputedStyle(item.chip).width) : 0;
    full += item.width;
    if (item.pressed || item === items[0]) pinned += item.width;
  });
  var overflow = items.length > required && (items.length > candidates.length || full > room);
  var budget = room - (required - 1) * gap - (overflow ? parseFloat(getComputedStyle(more).width) + gap : 0);
  var spare = budget - pinned;
  var visible = candidates.filter(function (item) {
    if (item === items[0] || item.pressed || !overflow) return true;
    spare -= item.width + gap;
    return spare >= 0;
  });
  nodes = visible.map(function (item) {
    var chip = item.chip;
    if (css) {
      chip.style.flexShrink = '';
      var width = Math.min(item.width, budget);
      if (pinned > budget && required === 2) {
        var other = pinned - width;
        width = Math.min(width, budget - Math.min(other, budget / 2));
      }
      chip.style.width = Math.max(0, width) + 'px';
      if (width < 58 && width < item.width) {
        chip.style.paddingInline = '3px';
        chip.lastElementChild.hidden = true;
      }
    }
    updateExtTagButton(chip, item, item.count);
    return chip;
  });
  if (overflow) {
    more.textContent = moreLabel + (items.length - visible.length);
    nodes.push(more);
    if (!bar._popup) createExtTagPopover(bar);
  } else if (bar._popup && !bar._popup.hidden) {
    inBar = inBar || bar._popup.contains(held);
    closeExtTagPopover(bar);
  }
  extTagOrder(bar, nodes);
  var stop = inBar && bar.contains(held) ? held : bar._selected.chip;
  nodes.forEach(function (node) { node.tabIndex = node === stop ? 0 : -1; });
  if (inBar) extFocusChip(bar, stop);
  positionExtTagPopover(bar);
}

function createExtTagBar() {
  var bar = document.createElement('div');
  bar.className = 'ext-tagbar';
  bar.id = 'ext-tagbar';
  bar.setAttribute('role', 'toolbar');
  bar.setAttribute('data-i18n-aria', 'ext.tags.aria');
  bar.addEventListener('keydown', extTagKeydown);
  var more = bar._more = document.createElement('button');
  more.type = 'button';
  more.id = 'ext-tag-more';
  more.className = 'ext-tag-chip';
  more.setAttribute('data-ext-tag-kind', 'more');
  more.setAttribute('aria-haspopup', 'dialog');
  more.setAttribute('aria-expanded', 'false');
  more.setAttribute('aria-controls', 'ext-tag-popover');
  more.addEventListener('click', function () {
    extFocusChip(bar, more);
    if (bar._popup.hidden) openExtTagPopover(bar);
    else closeExtTagPopover(bar, true);
  });
  var frame, observer, lastWidth;
  function schedule() {
    if (frame) return;
    frame = requestAnimationFrame(function () {
      frame = 0;
      fitExtTagBar(bar);
    });
  }
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(function (entries) {
      var width = entries[0].contentRect.width;
      if (width !== lastWidth) schedule();
      lastWidth = width;
    });
    observer.observe(bar);
  }
  if (window.addEventListener) window.addEventListener('resize', schedule);
  if (document.fonts) document.fonts.addEventListener('loadingdone', schedule);
  bar._destroy = function () {
    closeExtTagPopover(bar);
    if (bar._popup) document.body.removeChild(bar._popup);
    if (observer) observer.disconnect();
    if (frame) cancelAnimationFrame(frame);
    if (window.removeEventListener) window.removeEventListener('resize', schedule);
    if (document.fonts) document.fonts.removeEventListener('loadingdone', schedule);
  };
  return bar;
}

function paintExtTagBar(grid, needle) {
  var info = extTagCatalog(_extRows, needle);
  if (!info.tags.length || (_extTagMode === 'tag' && !info.byKey[_extTagKey]) ||
      (_extTagMode === 'none' && !info.untagged)) {
    _extTagMode = 'all';
    _extTagKey = '';
  }
  var bar = document.getElementById('ext-tagbar');
  if (!info.tags.length) {
    if (!bar) return;
    if (bar.contains(document.activeElement) || (bar._popup && bar._popup.contains(document.activeElement))) {
      var input = extSearchInput();
      if (input) input.focus({ preventScroll: true });
    }
    bar._destroy();
    bar.parentNode.removeChild(bar);
    return;
  }
  if (!bar) bar = createExtTagBar();
  var before = document.getElementById('ext-list-head') || grid;
  if (grid.parentNode && (bar.parentNode !== grid.parentNode || bar.nextElementSibling !== before)) {
    grid.parentNode.insertBefore(bar, before);
  }
  var items = [{ kind: 'all', key: '', label: t('ext.tags.all'), count: info.hits, total: _extRows.length }];
  info.tags.forEach(function (tag) {
    tag.kind = 'tag';
    items.push(tag);
  });
  if (info.untagged) {
    items.push({ kind: 'none', key: '', label: t('ext.tags.untagged'), count: info.untaggedHits, total: info.untagged });
  }
  var aria = t('ext.tags.aria');
  var previous = bar._byId || Object.create(null);
  var changed = !bar._items || items.length !== bar._items.length || aria !== bar._aria;
  var counts = false;
  bar._byId = Object.create(null);
  items.forEach(function (item, index) {
    var id = item.kind + ':' + item.key;
    var old = previous[id];
    bar._byId[id] = item;
    item.pressed = item.kind === _extTagMode && item.key === _extTagKey;
    if (item.pressed) bar._selected = item;
    if (!old) {
      changed = true;
      return;
    }
    item.chip = old.chip;
    item.option = old.option;
    if (old !== bar._items[index] || old.label !== item.label || old.total !== item.total || old.pressed !== item.pressed) changed = true;
    if (old.count !== item.count) {
      counts = true;
      if (item.chip) updateExtTagButton(item.chip, item, item.count);
    }
  });
  bar._items = items;
  if (changed) {
    bar._aria = aria;
    bar.setAttribute('aria-label', aria);
    fitExtTagBar(bar);
  }
  if (changed || counts) paintExtTagOptions(bar);
}

function extRowByName(name) {
  var rows = _extRows || [];
  for (var i = 0; i < rows.length; i++) {
    if (rows[i] && rows[i].name === name) return rows[i];
  }
  return null;
}

/* THE FOUR VERBS THAT ARE NOT THE SHARED COMPONENT'S: stop, start, enable,
 * disable.
 *
 * THEY ARE BUILT HERE RATHER THAN IN index.html because the markup file has a size
 * budget (index.html is a shell; the columns bring their own parts) and because
 * these four words are this plate's vocabulary — batch-bar.js is shared with two
 * other columns that have no use for them, so it must not learn them.
 *
 * THEY ARE ONE DROPDOWN, NOT FOUR KEYS. Four wordless glyphs were the widest thing
 * on this bar in the state that matters — a selection makes export, delete and all
 * four appear at once, and on a narrow column that strip ran off the end. Worse,
 * disable and enable were a circled slash and a circled tick that at 14px read as
 * the same dot twice: a key nobody can name is a key nobody presses. A menu item
 * carries its WORD, which is the part that was missing, and the whole vocabulary
 * costs one key.
 *
 * STOP AND DISABLE ARE NOT THE SAME KEY, and the tooltips plus the words are where
 * that is learned: stop is "not now" (the next ask undoes it, a restart forgets it),
 * disable is "not here" (a file, and it covers every later process). Both are
 * offered because a batch of five extensions is exactly when the difference
 * matters — stopping them to free the box is not the same intent as parking them.
 *
 * THE ORDER IS THE LIKELY INTENT: stop, start, disable, enable — the two runtime
 * verbs first, the two file verbs after them.
 */
var EXT_BATCH_VERBS = [
  { id: 'ext-batch-stop', verb: 'stop', key: 'ext.batch.stopTitle', title: t('ext.batch.stopTitle'),
    labelKey: 'ext.batch.stop', label: t('ext.batch.stop'),
    svg: '<rect x="3.5" y="3.5" width="9" height="9" rx="1.5" fill="currentColor"/>' },
  { id: 'ext-batch-start', verb: 'retry', key: 'ext.batch.startTitle', title: t('ext.batch.startTitle'),
    labelKey: 'ext.batch.start', label: t('ext.batch.start'),
    svg: '<path d="M5 3.2l8 4.8-8 4.8z" fill="currentColor"/>' },
  { id: 'ext-batch-disable', verb: 'disable', key: 'ext.batch.disableTitle', title: t('ext.batch.disableTitle'),
    labelKey: 'ext.status.disable', label: t('ext.status.disable'),
    svg: '<circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-width="1.6"/>' +
      '<path d="M5.2 5.2l5.6 5.6" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>' },
  { id: 'ext-batch-enable', verb: 'enable', key: 'ext.batch.enableTitle', title: t('ext.batch.enableTitle'),
    labelKey: 'ext.status.enable', label: t('ext.status.enable'),
    svg: '<circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-width="1.6"/>' +
      '<path d="M4.6 8.2l2.2 2.2 4.6-4.8" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>' }
];

/* Built once, on the first paint, immediately LEFT of the delete key — the bar's
   rightmost keys are fixed and new keys grow leftwards, so the pointer's path to
   delete never moves. Idempotent: a repaint that ran this twice would stack two
   menus on one bar. */
function closeExtBatchMenu() {
  var m = document.getElementById('ext-batch-menu');
  var k = document.getElementById('ext-batch-verbs');
  if (m) m.hidden = true;
  if (k) k.setAttribute('aria-expanded', 'false');
}

function ensureExtBatchVerbKeys() {
  var anchor = document.getElementById('ext-batch-delete');
  if (!anchor || !anchor.parentNode) return;
  if (document.getElementById('ext-batch-verbs')) return;
  var bar = anchor.parentNode;

  var wrap = document.createElement('div');
  wrap.className = 'ext-verb-menu-wrap';
  wrap.id = 'ext-batch-verbs-wrap';
  wrap.hidden = true;

  var key = document.createElement('button');
  key.type = 'button';
  key.className = 'ext-key';
  key.id = 'ext-batch-verbs';
  key.setAttribute('aria-haspopup', 'menu');
  key.setAttribute('aria-expanded', 'false');
  key.title = t('ext.batch.actionsTitle');
  key.setAttribute('aria-label', t('ext.batch.actionsTitle'));
  /* Both attributes so a language switch re-translates the key: the catalog's own
     pass walks data-i18n-* markers, and a key built by script has no other way to
     be found. */
  key.setAttribute('data-i18n-title', 'ext.batch.actionsTitle');
  key.setAttribute('data-i18n-aria', 'ext.batch.actionsTitle');
  key.innerHTML = '<span data-i18n="ext.batch.actions">' + escapeHtml(t('ext.batch.actions')) + '</span>' +
    '<svg viewBox="0 0 12 8" width="10" height="10" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 2l5 4 5-4"/></svg>';

  var menu = document.createElement('div');
  menu.className = 'nethub-open-menu ext-verb-menu';
  menu.id = 'ext-batch-menu';
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', t('ext.batch.actionsTitle'));
  menu.setAttribute('data-i18n-aria', 'ext.batch.actionsTitle');
  menu.hidden = true;

  EXT_BATCH_VERBS.forEach(function (def) {
    var item = document.createElement('button');
    item.type = 'button';
    item.className = 'nethub-menu-item';
    item.id = def.id;
    item.setAttribute('role', 'menuitem');
    item.title = def.title;
    item.setAttribute('aria-label', def.title);
    item.setAttribute('data-i18n-title', def.key);
    item.setAttribute('data-i18n-aria', def.key);
    var label = document.createElement('span');
    label.textContent = def.label;
    label.setAttribute('data-i18n', def.labelKey);
    item.innerHTML = '<svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">' + def.svg + '</svg>';
    item.appendChild(label);
    item.addEventListener('click', function (e) {
      e.stopPropagation();
      var names = _extBatch.selected();
      if (!names.length) return;
      closeExtBatchMenu();
      /* THE ITEM STAYS PRESSED UNTIL THE REQUESTS LAND, which is the receipt: the
         reconciler repaints the grid and the item comes back enabled. Pressing it
         twice while the first batch is in flight would queue a second walk. */
      item.disabled = true;
      extBatchVerb(names, def.verb).then(function () { item.disabled = false; });
    });
    menu.appendChild(item);
  });

  wrap.appendChild(key);
  wrap.appendChild(menu);
  bar.insertBefore(wrap, anchor);

  key.addEventListener('click', function (e) {
    e.preventDefault();
    e.stopPropagation();
    menu.hidden = !menu.hidden;
    key.setAttribute('aria-expanded', String(!menu.hidden));
  });
  menu.addEventListener('click', function (e) { e.stopPropagation(); });
  document.addEventListener('click', function (e) {
    if (menu.hidden) return;
    if (e.target && e.target.closest &&
        (e.target.closest('#ext-batch-menu') || e.target.closest('#ext-batch-verbs'))) return;
    closeExtBatchMenu();
  });
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && !menu.hidden) closeExtBatchMenu();
  });
}

function renderExtensionGrid(rows) {
  _extRows = rows || [];
  saveExtensionRows(_extRows);
  ensureExtBatchVerbKeys();
  var grid = document.getElementById('ext-grid');
  if (!grid) return;
  if (_extRows.length) {
    ensureGridSearch(grid, '_extFilter', 'ext.search.placeholder', t('ext.search.placeholder'), function () {
      renderExtensionGrid(_extRows || []);
    });
    var box = document.querySelector('.grid-search[data-grid-search-for="ext-grid"]');
    var headActions = document.getElementById('ext-head-actions');
    if (box && headActions && box.parentElement !== headActions) {
      headActions.insertBefore(box, headActions.firstChild);
    }
    if (box) box.classList.add('grid-search-inhead');
  }
  var extNeedle = gridSearchNeedle(grid);
  /* The chip row is painted BEFORE the list is cut: painting it is also what drops a
     pressed chip whose tag is no longer in the frame, and the cut below has to read
     the selection after that. The two filters stack: the box narrows, the chip
     narrows again. */
  var head = document.getElementById('ext-list-head');
  if (head && grid.parentNode && head.nextElementSibling !== grid) grid.parentNode.insertBefore(head, grid);
  paintExtTagBar(grid, extNeedle);
  var list = extVisibleRows(extNeedle);
  var listView = grid.getAttribute('data-ext-view') === 'list';
  if (head) head.hidden = !listView || !list.length;
  if (listView) list.sort(extListOrder);
  /* The column is permanent in the markup (.ext-on is on the frame from the
     start), so an empty list is laid out exactly like a full one and the empty
     state is where the first extension is created from — a panel that
     disappeared when empty was a panel the author could not open to author
     with. */
  /* REBUILT ONLY WHERE IT CHANGED, and that is the whole difference between a panel
   * that breathes and one that flinches.
   *
   * The frame carries the whole list, and this used to answer every frame by emptying
   * the grid and building all the cards again. That threw away the node the reader was
   * touching — the switch they had just pressed, its focus, its hover — and,
   * because the cards are laid out by the scroll container itself, it emptied a
   * scrolled column for the instant it took to rebuild, which snaps the scroll back to
   * the top. Every status transition of any extension moved the whole panel.
   *
   * So a card is memoised by name and rebuilt only when its own row differs from the
   * one it was drawn from; the rest are moved into place, which keeps the node. The
   * signature is the row as the panel receives it: if nothing that is on the card
   * changed, nothing about the card changes. */
  /* A rebuilt card is a new node, and a new node has no focus. The one card that
     changes while the reader is on it is the one they just acted on, so the element
     they are holding is the thing to carry across: its identity inside the card
     (tick, switch, run key, gear) survives the rebuild, its node does not. */
  var held = document.activeElement;
  var heldIn = held && grid.contains(held) ? held.className : '';
  var restoreCardFocus;
  var draw = {};
  var prev = null;
  list.forEach(function (ext) {
    var name = ext.name || '';
    var sig = JSON.stringify(ext);
    var node = _extCards[name];
    if (!node || node._extSig !== sig) {
      var rebuilt = renderExtensionCard(ext);
      if (heldIn && node && node.contains(held)) {
        restoreCardFocus = rebuilt.querySelector('.' + heldIn.split(' ')[0]);
      }
      /* The new node takes the old one's place, or the old one stays on the plate
         beside it and the reader sees the card twice. */
      if (node && node.parentNode) node.parentNode.replaceChild(rebuilt, node);
      node = rebuilt;
      node._extSig = sig;
      _extCards[name] = node;
    }
    /* insertBefore, not appendChild: an append moves the node to the end whether or
       not it is already where it belongs, and a move can drop the focus the reader
       left on it. */
    var want = prev ? prev.nextSibling : grid.firstChild;
    if (node !== want) grid.insertBefore(node, want);
    prev = node;
    draw[name] = true;
  });
  /* WHAT THE FRAME NO LONGER NAMES IS GONE — a deleted extension, or one the
     filter box no longer matches. Both were removals the wipe used to do for free. */
  Object.keys(_extCards).forEach(function (name) {
    if (draw[name]) return;
    var stale = _extCards[name];
    if (stale && stale.parentNode) stale.parentNode.removeChild(stale);
    delete _extCards[name];
  });
  /* THE PLATE'S WORDS ARE ITS EMPTY STATE, so they go the moment a card exists —
     the same rule the archive applies to its own sentence. The element stays in
     the DOM (it is part of the plate) and is toggled, never re-created: a node
     that came and went would be another thing the next render has to know about. */
  var inscription = document.getElementById('ext-inscription');
  /* Keyed on the FRAME, not on what was drawn: a filter that matches nothing has
     its own line to say so, and the watermark behind that line would be text
     behind text. Only a list that is really empty lets the inscription speak. */
  if (inscription) inscription.hidden = _extRows.length > 0;
  /* Two empties, and they are not the same statement: no extensions at all (the
     bare slot, the plate's inscription speaks), and extensions that the filter
     hides (a line saying so, with the key that clears the filter). The slot is
     swapped when the kind changes and its words are refreshed in place, so a
     language switch repaints them without a new node. */
  var filteredOut = _extRows.length > 0 && list.length === 0;
  var empty = grid.querySelector('.ext-empty');
  if (empty && (list.length > 0 || empty.classList.contains('ext-filter-empty') !== filteredOut)) {
    if (empty.parentNode) empty.parentNode.removeChild(empty);
    empty = null;
  }
  if (list.length === 0) {
    if (!empty) {
      grid.appendChild(filteredOut ? renderExtensionFilterEmpty() : renderExtensionEmpty());
    } else if (filteredOut) {
      var emptyText = empty.querySelector('.ext-filter-empty-text');
      if (emptyText) emptyText.textContent = t('ext.filter.empty');
      var emptyClear = empty.querySelector('.ext-filter-clear');
      if (emptyClear) emptyClear.textContent = t('ext.filter.clear');
    }
  }
  if (heldIn && document.activeElement !== held && document.activeElement === document.body) {
    var target = restoreCardFocus || (grid.contains(held) ? held : extSearchInput());
    if (target) target.focus({ preventScroll: true });
  }
  _extBatch.syncCards(true);
  _extBatch.update();
  /* The count above the grid updates with the list: whether empty or populated,
     the readout is permanent. */
  paintExtensionStat(list.length, !!extNeedle || _extTagMode !== 'all');
  /* The cards are live: a frame that arrives while one is open is what it was
     opened to watch, so every open card repaints from the row that just changed. */
  extRepaintWindows();
}

/* The empty state carries NO copy any more, and that is deliberate.
 *
 * The panel's words are printed on the plate itself (see #ext-inscription in
 * index.html): a watermark under the grid that is there at zero extensions and at
 * fifty. Copy that lives in the empty state can only exist while the list is empty,
 * which is what made the column one height before the first card and another after —
 * and a slogan that appears and vanishes with the data reads as a rendering glitch
 * rather than as the surface's own inscription.
 *
 * So this function is down to keeping the flow's shape: the grid keeps its place, and
 * the inscription behind it never moves. Nothing is added, so nothing changes height.
 */
/* The one exception is a FILTERED empty: rows exist and the filter box or a tag
 * chip hides them all. That is not the plate's empty state, it is the filter's, so
 * it says so and offers the way out (.ext-filter-empty, .ext-filter-clear). */
function renderExtensionFilterEmpty() {
  var slot = renderExtensionEmpty();
  slot.className += ' ext-filter-empty';
  var msg = document.createElement('span');
  msg.className = 'ext-filter-empty-text';
  msg.setAttribute('data-i18n', 'ext.filter.empty');
  msg.textContent = t('ext.filter.empty');
  var clear = document.createElement('button');
  clear.type = 'button';
  clear.className = 'ext-filter-clear';
  clear.setAttribute('data-i18n', 'ext.filter.clear');
  clear.textContent = t('ext.filter.clear');
  clear.addEventListener('click', function (e) {
    e.stopPropagation();
    extClearFilters();
  });
  slot.appendChild(msg);
  slot.appendChild(clear);
  return slot;
}

/* The plate's own empty: the bare slot, no copy, no parameters. */
function renderExtensionEmpty() {
  var slot = document.createElement('div');
  slot.className = 'ext-empty';
  return slot;
}

/* The column's count, painted on the header trigger.
 *
 * It used to be a line of its own above the cards, labelled "Extensions:" — under a
 * header that already said "Extensions", which is the same word twice, one row apart.
 * On the header the number belongs to the title instead, and the body is left to the
 * cards. The archive's own count rides its header the same way.
 *
 * It does NOT hide at zero, and that is the difference from the archive: an empty
 * archive has nothing to say, while "no extensions yet" is exactly what an author
 * needs to see before creating the first one.
 *
 * The capacity bar beside it is pure CSS: `html[data-theme="cyberpunk"]` lays it out
 * and every other theme leaves it `display: none`. The theme also renames the column
 * to 义体容量 through the catalog, so the same number reads as a capacity there — no
 * branch here knows which theme is active.
 */
function paintExtensionStat(visible, filtered) {
  var badge = document.getElementById('ext-count');
  if (!badge) return;
  var total = _extRows.length;
  var text = filtered ? visible + '/' + total : String(total);
  var label = t('ext.filter.results', { visible: visible, total: total });
  if (badge.title === label && badge.textContent === text) return;
  badge.setAttribute('role', 'status');
  badge.setAttribute('aria-live', 'polite');
  badge.setAttribute('aria-atomic', 'true');
  badge.setAttribute('aria-label', label);
  badge.title = label;
  badge.textContent = text;
}

function renderExtensionCard(ext) {
  var tile = document.createElement('div');
  var lamp = extLampClass(ext.status);
  /* ONE KEY, TWO MEANINGS, NEVER BOTH. A card that is running offers Stop; a card
     that is down offers the way up (Start / Retry). The slot is the same so the
     button does not move under the pointer, and which glyph is there *is* the
     action that applies — a single "toggle" glyph would make the reader guess
     which way it goes.

     STOP IS RUNTIME, NOT THE PACKAGE'S. It closes what is running and tells the
     reconciler not to bring it back, which is the one thing Release could not say
     for a resident extension: that walk brings it up again. Parking it (the enable
     switch) is a bigger statement — it also keeps it down after a restart — so the
     two are separate keys rather than one. */
  var selected = _extBatch.has(ext.name);
  tile.className = 'conn-tile entry-card ext-card' + (selected ? ' batch-selected' : '');
  tile.setAttribute('data-ext-name', ext.name || '');
  tile.setAttribute('data-ext-status', ext.status || '');
  var name = ext.name || '';
  /* One line under the name. The full text rides the title; the cut is CSS's. */
  var desc = (ext.description === null || ext.description === undefined)
    ? '' : String(ext.description).trim();
  var running = ext.status === 'available' || (ext.instances > 0);
  var stopped = !!ext.stopped;
  var failure = ext.status === 'unavailable' && !stopped && ext.enabled !== false && ext.failure && ext.failure.reason;
  var runBtn = '';
  if (ext.enabled === false) {
    /* A parked extension has no runtime to act on: the only way up is the switch,
       and offering Stop here would be a key that cannot do anything. */
    runBtn = '';
  } else if (running && !stopped) {
    var stopTitle = t('ext.stop.title');
    runBtn = '<button type="button" class="ext-retry-btn ext-run-btn" data-ext-act="stop" title="' +
      escapeHtml(stopTitle) + '" aria-label="' + escapeHtml(stopTitle) + '">' + SVG_EXT_STOP + '</button>';
  } else {
    var upTitle = failure ? t('ext.retry.title') : (ext.status === 'idle' && !stopped ? t('ext.use.title') : t('ext.start.title'));
    runBtn = '<button type="button" class="ext-retry-btn ext-run-btn" data-ext-act="start" title="' +
      escapeHtml(upTitle) + '" aria-label="' + escapeHtml(upTitle) + '">' + (failure ? SVG_EXT_RETRY : SVG_EXT_RUN) + '</button>';
  }
  /* THE SWITCH, ON THE CARD, because it is the one decision that is not about this
     run: enabled=false is a file, it covers every host and every later process, and
     it is the answer a person gives when they mean "not here". It used to live only
     inside the status window, which meant two clicks to say one word about a card
     the person was already looking at.

     A CHECKBOX, NOT A GLYPH BUTTON: it has two states and both are visible, which is
     what a switch is for — the run/stop key next to it cannot show "off" because off
     is the absence of a run. */
  var enabledBox = ext.enabled === false
    ? '<input type="checkbox" class="ext-card-switch"' +
      ' title="' + escapeHtml(t('ext.card.enableTitle', { name: name })) + '"' +
      ' aria-label="' + escapeHtml(t('ext.card.enableTitle', { name: name })) + '">'
    : '<input type="checkbox" class="ext-card-switch" checked' +
      ' title="' + escapeHtml(t('ext.card.disableTitle', { name: name })) + '"' +
      ' aria-label="' + escapeHtml(t('ext.card.disableTitle', { name: name })) + '">';
  /* The gear opens the configuration, the way the host cards' own gear does: the
     card is the readout, and the one thing a human reaches for by hand is filed
     behind the key that means "settings". */
  var gearBtn = '<button type="button" class="conn-edit-btn" title="' + escapeHtml(t('conn.aria.editProfile')) +
    '" aria-label="' + escapeHtml(t('conn.aria.editProfile')) + '">' + SVG_CONN_EDIT + '</button>';
  /* COUNTS, NOT CONTENT. A template that names eight hosts with three tunnels
     each would push every other card off the panel; what a reader needs at this
     level is "how much is behind this one", and the window behind the card is
     where the list itself lives. */
  var hostCount = ext.host_count !== undefined ? ext.host_count :
    (ext.targets && ext.targets.length ? ext.targets.length : (ext.target ? 1 : 0));
  var fwdCount = ext.forward_count !== undefined ? ext.forward_count : (ext.forwards || []).length;
  if (ext.forward_count === undefined) {
    (ext.targets || []).forEach(function (row) { fwdCount += (row.forwards || []).length; });
  }
  var scope = [];
  if (hostCount > 0) scope.push(tCount('ext.card.hosts.one', 'ext.card.hosts.other', { count: hostCount }));
  if (fwdCount > 0) scope.push(tCount('ext.card.forwards.one', 'ext.card.forwards.other', { count: fwdCount }));
  var needs = ext.needs && ext.needs.length ? t('ext.card.needs', { names: ext.needs.join(', ') }) : '';
  var detail = failure || needs || scope.join(' · ');
  var meta = '<span class="node-status ' + lamp + '">' + escapeHtml(extStatusLabel(ext.status)) + '</span>';
  if (detail) {
    var kind = failure ? 'ext-fail' : (needs ? 'ext-needs' : 'ext-scope');
    var title = failure ? t('ext.fail.title', { stage: ext.failure.stage || '' }) + '\n' + detail : detail;
    meta += '<span class="node-sep" aria-hidden="true">·</span>' +
      '<span class="ext-card-detail ' + kind + '" title="' + escapeHtml(title) + '">' + escapeHtml(detail) + '</span>';
  }
  tile.innerHTML =
    '<div class="entry-card-inner">' +
    /* The tick target. A real checkbox, the same choice the archive's rows make and
       for the same reason: the card body already means "open", so the tick needs an
       element of its own rather than a mode that reinterprets the body. */
    '<input type="checkbox" class="ext-card-tick"' + (selected ? ' checked' : '') +
      ' title="' + escapeHtml(t('nethub.batch.selectOne', { name: name })) + '"' +
      ' aria-label="' + escapeHtml(t('nethub.batch.selectOne', { name: name })) + '">' +
    '<span class="node-lamp ' + lamp + '" aria-hidden="true"></span>' +
    '<div class="entry-card-main">' +
    '<div class="conn-nm-row">' +
    '<span class="conn-nm-cluster">' +
    '<span class="conn-nm">' + escapeHtml(name) + '</span>' +
    '</span>' +
    runBtn +
    gearBtn +
    '</div>' +
    /* Empty on purpose: the description is the author's text and is written with
       textContent once the markup exists. */
    '<div class="ext-card-desc"></div>' +
    /* THE SWITCH RIDES THE STATUS LINE, at its far right. It is a second reading of the
       same question the word beside it answers (is this extension doing anything here),
       so the two belong on one line: on a row of its own it floated under the gear and
       read as a third key. */
    '<div class="node-meta">' + meta + enabledBox + '</div>' +
    '</div>' +
    '</div>';
  // Give the status window its own keyboard target, separate from the controls.
  var opener = tile.querySelector('.conn-nm');
  if (opener) {
    opener.title = name;
    opener.tabIndex = 0;
    opener.setAttribute('role', 'button');
    opener.setAttribute('aria-label', name + ' · ' + t('ext.tip.status'));
    opener.addEventListener('click', function () { openExtensionWindow(name, null); });
    opener.addEventListener('keydown', function (e) {
      if (e.key !== 'Enter' && e.key !== ' ') return;
      e.preventDefault();
      e.stopPropagation();
      if (!e.repeat) opener.click();
    });
  }
  var descEl = tile.querySelector('.ext-card-desc');
  if (descEl) {
    if (!desc) {
      desc = extTagsOf(ext).map(function (tag) { return tag.label; }).join(' · ');
      if (desc) descEl.classList.add('is-tag-fallback');
    }
    descEl.textContent = desc;
    descEl.title = desc;
  }
  var inner = tile.querySelector('.entry-card-inner');
  if (inner) {
    /* The card OPENS. It used to branch on the component's mode flag, which this
       column always answers true to — it runs alwaysOn — so every click ticked and
       the card could only ever be selected, never opened. That branch was written
       when this plate had a selection MODE; when the mode went away the check became
       a constant and the open path below it became dead code.
     *
     * So the tick has its own target, exactly as the archive's rows do: a checkbox
     * on the card. Two targets, two meanings, no mode to consult. */
    inner.title = t('ext.tip.status');
    inner.addEventListener('click', function (e) {
      if (e.defaultPrevented || e.target.closest('button, input, label, a, [role="button"]')) return;
      /* A status card is a readout, not a terminal the click is aiming at: it opens
         centred, in the cascade, wherever the pointer happened to be. */
      openExtensionWindow(name, null);
    });
  }
  var tick = tile.querySelector('.ext-card-tick');
  if (tick) tick.addEventListener('click', function (e) {
    e.stopPropagation();
    _extBatch.toggleSelection(name, tile);
  });
  var btn = tile.querySelector('.ext-retry-btn');
  if (btn) {
    btn.addEventListener('click', function (e) {
      e.stopPropagation();
      if (btn.getAttribute('data-ext-act') === 'stop') stopExtension(name, btn);
      else retryExtension(name, btn);
    });
  }
  var sw = tile.querySelector('.ext-card-switch');
  if (sw) {
    sw.addEventListener('click', function (e) { e.stopPropagation(); });
    sw.addEventListener('change', function (e) {
      e.stopPropagation();
      sw.disabled = true;
      setExtensionEnabled(name, sw.checked, sw).then(function () {
        /* On success the reconciler's next frame repaints the card with the new
           state; the box is re-enabled by that repaint, not here — a box that
           flipped back to its old tick before the frame arrived would look like a
           refusal that had not happened. On failure the catch restores it. */
      }, function () {
        sw.disabled = false;
        sw.checked = !sw.checked;
      });
    });
  }
  var gear = tile.querySelector('.conn-edit-btn');
  if (gear) {
    gear.addEventListener('click', function (e) {
      e.stopPropagation();
      openExtensionDialog(name);
    });
  }
  return tile;
}

/* Bring an extension down now, and keep it down until something asks for it again.
   Runtime only: a restart forgets it, and it is not the enable switch — parking also
   keeps it down tomorrow, which is a different statement. */
function stopExtension(name, btn) {
  if (!name) return;
  if (btn) btn.disabled = true;
  fetch(apiPath('/api/extensions/') + encodeURIComponent(name) + '/stop', { method: 'POST' })
    .then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok || j.ok === false) throw new Error(j.error || r.status);
      });
    })
    .catch(function (err) {
      if (btn) btn.disabled = false;
      showCopyToast(t('ext.toast.stopFailed', { msg: String((err && err.message) || err) }));
    });
}

/* Ask the reconciler to try again now. The human's nudge is the same call the
   agent's extension(action=retry) makes, so the two cannot drift apart in what
   they are allowed to do. The card stays pressed until the next frame lands;
   the repaint is the receipt. */
function retryExtension(name, btn) {
  if (!name) return;
  if (btn) btn.disabled = true;
  fetch(apiPath('/api/extensions/') + encodeURIComponent(name) + '/retry', { method: 'POST' })
    .then(function (r) {
      if (!r.ok) {
        return r.json().catch(function () { return {}; }).then(function (j) {
          throw new Error(j.error || r.status);
        });
      }
    })
    .catch(function (err) {
      if (btn) btn.disabled = false;
      showCopyToast(t('ext.toast.retryFailed', { msg: String((err && err.message) || err) }));
    });
}

/* ---- Batch selection ---
 * The extension plate keeps the SAME selection engine as the hosts column
 * (batch-bar.js) but wears it differently: flat keys on the header bar instead of
 * the hosts column's mode-switched row.
 *
 * The difference is not styling. A host card's click CONNECTS, so the column
 * needs a switch that turns that click into a tick — hence the big list-checks
 * key. An extension card's click opens a status window, which is not something a
 * batch needs, so there is no mode to enter: every card is tickable, the keys
 * that act on a selection simply appear when there is one, and `alwaysOn` tells
 * the shared component to skip the switch and keep the mode on.
 *
 * The verbs the shared component calls are open / export / delete; only export
 * and delete are surfaced as keys here. Opening several status windows at once
 * was a key nobody reached for — the cards are opened one at a time, by clicking
 * them.
 */
var _extBatch = createBatchBar({
  bodyId: 'sec-exts-body',
  /* The keys live on the plate's HEADER bar, so the selecting class has to sit on
     the plate that contains both the bar and the cards. */
  selectingHostId: 'ext-plate',
  alwaysOn: true,
  /* No toggle, no split key, no menu: this column's controls are flat. */
  toggleId: null,
  countId: null,
  invertId: 'ext-sel-invert',
  splitId: null,
  mainId: null,
  caretId: null,
  menuId: null,
  exportId: 'ext-batch-export',
  deleteId: 'ext-batch-delete',
  /* Only the two keys the shared component knows: the four verbs built by
     ensureExtBatchVerbKeys answer to their own handler, which also owns their
     disabled state while a batch is in flight. */
  actionIds: ['ext-batch-export', 'ext-batch-delete'],
  gridId: 'ext-grid',
  cardSelector: '.conn-tile[data-ext-name]',
  nameAttr: 'data-ext-name',
  selectingClass: 'ext-selecting',
  selectKey: 'nethub.batch.select',
  /* Only what the filter box and the tag chips leave on screen: a batch must not
     reach a card the reader cannot see. */
  names: visibleExtensionNames,
  render: function () { renderExtensionGrid(_extRows || []); },
  tipFor: function () { return t('ext.tip.status'); },
  onExport: function (names) { exportSelectedExtensions(names); },
  onDelete: function (names) { deleteSelectedExtensions(names); },
  /* The flat bar's own dressing: the two action keys exist only while something
     is ticked. The component paints them disabled in that state (an always-live
     key that does nothing reads as broken), but this bar has no switch to sit a
     disabled key beside, so they are hidden outright and the bar stays two keys
     wide when idle. Hidden, not disabled, for the same reason the hosts column's
     trash is: the ticked cards are already the signal that a batch exists. */
  onUpdate: function (n) {
    ['ext-batch-export', 'ext-batch-delete', 'ext-batch-verbs-wrap'].forEach(function (id) {
      var b = document.getElementById(id);
      if (b) b.hidden = n === 0;
    });
    /* A menu left open over a bar that just went idle is a menu over nothing: the
       selection was the only thing its items act on. */
    if (n === 0) closeExtBatchMenu();
    /* The card's checkbox is its visible state, and CSS cannot set `checked`, so it
       is written here from the component's set — the same source the card's
       .batch-selected class comes from. Painted on every update rather than at the
       end of a render, because a rebuild happens when the LIST changes and a tick
       happens when the SELECTION does: painting in the renderer left invert
       showing a count over visibly clean boxes, which is the bug the archive had
       for exactly the same reason. */
    var grid = document.getElementById('ext-grid');
    if (!grid) return;
    grid.querySelectorAll('.ext-card').forEach(function (card) {
      var box = card.querySelector('.ext-card-tick');
      if (!box) return;
      var key = card.getAttribute('data-ext-name');
      box.checked = !!(key && _extBatch.has(key));
    });
  }
});

function openSelectedExtensions(names) {
  if (!names || !names.length) return;
  names.forEach(function (name) { openExtensionWindow(name, null); });
  // The ticks are spent: clear the selection, keep the mode on for the next batch.
  _extBatch.clear();
  _extBatch.repaint();
}

/* Open the ticked extensions: one card per extension, the way a host batch opens
   one session per ticked host. No key calls this any more — the flat bar has no
   "open the selection" verb — but it is kept because it is the correct meaning of
   that verb if the key ever returns, and because openExtensionWindow is what the
   per-card click path uses. */

/* The four batch verbs act on the ticked names, one request each.
 *
 * THE LOOP IS THE POINT, not a shortcut. Each verb already exists as one name's
 * route (`/stop`, `/retry`, `PUT {enabled}`), and a batch that grew its own
 * endpoint would be a second implementation of "stop this extension" free to drift
 * from the button's. The panel's batch keys are a convenience for the human —
 * "do the same thing to these five" — not a different operation.
 *
 * FAILURES ARE COLLECTED PER NAME. A batch of five where two refused (already
 * stopped, disabled, gone) must say which two; a single toast saying "failed" over
 * a set that is mostly done is a report the reader cannot act on.
 */
/* The four batch verbs act on the ticked names in ONE request.
 *
 * THE PATH IS COMMA-SEPARATED, the shape delete and the session lifecycle routes
 * already take: names cannot contain a comma, the server answers per-name outcomes,
 * and one refusal does not stop the rest. It used to be a fetch per name from here,
 * and that was the wrong side of the wire for three reasons: a batch of twenty was
 * twenty chances to half-succeed with no single answer to read, it was twenty frames
 * for one press, and "enable these" was never one operation the server could see.
 *
 * FAILURES ARE REPORTED PER NAME. A batch of five where two refused (already
 * stopped, disabled, gone) must say which two; a single toast saying "failed" over
 * a set that is mostly done is a report the reader cannot act on.
 */
function extBatchVerb(names, verb) {
  if (!names || !names.length) return Promise.resolve();
  var path = apiPath('/api/extensions/') + names.map(encodeURIComponent).join(',');
  var req;
  if (verb === 'enable' || verb === 'disable') {
    req = fetch(path, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled: verb === 'enable' })
    });
  } else {
    req = fetch(path + '/' + verb, { method: 'POST' });
  }
  return req.then(function (r) {
    return r.text().then(function (txt) {
      if (!r.ok) throw new Error(txt || String(r.status));
      var data = null;
      try { data = JSON.parse(txt); } catch (e) { data = null; }
      var bad = ((data && data.results) || []).filter(function (row) {
        return row && row.ok === false;
      });
      if (bad.length) {
        showCopyToast(t('ext.toast.batchFailed', {
          msg: bad.map(function (row) {
            return row.id + ': ' + (row.error || row.code || '');
          }).join('; ')
        }));
      }
    });
  }).catch(function (err) {
    showCopyToast(t('ext.toast.batchFailed', { msg: String((err && err.message) || err) }));
  });
}

/* Delete the ticked templates. Deleting a template closes the connection kept
   warm for it once nothing else is served by that connection, which is what the
   dialog says: the author is removing both the recipe and what is running from
   it. */
function deleteSelectedExtensions(names) {
  if (!names || !names.length) return;
  var message = tCount('ext.batch.deleteMsg.one', 'ext.batch.deleteMsg.other', { count: names.length });
  confirmDialog({
    title: t('ext.batch.deleteTitle'),
    message: message,
    okText: t('batch.del.ok', { count: names.length }),
    danger: true
  }).then(function (ok) {
    if (!ok) return;
    /* One request for every name (comma-separated path, like the session and
       profile routes): the server reports per-name outcomes and a name that is
       already gone counts as cleared here. */
    deleteResourcesBatch('extensions', names).then(function (results) {
      var failed = [];
      (results || []).forEach(function (r) {
        if (r.ok || r.code === 'extension_not_found') {
          /* A removed template takes its own card with it, exactly as the single
             delete does: a window left behind says "this extension is gone" over
             a readout of something the author just removed. */
          _extBatch.deselect(r.id);
          var win = extWinFor(r.id);
          if (win) closeShellWindow(win);
        } else {
          failed.push(r.id + ': ' + (r.error || r.code || 'failed'));
        }
      });
      if (failed.length) showCopyToast(t('toast.delete.failed', { msg: failed.join('; ') }));
      if (_extDialogName && names.indexOf(_extDialogName) >= 0) closeExtensionDialog();
    }).catch(function (err) {
      showCopyToast(t('toast.delete.failed', { msg: String((err && err.message) || err) }));
    });
  });
}

/* The TOML download. The backend composes the document — the selection, or every
   stored template when the export-all key is used — so the browser stays a pipe
   for bytes. */
function downloadExtensionsToml(names) {
  var path = apiPath('/api/extensions/batch');
  if (names && names.length) path += '?names=' + names.map(encodeURIComponent).join(',');
  return downloadTOML(path, 'termcp-extensions.toml');
}

function exportSelectedExtensions(names) {
  if (!names || !names.length) return;
  downloadExtensionsToml(names).catch(function (e) {
    showCopyToast(t('conn.batch.exportFailed', { msg: String((e && e.message) || e) }));
  });
}

/* ---- The first paint is the last one we saw --------------------------------
 *
 * A page load used to show an EMPTY extension column until the socket opened and
 * its first frame arrived — 135ms measured on a loopback socket, ~210ms over REST,
 * and longer on a loaded instance. Nothing was re-fetching on a tab switch: the
 * column was simply empty between the load and the first frame, and every reload
 * paid it again.
 *
 * So the rows are remembered in localStorage and painted at script load, before the
 * socket exists. The frame then arrives and repaints from the truth, which is what
 * makes the cache safe to be slightly stale: it is a guess held for ~150ms, never a
 * second source of truth. The paint happens at the BOTTOM of this file, where every
 * helper the renderer calls is already defined.
 *
 * A parse failure or a quota error is dropped silently and the panel simply starts
 * empty, which is what it did before. */
var EXT_ROWS_CACHE_KEY = 'termcp.extensions';
// True while the rows on screen came from localStorage rather than the server, so
// loadExtensionsOnce still asks: the cache is a paint, not an answer.
var _extRowsCached = false;
// The last string written to the cache, so a repaint of identical rows writes nothing.
var _extRowsSaved = null;

function saveExtensionRows(rows) {
  try {
    var s = JSON.stringify(rows || []);
    /* A socket frame repaints on every status transition, and the layout probe repaints
       in a loop; the write is what costs, and the same rows twice write the same bytes. */
    if (s === _extRowsSaved) return;
    _extRowsSaved = s;
    localStorage.setItem(EXT_ROWS_CACHE_KEY, s);
  } catch (e) {}
}

function cachedExtensionRows() {
  try {
    var rows = JSON.parse(localStorage.getItem(EXT_ROWS_CACHE_KEY) || 'null');
    return Array.isArray(rows) ? rows : null;
  } catch (e) { return null; }
}

/* The socket frame is the panel's usual painter, but it only carries the key
   when a reconciler is running — a Termcp started without one sends nothing,
   and the column is in the markup whether or not anything answers. This fills
   that gap once: it runs after the socket connects, paints nothing the frame
   has not already painted, and a failure still lands as an empty column rather
   than as an unrendered one. */
function loadExtensionsOnce() {
  if (_extRows && !_extRowsCached) return;
  fetch(apiPath('/api/extensions'))
    .then(function (r) { return r.json(); })
    .then(function (j) { _extRowsCached = false; renderExtensionGrid(j.extensions || []); })
    .catch(function () { _extRowsCached = false; renderExtensionGrid([]); });
}

onLangChange(function () {
  if (_extRows) renderExtensionGrid(_extRows);
  extRepaintWindows();
});

/* ---- One card per extension: a window, and the configuration behind it --------
 * A card click opens the extension's card — its status — as a window, the kind a
 * session opens: several are open at once, they drag, tile and minimise together,
 * and the batch row's ▶ opens one for every ticked extension. The readout is the
 * reconciler's verdict, the handles an agent drives it through, which other
 * extensions share that connection, the tunnels it bound, the next retry, and the
 * failure history.
 *
 * The template itself lives behind the card's gear, in a modal — editing is one
 * thing at a time, and one TOML document is what it edits (removal included,
 * because removing a template is a template-level act). A create uses the same
 * modal with its name editable and a documented default seeded into the box.
 *
 * The window is a session window with the terminal taken out; the connecting
 * placeholder is the precedent. The chrome, drag, z-order, tile and touch
 * behaviour come from those classes, the body is ours, and it deliberately has no
 * session behind it: no _parentSid (a session frame must not close it), no
 * _placeholder (the Sessions plate must not grow a card for it), no _channels.
 * _sid carries the extension's name — which is what the tab bar labels it with —
 * and _extName is the identity every session lookup excludes it by (see
 * getShellWindowBySid): a name and a session id are both [A-Za-z0-9_-]{1,64}, so
 * _sid alone cannot tell the two kinds of window apart.
 */
var _extDialogName = null;   // extension the configuration modal is showing; null = a new one
/* The single host the document says, as far as this page knows: the picker offers it when
   there is nothing else to offer, and it is '' when the document names none. */
var _extTargetInDoc = '';
var _extDetail = {};         // name -> failure history, for the open windows

function extModalEl(id) { return document.getElementById(id); }

/* The open card of one extension, found by _extName — the identity only these
 * windows carry. Looking it up by _sid was a collision waiting to happen: _sid
 * holds the extension's NAME, and a name is the author's to choose under the same
 * [A-Za-z0-9_-]{1,64} rule a session id is a valid 12-hex string under, so an
 * extension named after a copied id would have resolved to that session's terminal
 * window (and a delete would have closed it). One open card per extension. */
function extWinFor(name) {
  var wins = allShellWins();
  for (var i = 0; i < wins.length; i++) {
    if (wins[i]._extName === name) return wins[i];
  }
  return null;
}

/* openExtensionWindow opens (or raises) the card of one extension. pos is where
 * the click was, or null for the centred cascade a batch uses. */
function openExtensionWindow(name, pos) {
  var ex = extWinFor(name);
  if (ex) { focusShellWindow(ex); return ex; }
  var container = shellWindowsEl();
  if (!container) return null;

  shellWindowCount += 1;
  var win = document.createElement('div');
  /* ext-window is the card's own class: the shared chrome comes from .shell-window,
     and the size rule (as tall as what it says) hangs off this name. */
  win.className = 'shell-window ext-window';
  win.id = 'shell-window-' + shellWindowCount;
  win._sid = name;
  win._extName = name;
  win._connName = '';
  win._streamDone = true;   // there is no session behind this to watch
  win.setAttribute('data-ext-name', name);
  win.innerHTML =
    '<div class="shell-window-header">' +
      '<div class="shell-window-title-cluster">' +
        /* The plate's glyph, in the same slot a terminal window puts its monitor.
           Without it this card carried no icon at all, so the dock fell back to the
           monitor drawing and an extension window was indistinguishable from a
           session window in the one list that holds both. `shell-header-icon` is the
           hook terminal-switcher.js turns into the window's TICK; keeping the class
           identical is what gives extension cards the same tick target as sessions
           rather than a second mechanism. */
        '<span class="shell-header-icon ext-window-icon"><svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><rect x="1.5" y="1.5" width="8" height="8" rx="1.5"/><rect x="6.5" y="6.5" width="8" height="8" rx="1.5"/><path d="M4 14.5v1.5M14.5 4H16"/></svg></span>' +
        '<span class="shell-link-state"></span>' +
        '<h3 class="shell-window-title"><span class="sw-conn">' + escapeHtml(name) + '</span></h3>' +
      '</div>' +
      '<div class="shell-window-header-btns">' +
        '<button type="button" class="conn-edit-btn ext-win-config" title="Edit profile" data-i18n-title="conn.aria.editProfile" aria-label="Edit profile" data-i18n-aria="conn.aria.editProfile">' + SVG_CONN_EDIT + '</button>' +
        SHELL_WINDOW_MAX_HTML +
        SHELL_WINDOW_MIN_HTML_CARD +
        '<button type="button" class="close-btn" title="Close" data-i18n-title="common.close"><svg viewBox="0 0 12 12" width="12" height="12"><use href="#i-x"/></svg></button>' +
      '</div>' +
    '</div>' +
    '<div class="shell-window-content"><div class="ext-win-body">' +
      '<div class="ext-status-head">' +
        '<span class="ext-status-word"></span>' +
        '<span class="ext-status-meta"></span>' +
      '</div>' +
      '<div class="ext-status-grid"></div>' +
      '<div class="ext-status-fails"></div>' +
      '<div class="modal-actions">' +
        '<button type="button" class="btn ext-win-toggle"></button>' +
        /* ONE SLOT, TWO WORDS, the same as the card's: Stop while it is up, Start or
           Retry while it is down. The label is painted from the row (paint), not
           baked here, because which word belongs depends on the frame. */
        '<button type="button" class="btn btn-primary ext-win-retry"></button>' +
      '</div>' +
    '</div>' +
    SHELL_RESIZE_HANDLES_HTML +
    '</div>';

  applyI18n(win);
  var header = win.querySelector('.shell-window-header');
  positionShellWindowFromClick(win, pos);
  container.appendChild(win);
  /* Placement ran on the session default (640x480) and a card is as big as what it
     says, so neither placement dimension is kept. BOTH overrides are desktop-only:
     on touch the window is .win-fullscreen, whose rule owns 100vw x 100dvh, and an
     inline width/height beats a media query — writing either here would shrink a
     full-screen card to its content (see the note on that rule in terminal.css). */
  if (!isMobileViewport()) {
    win.style.width = 'max-content';
    win.style.height = 'auto';
    /* The box has to be in the document and measured before it can be re-centred on
       the placement's centre lines. */
    recentreShellWindowForSize(win);
  }
  /* The card stays on those centre lines while its own numbers arrive — the failure
     history is fetched after the window exists. Grabbing the header or a grip hands
     the geometry over for good: a card the reader has moved (or sized) is theirs. */
  [header].concat(Array.prototype.slice.call(win.querySelectorAll('.shell-window-resize-handle')))
    .forEach(function (el) {
      if (el) el.addEventListener('pointerdown', function () { win._extTaken = true; }, true);
    });
  bindShellWindowMouseToFront(win);
  bindShellWindowMinButton(win, win.querySelector('.shell-window-min-btn'));
  bindShellWindowMaxButton(win);
  setupShellWindowDrag(win, header);
  setupShellWindowResize(win);
  setupMobileSessionSwitcher(win);
  bringShellWindowToFront(win);
  if (_layoutMode === 'tile') { tileWindow(win); openPaneWorkspace(); }
  else { _layoutMaybeAutoTile(); }
  if (_winsHidden) showAllWindows();

  /* This window's close is its own: there is no session to archive, so it must not
     reach the close-session dialog the shared binding offers. */
  var closeBtn = win.querySelector('.close-btn');
  if (closeBtn) closeBtn.addEventListener('click', function (e) { e.stopPropagation(); closeShellWindow(win); });
  var cfg = win.querySelector('.ext-win-config');
  if (cfg) cfg.addEventListener('click', function (e) { e.stopPropagation(); openExtensionDialog(name); });
  var toggle = win.querySelector('.ext-win-toggle');
  if (toggle) toggle.addEventListener('click', function () {
    var row = extRowByName(name);
    setExtensionEnabled(name, !(row && row.enabled), toggle);
  });
  var retry = win.querySelector('.ext-win-retry');
  if (retry) retry.addEventListener('click', function () {
    if (retry.getAttribute('data-ext-act') === 'stop') stopExtension(name, retry);
    else retryExtension(name, retry);
  });

  paintExtensionWindow(win, name);
  loadExtensionHistory(name);
  return win;
}

/* paintExtensionWindow is the card's readout, painted from the frame the panel
 * already has: a status transition repaints every open card, the same way it
 * repaints the grid behind them. */
function paintExtensionWindow(win, name) {
  var row = extRowByName(name);
  var body = win && win.querySelector('.ext-win-body');
  if (!body) return;
  if (!row) {
    body.innerHTML = '<p class="ext-empty-text">' + escapeHtml(t('ext.status.gone')) + '</p>';
    return;
  }
  /* The dot: is-live for a working extension, and the neutral base style for
     everything else — there is no is-idle rule, and the panel's own word sits
     right beside it. The shared helper's fallback tip is session vocabulary
     ("Running"), which would be a lie on an extension that is down, so the tip
     is this panel's own label instead. */
  setWindowLinkState(win, row.status === 'available' ? 'is-live' : 'is-idle');
  var dot = win.querySelector('.shell-link-state');
  if (dot) {
    dot.title = extStatusLabel(row.status);
    dot.setAttribute('aria-label', extStatusLabel(row.status));
    /* setWindowLinkState stamps session vocabulary on the dot's i18n hooks; an
       extension is not a session, and the shared language switch would rewrite
       the tip from them. The panel's own word beside the dot already names the
       state in translated text, so the dot's hooks go with the tip. */
    dot.removeAttribute('data-i18n-title');
    dot.removeAttribute('data-i18n-aria');
  }
  var word = win.querySelector('.ext-status-word');
  if (word) word.textContent = extStatusLabel(row.status);
  var meta = win.querySelector('.ext-status-meta');
  if (meta) {
    meta.textContent = [row.target, row.enabled ? '' : t('ext.status.parked')]
      .filter(function (x) { return !!x; }).join(' · ');
  }
  /* Per-host rows, only when there is more than one host. A single-target
     extension already says everything above; repeating it as a row of one is
     noise, and the counts on the card are what told the reader to look here. */
  var hostRows = '';
  if ((row.targets || []).length > 1) {
    hostRows = (row.targets || []).map(function (h) {
      var ports = (h.forwards || []).filter(function (f) { return !!f.listen_addr; })
        .map(function (f) { return f.listen_addr; }).join(', ');
      return extStatusRow(h.target, [extStatusLabel(h.status), ports].filter(function (x) { return !!x; }).join(' · '), false);
    }).join('');
  }

  var grid = win.querySelector('.ext-status-grid');
  if (grid) {
    var rows = hostRows;
    if (row.description) rows += extStatusRow(t('ext.modal.description'), row.description, false);
    /* A url template's endpoint is what it talks to, and the one field that says
       which of the two mcp shapes this is; the kind label alone cannot. */
    if (row.url) rows += extStatusRow(t('ext.status.url'), row.url, false);
    rows += extStatusRow(t('ext.status.session'), row.session_id, true);
    rows += extStatusRow(t('ext.status.shell'), row.shell_id, true);
    (row.forwards || []).forEach(function (f) {
      rows += extStatusRow(extForwardLabel(f.kind),
        [f.listen_addr, f.target_addr].filter(function (x) { return !!x; }).join(' → '), false);
    });
    // A multi-target template carries its tunnels per host, not at the top.
    if (!(row.forwards || []).length && (row.targets || []).length < 2) {
      (row.targets || []).forEach(function (t) {
        (t.forwards || []).forEach(function (f) {
          rows += extStatusRow(t.target + ' · ' + extForwardLabel(f.kind),
            [f.listen_addr, f.target_addr].filter(function (x) { return !!x; }).join(' → '), false);
        });
      });
    }
    if (row.next_retry_ms) {
      var secs = Math.max(0, Math.round((row.next_retry_ms - Date.now()) / 1000));
      rows += extStatusRow(t('ext.status.nextRetry'), t('ext.status.inSeconds', { count: secs }), false);
    }
    var shared = extSharingNote(row);
    if (shared) rows = '<p class="conn-check-hint">' + escapeHtml(shared) + '</p>' + rows;
    grid.innerHTML = rows;
    grid.querySelectorAll('.ext-copy-btn').forEach(function (btn) {
      btn.addEventListener('click', function () {
        copyTextToClipboard(btn.getAttribute('data-copy')).then(function () {
          showCopyToast();
        }).catch(function () {
          showCopyToast(t('toast.copy.failed'));
        });
      });
    });
  }

  var fails = win.querySelector('.ext-status-fails');
  if (fails) {
    var history = _extDetail[name] || [];
    if (!history.length) {
      fails.innerHTML = '';
    } else {
      fails.innerHTML = '<div class="ext-status-sub">' + escapeHtml(t('ext.status.failures')) + '</div>' +
        history.slice().reverse().map(function (f) {
          return '<div class="ext-fail-item"><span class="ext-fail-stage">' + escapeHtml(f.stage || '') + '</span>' +
            '<span class="ext-fail-time">' + escapeHtml(fmtTime(f.at)) + '</span>' +
            '<span class="ext-fail-reason">' + escapeHtml(f.reason || '') + '</span></div>';
        }).join('');
    }
  }

  /* THE ACTION WORD IS THE READOUT'S, NOT THE BUTTON'S. A window left open while the
     extension comes up must change its own key from Start to Stop, or the reader
     presses a word that no longer describes what will happen. */
  var retryBtn = win.querySelector('.ext-win-retry');
  if (retryBtn) {
    var winRunning = row.status === 'available' || row.instances > 0;
    var winStopped = !!row.stopped;
    if (row.enabled === false) {
      retryBtn.hidden = true;
    } else {
      retryBtn.hidden = false;
      var act = (winRunning && !winStopped) ? 'stop' : 'start';
      var word = act === 'stop' ? t('ext.stop.title')
        : (winStopped ? t('ext.start.title') : (row.status === 'idle' ? t('ext.use.title') : t('ext.retry.title')));
      retryBtn.setAttribute('data-ext-act', act);
      retryBtn.title = word;
      retryBtn.setAttribute('aria-label', word);
      retryBtn.textContent = word;
      retryBtn.disabled = false;
    }
  }
  var toggleBtn = win.querySelector('.ext-win-toggle');
  if (toggleBtn) toggleBtn.textContent = row.enabled ? t('ext.status.disable') : t('ext.status.enable');
  /* A taller readout is still the card the click asked for, in the middle. */
  if (!win._extTaken) recentreShellWindowForSize(win);
}

/* loadExtensionHistory reads the failure history the frame does not carry. The
 * card is already up — the row it was opened from is the verdict — so a failed
 * read costs the history, not the window. */
function loadExtensionHistory(name) {
  fetch(apiPath('/api/extensions/') + encodeURIComponent(name))
    .then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.json();
    })
    .then(function (j) {
      _extDetail[name] = j.failures || [];
      var win = extWinFor(name);
      if (win) paintExtensionWindow(win, name);
    })
    .catch(function () {});
}

/* Every open card repaints from the frame, and from a language switch. */
function extRepaintWindows() {
  allShellWins().forEach(function (w) {
    if (w._extName) paintExtensionWindow(w, w._extName);
  });
}

/* openExtensionDialog is the configuration, and only that: a create (name null,
 * the name editable, a documented default in the box) or an edit of a stored
 * template, which is the TOML file the store holds. */
function openExtensionDialog(name) {
  var modal = extModalEl('modal-ext');
  if (!modal) return;
  var preview = document.getElementById('modal-ext-preview-view');
  if (preview) preview.classList.add('hidden');
  _extDialogName = name || null;
  showExtError('');
  var title = extModalEl('modal-ext-title');
  if (title) title.textContent = name || t('ext.modal.title');
  var nameEl = extModalEl('ext-f-name');
  if (nameEl) {
    nameEl.readOnly = !!name;
    nameEl.value = name || '';
  }
  /* Removal is a stored template's business: a create has nothing to remove. */
  var delBtn = extModalEl('modal-ext-delete');
  if (delBtn) delBtn.style.display = name ? '' : 'none';
  /* A preview renders THIS installation's values into the template, so there is
     nothing to preview before the name (and therefore the values) exists. */
  var previewBtn = extModalEl('modal-ext-preview');
  if (previewBtn) previewBtn.style.display = name ? '' : 'none';
  modal.classList.remove('hidden');
  var area = extModalEl('ext-f-toml');
  if (name) {
    loadExtensionTemplate(name);
  } else {
    paintExtensionHoles(null, null);
    if (area) area.value = extTomlSeed();
    if (nameEl) nameEl.focus();
  }
  /* Built per open rather than once per page: the labels come from t(), and a language
   * switch while the dialog is closed would otherwise leave the next open in the old one. */
  if (area) buildExtForwardsSection(area);
  refreshExtForwards();
}

function closeExtensionDialog() {
  var modal = extModalEl('modal-ext');
  if (modal) modal.classList.add('hidden');
  /* THE FORM THE EDITOR RAISED GOES WITH IT. Left open it would be a dialog over nothing,
   * and an entry into its fields would land in a document the person can no longer see. */
  if (_fwdDeclare) hideModal('modal-forward');
  _extDialogName = null;
  showExtError('');
}

function showExtError(msg) {
  var err = extModalEl('modal-ext-err');
  if (!err) return;
  err.textContent = msg || '';
  err.style.display = msg ? 'block' : 'none';
}

/* ---- The tunnels a template declares ---------------------------------------- */

/* THE LIST ABOVE THE DOCUMENT IS THE SAME DATA, READABLE. A `[[forward]]` table is
 * three to five lines of TOML that have to agree with each other (`kind` decides which
 * of the address keys mean anything), and the form that already gets that right is the
 * port-forward dialog the session panel uses. So this section is a list plus that
 * dialog, and the document stays the single place the data lives: every edit here goes
 * to the server, which returns the new TEXT, and the textarea is what gets saved.
 *
 * WHY THE SERVER WRITES THE TEXT. Finding where one `[[forward]]` table ends and the
 * next begins is a fact about TOML, not about a string; a browser-side splitter would be
 * a second parser that disagrees with the one that will read the file.
 */
var _extForwards = [];
/* The hosts a [[targets]] template declares its tunnels for, in order. Empty for the
 * single-target form, whose one host the document writes as `target` - and that host is
 * what the dialog's picker offers instead, so a tunnel can be declared before it exists. */
var _extForwardHosts = [];

/* THE LIST IS GROUPED BY THE MACHINE THE TUNNELS ARE BUILT ON, because that is what the
 * document says and what decides who can reach them. A template with one host has one
 * group and its heading is that host's name; a [[targets]] template has one group per
 * host, in the order it declares them. Writing the host on every row instead was the
 * version that read as `pi: -D 1080`, `pi: -L 5432` — the same word repeated to say
 * something once — and it left the document's own structure (there is one `target` line,
 * not one per tunnel) invisible in the thing the person reads before saving.
 *
 * A TUNNEL WITH NO HOST IS NOT GROUPED UNDER A MADE-UP ONE. Before the first pick the
 * document names no host at all, and the honest readout is the bare tunnels: the host is
 * the question the picker asks next.
 */
function renderExtForwards() {
  var list = document.getElementById('ext-fw-list');
  if (!list) return;
  if (!_extForwards.length) {
    list.innerHTML = '<div class="ext-fw-empty">' + escapeHtml(t('ext.modal.forwardsEmpty')) + '</div>';
    return;
  }
  var title = escapeHtml(t('ext.modal.forwardsRemove'));
  var groups = [];
  var at = {};
  /* A SINGLE-HOST DOCUMENT'S ONE HOST IS ITS HEADING TOO. Its tunnels carry no `host` of
   * their own — the document names the machine once, in `target` — so the group takes the
   * name from there, which is the same place the tunnels would be built. */
  var soleHost = _extForwardHosts.length ? '' : _extTargetInDoc;
  _extForwards.forEach(function (f, i) {
    var host = f.host || soleHost || '';
    if (!(host in at)) { at[host] = groups.length; groups.push({ host: host, rows: [] }); }
    groups[at[host]].rows.push({ f: f, i: i });
  });
  list.innerHTML = groups.map(function (g) {
    var head = g.host
      ? '<div class="ext-fw-host">' + escapeHtml(g.host) + '</div>'
      : '';
    return head + g.rows.map(function (row) {
      return '<div class="ext-fw-row"><span class="ext-fw-label">' + escapeHtml(forwardLabel(row.f)) +
        '</span><button type="button" class="ext-fw-del" data-fw-index="' + row.i + '" title="' + title +
        '" aria-label="' + title + '">\u2715</button></div>';
    }).join('');
  }).join('');
}

/* One round trip per edit: the document goes up, the document comes back. `op` is the
 * whole request, so the three operations share this function rather than three fetches. */
function editExtForwards(op, extra) {
  var area = extModalEl('ext-f-toml');
  if (!area) return Promise.resolve();
  /* WHAT THE EDIT ADDED IS THE DIFFERENCE between the two documents: the server decides
   * where the table goes — appended for a one-host document, inside a [[targets]] block for
   * a multi-host one — and the reply carries only the result. A common prefix and a common
   * suffix name the middle of one insertion exactly, as long as the inserted text is not
   * also spelled at either end of the document. */
  var before = area.value;
  var body = { toml: area.value, op: op };
  if (extra) { Object.keys(extra).forEach(function (k) { body[k] = extra[k]; }); }
  return fetch(apiPath('/api/extensions/template/forwards'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  }).then(function (r) {
    if (!r.ok) {
      return r.text().then(function (msg) { throw new Error((msg || '').trim() || r.status); });
    }
    return r.json();
  }).then(function (j) {
    area.value = j.toml;
    _extForwards = j.forwards || [];
    _extForwardHosts = j.hosts || [];
    _extTargetInDoc = j.target || '';
    renderExtForwards();
    var added = insertedText(before, j.toml);
    /* AN APPENDED TABLE LANDS AT THE END OF THE DOCUMENT, which is always below the fold:
     * without this the person presses Add, sees a row appear above, and has to take it on
     * faith that the text they will save contains it. Scrolling is not enough on its own —
     * the box opens on a comment menu and the new table is past the last line of it, so the
     * reader arrives at a paragraph of `#` and has to spot the one line that is not one.
     * The added text is selected as well, which puts the caret there and paints it; the
     * server names it, because a document that repeats a line defeats a prefix/suffix
     * comparison. */
    if (added) {
      area.scrollTop = area.scrollHeight;
      var at = area.value.indexOf(added);
      if (at >= 0) {
        area.focus();
        area.setSelectionRange(at, at + added.length);
      }
    }
  }).catch(function (e) {
    showExtError(t('ext.modal.forwardsFailed', { msg: String(e.message || e) }));
  });
}

function addExtForward(decl) {
  showExtError('');
  return editExtForwards('add', { forward: decl });
}

/* A document that cannot be read (mid-typing, or a syntax error) has no list to show;
 * saying so beats an empty list that reads like "this template declares nothing". */
function refreshExtForwards() {
  var area = extModalEl('ext-f-toml');
  if (!area) return Promise.resolve();
  if (!document.getElementById('ext-fw-list')) buildExtForwardsSection(area);
  return editExtForwards('list', null).then(function () { renderExtForwards(); });
}

/* The section above the template box, built here rather than written into the page.
 *
 * index.html has a size budget precisely so that the page keeps carrying structure and
 * the modules keep carrying their own furniture; a dialog's internal list is the latter.
 * Rebuilding it on every open is also what keeps its labels translated: the page's
 * language switch rewrites markers it can see, and these two are made fresh from t() each
 * time the dialog opens.
 */
/* insertedText is the middle that the second document has and the first does not.
 *
 * A table edit touches one place, so everything before it is the same and everything after
 * it is the same; what differs is the block to show the person. This is not a diff: one
 * insertion has one answer, and the answer is wrong only if the text that was inserted is
 * also spelled at the very start or the very end of the document it was inserted into. */
function insertedText(before, after) {
  if (!before || !after || after.length <= before.length) return '';
  var p = 0;
  while (p < before.length && before.charAt(p) === after.charAt(p)) p++;
  var q = 0;
  while (q < before.length - p &&
         before.charAt(before.length - 1 - q) === after.charAt(after.length - 1 - q)) q++;
  return after.slice(p, after.length - q).trim();
}

/* THE HOSTS THIS DOCUMENT CAN PUT A TUNNEL ON, in the order to offer them.
 *
 * A template that names its hosts has already answered: [[targets]] lists them and a
 * single `target` names the one it runs on, so those are the choices and nothing else is.
 * Offering the other machines in ssh_config there would let a person pick a host the file
 * does not have, and the only way to honour that would be to rewrite every tunnel in it.
 *
 * A template that names NO host is the case this picker exists for: the choice is what
 * writes the host into the document, so it has to be a host that can actually be reached —
 * the ssh_config profiles plus `internal`, which needs no connection at all.
 */
var _extConnHosts = null;
function extForwardHostChoices(done) {
  if (_extForwardHosts.length) { done(_extForwardHosts.slice()); return; }
  if (_extTargetInDoc) {
    /* A HOST THAT IS A HOLE IS THE PACKAGE'S ANSWER, NOT THIS INSTALLATION'S: the template
     * takes its host as a parameter, so there is nothing here to choose and the tunnel is
     * written without one. A list holding "{{target}}" would read as a host named that. */
    done(_extTargetInDoc.indexOf('{{') < 0 ? [_extTargetInDoc] : []);
    return;
  }
  if (_extConnHosts) { done(_extConnHosts.slice()); return; }
  fetch(apiPath('/api/connections')).then(function (r) { return r.json(); }).then(function (j) {
    /* THE LIST ALREADY CARRIES THE BUILT-IN `internal` PROFILE, so it is taken as it comes:
       seeding it here would be a second copy to de-duplicate, and on an installation that
       hides that profile it would offer a host the save then refuses. */
    var names = (j.connections || []).map(function (c) { return c && c.name; }).filter(Boolean);
    _extConnHosts = names.length ? names : ['internal'];
    done(_extConnHosts.slice());
  }).catch(function () { done(['internal']); });
}

function buildExtForwardsSection(area) {
  var old = document.getElementById('ext-fw-list');
  if (old) {
    if (old.previousElementSibling) old.previousElementSibling.remove();
    old.remove();
  }
  var head = document.createElement('div');
  head.className = 'ext-fw-head';
  head.innerHTML = '<span>' + escapeHtml(t('ext.modal.forwards')) + '</span>' +
    '<button type="button" class="btn" id="ext-fw-add">' + escapeHtml(t('ext.modal.forwardsAdd')) + '</button>';
  var list = document.createElement('div');
  list.className = 'ext-fw-list';
  list.id = 'ext-fw-list';
  head.querySelector('#ext-fw-add').addEventListener('click', function () {
    /* THE SAME FORM AS THE PANEL, collecting a declaration instead of creating a live
     * forward: the fields, the direction rules and the listen-address naming are
     * identical, and a second dialog would be a second place for them to drift. */
    extForwardHostChoices(function (hosts) {
      openForwardModal(null, { onDeclare: addExtForward, hosts: hosts, host: hosts[0] });
    });
  });
  list.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('.ext-fw-del') : null;
    if (!btn) return;
    showExtError('');
    editExtForwards('remove', { index: parseInt(btn.getAttribute('data-fw-index'), 10) || 0 });
  });
  area.parentNode.insertBefore(head, area);
  area.parentNode.insertBefore(list, area);
}

/* Typed edits are the other way this data changes, so the list catches up when the box
 * loses focus rather than on every keystroke: a document is not valid TOML for most of
 * the time somebody is writing one. It is bound ONCE, at load, because the textarea is
 * page structure that the dialog shows rather than creates — binding it beside the
 * rebuilt list would add a handler per open. */
var _extFwArea = document.getElementById('ext-f-toml');
if (_extFwArea) {
  _extFwArea.addEventListener('change', function () { refreshExtForwards(); });
}

/* ---- The card's readout ----------------------------------------------------- */

/* A labelled row of the card. The value is monospace because most of them are
   identifiers an author copies into a tool call. */
function extStatusRow(label, value, copyable) {
  if (!value) return '';
  var copy = copyable
    ? '<button type="button" class="ext-copy-btn" data-copy="' + escapeHtml(value) + '" title="' +
      escapeHtml(t('ext.status.copy')) + '" aria-label="' + escapeHtml(t('ext.status.copy')) + '">' + SVG_COPY_12 + '</button>'
    : '';
  return '<div class="ext-status-row"><span class="ext-status-label">' + escapeHtml(label) + '</span>' +
    '<span class="ext-status-value">' + escapeHtml(value) + '</span>' + copy + '</div>';
}

/* Other extensions served by the same connection. The session is shared per host,
   and saying so is what explains why an agent's shell_id is not the session the
   listing names. */
function extSharingNote(row) {
  if (!row.session_id) return '';
  var names = (_extRows || []).filter(function (e) {
    return e && e.session_id === row.session_id && e.name !== row.name;
  }).map(function (e) { return e.name; });
  if (!names.length) return '';
  return t('ext.status.shared', { names: names.join(', ') });
}

/* ---- The configuration page ------------------------------------------------- */

/* TWO THINGS, AND NEITHER IS A FILE NAME.
 *
 * The template is the document: what the extension IS, with holes where this
 * machine has to answer. The values are this installation's answers, one per hole.
 * Which file either lands in is the store's business — a person filling in a
 * hostname has no reason to learn that it went into config.local.toml, and an
 * agent that had to know would be one more thing to get wrong.
 *
 * A template with unfilled holes is a normal, finished-looking state: the card
 * shows what it still needs, and this form is where it gets it. Nothing here
 * deletes a value for being wrong; a value that does not render yet is kept and
 * the reason is shown, because the value is the only copy of what was typed. */
var _extHoles = [];

/* paintExtensionHoles draws the variable table: one row per hole — `{{name}}: what
   it is for`, then this installation's answer as a preview. */
function paintExtensionHoles(name, holes) {
  _extHoles = holes || [];
  var box = extModalEl('ext-holes');
  if (!box) {
    // Built here rather than in index.html, which is at its size budget.
    box = document.createElement('div');
    box.id = 'ext-holes';
    box.className = 'ext-holes';
    var anchor = extModalEl('ext-f-toml');
    if (!anchor || !anchor.parentNode) return;
    anchor.parentNode.insertBefore(box, anchor.nextSibling);
  }
  if (!name || !_extHoles.length) {
    box.innerHTML = '';
    box.hidden = true;
    return;
  }
  box.hidden = false;
  var head = '<div class="ext-holes-head">' + escapeHtml(t('ext.holes.title')) + '</div>';
  box.innerHTML = head + _extHoles.map(function (h) {
    /* A BOOLEAN IS ITS OWN EDITOR. A dialog holding one checkbox asks the same
       question twice, so a true/false hole is a checkbox in the row and saves when
       it is ticked; everything else previews its value and opens the editor. */
    var cell = h.type === 'boolean'
      ? '<input class="ext-hole-tick" type="checkbox" data-hole="' + escapeHtml(h.name) +
        '" data-hole-type="boolean" aria-label="' + escapeHtml(h.name) + '"' +
        (h.value === true ? ' checked' : '') + '>'
      : '<button type="button" class="ext-hole-value" data-hole="' + escapeHtml(h.name) + '"' +
        ' title="' + escapeHtml(t('ext.holes.edit')) + '">' +
        escapeHtml(holePreview(h)) + '</button>';
    return '<div class="ext-hole' + (h.set ? '' : ' is-empty') + '">' +
      '<span class="ext-hole-name"><code>{{' + escapeHtml(h.name) + '}}</code>' +
      (h.help ? ': <span class="ext-hole-help">' + escapeHtml(h.help) + '</span>' : '') + '</span>' +
      cell + '</div>';
  }).join('');
  box.querySelectorAll('.ext-hole-value').forEach(function (btn) {
    btn.addEventListener('click', function () {
      var hole = _extHoles.filter(function (h) { return h.name === btn.getAttribute('data-hole'); })[0];
      if (hole) openHoleEditor(name, hole);
    });
  });
  box.querySelectorAll('.ext-hole-tick').forEach(function (tick) {
    tick.addEventListener('change', function () {
      var hole = tick.getAttribute('data-hole');
      putExtensionValue(name, hole, tick.checked).then(function (res) {
        if (!res.ok) showExtError(t('ext.holes.notApplied') + ' ' + res.text);
        return res;
      }).then(function (res) {
        var doc = {};
        try { doc = JSON.parse(res.text) || {}; } catch (e) { doc = {}; }
        paintExtensionHoles(name, doc.holes || _extHoles);
      }).catch(function (err) {
        showExtError(t('ext.modal.saveFailed') + ' ' + ((err && err.message) || err));
      });
    });
  });
}

/* holePreview is the cell's text: the value as a person would read it, or a dash
   for a hole this installation has not answered. The cell is a button, not a
   field — a one-line box for a JSON array is a scrollbar and a resize grip where
   the whole value belongs behind a click. */
function holePreview(h) {
  if (!h.set || h.value === undefined || h.value === null) return t('ext.holes.empty');
  if (typeof h.value === 'string') return h.value;
  return JSON.stringify(h.value);
}

/* readHoleInput turns what the editor holds into the TOML value the template
   expects. It reads `data-hole-type`, `value` and `checked` off any element, so
   the same rules serve the inline box and the editor's textarea. */
function readHoleInput(el) {
  var kind = el.getAttribute('data-hole-type');
  if (kind === 'boolean') return el.checked;
  var raw = String(el.value || '').trim();
  if (raw === '') return null;   // null removes the value, which is "unset" again
  if (kind === 'integer') {
    var i = Number(raw);
    if (!Number.isInteger(i)) throw new Error(t('ext.holes.badInteger'));
    return i;
  }
  if (kind === 'number') {
    var n = Number(raw);
    if (!isFinite(n)) throw new Error(t('ext.holes.badNumber'));
    return n;
  }
  if (kind === 'array' || kind === 'table') {
    try { return JSON.parse(raw); } catch (e) { throw new Error(t('ext.holes.badJSON')); }
  }
  return raw;
}

/* The value editor: one hole, opened from its row. Built on demand for the same
   reason the table is — the dialog's markup budget belongs to the template. */
function holeEditor() {
  var box = document.getElementById('modal-ext-value');
  if (box) return box;
  box = document.createElement('div');
  box.id = 'modal-ext-value';
  box.className = 'modal-backdrop hidden';
  box.setAttribute('role', 'dialog');
  box.setAttribute('aria-modal', 'true');
  box.innerHTML =
    '<div class="modal" style="max-width:420px">' +
    '<div class="modal-h"><h2 id="modal-ext-value-title"></h2>' +
    '<button type="button" class="modal-x" data-act="cancel" title="' + escapeHtml(t('common.close')) + '">' +
    '<svg viewBox="0 0 12 12" width="12" height="12"><use href="#i-x"/></svg></button></div>' +
    '<div class="modal-body">' +
    '<p id="modal-ext-value-help" class="ext-hole-help"></p>' +
    '<p id="modal-ext-value-err" class="err" style="display:none"></p>' +
    '<textarea id="modal-ext-value-text" spellcheck="false" rows="5"></textarea>' +
    '<div class="modal-actions">' +
    '<button type="button" class="btn" data-act="cancel">' + escapeHtml(t('common.cancel')) + '</button>' +
    '<button type="button" class="btn btn-primary" data-act="save">' + escapeHtml(t('common.save')) + '</button>' +
    '</div></div></div>';
  document.body.appendChild(box);
  return box;
}

function openHoleEditor(name, hole) {
  var box = holeEditor();
  var title = box.querySelector('#modal-ext-value-title');
  var help = box.querySelector('#modal-ext-value-help');
  var err = box.querySelector('#modal-ext-value-err');
  var text = box.querySelector('#modal-ext-value-text');
  title.textContent = hole.name;
  help.textContent = hole.help || '';
  help.hidden = !hole.help;
  err.style.display = 'none';
  err.textContent = '';
  text.value = hole.value === undefined || hole.value === null ? '' :
    (typeof hole.value === 'string' ? hole.value : JSON.stringify(hole.value));
  text.setAttribute('data-hole-type', hole.type || 'string');
  function close() {
    box.classList.add('hidden');
    box.removeEventListener('keydown', onKey);
    box.removeEventListener('click', onClick);
  }
  function fail(msg) {
    err.textContent = msg;
    err.style.display = 'block';
  }
  function save() {
    var value;
    try { value = readHoleInput(text); } catch (e) {
      fail((e && e.message) || String(e));
      return;
    }
    putExtensionValue(name, hole.name, value).then(function (res) {
      if (!res.ok) {
        /* Stored but not applied: the dialog stays open on the value the caller
           typed, and the reason is the answer's own words. */
        fail(t('ext.holes.notApplied') + ' ' + res.text);
        return;
      }
      close();
      var doc = {};
      try { doc = JSON.parse(res.text) || {}; } catch (e) { doc = {}; }
      paintExtensionHoles(name, doc.holes || _extHoles);
    }).catch(function (e) {
      fail(t('ext.modal.saveFailed') + ' ' + ((e && e.message) || e));
    });
  }
  function onClick(e) {
    var act = e.target.closest('[data-act]');
    if (act) {
      if (act.getAttribute('data-act') === 'save') save(); else close();
      return;
    }
  }
  function onKey(e) {
    if (e.key === 'Escape') { e.stopPropagation(); close(); }
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); save(); }
  }
  box.addEventListener('click', onClick);
  box.addEventListener('keydown', onKey);
  box.classList.remove('hidden');
  try { text.focus(); } catch (e) {}
}

/* putExtensionValue is the one write both the table and the editor use. */
function putExtensionValue(name, hole, value) {
  var body = {};
  body[hole] = value;
  return fetch(apiPath('/api/extensions/') + encodeURIComponent(name), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ values: body })
  }).then(function (r) {
    return r.text().then(function (txt) { return { ok: r.ok, text: txt }; });
  });
}

/* loadExtensionTemplate reads the document with its holes, then the holes with
   what this installation has already answered. Two reads because they are two
   facts: the document is what an author wrote, the holes are what is still open. */
function loadExtensionTemplate(name) {
  _extHoles = [];
  var area = extModalEl('ext-f-toml');
  if (area) area.value = '';
  paintExtensionHoles(name, null);
  fetch(apiPath('/api/extensions/') + encodeURIComponent(name) + '?format=toml')
    .then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.text();
    })
    .then(function (text) {
      if (_extDialogName !== name) return;
      if (area) area.value = text;
      refreshExtForwards();
      return fetch(apiPath('/api/extensions/') + encodeURIComponent(name))
        .then(function (r) { return r.ok ? r.json() : {}; })
        .then(function (doc) {
          if (_extDialogName !== name) return;
          paintExtensionHoles(name, doc.holes || []);
        });
    })
    .catch(function () {
      showExtError(t('ext.modal.loadFailed'));
    });
}

/* THE DOCUMENT A CREATE STARTS FROM IS A COMMENT; the rest is what the person adds.
 *
 * It used to be a package skeleton: a description, `mode = "pipe"`, `command = "{{command}}"`
 * and a [params] block teaching the hole syntax. That is the shape of a template somebody
 * PUBLISHES - an unfilled hole, a program the installation has not chosen yet - and a person
 * who wants a tunnel to their own host was handed a document they could not read, could not
 * run, and had to delete line by line before it described their case. The syntax it taught
 * lives in /api.md and in the panel's own hole rows.
 *
 * COMMENTS THAT TEACH, AND NOT ONE LIVE LINE. Two earlier versions were wrong in opposite
 * ways. The skeleton was live config nobody could read; then it was `target = "internal"`,
 * one live key, which is a line somebody edits by accident into a document that does not
 * load. Now every line is a comment - inert, so the box cannot be broken from inside it -
 * and the comments are the MENU: the four shapes an extension can have, two keys each, so a
 * person can see what is possible and delete four `#` characters, and an agent reading the
 * same box knows the field names without being told; the tunnels are not here because they
 * have a button. What is left is the part that has no other way to be explained.
 *
 * AND IT IS ENGLISH WHATEVER THE UI LANGUAGE IS. This text is not interface copy: it is the
 * beginning of a document that gets saved, committed to a repository, opened in an editor
 * and read by other tools, and a non-ASCII line in it is a line that arrives as mojibake in
 * whatever locale touched it first. Everything else in the file it introduces - `command`,
 * `[[forward]]`, the program's own arguments - is ASCII for the same reason, and an
 * English menu matches the language those keys are spelled in. The line under it says so,
 * once, so nobody translates it back.
 *
 * ONE BLOCK PER SHAPE, AND EACH BLOCK NAMES ITS PREREQUISITE. The earlier version listed the
 * keys and stopped there, which answers "what can I write" and not "will it work": a
 * program that is not installed on the host, a url that is only reachable from this machine,
 * a relative path, a `command` and a `url` in the same document. Those are the mistakes the
 * menu can prevent, so each block says the one thing that has to be true for it to load and
 * run, in the words the failure would use. */
function extTomlSeed() {
  return [
    '# Everything this extension provides goes in this box, and every line of it is a',
    '# comment: delete the leading # from the lines you need. Tunnels are here too,',
    '# though the button above writes the same tables for you.',
    '#',
    '# ==== Which machine this runs on ====',
    '# Every shape below runs ON a host, and that host is named here: an ssh_config',
    '# profile, or internal for this machine itself. A tunnel added with the button above',
    '# writes this line for you - pick the host in the dialog and it lands here.',
    '# Several machines at once is a targets list instead of this line, and then each',
    '# tunnel says which one it belongs to; that shape is written by hand (see api.md).',
    '#   target = "internal"',
    '#',
    '# ==== A program to run ====',
    '# Installed on that host, on its PATH, and it has to KEEP RUNNING: the',
    '# channel is a conversation, so a command that exits leaves the extension unavailable.',
    '# If it speaks MCP on stdin/stdout the agent can open it as a peer; if not, it is a',
    '# program you type into.',
    '# It starts when something asks for it - unless this extension also carries a tunnel',
    '# above, which keeps it up from boot.',
    '#   command = "my-server"',
    '#   args = ["--stdio"]',
    '#',
    '# ==== An HTTP MCP endpoint ====',
    '# Requests leave FROM that host, not from this machine: 127.0.0.1 is that host\'s',
    '# loopback. A command and a url exclude each other - both would claim the same',
    '# channel.',
    '#   url = "http://127.0.0.1:8080/mcp"',
    '#',
    '# ==== A file window ====',
    '# Absolute paths on that host, read-only. A directory grants its whole',
    '# subtree. No program and no shell run for this: the connection is there so the file',
    '# tools can read. Writing is a separate decision, and allow is a whole whitelist - a',
    '# write window lists all four ids, not just the one it adds.',
    '#   paths = ["C:/work"]',
    '#   allow = ["file.read", "file.stat", "file.urls", "file.write"]',
    '#',
    '# ==== A shell of your own ====',
    '# An interactive terminal in this window, on that host. No program',
    '# needed.',
    '#   mode = "pty"',
    '#',
    '# ==== A tunnel ====',
    '# A listener that opens with the extension and stays open: it is what makes a',
    '# template with no program worth having, and it is also what keeps this one up',
    '# from boot instead of starting when something asks for it. kind decides the',
    '# direction - "local" listens here and dials FROM that host, "remote"',
    '# listens there and dials from here, "dynamic" is a SOCKS proxy listening here.',
    '# A port of 0 lets the kernel choose, and the card shows the number it got.',
    '# bind_host left out means loopback only; "0.0.0.0" publishes the listener.',
    '#   [[forward]]',
    '#   kind = "local"',
    '#   bind_host = "127.0.0.1"',
    '#   local_port = 18080',
    '#   remote_host = "127.0.0.1"',
    '#   remote_port = 5432',
    '#',
    '# ==== For the person and for the agent (with any of the above) ====',
    '# description is the line a person reads; notes is what the agent is told.',
    '#   description = "what this extension is for"',
    '#   tags = ["media", "OCR"]',
    '#   keywords = ["scan", "text recognition"] # Optional search aliases, not a copy of description or notes.',
    '#   notes = "when to reach for it, and how"'
  ].join(String.fromCharCode(10)) + String.fromCharCode(10);
}

/* extSaveTemplate writes the document. The values are NOT part of this call: they
   are saved one at a time, as they are typed, and replacing the template must not
   disturb them — that separation is the whole reason a package can be upgraded. */
function previewExtensionTemplate() {
  var name = _extDialogName;
  var template = String((extModalEl('ext-f-toml') || {}).value || '');
  if (!name) {
    showExtError(t('ext.preview.needsInstall'));
    return;
  }
  var button = extModalEl('modal-ext-preview');
  if (button) button.disabled = true;
  fetch(apiPath('/api/extensions/') + encodeURIComponent(name) + '/preview', {
    method: 'POST',
    headers: { 'Content-Type': 'application/toml; charset=utf-8' },
    body: template
  }).then(function (r) {
    return r.text().then(function (text) {
      if (!r.ok) throw new Error(text || r.status);
      return text;
    });
  }).then(function (text) {
    showExtensionPreview(name, text);
  }).catch(function (err) {
    showExtError((err && err.message) || String(err));
  }).then(function () {
    if (button) button.disabled = false;
  }, function () {
    if (button) button.disabled = false;
  });
}

function showExtensionPreview(name, rendered) {
  var box = document.getElementById('modal-ext-preview-view');
  if (!box) {
    box = document.createElement('div');
    box.id = 'modal-ext-preview-view';
    box.className = 'modal-backdrop hidden';
    box.setAttribute('role', 'dialog');
    box.setAttribute('aria-modal', 'true');
    box.innerHTML = '<div class="modal ext-rendered-preview"><div class="modal-h">' +
      '<h2></h2><button type="button" class="modal-x" data-preview-close aria-label="' +
      escapeHtml(t('common.close')) + '">×</button></div>' +
      '<div class="modal-body"><pre></pre></div></div>';
    document.body.appendChild(box);
    /* Only the explicit close: same reason as the editor. A preview is a window
       the user may select text in, and a click on the backdrop to finish a
       selection would dismiss the text they were reading. */
    box.addEventListener('click', function (e) {
      if (e.target.closest('[data-preview-close]')) box.classList.add('hidden');
    });
    box.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.stopPropagation(); box.classList.add('hidden'); }
    });
  }
  box.querySelector('h2').textContent = t('ext.preview.title', { name: name });
  box.querySelector('pre').textContent = rendered;
  box.classList.remove('hidden');
}

function extSaveTemplate() {
  var name = _extDialogName;
  var forCreate = !name;
  var query = '';
  if (forCreate) {
    var nameEl = extModalEl('ext-f-name');
    var newName = nameEl ? nameEl.value.trim() : '';
    if (!newName) {
      showExtError(t('ext.modal.nameRequired'));
      return;
    }
    query = '?name=' + encodeURIComponent(newName);
  }
  var saveBtn = extModalEl('modal-ext-save');
  if (saveBtn) saveBtn.disabled = true;
  /* THE DOCUMENT IS THE WHOLE STORY, and an empty one is an error rather than an empty
   * template: a document with no text declares nothing, and the store would refuse it with
   * a message about a key instead of about the box the person left blank. */
  var area = extModalEl('ext-f-toml');
  var body = area ? area.value : '';
  if (!body.trim()) {
    if (saveBtn) saveBtn.disabled = false;
    showExtError(t('ext.modal.tomlEmpty'));
    return;
  }
  extSendTemplate(name, forCreate, query, body, saveBtn);
}

/* extSendTemplate posts the document. It is the second half of the save, split off because
   the first half may have to write the host field into the text before there is anything to
   post - and a nested promise chain for that would have put the whole request one indent
   deeper for no reason. */
function extSendTemplate(name, forCreate, query, body, saveBtn) {
  fetch(forCreate ? apiPath('/api/extensions') + query
                  : apiPath('/api/extensions/') + encodeURIComponent(name), {
    method: forCreate ? 'POST' : 'PUT',
    headers: { 'Content-Type': 'application/toml; charset=utf-8' },
    body: body
  }).then(function (r) {
    if (saveBtn) saveBtn.disabled = false;
    if (!r.ok) {
      return r.text().then(function (txt) { throw new Error(txt || r.status); });
    }
    /* SAVING CLOSES, whether the template was created or edited. A create used to stay
       open on the theory that the holes still needed filling, but the card is where a
       template's needs are read (`ext.card.needs`) and where the result of a save is
       read at all — so staying open put a second Save in front of a person who had
       already saved, and the dialog only went away when they pressed it again. A
       document with holes is a finished document whose values are this installation's
       business, not a half-finished form. */
    closeExtensionDialog();
  }).catch(function (err) {
    if (saveBtn) saveBtn.disabled = false;
    showExtError(t('ext.modal.saveFailed') + ' ' + ((err && err.message) || err));
  });
}

/* Park or wake a template. The reconciler does the rest: a parked extension's
 * channel and tunnels are closed, and enabling one lets it run again — but it is
 * not a request to run: an extension a person stopped comes back enabled and still
 * stopped, so the card offers the start key rather than bringing it up itself. */
function setExtensionEnabled(name, enabled, btn) {
  if (!name) return Promise.resolve();
  if (btn) btn.disabled = true;
  /* THE PROMISE IS THE CONTRACT with the two callers that are not this window's
     button: a card's switch has to know whether to flip back, and a batch verb
     has to collect per-name failures. Returning it costs nothing and a caller that
     ignores it behaves exactly as before. */
  return fetch(apiPath('/api/extensions/') + encodeURIComponent(name), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ enabled: enabled })
  }).then(function (r) {
    if (btn) btn.disabled = false;
    if (!r.ok) return r.text().then(function (txt) { throw new Error(txt || r.status); });
  }).catch(function (err) {
    if (btn) btn.disabled = false;
    showCopyToast(t('ext.toast.saveFailed', { msg: String((err && err.message) || err) }));
    throw err;
  });
}

/* Delete is a confirm, because the template is a file but the extension is a
 * connection the reconciler was holding warm — the author is removing both. */
function deleteOneExtension(name, win) {
  if (!name) return;
  confirmDialog({
    title: t('ext.delete.title'),
    message: t('ext.delete.confirm', { name: name })
  }).then(function (ok) {
    if (!ok) return;
    fetch(apiPath('/api/extensions/') + encodeURIComponent(name), { method: 'DELETE' })
      .then(function (r) {
        if (!r.ok && r.status !== 204) {
          return r.text().then(function (txt) { throw new Error(txt || r.status); });
        }
        if (win) closeShellWindow(win);
        closeExtensionDialog();
      })
      .catch(function (err) {
        showCopyToast(t('toast.delete.failed', { msg: String((err && err.message) || err) }));
      });
  });
}

/* ---- The add split key -------------------------------------------------------
 * The hosts column's split key, used for the same reason: one key whose wide half
 * runs the common verb and whose caret holds the rarer one. Here the face creates
 * a blank extension and the menu imports a file — authoring one is what people do
 * most, importing a set is the occasional door.
 *
 * The menu is a SIBLING of the plate, not a child of it, because the plate carries
 * the shared clip-path and a clip cuts descendants too — the same trap the hosts
 * column documents. Escape closes the menu first and does nothing else; the
 * column has no mode to leave. */
function closeExtAddMenu() {
  var m = document.getElementById('ext-add-menu');
  var c = document.getElementById('ext-add-caret');
  if (m) m.hidden = true;
  if (c) c.setAttribute('aria-expanded', 'false');
}

(function () {
  var caret = document.getElementById('ext-add-caret');
  var menu = document.getElementById('ext-add-menu');
  if (!caret || !menu) return;
  caret.addEventListener('click', function (e) {
    e.preventDefault();
    e.stopPropagation();
    menu.hidden = !menu.hidden;
    caret.setAttribute('aria-expanded', String(!menu.hidden));
  });
  menu.addEventListener('click', function (e) { e.stopPropagation(); });
  document.addEventListener('click', function (e) {
    if (menu.hidden) return;
    if (e.target && e.target.closest &&
        (e.target.closest('#ext-add-menu') || e.target.closest('#ext-add-caret'))) return;
    closeExtAddMenu();
  });
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && !menu.hidden) closeExtAddMenu();
  });
})();

/* ---- Import ----------------------------------------------------------------
 * The dialog and the readout are the connection import's, over the extension
 * document: one file, no overwrites, and the names that had to move are listed
 * because that is the only thing the author has to be told about. */
(function () {
  /* Import lives in the add key's dropdown now: creating one and importing a set
     are the two ways an extension enters the list, so they are one control with
     two doors rather than two keys competing for the bar's width. */
  var open = document.getElementById('ext-menu-import');
  if (!open) return;
  open.addEventListener('click', function (e) {
    e.stopPropagation();
    closeExtAddMenu();
    var btn = document.getElementById('ext-import-run');
    if (btn) btn.disabled = false;
    var file = document.getElementById('ext-import-file');
    if (file) file.value = '';
    var err = document.getElementById('ext-import-err');
    if (err) { err.style.display = 'none'; err.textContent = ''; }
    var out = document.getElementById('ext-import-result');
    if (out) { out.style.display = 'none'; out.textContent = ''; }
    showModal('modal-ext-import');
  });
  var close = document.getElementById('ext-import-close');
  if (close) close.addEventListener('click', function () { hideModal('modal-ext-import'); });
  var run = document.getElementById('ext-import-run');
  if (run) run.addEventListener('click', function () {
    var input = document.getElementById('ext-import-file');
    var err = document.getElementById('ext-import-err');
    var out = document.getElementById('ext-import-result');
    if (err) err.style.display = 'none';
    if (out) out.style.display = 'none';
    var file = input && input.files && input.files[0];
    if (!file) {
      if (err) { err.textContent = t('conn.batch.selectFile'); err.style.display = 'block'; }
      return;
    }
    var btn = this;
    btn.disabled = true;
    // The file is opaque to the UI; the backend parses and validates its TOML.
    fetch(apiPath('/api/extensions/batch'), {
      method: 'POST', headers: { 'Content-Type': 'application/toml' }, body: file
    }).then(function (r) {
      if (!r.ok) return r.text().then(function (message) { throw new Error(message || String(r.status)); });
      return r.json();
    }).then(function (result) {
      if (result.renamed && result.renamed.length) {
        var lines = [t('ext.batch.imported', { count: result.imported })];
        result.renamed.forEach(function (entry) {
          lines.push(t('conn.batch.renamed', { from: entry.from, to: entry.to }));
        });
        if (out) {
          out.textContent = lines.join('\n');
          out.style.display = 'block';
        }
        if (input) input.value = '';
      } else {
        hideModal('modal-ext-import');
        showCopyToast(t('ext.batch.imported', { count: result.imported }));
      }
    }).catch(function (e) {
      if (err) { err.textContent = String((e && e.message) || e); err.style.display = 'block'; }
    }).finally(function () { btn.disabled = false; });
  });
})();
/* ---- Panel wiring ---------------------------------------------------------- */
(function () {
  var add = document.getElementById('ext-add');
  if (add) {
    /* A real <button> now (it is the wide half of a split key), so Enter and Space
       already click it — a keydown shim here would fire the dialog twice. */
    add.addEventListener('click', function () { openExtensionDialog(null); });
  }

  var modal = extModalEl('modal-ext');
  if (!modal) return;
  extModalEl('modal-ext-close').addEventListener('click', closeExtensionDialog);
  extModalEl('modal-ext-cancel').addEventListener('click', closeExtensionDialog);
  extModalEl('modal-ext-save').addEventListener('click', extSaveTemplate);
  extModalEl('modal-ext-preview').addEventListener('click', previewExtensionTemplate);
  var modalDelete = extModalEl('modal-ext-delete');
  if (modalDelete) modalDelete.addEventListener('click', function () {
    var name = _extDialogName;
    if (!name) return;
    deleteOneExtension(name, extWinFor(name));
  });
  /* NO CLICK-OUTSIDE-TO-CLOSE. The dialog owns a resize corner, so a drag that ends
     outside its panel lands a click on this backdrop and would close the thing the
     user was in the middle of sizing. There is an X in the header and Escape: two
     explicit doors, and neither fires from a gesture meant to resize. */
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    if (!modal.classList.contains('hidden')) {
      e.stopImmediatePropagation();
      closeExtensionDialog();
    }
  }, true);
})();

/* THE LAST PAINT FROM BEFORE THIS LOAD, kept so the column is not empty between the
   page arriving and the first socket frame. Placed at the end of the file on purpose:
   everything renderExtensionGrid calls is defined above it. */
(function () {
  var rows = cachedExtensionRows();
  if (rows && rows.length) {
    _extRowsCached = true;
    renderExtensionGrid(rows);
  }
})();
