package guard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// TestNoHardcodedChineseInTUI is a gate on the SOURCE, for the same reason the
// argument-table and lock gates are: the failure it protects against compiles
// and passes its own tests. A literal Chinese label added to a TUI file renders
// correctly in the zh-Hans catalog's language and nowhere else — the client
// would show English beside it, and no test that asserts on a rendered frame
// can tell that apart from a missing translation.
//
// It inspects STRING LITERALS, not file text: the TUI's comments are Chinese on
// purpose (this repository writes its reasoning in Chinese), and a text scan
// would either fail on every comment or be loosened until it caught nothing.
// i18n_catalog.go is the one file whose literals ARE the translations.
func TestNoHardcodedChineseInTUI(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "internal", "tui")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	catalogFile := "i18n_catalog.go"
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	var offenders []string
	scanned := 0
	for _, name := range names {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == catalogFile {
			continue
		}
		path := filepath.Join(dir, name)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			// A file this build does not compile (a build-tagged sibling for
			// another OS is still parsed, so this is a real parse error) is
			// another gate's problem.
			t.Errorf("parse %s: %v", name, err)
			continue
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if s := hanRunes(lit.Value); s != "" {
				pos := fset.Position(lit.Pos())
				offenders = append(offenders, pos.String()+": "+s)
			}
			return true
		})
	}
	if scanned == 0 {
		t.Fatalf("scanned no Go files under internal/tui; the layout changed")
	}
	if len(offenders) > 0 {
		t.Fatalf("interface text is hardcoded in Chinese, so it can only be read in zh-Hans:\n  %s\n\nAdd the entry to internal/tui/i18n_catalog.go (en, zh-Hans, zh-Hant) and look it up through T(...) / the Model's T method.",
			strings.Join(offenders, "\n  "))
	}
}

// hanRunes returns the CJK characters of a Go string literal, or "".
func hanRunes(literal string) string {
	// Unquote so \u escapes are seen as the runes they denote; a literal that
	// does not unquote is reported as-is by the compiler anyway.
	if u, err := strconv.Unquote(literal); err == nil {
		literal = u
	}
	var b strings.Builder
	for _, r := range literal {
		if unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
