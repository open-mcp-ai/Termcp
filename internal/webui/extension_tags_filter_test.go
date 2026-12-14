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
const scan = { name: 'scan', description: 'Paper', tags: [' OCR ', 'ocr', 'Fine  Print'], keywords: ['Lens'] };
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
assert.ok(extMatchesNeedle(scan, 'fine print'));
assert.equal(extMatchesNeedle(scan, 'fine missing'), false);
assert.equal(extTagCatalog(_extRows, '').byKey.ocr.count, 2);

function checkVisible(expected) {
  assert.deepEqual(extVisibleRows().map(row => row.name), expected);
  assert.deepEqual(visibleExtensionNames(), expected);
  assert.deepEqual(_extBatch.names(), expected, 'batch must exclude hidden rows');
}
input.value = 'paper lens ocr';
checkVisible(['scan']);
input.value = '';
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
// OCR still leads by total coverage even though the search leaves a three-way tie.
assert.deepEqual(catalog.tags.map(tag => tag.key), ['ocr', 'fine  print', 'print', 'storage']);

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
	runExtensionFilterJS(t, `
const rows = [{name:'paper', tags:['alpha','beta']}, {name:'ink', tags:['gamma']}];
renderExtensionGrid(rows);
const bar = document.getElementById('ext-tagbar'), input = extSearchInput();
assert.equal(actions.firstChild.firstChild, input);
assert.equal(bar.nextElementSibling, head);
assert.equal(head.nextElementSibling, grid);
assert.equal(head.hidden, true);
setExtensionView('list');
assert.equal(head.hidden, false);
const stops = () => bar.children.filter(chip => chip.tabIndex === 0);
const visible = bar.children.filter(chip => !chip.hidden);
assert.deepEqual(stops(), [bar.firstChild]);
assert.ok(key(bar.firstChild, 'End'));
assert.equal(document.activeElement, visible.at(-1));
assert.deepEqual(stops(), [document.activeElement]);
assert.equal(_extTagMode, 'all');
for (const name of ['Tab','Enter',' ','Escape']) assert.ok(!key(document.activeElement, name));
assert.ok(!key(document.activeElement, 'Home', {metaKey:true}));
assert.ok(key(document.activeElement, 'ArrowLeft'));
assert.equal(document.activeElement, visible.at(-2));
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
assert.equal(head.hidden, true);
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
assert.equal(head.hidden, true);
assert.equal(document.activeElement, input);
assert.ok(!document.getElementById('ext-tagbar'));
renderExtensionGrid(rows);
assert.deepEqual(_extBatch.selected(), []);
`)
}

func TestExtensionListSort(t *testing.T) {
	runExtensionFilterJS(t, `
setExtensionView('list');
const sample = [
  {name:'doc-c', status:'available'}, {name:'doc-b', status:'idle'},
  {name:'doc-a', status:'idle'}, {name:'other', status:'disabled'}
].map(row => ({...row, tags:['alpha']}));
sample.push({name:'doc-d', status:'idle', tags:['beta']});
renderExtensionGrid(sample);
extSelectTag('tag', 'alpha');
const input = extSearchInput();
input.value = 'doc'; input.listeners.input({});
_extBatch.toggleSelection('doc-b');
function order(names, button, direction) {
  assert.deepEqual(grid.children.map(card => card.name), names.split(' '));
  assert.equal(head.hidden, !button);
  if (button) {
    assert.equal(button.getAttribute('data-direction'), direction);
    assert.equal(button.getAttribute('aria-pressed'), 'true');
  }
  assert.deepEqual(_extBatch.selected(), ['doc-b']);
  assert.deepEqual([input.value, _extTagMode, _extTagKey], ['doc', 'tag', 'alpha']);
}
byName.listeners.click();
order('doc-c doc-b doc-a', byName, 'desc');
byName.listeners.click();
order('doc-a doc-b doc-c', byName, 'asc');
byStatus.listeners.click();
order('doc-c doc-a doc-b', byStatus, 'asc');
byStatus.listeners.click();
order('doc-a doc-b doc-c', byStatus, 'desc');
byStatus.listeners.click();
renderExtensionGrid(sample.slice().reverse());
order('doc-c doc-a doc-b', byStatus, 'asc');
setExtensionView('grid');
order('doc-a doc-b doc-c');
`)
}

func runExtensionFilterJS(t *testing.T, checks string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	const setup = `
const assert = require('assert').strict;
class Element {
  children = []; listeners = {}; className = '';
  classList = { add() {}, contains: name => this.className.split(' ').includes(name) };
  setAttribute(key, value) { this[key] = value; }
  getAttribute(key) { return this[key]; }
  addEventListener(type, listener) { this.listeners[type] = listener; }
  dispatchEvent(event) { this.listeners[event.type](event); }
  focus(options) { assert.ok(options.preventScroll); document.activeElement = this; }
  contains(child) { return this.children.includes(child); }
  appendChild(child) { this.insertBefore(child, null); }
  insertBefore(child, before) {
    if (child.parentNode) child.parentNode.removeChild(child);
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, child);
    child.parentNode = child.parentElement = this;
  }
  removeChild(child) { this.children.splice(this.children.indexOf(child), 1); child.parentNode = child.parentElement = null; }
  get firstChild() { return this.children[0]; }
  get firstElementChild() { return this.firstChild; }
  get lastElementChild() { return this.children.at(-1); }
  get nextSibling() { return this.nextElementSibling; }
  get nextElementSibling() { return this.parentNode.children[this.parentNode.children.indexOf(this)+1]; }
  get previousElementSibling() { return this.parentNode.children[this.parentNode.children.indexOf(this)-1]; }
  getBoundingClientRect() { return {left: 0, right: 0, width: 0}; }
  querySelectorAll() { return []; }
  querySelector(selector) {
    return this.children.find(child => selector === '[tabindex="0"]' ? child.tabIndex === 0 :
      child.classList.contains(selector.slice(1)));
  }
}
const panel = new Element(), grid = new Element(), badge = new Element();
const head = new Element(), toggle = new Element(), actions = new Element();
actions.appendChild(toggle);
head.id = 'ext-list-head'; head.hidden = true; panel.appendChild(head);
const [byName, byStatus] = ['name','status'].map(key => {
  const button = new Element();
  button.setAttribute('data-ext-sort', key);
  button.setAttribute('aria-pressed', String(key === 'name'));
  if (key === 'name') button.setAttribute('data-direction', 'asc');
  head.appendChild(button);
  return button;
});
head.querySelectorAll = selector => selector === '[data-ext-sort]' ? head.children : [];
grid.id = 'ext-grid'; panel.appendChild(grid);
const document = {
  createElement: () => new Element(), addEventListener() {},
  getElementById: id => id === 'ext-head-actions' ? actions : id === 'ext-view-toggle' ? toggle : id === 'ext-count' ? badge : panel.children.find(child => child.id === id),
  querySelector(selector) {
    const wrap = actions.querySelector('.grid-search') || panel.querySelector('.grid-search');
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
	const cards = `
renderExtensionCard = row => Object.assign(new Element(), {name:row.name});
`
	_, search, ok := strings.Cut(readAssetLF(t, "static/js/util.js"), "function ensureGridSearch(")
	if !ok {
		t.Fatal("missing grid search")
	}
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(setup + "function ensureGridSearch(" + search +
		readAssetLF(t, "static/js/batch-bar.js") + readAssetLF(t, "static/js/extensions.js") + cards + checks)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension filter interaction: %v\n%s", err, out)
	}
}
