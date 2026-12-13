
/** The window's link state, in one place: connecting while the dial is open,
 *  live once a session exists, dead once it is read-only history. The marker is a
 *  6px dot beside the identity rather than a worded badge: the state has to be
 *  readable at a glance across several windows, and the words are already on the
 *  tab bar and the session card. */
function setWindowLinkState(win, state) {
  if (!win) return;
  var el = win.querySelector('.shell-link-state');
  if (!el) return;
  el.className = 'shell-link-state ' + state;
  var tip;
  if (state === 'is-dead') {
    el.setAttribute('data-i18n-title', 'session.dead.badgeTitle');
    el.setAttribute('data-i18n-aria', 'session.dead.badgeTitle');
    tip = t('session.dead.badgeTitle');
  } else if (state === 'is-connecting') {
    el.setAttribute('data-i18n-title', 'tab.connecting');
    el.setAttribute('data-i18n-aria', 'tab.connecting');
    tip = t('tab.connecting');
  } else {
    el.setAttribute('data-i18n-title', 'session.status.running');
    el.setAttribute('data-i18n-aria', 'session.status.running');
    tip = t('session.status.running');
  }
  el.title = tip;
  el.setAttribute('role', 'img');
  el.setAttribute('aria-label', tip);
}

function openPendingShellWindow(connName, pos, abortCtl) {
  if (typeof Terminal === 'undefined') { alert(t('alert.xterm.failed')); return null; }
  var container = shellWindowsEl();
  if (!container) return null;
  shellWindowCount += 1;
  var win = document.createElement('div');
  win.className = 'shell-window';
  win.id = 'shell-window-' + shellWindowCount;
  win._sid = null;
  win._placeholder = true;
  win._pendingConnName = connName;
  win._connectAbort = abortCtl;

      win.innerHTML =
    '<div class="shell-window-header">' +
      '<span class="shell-header-icon"><svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><rect x="1.5" y="2.5" width="13" height="9" rx="1.5"/><path d="M5 14.5h6M8 11.5v3"/></svg></span>' +
      '<div class="shell-window-title-cluster">' +
      '<span class="shell-link-state"></span>' +
      '<h3 class="shell-window-title">' +
      '<span class="sw-conn">' + escapeHtml(connName) + '</span>' +
      '<span class="shell-title-id-group">' +
      '<span class="shell-sid-copy">' +
      '<span class="sid">…</span>' +
      '<button type="button" class="title-copy-btn" style="display:none" title="Copy URL" data-i18n-title="common.copyUrl" aria-label="Copy URL" data-i18n-aria="common.copyUrl">' + SVG_COPY_12 + '</button>' +
      '</span>' +
      '</span>' +
      '</h3>' +
      '</div>' +
      '<div class="shell-tab-bar">' +
        // The lock leads the tab strip: it is the session-wide gate, and the
        // tabs to its right are the faces it governs.
        SHELL_REVIEW_LOCK_HTML +
        '<button type="button" class="shell-tab-btn active" data-stab="term" title="Terminal" data-i18n-title="win.term.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"><rect x="1" y="2" width="12" height="10" rx="1.5"/><path d="M4 5l2 2-2 2"/><line x1="8" y1="9" x2="11" y2="9"/></svg></button>' +
        '<button type="button" class="shell-tab-btn" data-stab="fw" title="Forwardings" data-i18n-title="win.fw.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3"><rect x="3.5" y="3.5" width="7" height="7" rx="1"/><path d="M1 7h3.5M9.5 7h3.5M7 1v3.5M7 9.5v3.5" stroke-linecap="round"/></svg></button>' +
        '<button type="button" class="shell-tab-btn" data-stab="file" title="Files" data-i18n-title="win.files.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M1 3v9a1 1 0 001 1h10a1 1 0 001-1V4.5a1 1 0 00-1-1h-5L5.5 2H2a1 1 0 00-1 1z"/></svg></button>' +
        '</div>' +
      '<div class="shell-window-header-btns">' +
        SHELL_WINDOW_MAX_HTML + '<button type="button" class="shell-window-collapse-btn" title="Collapse" data-i18n-title="win.collapse">' +
          '<svg class="ic-d" viewBox="0 0 12 8" width="12" height="8"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M1 2l5 4 5-4"/></svg>' +
          '<svg class="ic-u" viewBox="0 0 12 8" width="12" height="8" style="display:none"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M1 6l5-4 5 4"/></svg>' +
        '</button>' +
        SHELL_WINDOW_MIN_HTML +
        '<button type="button" class="close-btn" title="Close (cancel connect)" data-i18n-title="win.closeCancel">' +
          '<svg viewBox="0 0 12 12" width="12" height="12"><use href="#i-x"/></svg>' +
        '</button>' +
      '</div>' +
    '</div>' +
    '<div class="shell-window-content"><div class="shell-terminal-wrap">' +
      '<div class="shell-channel-body">' +
        '<div class="shell-pending"><div class="shell-pending-spinner" aria-hidden="true"></div><div><span data-i18n="win.connecting.label">Connecting</span> <strong>' + escapeHtml(connName) + '</strong>…</div></div>' +
      '</div>' +
      '<div class="shell-window-footer">' +
        '<div class="shell-channel-tabs">' +
          '<span class="shell-split">' +
            '<button type="button" class="shell-channel-tab-add" title="New shell channel" data-i18n-title="channel.add">+</button>' +
            '<button type="button" class="shell-channel-add-caret" aria-haspopup="menu" title="New shell channel · choose mode" data-i18n-title="channel.addMenu">▾</button>' +
          '</span>' +
        '</div>' +
      '</div>' +
      '<div class="shell-channel-empty">' +
        '<span data-i18n="channel.empty">No shell channels</span>' +
        /* Split control, same as the footer "+": label presses for the default
           shell, caret opens the mode menu. */
        '<span class="shell-split">' +
          '<button type="button" class="shell-channel-empty-add" data-i18n="channel.newShell">+ New Shell</button>' +
          '<button type="button" class="shell-channel-empty-caret" aria-haspopup="menu" title="New shell channel · choose mode" data-i18n-title="channel.addMenu">▾</button>' +
        '</span>' +
      '</div>' +
    '</div>' +
SHELL_REVIEW_SHEET_HTML +
SHELL_WINDOW_PANELS_HTML +
    SHELL_RESIZE_HANDLES_HTML;

  /* The template above carries English fallbacks plus data-i18n* keys; fill them
     here so a window created after a language switch is not born in the previous
     language. */
  applyI18n(win);
  setWindowLinkState(win, 'is-connecting');

  var termEl = win.querySelector('.shell-channel-body');
  var header = win.querySelector('.shell-window-header');
  var closeBtn = win.querySelector('.close-btn');
  var minBtn = win.querySelector('.shell-window-min-btn');
  positionShellWindowFromClick(win, pos);
  /* First mount only — never re-append this node to reorder; use bringShellWindowToFront (z-index). */
  container.appendChild(win);

  bindShellWindowMouseToFront(win);
  bindShellWindowMinButton(win, minBtn);
  bindShellWindowCloseButton(win, closeBtn);
  bindShellWindowMaxButton(win);
  setupShellWindowDrag(win, header);
  setupShellWindowResize(win);
  /* The header's switcher and drawer buttons must work while the connection is
     still being established: waiting for a slow or failing dial to be able to
     switch sessions (or reach another profile) is exactly when they matter. The
     session menu only lists established windows, so a pending one contributes
     nothing to it — but it can still open it. */
  setupMobileSessionSwitcher(win);
  bringShellWindowToFront(win);
  if (_layoutMode === 'tile') { tileWindow(win); openPaneWorkspace(); }
  else { _layoutMaybeAutoTile(); }
  if (_winsHidden) showAllWindows();
  /* The card's "connecting" state lives in this window, so opening and closing
     one is what changes it. Painted here rather than only on the session frame:
     a dial that fails never produces one, and a card left on "connecting" for a
     connection that already gave up is the same wrong answer as a red lamp under
     a live session. */
  if (typeof repaintNodeStates === 'function') repaintNodeStates();
  return win;
}

