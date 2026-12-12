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
)

// TestEveryKeyringMethodSurvivesANilReceiver is a GATE ON THE SOURCE, and it exists
// because one method escaped it and took the daemon down.
//
// A *Keyring is nil whenever this process has no keychain, and callers read one out
// of a snapshot in a single expression — `r.snap().keyring.activationKey(…)` — so
// there is no line where they could check it. That made the receiver itself
// responsible for answering, and eight of eighteen methods did. The ten that did not
// were indistinguishable from the eight by reading them: the crash arrived as
// `(*Keyring).activationKey` in a WebSocket goroutine while the process was
// shutting down, which is a place nobody looks for a nil check.
//
// THE RULE IS ONE SHAPE, NOT A COUNT. A method on *Keyring either asks loadState()
// (which answers nil for both "no keyring" and "destroyed") or checks its own
// receiver; anything else dereferences k.state before anything could stop it. The
// test parses the source rather than grepping, because a comment that mentions
// loadState is not a call to it, and `k.state.Load()` written directly is exactly
// the mistake.
func TestEveryKeyringMethodSurvivesANilReceiver(t *testing.T) {
	path := filepath.Join("..", "configstore", "keyring.go")
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	var bad []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv == nil || len(fd.Recv.List) == 0 || fd.Body == nil {
			continue
		}
		star, ok := fd.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		if id, ok := star.X.(*ast.Ident); !ok || id.Name != "Keyring" {
			continue
		}
		recv := ""
		if len(fd.Recv.List[0].Names) > 0 {
			recv = fd.Recv.List[0].Names[0].Name
		}
		if recv == "" {
			continue
		}
		if keyringMethodIsNilSafe(fd, recv) {
			continue
		}
		bad = append(bad, fd.Name.Name)
	}

	sort.Strings(bad)
	if len(bad) == 0 {
		return
	}
	t.Errorf("these *Keyring methods read their own state without surviving a nil receiver: %s. "+
		"A nil *Keyring means this process has no keychain, which is ordinary, and callers reach it "+
		"through `r.snap().keyring.<method>(…)` where nothing can check it in between — so the method "+
		"has to. Read the state through loadState() (it answers nil for both \"no keyring\" and "+
		"\"destroyed\") and return the neutral value of the shape: no key, no count, ErrClosed.",
		strings.Join(bad, ", "))
}

// keyringMethodIsNilSafe reports whether the body either guards its receiver or
// never touches it at all.
func keyringMethodIsNilSafe(fd *ast.FuncDecl, recv string) bool {
	touches, guarded := false, false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := e.X.(*ast.Ident); ok && id.Name == recv {
				touches = true
			}
		case *ast.CallExpr:
			// `k.loadState()` IS the guard: it answers nil for a nil receiver and for a
			// destroyed one, so a method that starts there cannot dereference either.
			if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "loadState" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == recv {
					guarded = true
				}
			}
		case *ast.BinaryExpr:
			if e.Op != token.EQL {
				return true
			}
			isNil := func(x ast.Expr) bool {
				id, ok := x.(*ast.Ident)
				return ok && id.Name == "nil"
			}
			isRecv := func(x ast.Expr) bool {
				id, ok := x.(*ast.Ident)
				return ok && id.Name == recv
			}
			if (isNil(e.X) && isRecv(e.Y)) || (isNil(e.Y) && isRecv(e.X)) {
				guarded = true
			}
		}
		return true
	})
	return guarded || !touches
}

// TestTheKeyringSourceIsTheOnlyPlaceThatReadsItsState keeps the gate above honest.
//
// loadState is only worth insisting on while it is the single door: a second place
// that reads k.state directly would be nil-safe there and would also let a method
// reach the pointer by a route the parser above cannot follow. This is the same
// reasoning as the close-icon test — one definition, or the copies drift.
func TestTheKeyringSourceIsTheOnlyPlaceThatReadsItsState(t *testing.T) {
	path := filepath.Join("..", "configstore", "keyring.go")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// Built from parts so this file does not count itself.
	needle := "k." + "state.Load()"
	var offenders []string
	for i, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, needle) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		offenders = append(offenders, path+":"+strconv.Itoa(i+1)+" "+strings.TrimSpace(line))
	}
	if len(offenders) == 1 {
		return
	}
	t.Errorf("the keyring's state pointer is read in %d places, want exactly one (inside loadState): %s. "+
		"Every other method has to go through loadState, or a nil receiver reaches a dereference that "+
		"no caller can guard.", len(offenders), strings.Join(offenders, " | "))
}
