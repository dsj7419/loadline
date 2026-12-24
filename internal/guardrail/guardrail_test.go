package guardrail

import (
	"bytes"
	"context"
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
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

const (
	// module starts the import path of each of this module's packages.
	module = "github.com/dsj7419/loadline/"
	// root is the repository's root, from this package's folder, where its
	// tests run.
	root = "../.."
)

// forbidden are the packages that hold usage, or through which a program
// could ask the running server for it.
var forbidden = []string{
	module + "internal/accounts",
	module + "internal/forward",
	module + "internal/otlp",
	module + "internal/poll",
	module + "internal/protocol",
	module + "internal/server",
	module + "internal/store",
	module + "internal/tracker",
	"database/sql",
	"modernc.org/sqlite",
	"net/http",
}

// mayReachUsage are the packages allowed to reach a forbidden one. Every
// other package of the module, a new one included, may not.
var mayReachUsage = map[string]bool{
	module + "cmd/loadline":      true,
	module + "internal/accounts": true,
	module + "internal/cli":      true,
	module + "internal/doctor":   true,
	module + "internal/forward":  true,
	module + "internal/otlp":     true,
	module + "internal/poll":     true,
	module + "internal/protocol": true,
	module + "internal/server":   true,
	module + "internal/store":    true,
	module + "internal/tracker":  true,
}

var (
	// exempt are the commands that reach usage by design. The package comment
	// says why each one does.
	exempt = []string{"serve", "status", "open", "hook", "tap", "doctor", "stop", "install"}
	// required are the commands that start or set up an account. Run must
	// have each, so that none escapes the check under another name.
	required = []string{"start", "shell-init", "accounts"}
	// notYetBuilt are the commands planned for this release that Run does not
	// have yet.
	notYetBuilt = []string{
		"start",
		"shell-init",
		"accounts",
	}
)

func TestView_HasNoCapacityChoiceFields(t *testing.T) {
	for _, problem := range fieldProblems(reflect.TypeFor[tracker.View]()) {
		t.Error(problem)
	}

	kinds := stringConstants(t, filepath.Join(root, "internal", "domain"), "AlertKind")
	if !slices.Contains(kinds, string(domain.AlertNeedsYou)) {
		t.Fatalf("alert kinds %q, read from the source of package domain, lack %q", kinds, domain.AlertNeedsYou)
	}
	for _, kind := range kinds {
		if word, found := capacityWord(kind); found {
			t.Errorf("the alert kind %q speaks of %q: accounts are chosen by purpose, never by capacity", kind, word)
		}
	}
}

func TestTracker_AccountOrderIgnoresUsage(t *testing.T) {
	now := time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

	problems := orderProblems(func(readings map[string]reading) []string {
		state := tracker.Restored{}
		for _, dir := range []string{"c", "a", "b"} {
			state.Accounts = append(state.Accounts, domain.Account{
				Dir: domain.ConfigDir(dir),
				Limits: domain.Limits{
					SevenDay:   &domain.Window{UsedPct: readings[dir].weeklyPct, ResetsAt: now.Add(48 * time.Hour)},
					ObservedAt: now,
				},
			})
			state.Usage = append(state.Usage, tracker.UsageRow{
				Minute: now, Dir: domain.ConfigDir(dir), Session: "s", Model: "Opus 5.5", CostUSD: readings[dir].spentUSD, Requests: 1,
			})
		}
		tr := tracker.New(func() time.Time { return now }, tracker.Config{Location: time.UTC}, nil)
		defer tr.Close()
		tr.Restore(state)

		var dirs []string
		for _, account := range tr.Snapshot().Accounts {
			dir := string(account.Dir)
			dirs = append(dirs, dir)
			// An order says nothing unless the view has the usage it ignores.
			if account.SevenDay == nil || account.SevenDay.UsedPct != readings[dir].weeklyPct || account.SpendTodayUSD != readings[dir].spentUSD {
				t.Fatalf("account %s shows the weekly window %+v and $%v today, want %+v", dir, account.SevenDay, account.SpendTodayUSD, readings[dir])
			}
		}
		return dirs
	})

	for _, problem := range problems {
		t.Error(problem)
	}
}

func TestPackages_OnlyTheAllowedReachUsage(t *testing.T) {
	deps := packageGraph(t)

	// A package renamed here but not in forbidden would no longer be guarded.
	for _, pkg := range forbidden {
		if _, found := deps[pkg]; !found {
			t.Errorf("the module no longer uses %s: name what took its place in forbidden", pkg)
		}
	}
	for _, problem := range importProblems(deps, mayReachUsage) {
		t.Error(problem)
	}
}

func TestCLI_LaunchAndSetupCommandsNeverReachUsage(t *testing.T) {
	files := parseGoFiles(t, filepath.Join(root, "internal", "cli"))

	for _, problem := range cliProblems(files, tainted(packageGraph(t)), exempt, required, notYetBuilt) {
		t.Error(problem)
	}
}

func TestCopy_NeverPitchesLimitStretching(t *testing.T) {
	phrases, skip := loadPhrases(t), listLines(t, "skip.txt")
	scanned := map[string]bool{}
	for _, name := range trackedFiles(t) {
		if skipped(skip, name) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // Deleted, and the deletion not yet staged.
		}
		if err != nil {
			t.Fatal(err)
		}
		if isBinary(text) {
			continue
		}
		scanned[name] = true
		for _, problem := range copyProblems(name, text, kindOf(name), phrases) {
			t.Error(problem)
		}
	}

	for _, name := range []string{"README.md", "CHANGELOG.md", "internal/cli/cli.go", "web/src/components/App.tsx"} {
		if !scanned[name] {
			t.Errorf("%s was not checked", name)
		}
	}
}