function finalizePendingShellWindow(win, connLabel, sessionId, shellId, pos, opt) {
  opt = opt || {};
  if (!win || !win.parentNode || !sessionId) return;
  win._connectAbort = null;
  win._placeholder = false;
  win._pendingConnName = '';
  setWindowLinkState(win, 'is-live');

  win._sid = sessionId;
  win._parentSid = sessionId;
  win._connName = connLabel || '';
  win._readOnly = false;
  var sidEl = win.querySelector('.shell-sid-copy .sid');
  if (sidEl) sidEl.textContent = stripSessionPrefix(sessionId);
  var pend = win.querySelector('.shell-pending');
  if (pend) pend.remove();
  /* The challenge form is not hidden by the terminal, it is UNDER it: xterm's
     instance is absolutely positioned, so the form keeps its layout box and stays
     focusable behind a pane nobody can see. It is answered, so it goes. */
  var authForm = win.querySelector('.shell-auth');
  if (authForm) authForm.remove();
  _wireChannelTabBar(win);
  _initShellWindowUI(win, connLabel, sessionId);
  wireReviewBar(win);
  // Seed the review UI here as well as in openShellWindow. This is the path a
  // session created in this tab takes, and without it _approvalMode stays
  // undefined, so typing is forwarded and the server silently drops it.
  applyApprovalModeFromSnapshot(win, sessionId);
  createChannelTab(win, shellId || sessionId, { index: opt.index > 0 ? opt.index : 1 });
  refreshSessionTabbar();
  // The placeholder that made this profile read "connecting" is gone; repaint so
  // the card shows the session it just got (or, on the failure path below, stops
  // showing a dial that is no longer running).
  if (typeof repaintNodeStates === 'function') repaintNodeStates();
}

