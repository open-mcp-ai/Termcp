package mcp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAStatusAssertionReadsTheStatusLine pins HOW a test decides what code a reply
// carried: from the status line, never from the body.
//
// The body of a TERM/1 reply is the channel's own bytes plus headers that quote
// handles, and a handle is twelve hex characters. `strings.Contains(reply, "404")`
// therefore answers "does this text contain 404 anywhere", which is true of a
// perfectly healthy 200 whose channel happens to be called `140493dd6547` — the
// characters at offset 1 are `404`. That is not a hypothesis: it is the failure
// this guard was written after, and it reported "channel did not survive the
// refused close" about a channel that had.
//
// The mistake is not specific to one literal. Any 3-digit code is three hex digits,
// so every one of them can appear inside an id, and the longer the test file the
// likelier a caller trips over it. `statusLineIs` is the answer that cannot: it
// reads the first line, which is the only place the code is stated.
//
// This scans SOURCE TEXT rather than running tests, because a test that reads the
// body can pass for years before the right id is generated — the guard has to be
// true of every assertion written from now on, not of the ones a run happens to
// execute.
func TestAStatusAssertionReadsTheStatusLine(t *testing.T) {
	codes := []string{"400", "401", "403", "404", "405", "409", "410", "422", "429"}
	checked := 0
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, "_test.go") || name == "status_line_guard_test.go" {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Contains" && sel.Sel.Name != "HasPrefix" && sel.Sel.Name != "HasSuffix") {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "strings" || len(call.Args) != 2 {
				return true
			}
			lit, ok := call.Args[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value := strings.Trim(lit.Value, "`\"")
			for _, code := range codes {
				if value != code {
					continue
				}
				checked++
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d asks whether the whole reply contains %q.\n"+
					"A handle is twelve hex characters, so a healthy reply can contain any 3-digit code inside an id.\n"+
					"Use statusLineIs(reply, %q) instead: the status line is the only place the code is stated.",
					filepath.Base(pos.Filename), pos.Line, value, value)
			}
			return true
		})
	}
	// The scan is worthless if it silently matches nothing: this file is the only
	// place allowed to name a code next to `strings.`, so 0 means the AST walk broke.
	if checked != 0 {
		t.Fatalf("the guard found %d status-code substring assertions still in place", checked)
	}
}