// capacityWords are the words that, in the name of a field or an alert, speak
// of choosing an account by capacity.
var capacityWords = []string{
	"headroom", "suggest", "recommend", "rank", "best", "prefer", "switch",
	"handoff", "reroute", "fallback", "alternative", "spare", "leastused",
}

// capacityWord returns the first of capacityWords that name holds, however it
// is spelled: leastUsed, least_used and least-used are one name.
func capacityWord(name string) (word string, found bool) {
	plain := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
	i := slices.IndexFunc(capacityWords, func(word string) bool { return strings.Contains(plain, word) })
	if i < 0 {
		return "", false
	}
	return capacityWords[i], true
}

// fieldProblems reports each field of t's JSON form, at any depth, whose name
// holds one of capacityWords.
func fieldProblems(t reflect.Type) []string {
	var problems []string
	seen := map[reflect.Type]bool{}
	var visit func(t reflect.Type, at string)
	visit = func(t reflect.Type, at string) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			visit(t.Elem(), at)
			return
		case reflect.Struct:
		default:
			return
		}
		if seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			field := t.Field(i)
			tag := field.Tag.Get("json")
			if tag == "-" || !field.IsExported() && !field.Anonymous {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if name == "" {
				name = field.Name
			}
			if word, found := capacityWord(name); found {
				problems = append(problems, fmt.Sprintf(
					"the view's field %s speaks of %q: accounts are chosen by purpose, never by capacity", at+name, word))
			}
			visit(field.Type, at+name+".")
		}
	}
	visit(t, "")
	return problems
}

// stringConstants returns the values of the constants of the named type in
// the Go package in dir.
func stringConstants(t *testing.T, dir, typeName string) []string {
	t.Helper()
	var values []string
	for _, file := range parseGoFiles(t, dir) {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if kind, ok := spec.Type.(*ast.Ident); !ok || kind.Name != typeName {
				return true
			}
			for _, value := range spec.Values {
				if literal, ok := value.(*ast.BasicLit); ok && literal.Kind == token.STRING {
					values = append(values, unquoted(literal))
				}
			}
			return true
		})
	}
	return values
}

// reading is what one account has used.
type reading struct{ weeklyPct, spentUSD float64 }

// orderProblems has build list the accounts a, b and c for every way of
// sharing out three weekly percentages and three amounts spent among them,
// and reports each list in another order.
func orderProblems(build func(map[string]reading) []string) []string {
	accounts := []string{"a", "b", "c"}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	weekly, spent := [3]float64{5, 50, 99}, [3]float64{0, 1, 10}

	var problems []string
	for _, w := range orders {
		for _, s := range orders {
			readings := map[string]reading{}
			for i, account := range accounts {
				readings[account] = reading{weeklyPct: weekly[w[i]], spentUSD: spent[s[i]]}
			}
			if got := build(readings); !slices.Equal(got, accounts) {
				problems = append(problems, fmt.Sprintf("accounts listed as %v for %+v, want %v whatever they have used", got, readings, accounts))
			}
		}
	}
	return problems
}