/**
/**
 * The review lock, beside the session title.
 *
 * One control, icon-only, because the title bar is the most crowded row on the
 * window and a phone has no room for a labelled pill there. The glyph is the
 * same closed/open lock the session card uses, so one shape means one thing: is
 * this session's AI gated. It opens the panel, which holds the switch and the
 * queue.
 *
 * It replaces the label the pill carried. "Review: off" told a reader the mode,
 * but the mode is also legible from the panel and from the session card, while
 * the width it cost was paid on every session that never uses review. The queue
 * count moved to the tab bar (see renderTabBadges), where it can say WHICH face
 * has work waiting instead of only how much.
 */
var SHELL_REVIEW_LOCK_HTML =
  '<button type="button" class="shell-review-lock" aria-expanded="false" aria-label="Review" data-i18n-aria="review.title">' +
    '<span class="shell-review-lock-icon" aria-hidden="true">' + SVG_LOCK_OPEN + '</span>' +
    '<span class="shell-review-count" hidden>0</span>' +
  '</button>';

var SHELL_RESIZE_HANDLES_HTML =
  '<div class="shell-window-resize-handle" data-corner="nw" title="Drag to resize" data-i18n-title="win.resize"></div>' +
  '<div class="shell-window-resize-handle" data-corner="ne" title="Drag to resize" data-i18n-title="win.resize"></div>' +
  '<div class="shell-window-resize-handle" data-corner="sw" title="Drag to resize" data-i18n-title="win.resize"></div>' +
  '<div class="shell-window-resize-handle" data-corner="se" title="Drag to resize" data-i18n-title="win.resize"></div>';

/* The header's two window keys, shared by every kind of window this app opens —
   a terminal session, a connecting placeholder, and an extension's status card.
   The card has no session behind it, so it wears SHELL_WINDOW_MIN_HTML_CARD
   instead: "session keeps running" is a promise only a session can make. Both
   are bound by the same helpers (bindShellWindowMaxButton, bindShellWindowMinButton),
   which is why the class names are the whole contract here. */
var SHELL_WINDOW_MAX_HTML =
  '<button type="button" class="shell-window-max-btn" title="Maximize (dblclick header)" data-i18n-title="win.max.tip"><svg viewBox="0 0 12 12" width="12" height="12"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" d="M2 5V2h3M10 7v3H7M2 2l3.5 3.5M10 10L6.5 6.5"/></svg></button>';
var SHELL_WINDOW_MIN_HTML =
  '<button type="button" class="shell-window-min-btn" title="Minimize (session keeps running)" data-i18n-title="win.minimize"><svg viewBox="0 0 12 12" width="12" height="12"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M2 6h8"/></svg></button>';
var SHELL_WINDOW_MIN_HTML_CARD =
  '<button type="button" class="shell-window-min-btn" title="Minimize" data-i18n-title="win.minimize.ext"><svg viewBox="0 0 12 12" width="12" height="12"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M2 6h8"/></svg></button>';

/**
 * The review panel: a floating card over the terminal's top-right corner.
 *
 * It floats rather than taking height on purpose. As a flex sibling it pushed
 * the terminal up by its own height, so every open reflowed the PTY and moved
 * the lines you were reading — the wrong trade for a queue that is checked
 * often. Its height is capped and it scrolls, so it never covers the whole
 * screen either.
 *
 * It holds the switch and the queue, and nothing else. There is no composer:
 * the commands in the queue are written by the AI, not typed here, and a human's
 * job is to accept or refuse them.
 *
 * The switch is a small track-and-knob rather than a full-size "Turn on review"
 * button: the mode is one bit, and a padded button for it read as the panel's
 * primary action while taking a row of its own. The footer button carries the
 * same state, so it stays legible with the panel closed.
 */
