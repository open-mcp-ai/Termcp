package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionTagPopoverRestoresFocus(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("Chrome or Edge required for extension tag focus")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	const probe = `<script>
window.addEventListener('load', async () => {
  try {
    const get = selector => document.querySelector(selector);
    get('#sec-exts-body').style.width = '340px';
    renderExtensionGrid([{name:'paper', tags:Array.from({length:20}, (_, i) => 'tag-' + i)}]);
    const more = get('#ext-tag-more');
    function open() {
      more.click();
      if (document.activeElement !== get('#ext-tag-search')) throw Error('search did not receive focus');
    }
    function checkClosed(reason) {
      if (!get('#ext-tag-popover').hidden) throw Error('popover still open after ' + reason);
      if (document.activeElement !== more) throw Error('More lost focus after ' + reason);
    }
    open();
    document.documentElement.dataset.workspaceLayout = 'classic';
    await Promise.resolve(); // Deliver the attribute mutation.
    checkClosed('layout change');
    open();
    more.style.transform = 'translateY(-200vh)';
    window.dispatchEvent(new Event('scroll'));
    checkClosed('scroll out of view');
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