// packageGraph returns what each package of the module, and each package it
// is built from, depends on, directly or not.
func packageGraph(t *testing.T) map[string][]string {
	t.Helper()
	deps, err := listPackages()
	if err != nil {
		t.Fatal(err)
	}
	// The go command repeats a test's last result until something the test
	// itself has opened changes, and what go list reads does not count. The
	// folders have to be opened here, or a new package would go unchecked.
	for _, dir := range []string{"cmd", "internal"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), func(_ string, _ fs.DirEntry, err error) error { return err }); err != nil {
			t.Fatal(err)
		}
	}
	return deps
}

// listPackages asks the go command for the graph once, whichever tests run.
var listPackages = sync.OnceValues(func() (map[string][]string, error) {
	list, err := outputInRoot(context.Background(), "go", "list", "-deps", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "./...")
	if err != nil {
		return nil, err
	}
	deps := map[string][]string{}
	for line := range strings.Lines(list) {
		if fields := strings.Fields(line); len(fields) > 0 {
			deps[fields[0]] = fields[1:]
		}
	}
	return deps, nil
})

// outputInRoot runs a command in the repository's root and returns what it
// prints.
func outputInRoot(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: go or git, with the tests' own arguments
	cmd.Dir = root
	out, err := cmd.Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		return "", fmt.Errorf("%s %s: %w\n%s", name, args[0], err, failed.Stderr)
	}
	if err != nil {
		return "", fmt.Errorf("run %s, which these tests need: %w", name, err)
	}
	return string(out), nil
}

// importProblems reports each package of the module that reaches a forbidden
// one without being in allow.
func importProblems(deps map[string][]string, allow map[string]bool) []string {
	var problems []string
	for _, pkg := range slices.Sorted(maps.Keys(deps)) {
		if !strings.HasPrefix(pkg, module) || allow[pkg] {
			continue
		}
		for _, target := range forbidden {
			if slices.Contains(deps[pkg], target) {
				problems = append(problems, fmt.Sprintf(
					"%s may not reach usage, but imports lead to %s: %s", short(pkg), short(target), chain(deps, pkg, target)))
			}
		}
	}
	return problems
}

// chain names the packages on a path of imports from pkg to target. deps
// holds everything a package depends on, so of the packages that lead to
// target, one that none of the others leads to is one that pkg itself
// imports.
func chain(deps map[string][]string, pkg, target string) string {
	path := short(pkg)
	for pkg != target {
		between := slices.DeleteFunc(slices.Clone(deps[pkg]), func(p string) bool {
			return p != target && !slices.Contains(deps[p], target)
		})
		next := slices.IndexFunc(between, func(p string) bool {
			return !slices.ContainsFunc(between, func(other string) bool { return slices.Contains(deps[other], p) })
		})
		pkg = between[next]
		path += " > " + short(pkg)
	}
	return path
}

// short is a package's import path without this module's part of it.
func short(pkg string) string { return strings.TrimPrefix(pkg, module) }

// tainted returns the forbidden packages and every package that reaches one.
func tainted(deps map[string][]string) map[string]bool {
	taint := map[string]bool{}
	for _, pkg := range forbidden {
		taint[pkg] = true
	}
	for pkg, reached := range deps {
		if slices.ContainsFunc(reached, func(p string) bool { return slices.Contains(forbidden, p) }) {
			taint[pkg] = true
		}
	}
	return taint
}

// matchedByName ends a problem that rests on a name alone.
const matchedByName = "matched by name: rename it or move the helper to a clean file"

