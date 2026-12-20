package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionTagOverflow(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("Chrome or Edge required for extension tag layout")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	const probe = `<script>
window.addEventListener('load', async () => {
  try {
    const get = selector => document.querySelector(selector);
    const visible = selector => [...document.querySelectorAll(selector)].filter(el => el.offsetWidth);
    function check(ok, message) { if (!ok) throw Error(message); }
    function search(input, value) {
      input.value = value;
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }
    // Let ResizeObserver and the paint it schedules run without a synthetic resize.
    const layout = () => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const long = 'zz-' + 'oversize'.repeat(20);
    const tags = ['bravo','delta','echo','foxtrot','golf','hotel','india','juliet'];
    const rows = [
      {name:'paper', tags:[long], keywords:['NeedleCase']},
      {name:'press', tags:['alpha'], keywords:['NeedleCase'], description:'Print'},
      {name:'ink', tags:['zulu', ...tags]}, {name:'draft', tags:['zulu']},
      {name:'note', keywords:['NeedleCase']}
    ];
    const body = get('#sec-exts-body');
    body.style.width = '340px';
    renderExtensionGrid(rows);
    const main = get('#ext-head-actions .grid-search input');
    search(main, 'needlecase');
    await layout();
    check(visible('#ext-grid .conn-nm').map(el => el.textContent).join() === 'note,paper,press', 'keyword matches');
    for (const desc of document.querySelectorAll('#ext-grid .ext-card-desc'))
      check(!/needlecase/i.test(desc.textContent), 'keyword leaked into description');

    function checkBar(selected) {
      const bar = get('#ext-tagbar'), chips = visible('#ext-tagbar .ext-tag-chip');
      const bounds = bar.getBoundingClientRect(), first = chips[0];
      check(first.textContent.includes(t('ext.tags.all')) && chips.at(-1).id === 'ext-tag-more', 'All or More missing');
      check(bar.scrollWidth <= bar.clientWidth + 1, 'horizontal overflow at ' + bar.clientWidth);
      const {top, bottom} = first.getBoundingClientRect(), y = (top + bottom) / 2;
      for (const chip of chips) {
        const r = chip.getBoundingClientRect();
        check(r.left >= bounds.left - 1 && r.right <= bounds.right + 1 && r.top < y && y < r.bottom &&
              chip.contains(document.elementFromPoint(r.left + r.width / 2, y)), 'clipped or wrapped: ' + chip.textContent);
      }
      const pressed = chips.filter(chip => chip.getAttribute('aria-pressed') === 'true');
      check(pressed.length === 1 && pressed[0].textContent.includes(selected), 'selected chip not visible');
      return chips.length;
    }
    checkBar(t('ext.tags.all'));
    const initial = visible('#ext-tagbar .ext-tag-chip');
    check(initial[1].textContent.includes('zulu'), 'most common tag must lead even with zero search hits');
    check(!initial.some(el => el.textContent.includes(long)), 'fixture must overflow');
    const options = () => visible('#ext-tag-options button.ext-tag-option[aria-pressed]');
    const label = el => el.querySelector('span.ext-tag-label').textContent;
    function open() {
      get('#ext-tag-more').click();
      const input = get('body > #ext-tag-popover #ext-tag-search');
      check(input?.offsetWidth && get('#ext-tag-popover #ext-tag-options'), 'missing popover controls');
      return input;
    }
    function closed(reason) {
      check(!get('#ext-tag-popover')?.offsetWidth, 'popover stayed open after ' + reason);
    }
    const input = open();
    // Zulu covers two rows but neither matches the main search. Counts follow
    // that search; order and membership still follow the entire catalog.
    const catalog = options().filter(el => label(el) !== t('ext.tags.all'));
    const expected = ['zulu','alpha',...tags,long,t('ext.tags.untagged')];
    check(catalog.map(label).join() === expected.join(), 'tag order: ' + catalog.map(label));
    check(catalog.map(el => el.querySelector('span.ext-tag-count').textContent).join() ===
          [0,1,...tags.map(() => 0),1,1].join(), 'tag counts under main search');
    search(input, 'needlecase');
    check(!options().length, 'keyword leaked into tag search');
    search(input, 'OVERSIZE');
    check(options().length === 1 && label(options()[0]) === long, 'hidden tag not searchable');
    check(get('#ext-tag-options').scrollWidth <= get('#ext-tag-options').clientWidth + 1, 'long option overflow');
    options()[0].click();
    closed('selection');
    await layout();
    const narrow = checkBar(long);
    _extBatch.toggleSelection('paper');
    body.style.width = '680px';
    await layout();
    check(checkBar(long) > narrow, 'no chips restored on expansion');
    body.style.width = '340px';
    await layout();
    check(checkBar(long) === narrow, 'chips not refitted on shrink');
    body.style.zoom = '125%';
    await layout();
    checkBar(long);
    body.style.zoom = '';
    renderExtensionGrid(rows.map(row => row.name === 'paper' ? {...row, status:'available'} : row));
    await layout();
    checkBar(long);
    const reopened = open();
    check(options().some(el => label(el) === long && el.getAttribute('aria-pressed') === 'true'), 'option lost selection');
    reopened.dispatchEvent(new KeyboardEvent('keydown', {key:'Escape', bubbles:true, cancelable:true}));
    closed('Escape');
    open();
    document.body.dispatchEvent(new PointerEvent('pointerdown', {bubbles:true}));
    document.body.dispatchEvent(new MouseEvent('mousedown', {bubbles:true}));
    document.body.click();
    closed('outside click');
    check(main.value === 'needlecase' && _extBatch.has('paper') && get('#ext-count').textContent === '1/5' &&
          get('#ext-grid .conn-nm').textContent === 'paper', 'filter or batch selection lost');
    renderExtensionGrid([rows[1]]);
    await layout();
    check(!get('#ext-tag-more')?.offsetWidth, 'More visible when all tags fit');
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
