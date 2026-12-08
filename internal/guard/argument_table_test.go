package guard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoSecondArgumentTableInShippingCode is a gate on the SOURCE, not a behaviour
// check, for the same reason the lock gate is: what it protects against is a copy
// that compiles and passes its own tests.
//
// THE RULE IT PROTECTS: what a `$` reference means is the protocol's, so the reader
// of `vars`/`secrets`/`args` and the frame-taking rule live in `term` and every
// entrance calls them. They used to live in `internal/mcp`, which Go's `internal`
// rule makes unimportable — so any other code wanting the same reading had to keep a
// re-implementation at its own boundary, and two copies of a refusal answer
// differently the moment either one changes.
//
// The names below are that implementation. A rename is fine — this is a gate on
// "there is only one of these", so a second copy under a new name arrives with this
// list updated and a reviewer asking why.
var argumentTableNames = map[string]bool{
	"readArgsArg":      true,
	"readNamedArg":     true,
	"mergeNamed":       true,
	"valueText":        true,
	"rawTableOf":       true,
	"framesFromTheBag": true,
	"isPositionalName": true,
}

// TestNoSecondArgumentTableInShippingCode asserts those names appear nowhere but the
// protocol package.
func TestNoSecondArgumentTableInShippingCode(t *testing.T) {
	root := repoRoot(t)
	var offenders []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "dist", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		// The one implementation, and the file that aliases it into the protocol
		// package's own surface.
		if strings.HasPrefix(rel, "term/") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return nil // a file this build does not compile is another gate's problem
		}
		ast.Inspect(f, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !argumentTableNames[fn.Name.Name] {
				return true
			}
			offenders = append(offenders, rel+": func "+fn.Name.Name)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(offenders) > 0 {
		t.Fatalf("the argument table is read in more than one place, so the two can disagree:\n  %s\n\nIt lives in term/bag.go; call term.ReadBag / Bag.TakeFrame instead of keeping a copy.",
			strings.Join(offenders, "\n  "))
	}
}

// repoRoot walks up from the test's own directory to the module root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}