var SHELL_REVIEW_SHEET_HTML =
  '<div class="shell-review-sheet" hidden>' +
    '<div class="shell-review-sheet-h">' +
      '<span class="shell-review-sheet-title" data-i18n="review.title">Review</span>' +
      '<label class="shell-review-switch" title="Review every write the AI sends to this session" data-i18n-title="review.switch.tip">' +
        '<input type="checkbox" class="shell-review-toggle" role="switch" aria-label="Review mode" data-i18n-aria="review.mode">' +
        '<span class="shell-review-switch-track" aria-hidden="true"></span>' +
        '<span class="shell-review-switch-text" data-i18n="review.off">Review</span>' +
      '</label>' +
      '<button type="button" class="shell-review-sheet-close" title="Close" aria-label="Close" data-i18n-title="common.close" data-i18n-aria="common.close">' +
        '<svg viewBox="0 0 12 12" width="11" height="11" aria-hidden="true"><use href="#i-x"/></svg>' +
      '</button>' +
    '</div>' +
    '<div class="shell-review-sheet-b">' +
      '<div class="shell-review-hint" data-i18n="review.hint">While review is on, every write the AI sends to this session waits here until a human accepts it.</div>' +
      '<div class="shell-review-queue">' +
        '<div class="shell-review-queue-h">' +
          '<span data-i18n="review.waiting">Waiting for review</span>' +
          '<button type="button" class="shell-review-refresh" title="Refresh" data-i18n-title="common.refresh">' +
            '<svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M13 8a5 5 0 11-1.5-3.5"/><path d="M13 2.5V5h-2.5"/></svg>' +
          '</button>' +
        '</div>' +
        '<div class="shell-review-list"></div>' +
      '</div>' +
    '</div>' +
  '</div>';