// cliProblems reports each command that Run, in the files of package cli,
// lets reach a file that imports a package in taint, unless it is exempt; each
// required command that Run lacks, unless it is in notYetBuilt; and each
// command in notYetBuilt that Run has.
func cliProblems(files map[string]*ast.File, taint map[string]bool, exempt, required, notYetBuilt []string) []string {
	index := indexDecls(files, taint)
	run, runFile := index.function("Run")
	if run == nil {
		return []string{"package cli has no function Run, so its commands cannot be checked"}
	}
	cases := commandCases(run)
	if len(cases) == 0 {
		return []string{"Run has no switch on the command's name, so the commands cannot be checked"}
	}

	var problems []string
	inRun := map[string]bool{}
	// What the walk of the rest of Run leaves out: its cases, which are walked
	// one by one, and its own name.
	checked := map[ast.Node]bool{run.Name: true}
	for _, clause := range cases {
		checked[clause] = true
		names, literal := commandNames(clause)
		for _, name := range names {
			inRun[name] = true
		}
		if literal && !slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(exempt, name) }) {
			continue
		}
		label := "loadline " + strings.Join(names, ", ")
		if !literal || !index.callsFunction(clause, localNames(run)) {
			problems = append(problems, fmt.Sprintf("cannot tell what %q runs: give Run a case that names "+
				"the command as a string and calls a function of package cli", label))
		}
		problems = append(problems, index.usageProblems(label, clause, runFile, nil)...)
	}
	problems = append(problems, index.usageProblems("Run, outside the cases of its switch,", run, runFile, checked)...)

	for _, name := range required {
		if !inRun[name] && !slices.Contains(notYetBuilt, name) {
			problems = append(problems, fmt.Sprintf("the command %s is missing from Run: if it has a new name, change it in required too", name))
		}
	}
	for _, name := range notYetBuilt {
		if inRun[name] {
			problems = append(problems, fmt.Sprintf("the command %s is in Run now: delete it from notYetBuilt", name))
		}
	}
	return problems
}

// commandCases returns the cases of the switch in run, the default one aside.
func commandCases(run ast.Node) []*ast.CaseClause {
	var cases []*ast.CaseClause
	ast.Inspect(run, func(n ast.Node) bool {
		clause, ok := n.(*ast.CaseClause)
		if ok && clause.List != nil {
			cases = append(cases, clause)
		}
		return !ok
	})
	return cases
}

// commandNames returns the commands clause names as string literals, and
// whether it names nothing else.
func commandNames(clause *ast.CaseClause) (names []string, literal bool) {
	for _, value := range clause.List {
		if text, ok := value.(*ast.BasicLit); ok && text.Kind == token.STRING {
			names = append(names, unquoted(text))
		}
	}
	return names, len(names) == len(clause.List)
}

// cliFile is a file of package cli.
type cliFile struct {
	name string
	// imports are the names the file's imports go by.
	imports map[string]bool
	// usage is a package the file imports that reaches usage, or empty.
	usage string
}

// decl is a package-level declaration: a function, a method, a type, or the
// variables or constants of one line.
type decl struct {
	name string
	node ast.Node
	file *cliFile
}

// declIndex finds the declarations of package cli by name. A name can have
// several, one for each system.
type declIndex struct {
	named     map[string][]*decl // all but the methods
	methods   map[string][]*decl // by the method's name
	methodsOf map[string][]*decl // by the receiver's type
}

func indexDecls(files map[string]*ast.File, taint map[string]bool) declIndex {
	index := declIndex{named: map[string][]*decl{}, methods: map[string][]*decl{}, methodsOf: map[string][]*decl{}}
	add := func(to map[string][]*decl, key string, d *decl) {
		// Nothing can refer to either of these.
		if key != "_" && key != "init" {
			to[key] = append(to[key], d)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := &cliFile{name: name, imports: map[string]bool{}}
		for _, spec := range files[name].Imports {
			pkg := unquoted(spec.Path)
			as := path.Base(pkg)
			if spec.Name != nil {
				as = spec.Name.Name
			}
			file.imports[as] = true
			if taint[pkg] {
				file.usage = pkg
			}
		}
		for _, d := range files[name].Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				function := &decl{name: d.Name.Name, node: d, file: file}
				if d.Recv == nil {
					add(index.named, d.Name.Name, function)
					continue
				}
				add(index.methods, d.Name.Name, function)
				add(index.methodsOf, receiver(d), function)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					for _, ident := range declared(spec) {
						add(index.named, ident.Name, &decl{name: ident.Name, node: spec, file: file})
					}
				}
			}
		}
	}
	return index
}

// receiver names the type that method is declared on.
func receiver(method *ast.FuncDecl) string {
	name := ""
	ast.Inspect(method.Recv.List[0].Type, func(n ast.Node) bool {
		// The type's own name comes before those of its type parameters.
		if ident, ok := n.(*ast.Ident); ok && name == "" {
			name = ident.Name
		}
		return name == ""
	})
	return name
}

