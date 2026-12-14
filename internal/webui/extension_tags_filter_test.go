package webui

import (
	"os/exec"
	"strings"
	"testing"
)

func TestExtensionTagFilter(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot exercise extension filters")
	}
	const setup = `
const assert = require('assert').strict;
const events = [];
const input = { value: '', focus() { document.activeElement = this; }, dispatchEvent: e => events.push(e.type) };
const document = {
  getElementById: id => id === 'ext-grid' ? {} : null,
  querySelector: () => input
};
const gridSearchNeedle = () => input.value;
const t = key => key;
const onLangChange = () => {};
const createBatchBar = options => options;
`
	const checks = `
renderExtensionGrid = () => {};
const scan = { name: 'scan', description: 'Paper', tags: [' OCR ', 'ocr', 'Fine  Print'] };
_extRows = [
  scan,
  { name: 'archive', tags: ['Ocr', 'Storage'] },
  { name: 'paper-copy', tags: ['Print'] },
  { name: 'paper-note' },
  { name: 'draft', tags: [' ', null] }
];
assert.deepEqual(extTagsOf(scan), [
  { key: 'ocr', label: 'OCR' }, { key: 'fine  print', label: 'Fine  Print' }
]);
assert.ok(extMatchesNeedle(scan, 'fine  print'));
assert.equal(extMatchesNeedle(scan, 'fine print'), false);
assert.equal(extTagCatalog(_extRows, '').byKey.ocr.count, 2);

function checkVisible(expected) {
  assert.deepEqual(extVisibleRows().map(row => row.name), expected);
  assert.deepEqual(visibleExtensionNames(), expected);
  assert.deepEqual(_extBatch.names(), expected, 'batch must exclude hidden rows');
}
extSelectTag('tag', 'ocr');
checkVisible(['archive', 'scan']);
input.value = 'paper';
checkVisible(['scan']);
const catalog = extTagCatalog(_extRows, input.value);
assert.equal(catalog.hits, 3);
assert.equal(catalog.untagged, 2);
assert.equal(catalog.untaggedHits, 1);
assert.equal(catalog.byKey.ocr.count, 1);
assert.equal(catalog.byKey.storage.count, 0);

extSelectTag('none');
checkVisible(['paper-note']);
extSelectTag('none');
checkVisible(['paper-copy', 'paper-note', 'scan']);
extSelectTag('tag', 'storage');
checkVisible([]);
extClearFilters();
assert.equal(input.value, '');
assert.equal(document.activeElement, input);
assert.deepEqual(events, ['input']);
checkVisible(['archive', 'draft', 'paper-copy', 'paper-note', 'scan']);
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(setup + readAssetLF(t, "static/js/extensions.js") + checks)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension tag filter: %v\n%s", err, out)
	}
}

func TestExtensionFilterInteraction(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	const setup = `
const assert = require('assert').strict;
class Element {
  children = []; scrollLeft = 0; listeners = {}; className = '';
  classList = { add() {}, contains: name => this.className.split(' ').includes(name) };
  setAttribute(key, value) { this[key] = value; }
  getAttribute(key) { return this[key]; }
  addEventListener(type, listener) { this.listeners[type] = listener; }
  dispatchEvent(event) { this.listeners[event.type](event); }
  focus(options) { assert.ok(options.preventScroll); document.activeElement = this; }
  contains(child) { return this.children.includes(child); }
  appendChild(child) { this.insertBefore(child, null); }
  insertBefore(child, before) {
    if (this.contains(child)) this.removeChild(child);
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, child);
    child.parentNode = child.parentElement = this;
  }
  removeChild(child) { this.children.splice(this.children.indexOf(child), 1); }
  get firstChild() { return this.children[0]; }
  get firstElementChild() { return this.firstChild; }
  get lastElementChild() { return this.children.at(-1); }
  get nextSibling() { return this.nextElementSibling; }
  get nextElementSibling() { return this.parentNode.children[this.parentNode.children.indexOf(this)+1]; }
  get previousElementSibling() { return this.parentNode.children[this.parentNode.children.indexOf(this)-1]; }
  getBoundingClientRect() {
    if (this.id === 'ext-tagbar') return {left: 0, right: 100};
    const left = this.parentNode.children.indexOf(this)*50 - this.parentNode.scrollLeft;
    return {left, right: left + 50};
  }
  querySelectorAll() { return []; }
  querySelector(selector) {
    return this.children.find(child => selector === '[tabindex="0"]' ? child.tabIndex === 0 :
      child.classList.contains(selector.slice(1)));
  }
}
const panel = new Element(), grid = new Element(), badge = new Element();
grid.id = 'ext-grid'; panel.appendChild(grid);
const document = {
  createElement: () => new Element(), addEventListener() {},
  getElementById: id => id === 'ext-count' ? badge : panel.children.find(child => child.id === id),
  querySelector(selector) {
    const wrap = panel.querySelector('.grid-search');
    return wrap && selector.endsWith(']') ? wrap : wrap?.firstChild;
  }
};
const window = {}, t = key => key, onLangChange = () => {}, applyI18n = () => {}, allShellWins = () => [];
function key(target, key, extra) {
  const event = {key, target, currentTarget: target.parentNode === bar ? bar : target,
    preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...extra};
  event.currentTarget.listeners.keydown(event);
  return !!event.defaultPrevented;
}
`
	const checks = `
