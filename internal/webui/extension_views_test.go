package webui

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestExtensionViewButton(t *testing.T) {
	tags := regexp.MustCompile(`<(\w+)\b[^>]*\bid=["']ext-view-toggle["'][^>]*>`).FindAllStringSubmatch(readAssetLF(t, "index.html"), -1)
	if len(tags) != 1 || tags[0][1] != "button" {
		t.Fatalf("want one native #ext-view-toggle button, got %v", tags)
	}
}

func runExtensionViewJS(t *testing.T, checks string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	const setup = `
const assert = require('assert').strict;
const t = (key, args) => args?.names || key, tCount = (one, many, args) => String(args.count);
const onLangChange = () => {};
const input = {value:'paper'}, prefs = new Map();
const localStorage = {getItem: k => prefs.get(k), setItem: (k,v) => prefs.set(k,v)};
let requests = 0;
const fetch = () => { requests++; throw Error('unexpected request'); };
const window = {localStorage, fetch};
function element() {
  const desc = {classList: new Set()};
  return {
    dataset: {}, classList: {toggle() {}}, addEventListener() {},
    setAttribute(k,v) { this[k] = v; }, getAttribute(k) { return this[k]; },
    querySelectorAll: () => [], querySelector: selector => selector === ".ext-card-desc" ? desc : null
  };
}
const grid = element(), toggle = element();
const document = {
  addEventListener() {},
  createElement: element, querySelector: () => input,
  getElementById: id => ({'ext-grid':grid, 'ext-view-toggle':toggle})[id]
};
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(setup + readAssetLF(t, "static/js/util.js") +
		readAssetLF(t, "static/js/batch-bar.js") + readAssetLF(t, "static/js/extensions.js") + checks)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension view: %v\n%s", err, out)
	}
}

func TestExtensionViewSwitch(t *testing.T) {
	runExtensionViewJS(t, `
_extRows = [{name:'paper', tags:['ocr']}];
_extTagMode = 'tag';
_extTagKey = 'ocr';
_extBatch.toggleSelection('paper');
function check(view) {
  setExtensionView(view);
  assert.equal(grid.getAttribute('data-ext-view') ?? grid.dataset.extView, view);
  assert.deepEqual([_extTagMode, _extTagKey, input.value], ['tag', 'ocr', 'paper']);
  assert.deepEqual(_extBatch.selected(), ['paper']);
  assert.equal(requests, 0);
}
for (const view of ['list', 'grid']) {
  check(view);
  assert.equal(prefs.get('termcp.extView'), view);
}
localStorage.getItem = localStorage.setItem = () => { throw Error('storage blocked'); };
check('list');
`)
}

func TestExtensionViewCard(t *testing.T) {
	runExtensionViewJS(t, `
function card(row, detail) {
  const html = renderExtensionCard({name:'paper', ...row}).innerHTML;
  const main = html.slice(html.indexOf('entry-card-main'));
  assert.deepEqual(Array.from(main.matchAll(/<div class="([^"]+)"/g), m => m[1]),
    ['conn-nm-row', 'ext-card-desc', 'node-meta']);
  const meta = main.match(/<div class="node-meta">([\s\S]*?)<\/div>/)[1];
  assert.match(meta, /node-status.*ext-card-switch/s);
  assert.equal((html.match(/ext-card-detail/g) || []).length, detail ? 1 : 0);
  if (detail) {
    const classes = meta.match(/<span class="([^"]*\bext-card-detail\b[^"]*)"/)[1];
    assert.ok(classes.split(' ').includes(detail), classes);
  }
  return html;
}
card({status:'idle'});
const failure = {reason:'broken <mark> & "quoted"'};
const row = {status:'unavailable', failure, needs:['scan'], host_count:2};
const failed = card(row, 'ext-fail');
assert.match(failed, /broken &lt;mark&gt; &amp;/);
assert.doesNotMatch(failed, /<mark>|ext-needs|ext-scope/);
card({status:'idle', needs:['scan']}, 'ext-needs');
const recovered = card({status:'available', failure, host_count:2}, 'ext-scope');
assert.doesNotMatch(recovered, /broken|ext-fail/);
`)
}

func TestExtensionDescriptionFallback(t *testing.T) {
	runExtensionViewJS(t, `
function check(description, tags, text, fallback) {
  const tile = renderExtensionCard({name:'paper', status:'idle', description, tags});
  const desc = tile.querySelector('.ext-card-desc');
  assert.equal(desc.textContent, text);
  assert.equal(desc.title, text);
  assert.equal(desc.classList.has('is-tag-fallback'), fallback);
}
const tags = [' OCR ', 'ocr', ' ', 'Fine Print'];
check(' Scan ', tags, 'Scan', false);
check('  ', tags, 'OCR · Fine Print', true);
check(undefined, ['<mark>'], '<mark>', true);
check(null, [' ', null], '', false);
`)
}
