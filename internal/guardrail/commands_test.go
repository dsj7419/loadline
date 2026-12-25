package guardrail

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
		"shell-init",
		"accounts",
	}
)

func TestCLI_LaunchAndSetupCommandsNeverReachUsage(t *testing.T) {
	files := parseGoFiles(t, filepath.Join(root, "internal", "cli"))

	for _, problem := range cliProblems(files, ownTaint(t), exempt, required, notYetBuilt) {
		t.Error(problem)
	}
}

func TestProgram_TakesUsageOnlyFromPackageCLI(t *testing.T) {
	program := parseGoFiles(t, filepath.Join(root, "cmd", "loadline"))
	commands := parseGoFiles(t, filepath.Join(root, "internal", "cli"))

	for _, problem := range mainProblems(program, commands, ownTaint(t)) {
		t.Error(problem)
	}
}

// ownTaint returns the packages that reach usage in any of builds.
func ownTaint(t *testing.T) map[string]bool {
	t.Helper()
	taint := map[string]bool{}
	for _, deps := range packageGraphs(t) {
		maps.Copy(taint, tainted(deps))
	}
	return taint
}

// How a problem ends: with what to do about a declaration that the code
// names, and about one that rests on a name alone.
const (
	keepUsageOut  = "keep usage out of it; if all it needs is a helper that sits beside usage, move the helper to a file that imports none"
	matchedByName = "matched by name: rename it or move the helper to a clean file"
)

// cliProblems reports each command that Run, in the files of package cli,
// lets reach a file that imports a package in taint, or that reads the running
// server's token, unless it is exempt; the same of code that runs before every
// command; each required command that Run lacks, unless it is in notYetBuilt;
// and each command in notYetBuilt that Run has.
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
	// The walk goes from the names in a case to their files, and says nothing
	// of what the case takes straight from an import.
	if runFile.usage != "" {
		problems = append(problems, fmt.Sprintf(
			"Run is in %s, which %s, so any of its cases could read usage: move what needs that to another file", runFile.name, runFile.usage))
	}
	for _, d := range index.startup {
		what := fmt.Sprintf("%s in %s, which runs before every command,", d.name, d.file.name)
		problems = append(problems, index.usageProblems(what, d.node, d.file, nil)...)
	}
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

// mainProblems reports each package in taint, other than package cli, that
// the files of cmd/loadline import, and each declaration they use of the files
// of package cli that leads to usage. Either could hand usage to a command
// from outside package cli. Run is left to cliProblems.
func mainProblems(program, commands map[string]*ast.File, taint map[string]bool) []string {
	index := indexDecls(commands, taint)
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(program)) {
		cli := ""
		for _, spec := range program[name].Imports {
			switch pkg := unquoted(spec.Path); {
			case pkg == module+"internal/cli":
				cli = importName(spec)
			case taint[pkg]:
				problems = append(problems, fmt.Sprintf(
					"cmd/loadline may reach usage only through package cli, but %s imports %s: use it in a command that shows usage", name, short(pkg)))
			}
		}
		ast.Inspect(program[name], func(n ast.Node) bool {
			use, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if of, ok := use.X.(*ast.Ident); ok && of.Name == cli && use.Sel.Name != "Run" {
				problems = append(problems, index.usageProblems("cmd/loadline", use.Sel, &cliFile{name: name}, nil)...)
			}
			return true
		})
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
	// usage says how the file can reach usage: with a package that it imports,
	// or with the token that has the running server answer. It is empty when the
	// file does neither.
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
	// startup is what runs before Run in the files that import no usage: init
	// functions, and variables whose value is worked out by a call.
	startup []*decl
}

func indexDecls(files map[string]*ast.File, taint map[string]bool) declIndex {
	index := declIndex{named: map[string][]*decl{}, methods: map[string][]*decl{}, methodsOf: map[string][]*decl{}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := &cliFile{name: name, imports: map[string]bool{}}
		for _, spec := range files[name].Imports {
			file.imports[importName(spec)] = true
			if pkg := unquoted(spec.Path); taint[pkg] {
				file.usage = "imports " + short(pkg)
			}
		}
		if reader := tokenReader(files[name]); reader != "" && file.usage == "" {
			file.usage = "reads the server's token with " + reader
		}
		runsFirst := func(d *decl) {
			if file.usage == "" {
				index.startup = append(index.startup, d)
			}
		}
		for _, d := range files[name].Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				name, function := d.Name.Name, &decl{name: d.Name.Name, node: d, file: file}
				switch {
				case d.Recv != nil:
					index.methods[name] = append(index.methods[name], function)
					index.methodsOf[receiver(d)] = append(index.methodsOf[receiver(d)], function)
				case name == "init":
					runsFirst(function)
				default:
					index.named[name] = append(index.named[name], function)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					names := declared(spec)
					for _, ident := range names {
						// Nothing can refer to a declaration without a name.
						if ident.Name != "_" {
							index.named[ident.Name] = append(index.named[ident.Name], &decl{name: ident.Name, node: spec, file: file})
						}
					}
					if d.Tok == token.VAR && makesCall(spec) {
						runsFirst(&decl{name: names[0].Name, node: spec, file: file})
					}
				}
			}
		}
	}
	return index
}

// tokenReader returns the function of package config that file takes to read the
// running server's token, or nothing.
func tokenReader(file *ast.File) string {
	config, reader := "", ""
	for _, spec := range file.Imports {
		if unquoted(spec.Path) == module+"internal/config" {
			config = importName(spec)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		use, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if of, ok := use.X.(*ast.Ident); ok && of.Name == config && (use.Sel.Name == "ReadToken" || use.Sel.Name == "EnsureToken") {
			reader = "config." + use.Sel.Name
		}
		return true
	})
	return reader
}

// importName is the name an import goes by: its own, or the last part of the
// path, which this module's packages and the standard library's are named by.
func importName(spec *ast.ImportSpec) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	return path.Base(unquoted(spec.Path))
}

// makesCall reports whether node calls something, other than in the body of a
// function it only defines.
func makesCall(node ast.Node) bool {
	calls := false
	ast.Inspect(node, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.CallExpr:
			calls = true
		case *ast.FuncLit:
			return false
		}
		return !calls
	})
	return calls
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

// keys returns the declarations that a key of that name in a literal may refer
// to. It is a field's name, or the key of a map, which no function can be.
func (x declIndex) keys(name string) []*decl {
	return slices.DeleteFunc(slices.Clone(x.named[name]), func(d *decl) bool {
		_, isFunction := d.node.(*ast.FuncDecl)
		return isFunction
	})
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
		case *ast.Field:
			// Its names are new ones, and refer to nothing.
			ast.Inspect(n.Type, visit)
			return false
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok {
				guessed = append(guessed, x.keys(key.Name)...)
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
// file that can reach usage. It goes no further than that file. The code in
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
		advice := keepUsageOut
		if at.guessed {
			advice = matchedByName
		}
		problems = append(problems, fmt.Sprintf("%s may not reach usage, but leads to %s in %s, which %s (%s): %s",
			what, at.name, at.file.name, at.file.usage, strings.TrimPrefix(at.path, " > "), advice))
	}
	return problems
}
