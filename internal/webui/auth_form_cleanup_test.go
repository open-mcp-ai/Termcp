package webui

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestTheAnsweredChallengeFormLeavesTheWindow pins one bug found by driving the
// real page through a keyboard-interactive connect.
//
// The form is not HIDDEN when the answer is accepted — the terminal instance is
// absolutely positioned over it, so it keeps its layout box and, more to the
// point, its input stays in the tab order and its submit handler stays live on a
// window nobody can see the form in. What the person sees is a working terminal;
// what the DOM holds is a second, invisible copy of a form that has already been
// answered.
//
// finalizePendingShellWindow is the single place every success path goes through
// (the ordinary connect, the answered challenge, the restored session), so the
// removal belongs there and this test watches that one function rather than the
// page: driving a real sshd + browser for it would be a slower way to assert the
// same decision.
func TestTheAnsweredChallengeFormLeavesTheWindow(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; cannot execute the window's own finalize step")
	}
	body := readAssetLF(t, "static/js/terminal-window.js")
	fn := between(t, body, "function finalizePendingShellWindow(", "\n/**")

	const script = `
const fs = require('fs');
const vm = require('vm');

const sandbox = { removed: [], created: 0 };
sandbox.created = 0;
sandbox.sandbox = sandbox;
vm.createContext(sandbox);
// The window's own helpers are not what this test is about; the stub names them
// so the extracted function can run, and createChannelTab counts that the rest
// of the finalize still ran.
vm.runInContext([
  'function setWindowLinkState() {}',
  'function _wireChannelTabBar() {}',
  'function _initShellWindowUI() {}',
  'function wireReviewBar() {}',
  'function applyApprovalModeFromSnapshot() {}',
  'function stripSessionPrefix(s) { return s; }',
  'function refreshSessionTabbar() {}',
  'function createChannelTab() { sandbox.created++; }',
].join('\n'), sandbox);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), sandbox);

function el(cls) {
  return { className: cls, remove: function () { sandbox.removed.push(cls); }, textContent: '' };
}
const pend = el('.shell-pending');
const form = el('.shell-auth');
const win = {
  parentNode: {},
  querySelector: function (sel) {
    if (sel === '.shell-pending') return pend;
    if (sel === '.shell-auth') return form;
    return null;
  },
};
sandbox.win = win;
vm.runInContext('finalizePendingShellWindow(win, "asking", "a1f3", "a1f3", null, {index: 1})', sandbox);

const removed = sandbox.removed.join(',');
console.log('removed: ' + removed + ' | createChannelTab calls: ' + sandbox.created);
// Both must go: the pending placeholder is the dial that is over, and the form is
// the question that was answered. A window that keeps either one is showing a
// state it is no longer in.
if (removed !== '.shell-pending,.shell-auth') {
  console.log('FAIL the window kept a node it was done with: ' + removed);
  process.exit(1);
}
if (sandbox.created !== 1) {
  console.log('FAIL the channel was not created (the removal must not short-circuit the rest)');
  process.exit(1);
}
console.log('OK');
`
	tmp := t.TempDir()
	fnPath := filepath.Join(tmp, "finalize.js")
	if err := os.WriteFile(fnPath, []byte(fn), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "probe.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, scriptPath, fnPath).CombinedOutput()
	if err != nil {
		t.Fatalf("the answered challenge form must be removed from the window, not left behind it:\n%s", out)
	}
	t.Logf("%s", out)
}