function openShellWindow(connLabel, sessionId, pos, opts) {
  opts = opts || {};
  var readOnly = !!opts.readOnly;
  if (typeof Terminal === 'undefined') { alert(t('alert.xterm.failed')); return null; }
  /* An explicit shell request means "open this channel in another panel"; with no
     shell requested, an existing session panel is raised instead. The window does
     not retain any role once it exists: every panel of the session is a peer. */
  if (!opts.shell && getShellWindowBySid(sessionId)) {
    focusSessionWindow(connLabel, sessionId, pos, opts);
    return null;
  }
  var container = shellWindowsEl();
  if (!container) return;
  shellWindowCount += 1;
  var win = document.createElement('div');
  win.className = 'shell-window';
  win.id = 'shell-window-' + shellWindowCount;
  win._sid = sessionId;
  win._readOnly = readOnly;

      win.innerHTML =
    '<div class="shell-window-header">' +
      '<span class="shell-header-icon"><svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><rect x="1.5" y="2.5" width="13" height="9" rx="1.5"/><path d="M5 14.5h6M8 11.5v3"/></svg></span>' +
      '<div class="shell-window-title-cluster">' +
      '<span class="shell-link-state"></span>' +
      '<h3 class="shell-window-title">' +
      (connLabel ? ('<span class="sw-conn">' + escapeHtml(connLabel) + '</span>') : '') +
      '<span class="shell-title-id-group">' +
      '<span class="shell-sid-copy">' +
      '<span class="sid">' + escapeHtml(stripSessionPrefix(sessionId)) + '</span>' +
      '<button type="button" class="title-copy-btn" title="Copy URL" data-i18n-title="common.copyUrl" aria-label="Copy URL" data-i18n-aria="common.copyUrl">' + SVG_COPY_12 + '</button>' +
      '</span>' +
      '</span>' +
      '</h3>' +
      '</div>' +
      '<div class="shell-tab-bar">' +
        // The lock leads the tab strip: it is the session-wide gate, and the
        // tabs to its right are the faces it governs.
        SHELL_REVIEW_LOCK_HTML +
        '<button type="button" class="shell-tab-btn active" data-stab="term" title="Terminal" data-i18n-title="win.term.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"><rect x="1" y="2" width="12" height="10" rx="1.5"/><path d="M4 5l2 2-2 2"/><line x1="8" y1="9" x2="11" y2="9"/></svg></button>' +
        '<button type="button" class="shell-tab-btn" data-stab="fw" title="Forwardings" data-i18n-title="win.fw.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3"><rect x="3.5" y="3.5" width="7" height="7" rx="1"/><path d="M1 7h3.5M9.5 7h3.5M7 1v3.5M7 9.5v3.5" stroke-linecap="round"/></svg></button>' +
        '<button type="button" class="shell-tab-btn" data-stab="file" title="Files" data-i18n-title="win.files.tab"><svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M1 3v9a1 1 0 001 1h10a1 1 0 001-1V4.5a1 1 0 00-1-1h-5L5.5 2H2a1 1 0 00-1 1z"/></svg></button>' +
        '</div>' +
      '<div class="shell-window-header-btns">' +
        SHELL_WINDOW_MAX_HTML + '<button type="button" class="shell-window-collapse-btn" title="Collapse" data-i18n-title="win.collapse">' +
          '<svg class="ic-d" viewBox="0 0 12 8" width="12" height="8"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M1 2l5 4 5-4"/></svg>' +
          '<svg class="ic-u" viewBox="0 0 12 8" width="12" height="8" style="display:none"><path fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" d="M1 6l5-4 5 4"/></svg>' +
        '</button>' +
        SHELL_WINDOW_MIN_HTML +
        '<button type="button" class="close-btn" title="Delete session" data-i18n-title="session.delete.title">' +
          '<svg viewBox="0 0 12 12" width="12" height="12"><use href="#i-x"/></svg>' +
        '</button>' +
      '</div>' +
    '</div>' +
    '<div class="shell-window-content"><div class="shell-terminal-wrap">' +
      '<div class="shell-channel-body"></div>' +
      '<div class="shell-window-footer">' +
        '<div class="shell-channel-tabs">' +
          '<span class="shell-split">' +
            '<button type="button" class="shell-channel-tab-add" title="New shell channel" data-i18n-title="channel.add">+</button>' +
            '<button type="button" class="shell-channel-add-caret" aria-haspopup="menu" title="New shell channel · choose mode" data-i18n-title="channel.addMenu">▾</button>' +
          '</span>' +
        '</div>' +
      '</div>' +
      '<div class="shell-channel-empty">' +
        '<span data-i18n="channel.empty">No shell channels</span>' +
        /* Split control, same as the footer "+": label presses for the default
           shell, caret opens the mode menu. */
        '<span class="shell-split">' +
          '<button type="button" class="shell-channel-empty-add" data-i18n="channel.newShell">+ New Shell</button>' +
          '<button type="button" class="shell-channel-empty-caret" aria-haspopup="menu" title="New shell channel · choose mode" data-i18n-title="channel.addMenu">▾</button>' +
        '</span>' +
      '</div>' +
    '</div>' +
SHELL_REVIEW_SHEET_HTML +
SHELL_WINDOW_PANELS_HTML +
    SHELL_RESIZE_HANDLES_HTML;

  /* The template above carries English fallbacks plus data-i18n* keys; fill them
     here so a window created after a language switch is not born in the previous
     language. */
  applyI18n(win);
  setWindowLinkState(win, readOnly ? 'is-dead' : 'is-live');

  positionShellWindowFromClick(win, pos);
  /* First mount only — never re-append this node to reorder; use bringShellWindowToFront (z-index). */
  container.appendChild(win);
  bindShellWindowMaxButton(win);
  bringShellWindowToFront(win);
  if (_layoutMode === 'tile') { tileWindow(win); openPaneWorkspace(); }
  else { _layoutMaybeAutoTile(); }
  if (_winsHidden) showAllWindows();
  win._parentSid = sessionId;
  win._connName = connLabel || '';
  win._inputClosed = readOnly;
  _wireChannelTabBar(win);
  wireReviewBar(win);
  // Seed the approval UI from the snapshot the page already has. Without this the
  // Approve button stays hidden until the next session-list frame arrives, which
  // can be a long time after the window opens.
  applyApprovalModeFromSnapshot(win, sessionId);
  _initShellWindowUI(win, connLabel, sessionId);
  // _initShellWindowUI resets the input gate; enforce read-only DEAD mode after.
  win._inputClosed = readOnly;

  /* An explicit shell request opens just that channel in the new panel. Fetching
     every shell here would race panels that already own them, and swap their
     WebSocket readers out. Any other shell this panel is asked to show arrives by
     the normal ownership path (createChannelTab / syncWindowTabs). */
  if (opts.shell) {
    createChannelTab(win, opts.shell, { index: opts.index || 0, readOnlyHistory: !!opts.channelReadOnly });
    refreshSessionTabbar();
    return win;
  }

  // Restore all peer shells. readOnly DEAD views include exited snapshot shells.
  fetch(sessionAPI(sessionId, '/shells'))
    .then(function(r) { if (!r.ok) return []; return r.json().then(function(j) { return j.shells || []; }); })
    .then(function(shells) {
      var running = shells.filter(function(s) { return s.status === 'running'; });
      var exited = shells.filter(function(s) { return s.status !== 'running'; });
      // Live container with only exited history shells (pipe commands that
      // finished): show them as read-only history tabs so the web UI is not
      // empty, while keeping the ability to open a new shell. Running parents
      // with zero shells still render the exited history instead of a blank view.
      if (running.length === 0 && exited.length > 0 && !readOnly) {
        exited.forEach(function(s) { createChannelTab(win, s.shell_id || s.id, { index: s.index || 0, readOnlyHistory: true }); });
        return;
      }
      var tabs = shells.filter(function(s) { return readOnly || s.status === 'running'; });
      tabs = tabs.filter(function(s) { return channelFitsWindow(win, s.shell_id || s.id); });
      if (tabs.length > 0) {
        tabs.forEach(function(s) { createChannelTab(win, s.shell_id || s.id, { index: s.index || 0 }); });
        /* The caller's channel wins over the remembered one: a window opened from
           the extension panel is a request for one extension's terminal, and the
           session behind it may be serving several. Falling back to the last
           active tab keeps every other caller's behaviour. */
        var want = opts.shell && win._channels[opts.shell] ? opts.shell : '';
        var lastActive = want || (window._shellLastActive && window._shellLastActive[sessionId]);
        if (lastActive && win._channels[lastActive]) switchChannelTab(win, lastActive);
        if (readOnly) lockWindowReadonly(win);
      } else {
        _showChannelEmpty(win, true);
        if (readOnly) lockWindowReadonly(win);
      }
    }).catch(function() {
      if (readOnly) { _showChannelEmpty(win, true); lockWindowReadonly(win); }
      else addChannelClick(win);
    });
}

