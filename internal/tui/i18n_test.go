package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The TUI ships three flat catalogs (en, zh-Hans, zh-Hant) in
// i18n_catalog.go and looks every user-visible string up through T(). These
// tests keep the three tables in lockstep and catch the two failures that are
// invisible to the compiler and to a zh-Hans render test: a key that exists in
// one language only (renders as the raw key for the others) and a key nothing
// references (dead weight that drifts).

// tuiKeyRe is the allowed key shape (dotted lowercase/camelCase segments); it
// also rejects a sentence used as a key.
var tuiKeyRe = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-z][a-zA-Z0-9]*)+$`)

var tuiCatalogs = map[string]map[string]string{
	LangEN:     catalogEN,
	LangZhHans: catalogZhHans,
	LangZhHant: catalogZhHant,
}

func sortedTuiKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func placeholderSet(s string) []string {
	ms := placeholderRe.FindAllStringSubmatch(s, -1)
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m[1])
	}
	sort.Strings(out)
	return out
}

// TestTUIMasterCatalogsHaveIdenticalKeys is the core invariant: en is
// authoritative and both Chinese catalogs cover exactly the same keys, with
// the same {placeholders} and the same interpolation slots.
func TestTUIMasterCatalogsHaveIdenticalKeys(t *testing.T) {
	for _, key := range sortedTuiKeys(catalogEN) {
		if !tuiKeyRe.MatchString(key) {
			t.Errorf("catalog key %q does not match %s; keys are dotted paths, never a sentence", key, tuiKeyRe)
		}
		if strings.TrimSpace(catalogEN[key]) == "" {
			t.Errorf("catalog key %q has an empty en value", key)
		}
	}
	for _, lang := range []string{LangZhHans, LangZhHant} {
		cat := tuiCatalogs[lang]
		for _, key := range sortedTuiKeys(cat) {
			if _, ok := catalogEN[key]; !ok {
				t.Errorf("%s has key %q that en does not; the three catalogs must be identical", lang, key)
			}
		}
		for _, key := range sortedTuiKeys(catalogEN) {
			v, ok := cat[key]
			if !ok {
				t.Errorf("%s is missing key %q", lang, key)
				continue
			}
			if strings.TrimSpace(v) == "" {
				t.Errorf("%s has an empty value for %q", lang, key)
			}
			if a, b := placeholderSet(catalogEN[key]), placeholderSet(v); !equalStrings(a, b) {
				t.Errorf("%s {%v} placeholders do not match en {%v} for %q", lang, b, a, key)
			}
		}
	}
	t.Logf("%d keys x %d languages", len(catalogEN), len(tuiCatalogs))
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestTUIZhHantIsHandWritten asserts the Traditional catalog is a real
// translation rather than an empty or copy-pasted table: most entries differ
// from zh-Hans and the Taiwan vocabulary the plan names is actually present.
func TestTUIZhHantIsHandWritten(t *testing.T) {
	if len(catalogZhHans) != len(catalogZhHant) {
		t.Fatalf("zh-Hans has %d keys, zh-Hant has %d", len(catalogZhHans), len(catalogZhHant))
	}
	if len(catalogZhHant) < 50 {
		t.Fatalf("only %d zh-Hant entries; the catalog looks truncated", len(catalogZhHant))
	}
	differ := 0
	for k, v := range catalogZhHant {
		if catalogZhHans[k] != v {
			differ++
		}
	}
	if differ < len(catalogZhHant)/2 {
		t.Errorf("only %d of %d zh-Hant values differ from zh-Hans; the Traditional catalog looks like a copy", differ, len(catalogZhHant))
	}
	joined := strings.Builder{}
	for _, v := range catalogZhHant {
		joined.WriteString(v)
	}
	for _, word := range []string{"工作階段", "視窗", "檔案", "連線", "審閱", "佇列"} {
		if !strings.Contains(joined.String(), word) {
			t.Errorf("zh-Hant catalog never uses the Taiwan term %q", word)
		}
	}
}

// tuiSourceKeys parses the non-test TUI sources and returns every string
// literal equal to a catalog key (the reference set) and every literal passed
// to T/TCount as a key (the call sites, where a typo would otherwise render on
// screen as the raw key).
func tuiSourceKeys(t *testing.T) (referenced map[string]bool, callKeys []string) {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	referenced = map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "i18n_catalog.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				idx := keyArgIndexes(call)
				for _, i := range idx {
					if i >= 0 && i < len(call.Args) {
						if lit, ok := call.Args[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							callKeys = append(callKeys, lit.Value)
						}
					}
				}
			}
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				referenced[s] = true
			}
			return true
		})
	}
	return referenced, callKeys
}

// keyArgIndexes names the argument positions of T/TCount that hold a catalog
// key: T(lang, key, params) and TCount(lang, one, other, count, params) take
// the key(s) from index 1, while the Model methods m.T(key, params) and
// m.TCount(one, other, count, params) start at index 0.
func keyArgIndexes(call *ast.CallExpr) []int {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		switch fn.Name {
		case "T":
			return []int{1}
		case "TCount":
			return []int{1, 2}
		}
	case *ast.SelectorExpr:
		switch fn.Sel.Name {
		case "T":
			return []int{0}
		case "TCount":
			return []int{0, 1}
		}
	}
	return nil
}

// TestTUIKeysReferencedFromSource guards both directions: every key a T call
// names exists in the catalog (a typo must fail here, not only on screen), and
// every catalog key is referenced somewhere in the package (no orphans).
func TestTUIKeysReferencedFromSource(t *testing.T) {
	referenced, callKeys := tuiSourceKeys(t)
	for _, lit := range callKeys {
		key, err := strconv.Unquote(lit)
		if err != nil {
			t.Errorf("unquotable key literal %s: %v", lit, err)
			continue
		}
		if _, ok := catalogEN[key]; !ok {
			t.Errorf("source references unknown catalog key %q", key)
		}
	}
	var orphans []string
	for _, key := range sortedTuiKeys(catalogEN) {
		if !referenced[key] {
			orphans = append(orphans, key)
		}
	}
	if len(orphans) > 0 {
		t.Errorf("catalog keys no source file references (dead entries): %s", strings.Join(orphans, ", "))
	}
}

// TestTUIWebKeysKeepWebTranslations: entries whose concept matches the Web UI
// reuse its key and its translation, so the two clients say the same thing in
// every language. Only keys the Web catalog actually has are checked.
func TestTUIWebKeysKeepWebTranslations(t *testing.T) {
	webPath := filepath.Join("..", "webui", "assets", "static", "js", "i18n-catalog.js")
	body, err := os.ReadFile(webPath)
	if err != nil {
		t.Skipf("web catalog not available: %v", err)
	}
	web := parseWebCatalog(t, string(body))
	shared := 0
	for _, key := range sortedTuiKeys(catalogEN) {
		if _, ok := web[LangEN][key]; !ok {
			continue // a tui.* entry; the Web UI has no such key
		}
		for _, lang := range []string{LangEN, LangZhHans, LangZhHant} {
			want, ok := web[lang][key]
			if !ok {
				t.Errorf("the Web catalog has %q in en but not in %s", key, lang)
				continue
			}
			shared++
			if got := tuiCatalogs[lang][key]; got != want {
				t.Errorf("shared key %q diverges from the Web catalog in %s: tui has %q, web has %q", key, lang, got, want)
			}
		}
	}
	if shared == 0 {
		t.Error("no key in the TUI catalog appears in the Web catalog; the shared vocabulary is gone")
	}
}

var (
	webCatalogLangRe  = regexp.MustCompile(`(?m)^  (en|'zh-Hans'|'zh-Hant'): \{$`)
	webCatalogEntryRe = regexp.MustCompile(`(?m)^    '([^']+)': '([^']*)',?$`)
)

// parseWebCatalog reads the Web UI's i18n-catalog.js into lang -> key -> value.
// It is deliberately regex-based (like internal/webui/i18n_test.go): the
// catalog is a flat literal and the repo stays free of node/npm.
func parseWebCatalog(t *testing.T, body string) map[string]map[string]string {
	t.Helper()
	locs := webCatalogLangRe.FindAllStringSubmatchIndex(body, -1)
	if len(locs) != 3 {
		t.Fatalf("found %d language blocks in the web catalog, want 3", len(locs))
	}
	out := map[string]map[string]string{}
	for i, loc := range locs {
		lang := strings.Trim(body[loc[2]:loc[3]], "'")
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		entries := map[string]string{}
		for _, m := range webCatalogEntryRe.FindAllStringSubmatch(body[loc[1]:end], -1) {
			entries[m[1]] = m[2]
		}
		if len(entries) == 0 {
			t.Fatalf("web catalog %s parsed to zero entries", lang)
		}
		out[lang] = entries
	}
	return out
}

func TestTInterpolatesAndFallsBack(t *testing.T) {
	cases := []struct {
		name   string
		lang   string
		key    string
		params map[string]string
		want   string
	}{
		{"plain", LangEN, "lang.label", nil, "Language"},
		{"zh-Hans", LangZhHans, "lang.label", nil, "界面语言"},
		{"zh-Hant", LangZhHant, "lang.label", nil, "介面語言"},
		{"interpolate", LangEN, "tui.op.failed", map[string]string{"action": "Delete shell"}, "Delete shell failed"},
		{"interpolate zh", LangZhHans, "tui.op.failed", map[string]string{"action": "删除 shell"}, "删除 shell失败"},
		{"unknown placeholder stays", LangEN, "tui.op.failed", map[string]string{"other": "x"}, "{action} failed"},
		{"no params leaves placeholder", LangEN, "tui.op.failed", nil, "{action} failed"},
		{"two params", LangEN, "tui.approvals.detail.other", map[string]string{"source": "mcp", "count": "2", "kind": "file write"}, " mcp · needs 2 approvals · file write"},
		{"unknown language falls back to en", "xx", "lang.label", nil, "Language"},
		{"missing key returns key", LangEN, "tui.no.such.key", nil, "tui.no.such.key"},
		{"missing key in zh returns key", LangZhHans, "tui.no.such.key", nil, "tui.no.such.key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := T(c.lang, c.key, c.params); got != c.want {
				t.Errorf("T(%q, %q, %v) = %q, want %q", c.lang, c.key, c.params, got, c.want)
			}
		})
	}
}

// TestTFallsBackToEnglishForMissingKey pins current language -> en -> key.
func TestTFallsBackToEnglishForMissingKey(t *testing.T) {
	const key = "tui.badge.exited"
	orig, had := catalogZhHans[key]
	delete(catalogZhHans, key)
	t.Cleanup(func() { catalogZhHans[key] = orig })
	_ = had
	if got := T(LangZhHans, key, nil); got != catalogEN[key] {
		t.Errorf("missing zh-Hans key did not fall back to en: got %q, want %q", got, catalogEN[key])
	}
}

func TestTCountPicksSingularOrPlural(t *testing.T) {
	if got := TCount(LangEN, "tui.scroll.indicator.one", "tui.scroll.indicator.other", 1, nil); !strings.Contains(got, " 1 line ") || strings.Contains(got, "lines") {
		t.Errorf("one line: %q", got)
	}
	if got := TCount(LangEN, "tui.scroll.indicator.one", "tui.scroll.indicator.other", 7, nil); !strings.Contains(got, " 7 lines ") {
		t.Errorf("seven lines: %q", got)
	}
	got := TCount(LangEN, "tui.approvals.detail.one", "tui.approvals.detail.other", 1, map[string]string{"source": "mcp", "kind": "file write"})
	if want := " mcp · needs 1 approval · file write"; got != want {
		t.Errorf("TCount with params = %q, want %q", got, want)
	}
	if got := TCount(LangZhHans, "tui.approvals.detail.one", "tui.approvals.detail.other", 2, map[string]string{"source": "mcp", "kind": "x"}); got != " mcp · 需要 2 人批准 · x" {
		t.Errorf("zh-Hans count = %q", got)
	}
}

func TestLangFromLocale(t *testing.T) {
	cases := map[string]string{
		"":                LangEN,
		"C":               LangEN,
		"POSIX":           LangEN,
		"en_US.UTF-8":     LangEN,
		"en-US":           LangEN,
		"en_GB":           LangEN,
		"zh_CN.UTF-8":     LangZhHans,
		"zh_CN.GB18030":   LangZhHans,
		"zh-CN":           LangZhHans,
		"zh_SG.UTF-8":     LangZhHans,
		"zh":              LangZhHans,
		"zh_TW.UTF-8":     LangZhHant,
		"zh_TW.Big5@cjk":  LangZhHant,
		"zh-TW":           LangZhHant,
		"zh_HK.UTF-8":     LangZhHant,
		"zh_MO":           LangZhHant,
		"zh-Hant":         LangZhHant,
		"zh-Hant-TW":      LangZhHant,
		"zh-Hans":         LangZhHans,
		"ja_JP.UTF-8":     LangEN,
		"de_DE.UTF-8":     LangEN,
		"fr_FR@euro":      LangEN,
		"  zh_TW.UTF-8  ": LangZhHant,
	}
	for loc, want := range cases {
		if got := langFromLocale(loc); got != want {
			t.Errorf("langFromLocale(%q) = %q, want %q", loc, got, want)
		}
	}
}

func TestResolveLang(t *testing.T) {
	cases := map[string]string{
		"en":        LangEN,
		"EN":        LangEN,
		"zh-Hans":   LangZhHans,
		"zh-hans":   LangZhHans,
		"zh_Hans":   LangZhHans,
		"zh-CN":     LangZhHans,
		"zh-Hant":   LangZhHant,
		"ZH-HANT":   LangZhHant,
		"zh_hant":   LangZhHant,
		"zh-TW":     LangZhHant,
		" zh-Hans ": LangZhHans,
	}
	for choice, want := range cases {
		if got := resolveLang(choice); got != want {
			t.Errorf("resolveLang(%q) = %q, want %q", choice, got, want)
		}
	}
	// auto resolves through the system locale, with the same rules.
	if got, want := resolveLang(LangAuto), langFromLocale(systemLocale()); got != want {
		t.Errorf("resolveLang(auto) = %q, want langFromLocale(systemLocale()) = %q", got, want)
	}
	if got := resolveLang("not-a-language"); got != langFromLocale(systemLocale()) {
		t.Errorf("resolveLang(unknown) = %q, want the system locale resolution", got)
	}
}

func TestNormalizeLangChoice(t *testing.T) {
	cases := map[string]string{
		"":           LangAuto,
		"auto":       LangAuto,
		"AUTO":       LangAuto,
		" en ":       LangEN,
		"zh-Hans":    LangZhHans,
		"zh-hans":    LangZhHans,
		"zh_Hans":    LangZhHans,
		"zh-Hant":    LangZhHant,
		"zh-hant":    LangZhHant,
		"zh_Hant":    LangZhHant,
		"zh-TW":      LangZhHant,
		"zh-CN":      LangZhHans,
		"klingon":    "",
		"en-US":      "",
		"zh-Hant-TW": "",
	}
	for in, want := range cases {
		if got := normalizeLangChoice(in); got != want {
			t.Errorf("normalizeLangChoice(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNextLangChoiceCyclesAndValidates(t *testing.T) {
	step := LangAuto
	want := []string{LangEN, LangZhHans, LangZhHant, LangAuto, LangEN}
	for i, w := range want {
		step = nextLangChoice(step)
		if step != w {
			t.Fatalf("cycle step %d = %q, want %q", i, step, w)
		}
	}
	if got := nextLangChoice("bogus"); got != LangAuto {
		t.Errorf("unknown choice cycled to %q, want auto", got)
	}
	if ValidLangChoice("") || ValidLangChoice("klingon") {
		t.Error("ValidLangChoice accepted an empty or unknown value")
	}
	for _, ok := range []string{"auto", "en", "zh-Hans", "ZH-HANT"} {
		if !ValidLangChoice(ok) {
			t.Errorf("ValidLangChoice(%q) = false", ok)
		}
	}
}

func TestLangLabelInItsOwnScript(t *testing.T) {
	if got := langLabel(LangZhHans, LangEN); got != "ENG" {
		t.Errorf("en label = %q", got)
	}
	if got := langLabel(LangZhHans, LangZhHans); got != "简中" {
		t.Errorf("zh-Hans label = %q", got)
	}
	if got := langLabel(LangZhHans, LangZhHant); got != "繁中" {
		t.Errorf("zh-Hant label = %q", got)
	}
	if got := langLabel(LangZhHant, LangAuto); got != "自動" {
		t.Errorf("auto label under zh-Hant = %q", got)
	}
	if got := langLabel(LangEN, LangAuto); got != "Auto" {
		t.Errorf("auto label under en = %q", got)
	}
	if got := langLabel(LangZhHans, LangAuto); got != "自动" {
		t.Errorf("auto label under zh-Hans = %q", got)
	}
}
