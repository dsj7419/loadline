package cicheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCommands_PickTestsThatAreThere(t *testing.T) {
	// The go command repeats a test's last result until a file or folder the
	// test itself opened changes, so all of them are read here, by this test.
	repo := os.DirFS("../..")
	files, err := fs.Glob(repo, ".github/workflows/*")
	if err != nil {
		t.Fatal(err)
	}
	picking := map[string]int{}
	for _, file := range append(files, "CONTRIBUTING.md") {
		problems, commands := check(t, repo, file)
		for _, problem := range problems {
			t.Error(problem)
		}
		picking[file] = commands
	}
	for _, file := range []string{".github/workflows/ci.yml", "CONTRIBUTING.md"} {
		if picking[file] == 0 {
			t.Errorf("%s: found no go test command that picks tests with -run: if it has none any more, take the file off this list", file)
		}
	}
}

func TestCheck_ReadsOrRefusesACommand(t *testing.T) {
	repo := fstest.MapFS{
		"one/one_test.go": {Data: []byte("package one\nfunc TestOne(t *testing.T) {}\nfunc FuzzOne(f *testing.F) {}\nfunc TestMain(m *testing.M) {}\nfunc Testimony() {}\nfunc (x) TestMethod() {}")},
		"two/two_test.go": {Data: []byte("//go:build plan9\n\npackage two_test\nfunc TestTwo(t *testing.T) {}")},
	}
	for _, tt := range []struct {
		name, text string
		want       []string // A part of each problem, in order.
	}{
		{name: "with quotes", text: `run: go test -race -p 1 -run '^TestOne$|TestTwo' ./one/ ./two/`},
		{name: "without quotes", text: `X=/tmp/x go test -run TestOne ./one/`},
		{name: "a fuzz test", text: `go test -run FuzzOne ./one/`},
		{name: "benchmarks alone", text: `go test -run '^$' -bench . ./one/`},
		{name: "a dead alternative", text: "\ngo test -run 'TestOne|TestGone' ./one/", want: []string{"ci.yml:2: -run names TestGone, and no test in ./one/ matches it:"}},
		{name: "a package without a match", text: `go test -run TestOne ./one/ ./two/`, want: []string{"ci.yml:1: -run 'TestOne' matches no test in ./two/:"}},
		{name: "a package that is not there", text: `go test -run TestOne ./one/ ./gone/`, want: []string{"no test in ./gone/:"}},
		{name: "names that are no test's", text: `go test -run 'TestOne|TestMain|Testimony|TestMethod' ./one/`, want: []string{"names TestMain,", "names Testimony,", "names TestMethod,"}},
		{name: "a variable", text: `go test -run TestOne $PACKAGES`, want: []string{"cannot read"}},
		{name: "a continued line", text: "go test \\\n-run TestOne ./one/", want: []string{"cannot read"}},
		{name: "every package", text: `go test -run TestOne ./...`, want: []string{"cannot read"}},
		{name: "two commands", text: `go test -run TestGone ./one/ && go test -run TestOne ./one/`, want: []string{"cannot read"}},
		{name: "a group", text: `go test -run 'Test(One|Gone)' ./one/`, want: []string{"cannot read"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo["ci.yml"] = &fstest.MapFile{Data: []byte(tt.text)}
			if problems, _ := check(t, repo, "ci.yml"); !slices.EqualFunc(problems, tt.want, strings.Contains) {
				t.Errorf("problems = %q, want one with each of %q", problems, tt.want)
			}
		})
	}
}

var (
	runFlag    = regexp.MustCompile(`\B--?(test\.)?run\b`)
	benchmarks = regexp.MustCompile(`^[^&|;]*\bgo test -run '\^\$' -bench [-\w./= ]+$`)
	// picksTests matches the one form of command that is read. A name in it is
	// \^?\w+\$?, so that every bar parts two names.
	picksTests = regexp.MustCompile(`^[^&|;]*\bgo test(?: [-\w.=]+)* -run '?(\^?\w+\$?(?:\|\^?\w+\$?)*)'?((?: \./[-\w/]+/)+)$`)
	// testName matches what the go command takes for a test or a fuzz test,
	// and TestMain, which is neither.
	testName = regexp.MustCompile(`^(Test|Fuzz)(\P{Ll}|$)`)
)

// check returns what is wrong with the commands in file that have -run, and
// how many of them pick tests.
func check(t *testing.T, repo fs.FS, file string) (problems []string, commands int) {
	t.Helper()
	text, err := fs.ReadFile(repo, file)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !runFlag.MatchString(line) || benchmarks.MatchString(line) {
			continue
		}
		at := fmt.Sprintf("%s:%d", file, i+1)
		command := picksTests.FindStringSubmatch(line)
		if command == nil {
			problems = append(problems, at+": cannot read this command: write it on a line of its own, as go test <flags> -run 'TestA|TestB' ./folder/ ./folder/")
			continue
		}
		commands++
		pattern, packages := command[1], strings.Fields(command[2])
		var all []string
		for _, pkg := range packages {
			tests := testsIn(t, repo, pkg)
			if !slices.ContainsFunc(tests, regexp.MustCompile(pattern).MatchString) {
				problems = append(problems, fmt.Sprintf("%s: -run '%s' matches no test in %s: correct the pattern, or name the package its tests are in now", at, pattern, pkg))
			}
			all = append(all, tests...)
		}
		for name := range strings.SplitSeq(pattern, "|") {
			if !slices.ContainsFunc(all, regexp.MustCompile(name).MatchString) {
				problems = append(problems, fmt.Sprintf("%s: -run names %s, and no test in %s matches it: write the name the test has now, or the package it is in now", at, name, strings.Join(packages, " ")))
			}
		}
	}
	return problems, commands
}

// testsIn returns the names of the tests in the package's folder, those built
// for another system included.
func testsIn(t *testing.T, repo fs.FS, pkg string) (tests []string) {
	t.Helper()
	files, err := fs.Glob(repo, path.Join(pkg, "[^_.]*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		source, err := fs.ReadFile(repo, file)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declared := range parsed.Decls {
			if fn, ok := declared.(*ast.FuncDecl); ok && fn.Recv == nil && testName.MatchString(fn.Name.Name) && fn.Name.Name != "TestMain" {
				tests = append(tests, fn.Name.Name)
			}
		}
	}
	return tests
}
