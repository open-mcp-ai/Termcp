package webui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The default field look in a dialog must stay LOSABLE.
//
// base.css gives every input/textarea/select in `.modal-body` a default box, and
// each dialog refines it for its own fields: `.conn-field input` picks the 0.85rem
// font the connection form was designed around, `.psw-wrap .psw-input` reserves
// 28px on the right for the reveal button, `.cs-name-row input` drops the bottom
// margin inside its flex row, `.cs-filter` is a 12px filter chip.
//
// Those refinements all score (0,1,1)–(0,2,1). When the default was written as
// `input:not([type="checkbox"]):not([type="radio"])` it scored (0,3,1) — one point
// above every one of them — so none of them ever applied. The visible defect that
// started this: the password field took the default 8px/10px padding instead of
// 4px/28px/4px/8px, so the value ran under the eye button, and its 12px bottom
// margin made the wrap taller than the field, hanging the button 12px below it.
//
// A source-text assertion cannot see a cascade, so this measures the computed
// styles of the real dialog in a real browser, on the real index.html.
func TestModalFieldDefaultsStayOverridableByTheDialog(t *testing.T) {
	chrome := findChrome()
	if chrome == "" {
		t.Skip("no Chrome or Edge installed; cannot measure the cascade")
	}
	dir := t.TempDir()
	copyEmbeddedAssets(t, dir)
	index := filepath.Join(dir, "index.html")

	// The probe waits for the page's own functions and for the stylesheet to have
	// applied — an @import'd sheet lands after the script can run, and a
	// measurement before it measures the browser's default box, not the app's.
	script := `
(function () {
  function report(obj) { document.title = 'RESULT::' + JSON.stringify(obj); }
  var deadline = Date.now() + 30000;

  function stylesApplied() {
    var m = document.querySelector('#modal-conn .modal');
    return !!m && getComputedStyle(m).maxHeight !== 'none';
  }

  (function ready() {
    if (typeof openConnModal === 'function' && stylesApplied()) return run();
    if (Date.now() > deadline) return report({ error: 'the dialog never came up, or its stylesheet never applied' });
    setTimeout(ready, 50);
  })();

  function box(el) {
    var s = getComputedStyle(el);
    var r = el.getBoundingClientRect();
    return { paddingTop: s.paddingTop, paddingRight: s.paddingRight, paddingBottom: s.paddingBottom,
             paddingLeft: s.paddingLeft, marginBottom: s.marginBottom, fontSize: s.fontSize,
             top: r.top, bottom: r.bottom, right: r.right, height: r.height };
  }

  function run() {
    try {
      openConnModal(false);
      var wrap = document.getElementById('conn-f-password-wrap');
      if (!wrap) return report({ error: 'the dialog has no password field' });
      var input = document.getElementById('conn-f-password');
      var eye = wrap.querySelector('.psw-eye');
      if (!input || !eye) return report({ error: 'the password field lost its reveal button' });
      input.value = 'hunter2hunter2hunter2hunter2';

      var host = document.getElementById('conn-f-host');
      var filter = document.getElementById('config-storage-key-filter');
      var name = document.getElementById('key-form-name');
      report({
        password: box(input),
        eye: box(eye),
        host: host ? box(host) : null,
        filter: filter ? box(filter) : null,
        name: name ? box(name) : null
      });
    } catch (e) {
      report({ error: String((e && e.message) || e) });
    }
  }
})();
`
	if err := os.WriteFile(filepath.Join(dir, "fieldprobe.js"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	page = []byte(strings.Replace(string(page), "</body>", `<script src="fieldprobe.js"></script></body>`, 1))
	if err := os.WriteFile(index, page, 0o600); err != nil {
		t.Fatal(err)
	}

	dom := renderedProbeDOMSized(t, chrome, index, 1280, 900)
	out := modalFieldProbe(t, dom)
	if out.Error != "" {
		t.Fatalf("the probe could not measure the dialog: %s", out.Error)
	}
	t.Logf("password=%+v eye=%+v host=%+v filter=%+v name=%+v",
		out.Password, out.Eye, out.Host, out.Filter, out.Name)

	// The password field's own rule: 4px 8px, 28px on the right for the button.
	if out.Password.PaddingRight != "28px" || out.Password.PaddingLeft != "8px" {
		t.Errorf("the password field kept the default padding %s %s; its own rule wants 8px left and 28px right",
			out.Password.PaddingTop, out.Password.PaddingRight)
	}
	// And no bottom margin, so the reveal button cannot hang below the field.
	if out.Password.MarginBottom != "0px" {
		t.Errorf("the password field's bottom margin is %s; .psw-wrap owns that gap, not the input", out.Password.MarginBottom)
	}
	if out.Eye.Top < out.Password.Top-0.5 || out.Eye.Bottom > out.Password.Bottom+0.5 {
		t.Errorf("the reveal button (%.0f–%.0f) is not inside the field (%.0f–%.0f): text and click area overlap the field's edge",
			out.Eye.Top, out.Eye.Bottom, out.Password.Top, out.Password.Bottom)
	}
	if out.Eye.Right > out.Password.Right+0.5 {
		t.Errorf("the reveal button ends at %.0f, past the field's edge at %.0f", out.Eye.Right, out.Password.Right)
	}

	// A second field whose rule lost the same way, so this fails for the class of
	// defect and not only for the password box: `.conn-field input` asks for a
	// 0.85rem font (13.6px), the default wants 16px.
	if out.Host != nil && out.Host.FontSize == out.Name.FontSize {
		t.Errorf("a .conn-field input is %s, the same as a plain dialog input; .conn-field's own rule does not apply",
			out.Host.FontSize)
	}
	// `.cs-filter` is built inside a modal body and asks for a 12px font.
	if out.Filter != nil && out.Filter.FontSize != "12px" {
		t.Errorf("a .cs-filter input is %s; its own rule (12px) does not apply", out.Filter.FontSize)
	}
}

type modalFieldBox struct {
	PaddingTop    string  `json:"paddingTop"`
	PaddingRight  string  `json:"paddingRight"`
	PaddingBottom string  `json:"paddingBottom"`
	PaddingLeft   string  `json:"paddingLeft"`
	MarginBottom  string  `json:"marginBottom"`
	FontSize      string  `json:"fontSize"`
	Top           float64 `json:"top"`
	Bottom        float64 `json:"bottom"`
	Right         float64 `json:"right"`
	Height        float64 `json:"height"`
}

type modalFieldProbeOut struct {
	Error    string         `json:"error"`
	Password modalFieldBox  `json:"password"`
	Eye      modalFieldBox  `json:"eye"`
	Host     *modalFieldBox `json:"host"`
	Filter   *modalFieldBox `json:"filter"`
	Name     *modalFieldBox `json:"name"`
}

func modalFieldProbe(t *testing.T, dom string) modalFieldProbeOut {
	t.Helper()
	m := regexp.MustCompile(`(?s)<title>(.*?)</title>`).FindStringSubmatch(dom)
	if m == nil {
		t.Fatal("the probe page produced no title")
	}
	const marker = "RESULT::"
	i := strings.Index(m[1], marker)
	if i < 0 {
		t.Fatalf("the probe did not report; the page never ran it: %.160q", m[1])
	}
	var out modalFieldProbeOut
	if err := json.Unmarshal([]byte(htmlUnescape(m[1][i+len(marker):])), &out); err != nil {
		t.Fatalf("decoding the probe's measurement: %v", err)
	}
	return out
}
