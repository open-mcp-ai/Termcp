/* Layout owns placement. The grids and window manager keep their own state. */
(function () {
  'use strict';
  var key = 'termcp.workspaceLayout';
  var state = document.documentElement.dataset;
  function byId(id) { return document.getElementById(id); }

  var toggle = byId('workspace-layout-toggle');
  var liveToggle = byId('workspace-live-toggle');
  var dock = byId('sessdock');
  var dockNext = dock.nextSibling;
  var archive = byId('extpanel-body');
  var keys = archive.querySelector('.archive-keys');
  var actions = byId('workspace-archive-actions');
  var tablist = byId('workspace-tabs');
  var head = document.querySelector('.ext-head-bar');
  var tabs = [byId('workspace-extensions'), byId('workspace-archive')];

  function selectTab(tab) {
    state.workspaceTab = tab === tabs[0] ? 'extensions' : 'archive';
    tabs.forEach(function (button) {
      button.tabIndex = button === tab ? 0 : -1;
      button.setAttribute('aria-selected', String(button === tab));
    });
  }
  tabs.forEach(function (tab, index) {
    tab.addEventListener('click', function () { selectTab(tab); });
    tab.addEventListener('keydown', function (event) {
      var target;
      switch (event.key) {
        case 'Home': target = tabs[0]; break;
        case 'End': target = tabs[1]; break;
        case 'ArrowLeft':
        case 'ArrowRight': target = tabs[1 - index]; break;
        default: return; // Native buttons handle Enter and Space.
      }
      event.preventDefault();
      selectTab(target);
      target.focus();
    });
  });

  function followCount(source, output) {
    function update() {
      output.textContent = source.textContent;
    }
    new MutationObserver(update).observe(source, { childList: true, subtree: true, characterData: true });
    update();
  }
  followCount(byId('ext-count'), tabs[0].querySelector('.workspace-count'));
  followCount(byId('extpanel-count'), tabs[1].querySelector('.workspace-count'));

  function setLive(open) {
    state.liveOpen = String(open);
    liveToggle.setAttribute('aria-expanded', state.liveOpen);
    if (state.workspaceLayout === 'workspace') syncDockDepth();
  }
  var desktop = window.matchMedia('(min-width: 800px)');
  setLive(desktop.matches);
  desktop.addEventListener('change', function () { setLive(desktop.matches); });
  liveToggle.addEventListener('click', function () { setLive(state.liveOpen !== 'true'); });

  // ensureGridSearch inserts the filter before the grid on its first render.
  function placeSearch() {
    var search = archive.querySelector('.grid-search[data-grid-search-for="archive-grid"]');
    if (search) actions.insertBefore(search, keys);
  }
  var searchObserver = new MutationObserver(placeSearch);

  function paintToggle() {
    var workspace = state.workspaceLayout === 'workspace';
    toggle.title = workspace ? t('workspace.toClassic') : t('workspace.toWorkspace');
    toggle.setAttribute('aria-label', toggle.title);
    toggle.querySelector('span').textContent = workspace ? t('workspace.classic') : t('workspace.modern');
  }
  onLangChange(paintToggle);

  function applyLayout(layout) {
    state.workspaceLayout = layout;
    var workspace = layout === 'workspace';
    var tools = byId(workspace ? 'workspace-tools' : 'sessdock-bar');
    tools.append(byId('dock-close-archived'), byId('session-tabbar-actions'), byId('clients-menu'));
    if (workspace) {
      head.prepend(tablist, actions);
      byId('workspace-live').appendChild(dock);
      byId('ext-plate').appendChild(archive);
      actions.appendChild(keys);
      placeSearch();
      searchObserver.observe(archive, { childList: true });
    } else {
      searchObserver.disconnect();
      dockNext.parentNode.insertBefore(dock, dockNext);
      // Park both controls outside the classic four-part extension header.
      byId('workspace-live').append(tablist, actions);
      byId('extpanel').appendChild(archive);
      var grid = byId('archive-grid');
      archive.insertBefore(keys, grid);
      var search = actions.querySelector('.grid-search');
      if (search) archive.insertBefore(search, grid);
    }
    tablist.hidden = !workspace;
    actions.hidden = !workspace;
    head.setAttribute('aria-labelledby',
      workspace ? 'workspace-tabs' : 'ext-head-label');
    tabs.forEach(function (tab) {
      var panel = byId(tab.getAttribute('aria-controls'));
      if (workspace) {
        panel.setAttribute('role', 'tabpanel');
        panel.setAttribute('aria-labelledby', tab.id);
      } else {
        panel.removeAttribute('role');
        panel.removeAttribute('aria-labelledby');
      }
    });
    toggle.querySelector('path').setAttribute('d', workspace ? 'M2 12h16M7 3v9' : 'M7 3v14M13 3v14');
    paintToggle();
    syncArchiveLayout();
    refreshSessionTabbar();
    syncDockDepth();
    syncAppHeaderDepth();
  }
  toggle.addEventListener('click', function () {
    var layout = state.workspaceLayout === 'workspace' ? 'classic' : 'workspace';
    applyLayout(layout);
    try { localStorage.setItem(key, layout); } catch (e) {}
  });
  var saved;
  try { saved = localStorage.getItem(key); } catch (e) {}
  applyLayout(saved === 'classic' ? 'classic' : 'workspace');
})();
