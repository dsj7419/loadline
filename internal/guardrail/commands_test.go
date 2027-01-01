package guardrail

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	program        = module + "cmd/loadline"
	commandPackage = module + "internal/cli"
	// testServer starts package cli's server for tests.
	testServer = module + "internal/cli/daemontest"
	// accountPackage holds the commands that start or set up an account. It is
	// not in mayReachUsage, so none of them can read any.
	accountPackage = module + "internal/accountcmd"
)

var (
	// accountCommands are the commands that start or set up an account, each
	// with the function of accountPackage that runs it.
	accountCommands = map[string]string{"start": "RunStart", "accounts": "RunAccounts", "shell-init": "RunShellInit"}
	// otherCommands are the rest. Packages cli and relay run them, and may reach
	// usage. The package comment says why each one that does may.
	otherCommands = []string{
		"serve", "status", "open", "stop", "hook", "tap", "install", "uninstall", "token", "doctor",
		"version", "help", "-h", "--help",
	}
)

func TestRun_SendsTheAccountCommandsWhereNoUsageIs(t *testing.T) {
	commands := parseGoFiles(t, filepath.Join(root, "internal", "cli"))

	for _, problem := range runProblems(commands, ownTaint(t)) {
		t.Error(problem)
	}
}

func TestProgram_TakesOnlyRunFromPackageCLI(t *testing.T) {
	program := parseGoFiles(t, filepath.Join(root, "cmd", "loadline"))

	for _, problem := range mainProblems(program, ownTaint(t)) {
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

// runProblems reports what in files, those of package cli, could give usage to
// a command that starts or sets up an account. That command is in
// accountPackage, which cannot import package cli, and callerProblems holds that
// no package but cli leads there. So usage would have to come from the command's
// own case, from what Run does for every command, or by a way to the command
// round its case. It also reports each command that is in neither list, and each
// of accountCommands that Run lacks.
func runProblems(files map[string]*ast.File, taint map[string]bool) []string {
	run, runFile := onlyRun(files)
	if run == nil {
		return []string{"package cli does not have one function Run for every system, so its commands cannot be checked"}
	}
	end := len(run.Body.List) - 1
	commands, ok := run.Body.List[end].(*ast.SwitchStmt)
	if !ok || commands.Init != nil || types.ExprString(commands.Tag) != "args[0]" {
		return []string{"Run does not end in a switch on args[0] alone, so its commands cannot be checked"}
	}

	var problems []string
	own := ownNames(files)
	forEveryCommand := func(node ast.Node) {
		for _, name := range used(node, own) {
			problems = append(problems, fmt.Sprintf(
				"Run names %s for every command, and package cli has something of that name, which could read usage: "+
					"use a constant, move it to a package that reaches no usage, or use it in the case of a command that may. "+
					"If it is another thing of the same name, rename it", name))
		}
	}
	for _, parameter := range run.Type.Params.List {
		forEveryCommand(parameter.Type)
	}
	for _, statement := range run.Body.List[:end] {
		forEveryCommand(statement)
	}

	ast.Inspect(run.Body, func(n ast.Node) bool {
		if branch, ok := n.(*ast.BranchStmt); ok && (branch.Tok == token.FALLTHROUGH || branch.Tok == token.GOTO) {
			problems = append(problems, fmt.Sprintf(
				"Run has a %s. One can lead from another command's case to one that starts or sets up an account, so Run may have none: "+
					"return from the case, or move the code that needs it to a function of its own", branch.Tok))
		}
		return true
	})

	accountCases, otherCases := map[ast.Node]bool{}, map[ast.Node]bool{}
	missing := maps.Clone(accountCommands)
	for _, clause := range casesOf(commands) {
		if clause.List == nil {
			forEveryCommand(clause)
		}
		for _, value := range clause.List {
			command := stringValue(value)
			function, isAccountCommand := accountCommands[command]
			delete(missing, command)
			switch {
			case command == "":
				problems = append(problems, "a case of Run does not name its command as a string, so what it runs cannot be checked")
			case isAccountCommand:
				accountCases[clause] = true
				if len(clause.List) > 1 || !onlyCalls(clause, importNames(files[runFile], accountPackage), function) || len(used(clause, own)) > 0 {
					problems = append(problems, fmt.Sprintf(
						"loadline %s must have a case of its own, which only returns accountcmd.%s, called with nothing of package cli", command, function))
				}
			case !slices.Contains(otherCommands, command):
				problems = append(problems, fmt.Sprintf(
					"loadline %s is a new command: if it starts or sets up an account, put it in package accountcmd and in accountCommands, and otherwise in otherCommands", command))
			default:
				otherCases[clause] = true
			}
		}
	}
	for _, command := range slices.Sorted(maps.Keys(missing)) {
		problems = append(problems, fmt.Sprintf("the command %s is missing from Run: if it has a new name, change it in accountCommands too", command))
	}
	for _, spec := range files[runFile].Imports {
		pkg := unquoted(spec.Path)
		if !taint[pkg] {
			continue
		}
		// No use is found of a blank import, nor of a package whose name is not
		// the last part of its path, and that one could be used for any command.
		if len(takenFrom(pkg, files[runFile], nil)) == 0 {
			problems = append(problems, fmt.Sprintf(
				"%s imports %s, which reaches usage, by the name %s and uses nothing by that name, so which commands it serves cannot be checked: "+
					"remove the import if nothing needs it, and otherwise write the package's own name before its path",
				runFile, short(pkg), strings.Join(importNames(files[runFile], pkg), " and ")))
		}
		for _, taken := range takenFrom(pkg, files[runFile], otherCases) {
			problems = append(problems, fmt.Sprintf(
				"%s uses %s of %s outside the cases of the commands that may reach usage, so one that starts or sets up an account could be given some: "+
					"such a command has to do without it, and any other can name it in its own case or in another file", runFile, taken, short(pkg)))
		}
	}
	return append(problems, wayRoundProblems(files, accountCases)...)
}

// wayRoundProblems reports each way in files, those of package cli, to a
// command that starts or sets up an account, other than through accountCases:
// what is on the way there may have read usage.
func wayRoundProblems(files map[string]*ast.File, accountCases map[ast.Node]bool) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		for _, taken := range takenFrom(accountPackage, files[name], accountCases) {
			problems = append(problems, fmt.Sprintf(
				"%s uses %s of package accountcmd: only the cases of Run for the commands that start or set up an account may", name, taken))
		}
		ast.Inspect(files[name], func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && isNamed(call.Fun, "Run") {
				problems = append(problems, name+" calls Run, which can start or set up an account: only cmd/loadline may")
			}
			return true
		})
	}
	return problems
}