/** POST /api/sessions/start then open shell window. command/mode may be '' to use server defaults (login shell, profile default_mode).
 *
 *  pos is the window's placement: a {x, y} client position, or null for the
 *  centred cascade. Callers that went through the host drawer pass null — that
 *  drawer is pinned to the left edge while the click is handled, so a position
 *  taken from that click would land the window against the left wall. */
function startSessionAndOpenShell(connName, pos, opt) {
  opt = opt || {};
  var dup = getPendingShellWindowForConn(connName);
  if (dup) {
    bringShellWindowToFront(dup);
    return Promise.resolve(null);
  }
  var ac = new AbortController();
  var pendingWin = openPendingShellWindow(connName, pos, ac);
  if (!pendingWin) {
    return Promise.reject(new Error('Could not open terminal window'));
  }
  var body = {
    command: opt.command != null ? opt.command : '',
    args: opt.args || [],
    mode: opt.mode != null ? opt.mode : '',
    ssh_config: connName,
    rows: 24,
    cols: 80
  };
  if (opt.name) body.name = opt.name;
  else if (connName) body.name = connName;
  /* A host that asks a question during the handshake needs no different route: the
     PROFILE declares the method (`keyboard_interactive = true`), and the server answers
     202 with the question when that is what the host does. One route, so the browser
     never has to know the method list — that copy is the one that drifts. */
  var url = apiPath('/api/sessions');
  return fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: ac.signal })
    .then(function (r) {
      if (!r.ok) return r.text().then(function (t) {
        /* The body may be a {code, error} pair (a key that is not loaded, for
           instance). Keep the code on the error so the surface that reports it
           can answer in the user's language instead of echoing the server's
           sentence. */
        var failure = new Error(t || r.status);
        try {
          var parsed = JSON.parse(t);
          failure.code = parsed.code;
          if (parsed.error) failure.message = parsed.error;
        } catch (ignored) { /* plain-text errors are the older shape */ }
        throw failure;
      });
      return r.json();
    })
    .then(function (j) {
      var sid = j && j.session_id;
      if (!sid) throw new Error('No session_id in response');
      if (j.status === 'awaiting_auth') {
        return _askAuthChallenge(pendingWin, connName, sid, j.challenge, pos);
      }
      var shellId = j && (j.shell_id || j.session_id);
      if (!shellId) throw new Error('No shell_id in response');
      pendingWin._connectAbort = null;
      if (pendingWin.parentNode) {
        finalizePendingShellWindow(pendingWin, connName || 'session', sid, shellId, pos, { index: j.index || 0 });
      } else {
        openShellWindow(connName || 'session', sid, pos);
      }
      return j;
    })
    .catch(function (err) {
      if (pendingWin && pendingWin.parentNode && pendingWin._placeholder) {
        closeShellWindow(pendingWin);
      }
      return Promise.reject(err);
    });
}


/** The keyboard-interactive form, shown in the window that is still connecting.
 *
 *  A HOST THAT ASKS HAS NO SHELL YET. The session exists (the server makes the
 *  record before dialling), but the handshake is parked on this question, so there
 *  is nothing to open a channel on and no terminal to type into — the question is
 *  the whole of what this window can show. Answering it either raises the next
 *  round or lets the connect finish, and the window becomes the terminal it was
 *  always going to be.
 *
 *  CLOSING THE WINDOW IS THE WAY OUT: it deletes the pending session, which
 *  cancels the half-open connection on the server. That rides on _connectAbort,
 *  the same cancellation the close button already performs for a dial in flight,
 *  so a cancelled challenge does not leave a session nobody can reach. */
