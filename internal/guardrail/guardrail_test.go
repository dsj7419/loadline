package guardrail

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	// module starts the import path of each of this module's packages.
	module = "github.com/dsj7419/loadline/"
	// root is the repository's root, from this package's folder, where its
	// tests run.
	root = "../.."

	// theRule ends a problem with a name that speaks of capacity.
	theRule = "accounts are chosen by purpose, never by capacity"
)

// output runs cmd and returns what it prints.
func output(cmd *exec.Cmd) (string, error) {
	out, err := cmd.Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		return "", fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args[:2], " "), err, failed.Stderr)
	}
	if err != nil {
		return "", fmt.Errorf("run %s, which these tests need: %w", cmd.Args[0], err)
	}
	return string(out), nil
}

// repositoryFile is a file git tracks or, when it is not tracked, would add.
type repositoryFile struct {
	// name is its path from the root.
	name    string
	tracked bool
}

// repositoryFiles returns every file of the repository. It skips the test in
// a source archive, where git cannot tell which those are.
func repositoryFiles(t *testing.T) []repositoryFile {
	t.Helper()
	if reason := withoutGit(root, os.Getenv("CI")); reason != "" {
		t.Skip(reason)
	}
	var files []repositoryFile
	var names []string
	for _, list := range []struct {
		cmd     *exec.Cmd
		tracked bool
	}{
		{cmd: exec.CommandContext(t.Context(), "git", "ls-files", "-z", "--cached"), tracked: true},
		{cmd: exec.CommandContext(t.Context(), "git", "ls-files", "-z", "--others", "--exclude-standard")},
	} {
		list.cmd.Dir = root
		listed, err := output(list.cmd)
		if err != nil {
			t.Fatal(err)
		}
		for name := range strings.SplitSeq(listed, "\x00") {
			// A name that ends in a slash is another repository's folder.
			if name != "" && !strings.HasSuffix(name, "/") {
				files = append(files, repositoryFile{name: name, tracked: list.tracked})
				names = append(names, name)
			}
		}
	}

	// The go command repeats a test's last result until something the test
	// itself has opened changes, and what go list and git read does not count.
	// The folders have to be opened here, or a new file would go unchecked.
	for _, folder := range foldersOf(names) {
		if _, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(folder))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	return files
}

// withoutGit returns why the tests that need git cannot run in dir, a
// repository's root, or "" when they can. They always can in CI, which checks
// the repository out: there, a missing .git has to fail them. An archive
// unpacked inside another repository has none either, though git itself would
// answer there, about that other one.
func withoutGit(dir, ci string) string {
	if _, err := os.Stat(filepath.Join(dir, ".git")); ci != "" || !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return "this is a source archive and not a git checkout, and only git can tell which files are the repository's"
}

// foldersOf returns every folder on the way to one of names, the root
// included.
func foldersOf(names []string) []string {
	folders := map[string]bool{".": true}
	for _, name := range names {
		for folder := path.Dir(name); !folders[folder]; folder = path.Dir(folder) {
			folders[folder] = true
		}
	}
	return slices.Sorted(maps.Keys(folders))
}

// positions holds where the code that parseGoFiles returns stands.
var positions = token.NewFileSet()

// parseGoFiles parses the Go files in dir, for every system, by their names
// and without their tests.
func parseGoFiles(t *testing.T, dir string) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, path := range paths {
		name := filepath.Base(path)
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(positions, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = file
	}
	if len(files) == 0 {
		t.Fatalf("no Go files in %s", dir)
	}
	return files
}

// unquoted is the text of a string literal that the parser has accepted.
func unquoted(literal *ast.BasicLit) string {
	text, err := strconv.Unquote(literal.Value)
	if err != nil {
		return literal.Value
	}
	return text
}