// declared returns the names that n, if it is a declaration, gives.
func declared(n ast.Node) []*ast.Ident {
	var defined []ast.Expr
	switch n := n.(type) {
	case *ast.TypeSpec:
		return []*ast.Ident{n.Name}
	case *ast.ValueSpec:
		return n.Names
	case *ast.Field:
		return n.Names
	case *ast.AssignStmt:
		if n.Tok == token.DEFINE {
			defined = n.Lhs
		}
	case *ast.RangeStmt:
		if n.Tok == token.DEFINE {
			defined = []ast.Expr{n.Key, n.Value}
		}
	}
	var names []*ast.Ident
	for _, expr := range defined {
		if ident, ok := expr.(*ast.Ident); ok {
			names = append(names, ident)
		}
	}
	return names
}

// localNames returns the names declared anywhere in node. Where one of them
// stands for a package-level declaration instead, as the second weekly in
// "weekly := weekly()" does, only its scope would tell.
func localNames(node ast.Node) map[string]bool {
	local := map[string]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		for _, ident := range declared(n) {
			local[ident.Name] = true
		}
		return true
	})
	return local
}

// function returns the function of that name and its file, or nil.
func (x declIndex) function(name string) (*ast.FuncDecl, *cliFile) {
	for _, d := range x.named[name] {
		if function, ok := d.node.(*ast.FuncDecl); ok {
			return function, d.file
		}
	}
	return nil, nil
}

// callsFunction reports whether clause calls a function of package cli by
// name, which none of the names local to Run hides, and does not go on into
// the next case.
func (x declIndex) callsFunction(clause *ast.CaseClause, local map[string]bool) bool {
	calls := false
	ast.Inspect(clause, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := call.Fun.(*ast.Ident); ok && !local[name.Name] {
			function, _ := x.function(name.Name)
			calls = calls || function != nil
		}
		return true
	})
	last := len(clause.Body) - 1
	if last < 0 {
		return false
	}
	branch, ok := clause.Body[last].(*ast.BranchStmt)
	return calls && (!ok || branch.Tok != token.FALLTHROUGH)
}

// uses returns the declarations node refers to: sure holds those it names,
// and guessed those that only share a name with a method, a field or a local
// variable it uses, which the source alone does not tell apart. What is in
// skip is left out.
func (x declIndex) uses(node ast.Node, file *cliFile, skip map[ast.Node]bool) (sure, guessed []*decl) {
	local := localNames(node)
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		if skip[n] {
			return false
		}
		switch n := n.(type) {
		case *ast.TypeSpec:
			// Code elsewhere can call a type's methods through an interface.
			sure = append(sure, x.methodsOf[n.Name.Name]...)
		case *ast.SelectorExpr:
			if of, ok := n.X.(*ast.Ident); ok && file.imports[of.Name] && !local[of.Name] {
				return false // Another package's.
			}
			guessed = append(guessed, x.methods[n.Sel.Name]...)
			ast.Inspect(n.X, visit)
			return false
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok {
				guessed = append(guessed, x.named[key.Name]...)
				ast.Inspect(n.Value, visit)
				return false
			}
		case *ast.Ident:
			if local[n.Name] {
				guessed = append(guessed, x.named[n.Name]...)
			} else {
				sure = append(sure, x.named[n.Name]...)
			}
		}
		return true
	}
	ast.Inspect(node, visit)
	return sure, guessed
}

// usageProblems reports each declaration that node, in file, leads to in a
// file that imports usage. It goes no further than that file. The code in
// skip is left out, and what names it as the command, or the code, at fault.
func (x declIndex) usageProblems(what string, node ast.Node, file *cliFile, skip map[ast.Node]bool) []string {
	type step struct {
		*decl
		path    string
		guessed bool
	}
	// What is sure is followed first, so that a declaration counts as a guess
	// only when nothing leads to it for sure.
	var certain, guesses []step
	follow := func(from step, node ast.Node, file *cliFile, skip map[ast.Node]bool) {
		sure, guessed := x.uses(node, file, skip)
		for _, d := range sure {
			next := step{decl: d, path: from.path + " > " + d.name, guessed: from.guessed}
			if from.guessed {
				guesses = append(guesses, next)
			} else {
				certain = append(certain, next)
			}
		}
		for _, d := range guessed {
			guesses = append(guesses, step{decl: d, path: from.path + " > " + d.name, guessed: true})
		}
	}
	follow(step{}, node, file, skip)

	var problems []string
	seen := map[*decl]bool{}
	for len(certain)+len(guesses) > 0 {
		from := &certain
		if len(certain) == 0 {
			from = &guesses
		}
		at := (*from)[0]
		*from = (*from)[1:]
		if seen[at.decl] {
			continue
		}
		seen[at.decl] = true
		if at.file.usage == "" {
			follow(at, at.node, at.file, nil)
			continue
		}
		advice := "keep usage out of it"
		if at.guessed {
			advice = matchedByName
		}
		problems = append(problems, fmt.Sprintf("%s may not reach usage, but leads to %s in %s, which imports %s (%s): %s",
			what, at.name, at.file.name, short(at.file.usage), strings.TrimPrefix(at.path, " > "), advice))
	}
	return problems
}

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
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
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