function _askAuthChallenge(win, connName, sid, challenge, pos) {
  if (!win || !win.parentNode) {
    /* Closed before the question arrived: nothing can show it, so the session it
       belongs to is cancelled here rather than left dialling for its timeout. */
    fetch(apiPath('/api/sessions/' + encodeURIComponent(sid)), { method: 'DELETE' }).catch(function () {});
    return Promise.resolve(null);
  }
  win._connectAbort = { abort: function () {
    fetch(apiPath('/api/sessions/' + encodeURIComponent(sid)), { method: 'DELETE' }).catch(function () {});
  } };
  var ch = challenge || {};
  var questions = ch.questions || [];
  var echos = ch.echos || [];
  var body = win.querySelector('.shell-channel-body');
  if (!body) return Promise.resolve(null);
  /* THE FRAME IS OURS, THE WORDS BELOW IT ARE THE HOST'S. A remote sshd writes its
     prompt in its own language, so an English "Verification code:" inside a Chinese
     page is not a translation somebody forgot — it is what the server said. Without
     this line the two are indistinguishable and the page reads as half-translated;
     with it, the line below is legibly the host speaking. */
  var html = '<form class="shell-auth">' +
    '<div class="shell-auth-from">' + escapeHtml(t('auth.fromHost', { round: ch.round || 1 })) + '</div>' +
    (ch.name ? '<div class="shell-auth-title">' + escapeHtml(ch.name) + '</div>' : '') +
    (ch.instruction ? '<p class="shell-auth-hint">' + escapeHtml(ch.instruction) + '</p>' : '');
  var submitHtml = '<button type="submit" class="btn btn-primary">' + escapeHtml(t('auth.answer')) + '</button>';
  for (var i = 0; i < questions.length; i++) {
    /* MASKED UNLESS THE HOST SAYS OTHERWISE. echos[i] is the host saying whether it
       will echo the value back, which is exactly the question "is this a secret" — a
       code or a password is hidden, a username is not. */
    var masked = !echos[i];
    var field = masked
      ? '<div class="shell-auth-field"><input type="password" id="shell-auth-a' + i + '" class="psw-input" autocomplete="off" spellcheck="false">' +
        '<button type="button" class="psw-eye" title="' + escapeHtml(t('modal.conn.showPassword')) + '" aria-label="' +
        escapeHtml(t('modal.conn.showPassword')) + '">' + SVG_EYE_OPEN + SVG_EYE_CLOSED + '</button></div>'
      : '<input type="text" id="shell-auth-a' + i + '" autocomplete="off" spellcheck="false">';
    /* THE ANSWER BUTTON SITS BESIDE THE FIELD IT SUBMITS. On its own line it was a
       separate object below the question, so the eye at the end of the input and
       the button below it read as two controls of the same weight. A question is
       one line: label, value, send. */
    html += '<label class="shell-auth-q" for="shell-auth-a' + i + '">' + escapeHtml(questions[i] || '') + '</label>' +
      '<div class="shell-auth-row">' + field + (i === questions.length - 1 ? submitHtml : '') + '</div>';
  }
  html += '<p class="shell-auth-err" role="alert" style="display:none"></p>';
  if (!questions.length) html += '<div class="shell-auth-actions">' + submitHtml + '</div>';
  html += '</form>';
  body.innerHTML = html;
  var form = body.querySelector('.shell-auth');
  var errEl = form.querySelector('.shell-auth-err');
  var submit = form.querySelector('button[type=submit]');
  var inputs = form.querySelectorAll('input');
  /* The eye is wired here rather than through a document-level handler: this form
     is rebuilt on every round, so a listener bound once at load would point at the
     input of a round that no longer exists. */
  form.querySelectorAll('.psw-eye').forEach(function (btn) {
    btn.addEventListener('click', function () { _toggleEye(btn); });
  });
  if (inputs[0]) { try { inputs[0].focus(); } catch (e) {} }
  return new Promise(function (resolve, reject) {
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var answers = [];
      for (var k = 0; k < inputs.length; k++) {
        if (!inputs[k].value) {
          errEl.textContent = t('auth.required');
          errEl.style.display = 'block';
          inputs[k].focus();
          return;
        }
        answers.push(inputs[k].value);
      }
      errEl.style.display = 'none';
      submit.disabled = true;
      fetch(apiPath('/api/sessions/' + encodeURIComponent(sid) + '/auth'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ answers: answers })
      }).then(function (r) {
        if (!r.ok) {
          return r.text().then(function (txt) {
            /* A 4xx is "nothing is waiting" (already answered, or expired): the answer
               cannot be retried, so it is reported and the form stays disabled. Anything
               else is the host or the transport, and the form is usable again. */
            var f = new Error(txt || String(r.status));
            f.code = r.status;
            throw f;
          });
        }
        return r.json();
      }).then(function (j) {
        if (j.status === 'awaiting_auth') {
          /* Another round, which is also what a REJECTED code looks like: the form is
             rebuilt from the new question rather than reused, so a changed question is
             never answered with the previous one's text. */
          return _askAuthChallenge(win, connName, sid, j.challenge, pos).then(resolve, reject);
        }
        var shellId = j.shell_id || j.session_id;
        win._connectAbort = null;
        if (win.parentNode && shellId) {
          finalizePendingShellWindow(win, connName || 'session', sid, shellId, pos, { index: j.index || 0 });
        } else {
          openShellWindow(connName || 'session', sid, pos);
        }
        resolve(j);
      }).catch(function (err) {
        /* THE HANDSHAKE IS OVER. A 4xx here means "nothing is waiting" and a 5xx
           means the host hung up instead of accepting the answer; either way no
           goroutine is left to read another one. Re-enabling the button after a
           5xx made a dead session look answerable, which is what invited the
           second submit whose error then filled the form. */
        _authFormDead(win, connName, sid, pos, form, err);
      });
    });
  });
}