renderExtensionCard = () => new Element();
const rows = [{name:'paper', tags:['alpha','beta']}, {name:'ink', tags:['gamma']}];
renderExtensionGrid(rows);
const bar = document.getElementById('ext-tagbar'), input = extSearchInput();
const stops = () => bar.children.filter(chip => chip.tabIndex === 0);
assert.deepEqual(stops(), [bar.firstChild]);
assert.ok(key(bar.firstChild, 'End'));
assert.equal(document.activeElement, bar.lastElementChild);
assert.ok(bar.lastElementChild.getBoundingClientRect().right <= 100);
assert.equal(_extTagMode, 'all');
for (const name of ['Tab','Enter',' ','Escape']) assert.ok(!key(document.activeElement, name));
assert.ok(!key(document.activeElement, 'Home', {metaKey:true}));
assert.ok(key(document.activeElement, 'ArrowLeft'));
assert.equal(document.activeElement, bar.children[2]);
assert.ok(key(document.activeElement, 'Home'));
assert.ok(key(document.activeElement, 'ArrowRight'));
_extBatch.toggleSelection('ink');
document.activeElement.listeners.click();
assert.equal(_extTagKey, 'alpha');
assert.deepEqual(stops(), [document.activeElement]);
assert.equal(_extBatch.has('ink'), false);
assert.equal(badge.textContent, '1/2');
assert.equal(badge['aria-live'], 'polite');
input.focus({preventScroll:true});
input.listeners.compositionstart();
input.value = 'ink';
input.listeners.input({isComposing:true});
renderExtensionGrid(rows);
assert.deepEqual(visibleExtensionNames(), ['paper']);
assert.ok(!key(input, 'Escape'));
input.listeners.compositionend();
assert.equal(badge.textContent, '0/2');
assert.equal(document.activeElement, input);
assert.ok(!key(input, 'Escape', {keyCode:229}));
assert.ok(key(input, 'Escape'));
assert.equal(input.value, '');
assert.equal(_extTagKey, 'alpha');
assert.ok(!key(input, 'Escape'));
input.value = 'ink'; input.listeners.input({});
const clear = grid.firstChild.querySelector('.ext-filter-clear');
clear.focus({preventScroll:true}); clear.listeners.click({stopPropagation(){}});
assert.equal(document.activeElement, input);
assert.equal(badge.textContent, '2');
_extBatch.toggleSelection('paper');
bar.firstChild.focus({preventScroll:true});
renderExtensionGrid([]);
assert.equal(document.activeElement, input);
assert.ok(!document.getElementById('ext-tagbar'));
renderExtensionGrid(rows);
assert.deepEqual(_extBatch.selected(), []);
`
	_, search, ok := strings.Cut(readAssetLF(t, "static/js/util.js"), "function ensureGridSearch(")
	if !ok {
		t.Fatal("missing grid search")
	}
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(setup + "function ensureGridSearch(" + search +
		readAssetLF(t, "static/js/batch-bar.js") + readAssetLF(t, "static/js/extensions.js") + checks)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension filter interaction: %v\n%s", err, out)
	}
}