// mainProblems reports what the files of cmd/loadline could hand usage to a
// command with, or run one with other than by cli.Run: a package in taint other
// than cli, accountPackage, and anything of package cli but Run. The graph of
// imports does not tell whether cmd/loadline imports accountPackage itself,
// since it leads there through cli.
func mainProblems(program map[string]*ast.File, taint map[string]bool) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(program)) {
		for _, spec := range program[name].Imports {
			if pkg := unquoted(spec.Path); pkg == accountPackage || taint[pkg] && pkg != commandPackage {
				problems = append(problems, fmt.Sprintf(
					"cmd/loadline may reach usage and run commands only through cli.Run, but %s imports %s", name, short(pkg)))
			}
		}
		for _, taken := range takenFrom(commandPackage, program[name], nil) {
			if taken != "Run" {
				problems = append(problems, fmt.Sprintf("cmd/loadline may use only Run of package cli, but %s uses %s", name, taken))
			}
		}
	}
	return problems
}

// onlyRun returns the function Run and its file, or nil when files have none,
// or one for each system.
func onlyRun(files map[string]*ast.File) (run *ast.FuncDecl, file string) {
	for name, parsed := range files {
		for _, d := range parsed.Decls {
			if function, ok := d.(*ast.FuncDecl); ok && function.Recv == nil && function.Name.Name == "Run" {
				if run != nil {
					return nil, ""
				}
				run, file = function, name
			}
		}
	}
	return run, file
}

func casesOf(commands *ast.SwitchStmt) []*ast.CaseClause {
	var cases []*ast.CaseClause
	for _, statement := range commands.Body.List {
		if clause, ok := statement.(*ast.CaseClause); ok {
			cases = append(cases, clause)
		}
	}
	return cases
}

// stringValue returns what a literal says, and nothing for anything else.
func stringValue(value ast.Expr) string {
	if literal, ok := value.(*ast.BasicLit); ok {
		return unquoted(literal)
	}
	return ""
}

// onlyCalls reports whether all that clause does is return what function
// returns, of a package that goes by one of the names pkg. Nothing that follows
// a return is run.
func onlyCalls(clause *ast.CaseClause, pkg []string, function string) bool {
	if len(clause.Body) == 0 {
		return false
	}
	returned, ok := clause.Body[0].(*ast.ReturnStmt)
	if !ok || len(returned.Results) == 0 {
		return false
	}
	call, ok := returned.Results[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	called, ok := call.Fun.(*ast.SelectorExpr)
	return ok && called.Sel.Name == function && isNamed(called.X, pkg...)
}

// ownNames returns the names of the functions, variables and types that files
// declare. A constant holds no usage.
func ownNames(files map[string]*ast.File) map[string]bool {
	own := map[string]bool{}
	for _, file := range files {
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					own[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						own[spec.Name.Name] = true
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							// Nothing can refer to a variable without a name.
							if d.Tok == token.VAR && name.Name != "_" {
								own[name.Name] = true
							}
						}
					}
				}
			}
		}
	}
	return own
}

// used returns the names in own that node holds, other than after a dot. A
// local variable of the same name counts too: only its scope would tell.
func used(node ast.Node, own map[string]bool) []string {
	var names []string
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			ast.Inspect(n.X, visit)
			return false
		case *ast.Ident:
			if own[n.Name] {
				names = append(names, n.Name)
			}
		}
		return true
	}
	ast.Inspect(node, visit)
	return names
}

// takenFrom returns the names of pkg that file uses, other than in the code in
// skip.
func takenFrom(pkg string, file *ast.File, skip map[ast.Node]bool) []string {
	var names []string
	as := importNames(file, pkg)
	if slices.Contains(as, ".") {
		names = append(names, "every name (its dot import does not say which)")
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if use, ok := n.(*ast.SelectorExpr); ok && isNamed(use.X, as...) {
			names = append(names, use.Sel.Name)
		}
		return !skip[n]
	})
	return names
}

// importNames returns the names that pkg goes by in file, which can import it
// more than once. The last part of the path is the name that this module's
// packages have.
func importNames(file *ast.File, pkg string) []string {
	var names []string
	for _, spec := range file.Imports {
		switch {
		case unquoted(spec.Path) != pkg:
		case spec.Name != nil:
			names = append(names, spec.Name.Name)
		default:
			names = append(names, path.Base(pkg))
		}
	}
	return names
}

func isNamed(node ast.Expr, names ...string) bool {
	ident, ok := node.(*ast.Ident)
	return ok && slices.Contains(names, ident.Name)
}
