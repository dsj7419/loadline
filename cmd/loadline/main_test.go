package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// defaultPortLiteral is the default port. main is the one place that may name
// it; a test that reaches it would reach a developer's own server.
const defaultPortLiteral = "8289"

// TestDefaultPort_NamedOnlyByMain walks every non-test Go file of the module,
// as go list does, and fails for any file that holds the literal default port,
// whether as a number or inside a string, other than main, its single source,
// and the hermetic test harness, which names it only to refuse it. A working
// tree can hold copies of the module in dot-folders that a plain walk would
// wrongly find, so the walk skips them exactly as the go tool does.
func TestDefaultPort_NamedOnlyByMain(t *testing.T) {
	// The test runs in its own package's folder, so the module root is two up.
	const root = "../.."
	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel := strings.TrimPrefix(filepath.ToSlash(path), root+"/")
		if rel == "cmd/loadline/main.go" || strings.HasPrefix(rel, "internal/hermetictest/") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Errorf("parse %s: %v", rel, parseErr)
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok {
				return true
			}
			names := (lit.Kind == token.INT && lit.Value == defaultPortLiteral) ||
				(lit.Kind == token.STRING && strings.Contains(lit.Value, defaultPortLiteral))
			if names {
				t.Errorf("%s:%d names the default port %s; only main may", rel, fset.Position(lit.Pos()).Line, defaultPortLiteral)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

// skipDir reports whether the walk skips a directory, as go list skips it: one
// whose name starts with a dot or an underscore, and the two the tool never
// builds from.
func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
		name == "testdata" || name == "node_modules"
}
