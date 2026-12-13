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
const input = { value: '', dispatchEvent: e => events.push(e.type) };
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
assert.deepEqual(events, ['input']);
checkVisible(['archive', 'draft', 'paper-copy', 'paper-note', 'scan']);
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(setup + readAssetLF(t, "static/js/extensions.js") + checks)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extension tag filter: %v\n%s", err, out)
	}
}