/* _authFormDead is the only true sentence left once the handshake has ended: the
   connection is gone and this question can never be answered. It replaces the
   form rather than decorating it — a disabled input above a red paragraph still
   reads as "fix the value and try again", and there is no value that can fix it.

   The raw error goes behind a disclosure instead of into the paragraph. It names
   ssh methods, tried users and library internals; it is diagnostic material, not
   a sentence for a person, and at four lines it buries the one fact that matters.

   RE-STARTING IS THE ONLY WAY FORWARD, because the handshake that held the
   question is gone. That new connect is a new session id; the window keeps its
   place, so it looks in-place even though the record underneath is replaced. */
function _authFormDead(win, connName, sid, pos, form, err) {
  /* The host's own words are dropped with the form: the question it asked can no
     longer be answered, so repeating it above "the connection is closed" would
     only look like something is still being asked.

     The dead form is one left-aligned column, centred as a block: what happened and
     what to do about it on one line, then the raw error, always visible. It shares
     no markup with the question form — a question row and this row look alike but
     have no sizing rule in common, and making them share one produced a stack of
     overrides that existed only to undo each other. */
  form.className = 'shell-auth';
  form.innerHTML =
    '<div class="shell-auth-dead">' +
      '<div class="shell-auth-dead-row">' +
        '<p>' + escapeHtml(t('auth.dead')) + '</p>' +
        '<button type="button" class="btn btn-primary">' + escapeHtml(t('auth.retry')) + '</button>' +
      '</div>' +
      /* THE DETAIL IS NOT A TOGGLE. It was a disclosure and it worked, but opening
         it pushed the sentence and the button up the window and closing it pulled
         them back: a person reading a diagnostic had to re-find the one control
         they came for. Always open, capped and scrollable, so the three lines above
         it never move. */
      '<p class="shell-auth-detail">' + escapeHtml(t('auth.detail')) + '</p>' +
      '<pre class="shell-auth-raw">' +
        escapeHtml(String(err && (err.message || err))) + '</pre>' +
    '</div>';
  var retry = form.querySelector('.shell-auth-dead-row button');
  if (retry) retry.addEventListener('click', function () {
    /* Closing deletes the dead pending record through _connectAbort; the fresh
       connect then opens a new placeholder at the same position. */
    closeShellWindow(win);
    startSessionAndOpenShell(connName, pos);
  });
}

/** Mobile session switcher.
 *
 *  The floating session tab bar is hidden on touch devices, which leaves the
 *  full-screen terminal with no way to reach another open session. Two controls
 *  go into the window header, in this order:
 *
 *    - the hamburger opens the connections drawer. It sits leftmost because
 *      switching connection is the outer scope of switching session — the same
 *      reason desktop apps put the sidebar toggle first.
 *    - the monitor glyph opens the session menu, for the current connection.
 *
 *  Both are touch-only: desktop has the tab bar for sessions and expands entries
 *  in place, so there the glyph stays an inert icon (it does not even take button
 *  semantics, which would advertise an action that is not there) and the
 *  hamburger is hidden.
 *
 *  The menu is a module-level singleton rather than a per-window node, because a
 *  per-window menu is built from whatever the DOM held when that window was
 *  created, so two windows would disagree about which sessions exist. One menu,
 *  rebuilt on every open, cannot go stale.
 *
 *  It is appended to <body>, not into the window: #pane-workspace carries a
 *  backdrop-filter, which makes it the containing block for position:fixed
 *  descendants, so a menu parented inside a window would be positioned against
 *  the pane grid (and clipped by its overflow) instead of the viewport. */