// trackedFiles returns the path of every file git tracks, from the root.
func trackedFiles(t *testing.T) []string {
	t.Helper()
	files, err := outputInRoot(t.Context(), "git", "ls-files", "-z")
	if err != nil {
		t.Fatal(err)
	}
	// Looked at for the reason packageGraph opens the folders: the index
	// changes when a file is added.
	index, err := outputInRoot(t.Context(), "git", "rev-parse", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	index = filepath.FromSlash(strings.TrimSpace(index))
	if !filepath.IsAbs(index) {
		index = filepath.Join(root, index)
	}
	if _, err := os.Stat(index); err != nil {
		t.Fatal(err)
	}
	return strings.FieldsFunc(files, func(r rune) bool { return r == 0 })
}

// listLines returns the lines of testdata/name without the blank ones and the
// comments.
func listLines(t *testing.T, name string) []string {
	t.Helper()
	list, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(list)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

// loadPhrases returns the expressions in testdata/phrases.txt.
func loadPhrases(t *testing.T) []*regexp.Regexp {
	t.Helper()
	var phrases []*regexp.Regexp
	for _, line := range listLines(t, "phrases.txt") {
		phrase, err := regexp.Compile("(?i)" + line)
		if err != nil {
			t.Fatal(err)
		}
		phrases = append(phrases, phrase)
	}
	return phrases
}

// skipped reports whether one of the patterns, in the form testdata/skip.txt
// describes, matches the tracked file name.
func skipped(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		if folder, ok := strings.CutSuffix(pattern, "**"); ok {
			return strings.HasPrefix(name, folder)
		}
		if !strings.Contains(pattern, "/") {
			matched, err := path.Match(pattern, path.Base(name))
			return err == nil && matched
		}
		return pattern == name
	})
}

// isBinary reports whether text, a file's contents, is not text.
func isBinary(text []byte) bool {
	return bytes.IndexByte(text[:min(len(text), 8<<10)], 0) >= 0
}

// fileKind says which parts of a file are copy that a user may read.
type fileKind int

const (
	// textCopy is copy throughout.
	textCopy fileKind = iota
	// goCopy has copy in its string literals, struct tags aside.
	goCopy
	// scriptCopy, TypeScript, and styleCopy, CSS, may have copy anywhere but
	// in their comments.
	scriptCopy
	styleCopy
)

func kindOf(name string) fileKind {
	switch ext := path.Ext(name); {
	case ext == ".go":
		return goCopy
	case ext == ".css":
		return styleCopy
	case strings.HasPrefix(name, "web/src/") && (ext == ".ts" || ext == ".tsx"):
		return scriptCopy
	default:
		return textCopy
	}
}

// copyProblems reports each phrase that the copy in text, a file of that kind,
// matches, as "file:line: phrase", with the line where the match starts.
func copyProblems(name string, text []byte, kind fileKind, phrases []*regexp.Regexp) []string {
	var passages []passage
	switch kind {
	case textCopy:
		passages = joinLines(string(text), sameParagraph)
	case goCopy:
		var err error
		if passages, err = goPassages(name, text); err != nil {
			return []string{err.Error()}
		}
	case scriptCopy:
		passages = joinLines(withoutComments(string(text)), sameSentence)
	case styleCopy:
		passages = joinLines(withoutComments(string(text)), func(string, string) bool { return false })
	}

	var problems []string
	for _, p := range passages {
		for _, phrase := range phrases {
			for _, at := range phrase.FindAllStringIndex(p.text, -1) {
				problems = append(problems, fmt.Sprintf("%s:%d: %q matches %s", name, p.lineAt(at[0]), p.text[at[0]:at[1]], phrase))
			}
		}
	}
	return problems
}

