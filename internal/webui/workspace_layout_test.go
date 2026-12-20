package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceLayoutRoundTrip(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("Chrome or Edge required for workspace layout")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	const probe = `<script>
window.addEventListener('load', async () => {
  try {
    const root = document.documentElement, state = root.dataset;
    const get = selector => document.querySelector(selector);
    function check(ok, message) { if (!ok) throw Error(message); }
    ` + classicExtensionHeaderProbe + `
    // A display:contents action group has no box of its own.
    function visible(selector) {
      const el = get(selector);
      return !!el.offsetHeight || [...el.querySelectorAll('button, input')].some(child => child.offsetHeight);
    }
    const tools = ['#dock-close-archived', '#session-tabbar-actions', '#clients-menu'];
    const nodes = [...tools, '#sessdock', '#session-tabs-scroll', '#dock-batch', '#extpanel-body']
      .map(selector => [selector, get(selector)]);
    window._lastSessionsSnapshot = [{id:'demo', name:'sample', status:'running', ssh_config:'box'}];
    refreshSessionTabbar();
    function retained() {
      for (const [selector, node] of nodes)
        check(node && get(selector) === node, state.workspaceLayout + ' replaced ' + selector);
      check(get('#session-tabs-scroll [data-win-id="sess:demo"]'), 'session lost in ' + state.workspaceLayout);
    }
    function workspace() {
      check(state.workspaceLayout === 'workspace', 'expected workspace');
      for (const selector of tools)
        check(visible('header.app-header > #workspace-tools ' + selector), 'missing header tool ' + selector);
      check(get('.workspace-frame > aside#workspace-live #sessdock #session-tabs-scroll') &&
            get('#workspace-live #sessdock #dock-batch'), 'live dock misplaced');
      check(get('#ext-plate #extpanel-body'), 'archive outside centre plate');
      syncDockDepth();
      check(parseFloat(getComputedStyle(root).getPropertyValue('--dock-h')) === 0, 'bottom dock still reserves space');
      retained();
    }
    workspace();
    renderExtensionGrid([{name:'paper', status:'idle'}, {name:'ink', status:'idle'}]);
    window._lastSessionsSnapshot.push({id:'alpha', status:'dead'}, {id:'beta', status:'dead'});
    renderSessionGrid('');
    // Let the archive observer move the newly created search into the toolbar.
    await Promise.resolve();
    const ext = get('#ext-head-actions .grid-search input');
    const archive = get('#workspace-archive-actions .grid-search input');
    function search(input, value) {
      check(input?.offsetWidth, 'missing search for ' + value);
      input.value = value;
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }
    function filtersRetained() {
      const parent = state.workspaceLayout === 'classic' ? '#extpanel-body' : '#workspace-archive-actions';
      check(get(parent + ' .archive-keys') && get(parent + ' .grid-search input') === archive &&
            archive.value === 'alpha', 'archive toolbar or query lost in ' + state.workspaceLayout);
      check(get('#ext-head-actions .grid-search input') === ext && ext.value === 'pap' &&
            get('#ext-count').textContent === '1/2', 'extension filter lost in ' + state.workspaceLayout);
      check(get('#archive-grid .archive-row[data-sid="alpha"]') && !get('#archive-grid [data-sid="beta"]'),
            'archive filter lost in ' + state.workspaceLayout);
    }
    search(ext, 'pap');
    const initial = state.liveOpen;
    for (const open of [String(initial !== 'true'), initial]) {
      get('#workspace-live #workspace-live-toggle').click();
      check(state.liveOpen === open, 'liveOpen expected ' + open);
    }
    for (const tab of ['archive', 'extensions']) {
      const button = get('.ext-head-bar #workspace-tabs button#workspace-' + tab);
      check(button?.offsetWidth, 'missing tab ' + tab);
      button.click();
      if (tab === 'archive') search(archive, 'alpha');
      const isArchive = tab === 'archive';
      check(state.workspaceTab === tab, 'failed to select ' + tab);
      for (const selector of ['#extpanel-body', '.ext-head-bar #workspace-archive-actions'])
        check(visible(selector) === isArchive, selector + ' visibility on ' + tab);
      for (const selector of ['#sec-exts-body', '.ext-head-bar #ext-head-actions'])
        check(visible(selector) !== isArchive, selector + ' visibility on ' + tab);
    }
    function switchTo(layout) {
      get('#workspace-layout-toggle').click();
      check(state.workspaceLayout === layout && localStorage.getItem('termcp.workspaceLayout') === layout,
            'failed to apply and save ' + layout);
    }
    filtersRetained();
    get('#workspace-archive').click();
    switchTo('classic');
    checkClassicHeader();
    filtersRetained();
    retained();
    for (const selector of tools) check(get('#sessdock-bar ' + selector), 'classic dock missing ' + selector);
    check(get('#extpanel #extpanel-body') && !get('#workspace-live #sessdock'), 'classic panels misplaced');
    switchTo('workspace');
    workspace();
    filtersRetained();
    document.title = 'RESULT::ok';
  } catch (e) { document.title = 'RESULT::' + e.message; }
});
</script>`
	index := filepath.Join(dir, "index.html")
	page := strings.Replace(readAssetLF(t, "index.html"), "</body>", probe+"</body>", 1)
	if err := os.WriteFile(index, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	dom := renderedProbeDOMSized(t, chrome, index, 1600, 900)
	if !strings.Contains(dom, "<title>RESULT::ok</title>") {
		t.Fatal(between(t, dom, "<title>", "</title>"))
	}
}