// passage is copy that reads as one text, however the file lays it out.
type passage struct {
	text  string
	parts []part
}

// part says that the text from offset on comes from that line of the file.
type part struct{ offset, line int }

func (p *passage) add(text string, line int) {
	p.parts = append(p.parts, part{offset: len(p.text), line: line})
	p.text += text
}

func (p passage) lineAt(offset int) int {
	next := slices.IndexFunc(p.parts, func(part part) bool { return part.offset > offset })
	if next < 0 {
		next = len(p.parts)
	}
	return p.parts[next-1].line
}

// joinLines returns the lines of text, each joined with a space to the one
// before it where continues says it goes on from it.
func joinLines(text string, continues func(before, line string) bool) []passage {
	var passages []passage
	before, number := "", 0
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		number++
		if number > 1 && continues(before, line) {
			passages[len(passages)-1].add(" "+line, number)
		} else {
			p := passage{}
			p.add(line, number)
			passages = append(passages, p)
		}
		before = line
	}
	return passages
}

var (
	// ownLine matches a line of text that no other goes on from or into: a
	// blank one, a heading, a table's row or a code fence.
	ownLine  = regexp.MustCompile("^(?:$|#{1,6} |\\||```|~~~)")
	listItem = regexp.MustCompile(`^(?:[-*+]|\d+[.)]) `)

	endsInWord     = regexp.MustCompile(`[\pL\pN],?$`)
	startsWithWord = regexp.MustCompile(`^[\pL\pN]`)
)

func sameParagraph(before, line string) bool {
	return !ownLine.MatchString(before) && !ownLine.MatchString(line) && !listItem.MatchString(line)
}

// sameSentence tells wrapped JSX text, and a wrapped template string, from two
// statements or two elements of a list, which have punctuation between them.
func sameSentence(before, line string) bool {
	return endsInWord.MatchString(before) && startsWithWord.MatchString(line)
}

// goPassages returns the string literals of a Go file, those added together
// as one passage.
func goPassages(name string, source []byte) ([]passage, error) {
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, name, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("find the string literals: %w", err)
	}

	var passages []passage
	read := map[ast.Expr]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if field, ok := n.(*ast.Field); ok && field.Tag != nil {
			read[field.Tag] = true
		}
		expr, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		var p passage
		for _, term := range terms(expr) {
			literal, ok := term.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING || read[literal] {
				passages, p = append(passages, p), passage{}
				continue
			}
			read[literal] = true
			line, raw := positions.Position(literal.Pos()).Line, strings.HasPrefix(literal.Value, "`")
			for text := range strings.Lines(unquoted(literal)) {
				p.add(text, line)
				if raw {
					line++
				}
			}
		}
		passages = append(passages, p)
		return true
	})
	return passages, nil
}

// terms returns what a sum adds up, and any other expression as it is.
func terms(expr ast.Expr) []ast.Expr {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return terms(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return append(terms(e.X), terms(e.Y)...)
		}
	}
	return []ast.Expr{expr}
}

// withoutComments takes the comments out of a TypeScript or CSS file and
// keeps its lines. A quote stays open to the end of its line at most, since
// the apostrophe in JSX text never closes. A comment after one is then kept,
// which is better than taking copy for a comment.
func withoutComments(text string) string {
	var kept strings.Builder
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		if quote == 0 && strings.HasPrefix(text[i:], "/*") {
			if comment, _, closed := strings.Cut(text[i+2:], "*/"); closed {
				kept.WriteString(" " + strings.Repeat("\n", strings.Count(comment, "\n")))
				i += len(comment) + 3
				continue
			}
		}
		// The slashes after a colon are an address's, outside a string as well.
		if quote == 0 && strings.HasPrefix(text[i:], "//") && !strings.HasSuffix(text[:i], ":") {
			comment, _, _ := strings.Cut(text[i:], "\n")
			i += len(comment) - 1
			continue
		}
		c := text[i]
		kept.WriteByte(c)
		switch {
		case quote != 0 && c == '\\' && i+1 < len(text):
			i++
			kept.WriteByte(text[i])
		case quote != 0 && (c == quote || c == '\n' && quote != '`'):
			quote = 0
		case quote == 0 && strings.IndexByte("\"'`", c) >= 0:
			quote = c
		}
	}
	return kept.String()
}
