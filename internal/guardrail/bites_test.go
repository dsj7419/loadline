package guardrail

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/dsj7419/loadline/internal/costtest"
)

// Each test here hands a check something that breaks the rule and expects the
// check to say so. They are what shows that a check which finds nothing in
// the product would have found something.

func TestFieldProblems_CatchesAHeadroomField(t *testing.T) {
	type window struct {
		HeadroomPct float64 `json:"headroomPct"`
	}
	type account struct {
		Label    string             `json:"label"`
		Windows  map[string]*window `json:"windows"`
		Internal string             `json:"-"`
	}
	type view struct {
		Accounts []account `json:"accounts"`
	}

	got := fieldProblems(reflect.TypeFor[view]())

	wantProblem(t, got, "accounts.windows.headroomPct")
	if len(got) != 1 {
		t.Errorf("problems %q, want the one field", got)
	}
}

func TestFieldProblems_ReadsANameHoweverItIsSpelled(t *testing.T) {
	type view struct {
		Next     string `json:"least_used"`
		Fallback string
		Kept     string `json:"-"`
	}

	got := fieldProblems(reflect.TypeFor[view]())

	wantProblem(t, got, "least_used")
	wantProblem(t, got, "Fallback")
	if len(got) != 2 {
		t.Errorf("problems %q, want the two fields", got)
	}
}

// A field that can hold anything may hold a name the check never sees.
func TestFieldProblems_CatchesAFieldThatCanHoldAnything(t *testing.T) {
	type account struct {
		Label string         `json:"label"`
		More  map[string]any `json:"more"`
	}
	type view struct {
		Accounts []account `json:"accounts"`
	}

	got := fieldProblems(reflect.TypeFor[view]())

	wantProblem(t, got, "accounts.more", "any")
	if len(got) != 1 {
		t.Errorf("problems %q, want the one field", got)
	}
}

func TestJSONNameProblems_CatchesAnAnswerOfTheServer(t *testing.T) {
	for name, test := range map[string]struct{ source, want string }{
		"a field": {
			"type answer struct {\n\tApp string `json:\"app\"`\n\tNext string `json:\"suggestedAccount,omitempty\"`\n}", "name suggestedAccount in",
		},
		"a field of a struct without a name": {
			"func answer() any { return struct { Next string `json:\"least_used\"` }{} }", "least_used",
		},
		"a map's key": {
			"var answer = map[string]any{\"app\": \"loadline\", \"headroomPct\": 95}", "headroomPct",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := jsonNameProblems(map[string]*ast.File{"api.go": parseGo(t, "api.go", "package server\n\n"+test.source)})

			wantProblem(t, got, "api.go", test.want)
			if len(got) != 1 {
				t.Errorf("problems %q, want the one name", got)
			}
		})
	}
}

func TestStringConstants_FindsEachWayToWriteOne(t *testing.T) {
	dir := t.TempDir()
	source := `package p

		import "github.com/dsj7419/loadline/internal/domain"

		const (
			typed     domain.AlertKind = "typed"
			converted                  = domain.AlertKind("converted")
			added     domain.AlertKind = "ad" + "ded"
			other                      = "of no kind"
		)

		var alert = domain.Alert{Kind: "in a field", Message: "of no kind"}

		func raise(kind domain.AlertKind, message string) bool { return kind == "compared" }

		func init() { raise("an argument", "of no kind") }`
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	got := stringConstants(t, "AlertKind", dir)

	slices.Sort(got)
	if want := []string{"added", "an argument", "compared", "converted", "in a field", "typed"}; !slices.Equal(got, want) {
		t.Errorf("kinds %q, want %q", got, want)
	}
}

const (
	packageX = module + "internal/x"
	packageY = module + "internal/y"
)

func TestImportProblems_CatchesAPathToUsage(t *testing.T) {
	deps := map[string][]string{
		packageX:                      {"fmt", packageY, module + "internal/tracker"},
		packageY:                      {"fmt", module + "internal/tracker"},
		module + "internal/tracker":   {"fmt"},
		module + "internal/unrelated": {"fmt"},
	}

	got := importProblems(deps, map[string]bool{packageY: true, module + "internal/tracker": true})

	wantProblem(t, got, "internal/x > internal/y > internal/tracker")
	if len(got) != 1 {
		t.Errorf("problems %q, want the one for internal/x", got)
	}
}

// serverctl may reach the running server. Whoever imports it may not for that
// reason alone, by this module's own imports.
func TestImportProblems_CatchesAPathThroughServerctl(t *testing.T) {
	const serverctl = module + "internal/serverctl"
	deps := maps.Clone(packageGraphs(t)[builds[0]])
	deps[packageX] = append([]string{serverctl}, deps[serverctl]...)

	got := importProblems(deps, mayReachUsage)

	wantProblem(t, got, "internal/x > internal/serverctl > internal/forward")
}

// Reading the stored token lets a package ask the running server for usage.
// Whoever imports internal/token may not for that reason alone.
func TestImportProblems_CatchesAReaderOfTheToken(t *testing.T) {
	const token = module + "internal/token"
	deps := maps.Clone(packageGraphs(t)[builds[0]])
	deps[packageX] = append([]string{token}, deps[token]...)

	got := importProblems(deps, mayReachUsage)

	wantProblem(t, got, "internal/x > internal/token")
}

func TestImportProblems_CatchesNetHTTP(t *testing.T) {
	deps := map[string][]string{
		packageX:            {"net/http/httputil", "net/http", "net"},
		"net/http/httputil": {"net/http", "net"},
		"net/http":          {"net"},
	}

	got := importProblems(deps, nil)

	wantProblem(t, got, "internal/x > net/http/httputil > net/http")
	if len(got) != 1 {
		t.Errorf("problems %q, want none for the standard library's own packages", got)
	}
}

func TestImportProblems_GuardsAPackageInTheRoot(t *testing.T) {
	top := strings.TrimSuffix(module, "/")

	got := importProblems(map[string][]string{top: {"net/http"}, top + "-tools/x": {"net/http"}}, nil)

	wantProblem(t, got, top+" > net/http")
	if len(got) != 1 {
		t.Errorf("problems %q, want none for another module's package", got)
	}
}

// A file for another system than the one the tests run on is read too.
// Each file here is in some build that a user can have, and which of them are
// read must not depend on the machine: its processor, or how its settings have
// Go built. The go command does not even know every system for a processor
// such as the 386.
func TestModuleGraphs_ReadTheFilesOfEveryBuild(t *testing.T) {
	const m = "example.com/m"
	constraints := map[string]string{
		"withcgo":           "cgo",
		"withoutcgo":        "!cgo",
		"withoutrace":       "!race",
		"withouttags":       "!netgo",
		"withoutexperiment": "!goexperiment.fieldtrack",
		"withoutfips":       "!fips140v1.0",
		"onanyprocessor":    "!amd64.v2 && !arm64.v8.1",
	}
	systems, processors := []string{"darwin", "linux", "windows"}, []string{"amd64", "arm64"}
	for _, name := range slices.Concat(systems, processors) {
		constraints["on"+name] = name
	}
	files := map[string]string{"go.mod": "module " + m + "\n\ngo 1.26\n", "m.go": "package m\n"}
	for name, constraint := range constraints {
		files["m_"+name+".go"] = "//go:build " + constraint + "\n\npackage m\n\nimport _ \"" + m + "/" + name + "\"\n"
		files[name+"/x.go"] = "package " + name + "\n"
	}
	dir := t.TempDir()
	writeFiles(t, dir, files)

	for name, env := range map[string]map[string]string{
		"on amd64": {"GOARCH": "amd64"},
		"on arm64": {"GOARCH": "arm64"},
		"on 386":   {"GOARCH": "386", "CGO_ENABLED": "0"},
		"with settings of its own": {
			"CGO_ENABLED": "1", "GOFLAGS": "-race -tags=netgo", "GOEXPERIMENT": "fieldtrack",
			"GOAMD64": "v3", "GOARM64": "v9.0", "GOFIPS140": "v1.0.0",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for key, value := range env {
				t.Setenv(key, value)
			}

			graphs, err := moduleGraphs(dir)
			if err != nil {
				t.Fatal(err)
			}

			for _, system := range systems {
				for _, processor := range processors {
					for cgo, cgoFile := range map[bool]string{true: "withcgo", false: "withoutcgo"} {
						b := build{system: system, processor: processor, cgo: cgo}
						want := []string{
							"on" + system, "on" + processor, cgoFile,
							"withoutrace", "withouttags", "withoutexperiment", "withoutfips", "onanyprocessor",
						}
						slices.Sort(want)
						var got []string
						for _, pkg := range graphs[b][m] {
							got = append(got, strings.TrimPrefix(pkg, m+"/"))
						}
						slices.Sort(got)
						if !slices.Equal(got, want) {
							t.Errorf("for %s the package depends on %q, want %q", b, got, want)
						}
					}
				}
			}
		})
	}
}

func TestWithoutGit_SkipsOnlyInASourceArchive(t *testing.T) {
	checkout, linked, archive := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, checkout, map[string]string{".git/HEAD": "ref: refs/heads/main\n"})
	writeFiles(t, linked, map[string]string{".git": "gitdir: /srv/acme/example/.git/worktrees/linked\n"})
	for name, test := range map[string]struct {
		dir, ci string
		skips   bool
	}{
		"a checkout":             {dir: checkout},
		"a linked worktree":      {dir: linked},
		"a source archive":       {dir: archive, skips: true},
		"a source archive in CI": {dir: archive, ci: "true"},
	} {
		if reason := withoutGit(test.dir, test.ci); (reason != "") != test.skips {
			t.Errorf("%s: the reason to skip is %q, want one: %v", name, reason, test.skips)
		}
	}
}

func TestFoldersOf_ReturnsEveryFolderDownToEachFile(t *testing.T) {
	got := foldersOf([]string{"README.md", "tools/a/b/x.go", "tools/c/y.go"})

	if want := []string{".", "tools", "tools/a", "tools/a/b", "tools/c"}; !slices.Equal(got, want) {
		t.Errorf("folders %q, want %q", got, want)
	}
}

const doctorLike = module + "internal/x/doctorlike"

// doctorLikeDeps is a graph where doctorLike reaches usage and packageY does
// not.
var doctorLikeDeps = map[string][]string{
	doctorLike:                  {"fmt", module + "internal/forward", "net/http"},
	packageY:                    {"fmt"},
	module + "internal/forward": {"fmt", "net/http"},
}

func TestTainted_AddsPackagesThatReachUsage(t *testing.T) {
	got := tainted(doctorLikeDeps)

	for _, pkg := range append([]string{doctorLike}, forbidden...) {
		if !got[pkg] {
			t.Errorf("%s is not tainted", pkg)
		}
	}
	if got[packageY] {
		t.Errorf("%s is tainted, but reaches no usage", packageY)
	}
}

// cliWithHole parses testdata/cliwithhole, with the files named in changed
// added or put in the place of its own.
func cliWithHole(t *testing.T, changed map[string]string) map[string]*ast.File {
	t.Helper()
	sources := map[string]string{}
	for _, name := range []string{"cli.go", "status.go", "start.go"} {
		source, err := os.ReadFile(filepath.Join("testdata", "cliwithhole", name))
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = string(source)
	}
	maps.Copy(sources, changed)

	files := map[string]*ast.File{}
	for name, source := range sources {
		files[name] = parseGo(t, name, source)
	}
	return files
}

// writeFiles writes files, by their paths from dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		name = filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func parseGo(t *testing.T, name, source string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// cliProblemsOf checks files against the taint of doctorLikeDeps, with status
// the one command allowed to read usage.
func cliProblemsOf(files map[string]*ast.File, required, notYetBuilt []string) []string {
	return cliProblems(files, tainted(doctorLikeDeps), []string{"status"}, required, notYetBuilt)
}

func TestCLIProblems_CatchesAHandlerThatReachesUsage(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, nil), nil, nil)

	wantProblem(t, got, "start", "runStart > weekly", "status.go", "internal/tracker")
	if len(got) != 1 {
		t.Errorf("problems %q, want the one for start", got)
	}
	if strings.Contains(strings.Join(got, "\n"), matchedByName) {
		t.Errorf("problems %q call a plain call a match by name", got)
	}
	// What is reached may be a harmless helper that only sits beside usage.
	wantProblem(t, got, "move the helper to a file that imports none")
}

func TestCLIProblems_CatchesAMethodThroughASelector(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": `package cli

		type renderer interface{ render() int }

		var x renderer

		func runStart([]string) int { return x.render() }`}), nil, nil)

	wantProblem(t, got, "start", "render", "status.go", matchedByName)
}

func TestCLIProblems_CatchesAMethodOfATypeItUses(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		type label string

		func runStart([]string) int { return show(label("Main")) }`,
		"label.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		func (l label) String() string { return tracker.View{}.Accounts[0].Label }`,
	}), nil, nil)

	wantProblem(t, got, "start", "String", "label.go")
}

func TestCLIProblems_CatchesAHelperTwoHopsAway(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"cli.go": `package cli

		func Run(args []string) int {
			switch args[0] {
			case "accounts":
				return runAccounts()
			}
			return 0
		}

		func runAccounts() int { return creds() }`,
		"signin.go": `package cli

		import "github.com/dsj7419/loadline/internal/x/doctorlike"

		func creds() int { return doctorlike.Check() }`,
	}), nil, nil)

	wantProblem(t, got, "accounts", "runAccounts > creds", "signin.go", "internal/x/doctorlike")
}

func TestCLIProblems_CatchesACommandThatControlsTheServer(t *testing.T) {
	files := cliWithHole(t, map[string]string{
		"start.go": `package cli

		func runStart([]string) int { return restart() }`,
		"restart.go": `package cli

		import "github.com/dsj7419/loadline/internal/serverctl"

		func restart() int { return int(serverctl.Stopped) }`,
	})

	got := cliProblems(files, ownTaint(t), []string{"status"}, nil, nil)

	wantProblem(t, got, "start", "runStart > restart", "restart.go", "imports internal/serverctl")
}

// The running server answers whoever has its token. A command that reaches the
// package which holds it can ask the server, here through Rotate, which returns
// a fresh token; reaching the package at all is the violation.
func TestCLIProblems_CatchesACommandThatReadsTheToken(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		func runStart([]string) int { return greet() }`,
		"greet.go": `package cli

		import settings "github.com/dsj7419/loadline/internal/token"

		func greet() int {
			token, _ := settings.Rotate("token")
			return len(token)
		}`,
	}), nil, nil)

	wantProblem(t, got, "start", "runStart > greet", "greet.go", "imports internal/token")
	if len(got) != 1 {
		t.Errorf("problems %q, want the one for start", got)
	}
}

func TestCLIProblems_CatchesALocalNameThatHidesAFunction(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": `package cli

		func runStart([]string) int {
			weekly := weekly()
			return int(weekly)
		}`}), nil, nil)

	wantProblem(t, got, "start", "weekly", "status.go", matchedByName)
}

// A method, unlike a function, can be called init by name.
func TestCLIProblems_CatchesAMethodCalledInit(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		type picker interface{ init() string }

		var pick picker

		func runStart([]string) int { return show(pick.init()) }`,
		"fullest.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		type fullest struct{}

		func (fullest) init() string { return tracker.View{}.Accounts[0].Label }`,
	}), nil, nil)

	wantProblem(t, got, "start", "init", "fullest.go", matchedByName)
}

// Such code runs before every command, so usage it stores is there for one
// that never names it.
func TestCLIProblems_CatchesUsageStoredBeforeRun(t *testing.T) {
	for name, start := range map[string]string{
		"a variable that init sets": `
			var pick func() float64

			func init() { pick = weekly }

			func runStart([]string) int { return int(pick()) }`,
		"a field that init sets": `
			var deps struct{ pick func() float64 }

			func init() { deps.pick = weekly }

			func runStart([]string) int { return int(deps.pick()) }`,
		"a table that a variable without a name fills": `
			var picks = map[string]func() float64{}

			var _ = register("start", weekly)

			func register(name string, pick func() float64) bool { picks[name] = pick; return true }

			func runStart([]string) int { return int(picks["start"]()) }`,
		"a table that a variable nothing mentions fills": `
			var picks = map[string]func() float64{}

			var registered = register("start", weekly)

			func register(name string, pick func() float64) bool { picks[name] = pick; return true }

			func runStart([]string) int { return int(picks["start"]()) }`,
	} {
		t.Run(name, func(t *testing.T) {
			got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": "package cli\n" + start}), nil, nil)

			wantProblem(t, got, "start.go", "before every command", "weekly", "status.go")
		})
	}
}

// A variable that only holds a function has stored nothing until something
// uses it, and what a guarded command uses is followed. What runs first in a
// file that imports usage is that file's own affair.
func TestCLIProblems_AllowsUsageOnlyAnotherCommandUses(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		var now, later = weekly, func() float64 { return weekly() }

		var _ any = report{}

		func runStart(args []string) int {
			_ = args[1:]
			return show(args[0])
		}`,
		"history.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		var latest tracker.View

		var atStart = weekly()

		func init() { latest = tracker.View{} }`,
	}), nil, nil)

	if len(got) != 0 {
		t.Errorf("problems %q, want none: start uses nothing that holds usage", got)
	}
}

// A field and a parameter are no function, whatever they are called.
func TestCLIProblems_AllowsAFieldNamedAsAFunction(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": `package cli

		type step struct{ Run, weekly func(runStatus int) int }

		func runStart(args []string) int {
			next := step{Run: ready, weekly: ready}
			return next.Run(len(args))
		}

		func ready(int) int { return 0 }`}), nil, nil)

	if len(got) != 0 {
		t.Errorf("problems %q, want none: start uses no function that reaches usage", got)
	}
}

// A field's type is followed, where its name is not.
func TestCLIProblems_CatchesAFieldOfATypeThatHoldsUsage(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		type step struct{ from fullest }

		func runStart(args []string) int { return len([]step{}) }`,
		"fullest.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		type fullest tracker.View`,
	}), nil, nil)

	wantProblem(t, got, "start", "fullest", "fullest.go")
}

// A map's key looks like a field's name, and can be a variable.
func TestCLIProblems_CatchesAKeyThatHoldsUsage(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"start.go": `package cli

		func runStart(args []string) int { return len(map[string]bool{fullest: true}) }`,
		"fullest.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		var fullest = tracker.View{}.Accounts[0].Label`,
	}), nil, nil)

	wantProblem(t, got, "start", "fullest", "fullest.go", matchedByName)
}

func TestCLIProblems_CatchesUsageReadInTheCaseItself(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{
		"cli.go": `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		func Run(args []string) int {
			switch args[0] {
			case "start":
				if len(tracker.View{}.Accounts) > 1 {
					return 1
				}
				return runStart(args)
			}
			return 0
		}`,
		"start.go": "package cli\n\nfunc runStart([]string) int { return 0 }",
	}), nil, nil)

	wantProblem(t, got, "Run", "cli.go", "internal/tracker")
}

// mainProblemsOf checks a main.go against testdata/cliwithhole.
func mainProblemsOf(t *testing.T, source string) []string {
	t.Helper()
	return mainProblems(map[string]*ast.File{"main.go": parseGo(t, "main.go", source)}, cliWithHole(t, nil), tainted(doctorLikeDeps))
}

func TestMainProblems_CatchesAnImportOfUsage(t *testing.T) {
	for _, pkg := range []string{module + "internal/tracker", doctorLike, "net/http"} {
		got := mainProblemsOf(t, `package main

			import (
				"`+module+`internal/cli"
				usage "`+pkg+`"
			)

			func main() { cli.Run(usage.Args()) }`)

		wantProblem(t, got, "main.go", short(pkg))
		if len(got) != 1 {
			t.Errorf("problems %q, want the one import", got)
		}
	}
}

func TestMainProblems_CatchesUsageTakenFromPackageCLI(t *testing.T) {
	got := mainProblemsOf(t, `package main

		import commands "`+module+`internal/cli"

		func main() { commands.Run(commands.IO{Pick: commands.weekly}) }`)

	wantProblem(t, got, "cmd/loadline", "weekly", "status.go")
	if len(got) != 1 {
		t.Errorf("problems %q, want none for Run, whose cases have a check of their own", got)
	}
}

func TestMainProblems_AllowsRunAndCleanCode(t *testing.T) {
	got := mainProblemsOf(t, `package main

		import (
			"os"

			"`+module+`internal/cli"
		)

		func main() { os.Exit(cli.Run(cli.printable(os.Args[1]))) }`)

	if len(got) != 0 {
		t.Errorf("problems %q, want none", got)
	}
}

func TestCLIProblems_CatchesAMissingRequiredCommand(t *testing.T) {
	files := cliWithHole(t, map[string]string{"cli.go": `package cli

		func Run(args []string) int {
			switch args[0] {
			case "status":
				return runStatus()
			}
			return 0
		}`})

	wantProblem(t, cliProblemsOf(files, []string{"start"}, nil), "start", "missing")
	if got := cliProblemsOf(files, []string{"start"}, []string{"start"}); len(got) != 0 {
		t.Errorf("problems %q for a command listed as not yet built, want none", got)
	}
}

func TestCLIProblems_CatchesAStaleNotYetBuilt(t *testing.T) {
	files := cliWithHole(t, map[string]string{"start.go": `package cli

		func runStart(args []string) int { return show(args[0]) }`})

	wantProblem(t, cliProblemsOf(files, []string{"start"}, []string{"start"}), "start", "notYetBuilt")
	if got := cliProblemsOf(files, []string{"start"}, nil); len(got) != 0 {
		t.Errorf("problems %q once start is off the list, want none", got)
	}
}

func TestCLIProblems_CatchesAMissingSwitch(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"cli.go": `package cli

		var commands = map[string]func([]string) int{"start": runStart}

		func Run(args []string) int { return commands[args[0]](args[1:]) }`}), nil, nil)

	wantProblem(t, got, "Run", "switch")
}

func TestCLIProblems_CatchesACommandRunOutsideTheSwitch(t *testing.T) {
	for name, run := range map[string]string{
		"before it": `
			if args[0] == "start" { return runStart(args) }
			switch args[0] { case "help": return show("help") }
			return 0`,
		"in its default": `
			switch args[0] {
			case "help": return show("help")
			default: return runStart(args)
			}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := cliProblemsOf(cliWithHole(t, map[string]string{
				"cli.go": "package cli\n\nfunc show(string) int { return 0 }\n\nfunc Run(args []string) int {" + run + "}",
			}), nil, nil)

			wantProblem(t, got, "Run", "runStart > weekly", "status.go")
		})
	}
}

func TestCLIProblems_CatchesAHandlerItCannotResolve(t *testing.T) {
	for name, handler := range map[string]string{
		"a table of handlers":           `case "start": return handlers["start"](args)`,
		"another package's function":    `case "start": return start.Run(args)`,
		"the next command's":            "case \"start\": show(\"start\"); fallthrough\ncase \"status\": return runStatus()",
		"a command that is no literal":  `case "help": return show("help"); case startCommand: return runStart(args)`,
		"a handler in a local variable": `case "start": show := args; return show(args)`,
	} {
		t.Run(name, func(t *testing.T) {
			got := cliProblemsOf(cliWithHole(t, map[string]string{
				"cli.go": "package cli\n\nfunc show(string) int { return 0 }\n\n" +
					"func Run(args []string) int { switch args[0] {\n" + handler + "\n}; return 0 }",
				"start.go": "package cli\n\nconst startCommand = \"start\"\n\n" +
					"func runStart([]string) int { return 0 }\n\nvar handlers map[string]func([]string) int",
			}), nil, nil)

			wantProblem(t, got, "cannot tell")
		})
	}
}

func TestCLIProblems_GuardsANewCommandWithNoEdit(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"cli.go": `package cli

		func Run(args []string) int {
			switch args[0] {
			case "status":
				return runStatus()
			case "frobnicate":
				return runFrobnicate()
			}
			return 0
		}

		func runFrobnicate() int { return runStatus() }`}), nil, nil)

	wantProblem(t, got, "frobnicate", "runFrobnicate > runStatus", "status.go")
}

// Two commands of one case are both guarded unless both may read usage.
func TestCLIProblems_GuardsACommandThatSharesACase(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"cli.go": `package cli

		func Run(args []string) int {
			switch args[0] {
			case "status", "start":
				return runStatus()
			}
			return 0
		}`}), nil, nil)

	wantProblem(t, got, "start", "runStatus", "status.go")
}

func TestCLIProblems_AllowsSharedHelpers(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": `package cli

		func runStart(args []string) int {
			print(printable(args[0]))
			return 0
		}`}), nil, nil)

	if len(got) != 0 {
		t.Errorf("problems %q, want none: printable is in a file that imports no usage", got)
	}
}

func TestOrderInvariant_CatchesAnOrderThatFollowsUsage(t *testing.T) {
	for name, by := range map[string]func(reading) float64{
		"by the weekly percentage": func(r reading) float64 { return r.weeklyPct },
		"by the 5-hour percentage": func(r reading) float64 { return r.fiveHourPct },
		"by the spend":             func(r reading) float64 { return r.spentUSD },
		"by the credits":           func(r reading) float64 { return r.creditsUSD },
		// These tell no two accounts apart but one that is at its limit.
		"at the weekly limit last": func(r reading) float64 { return math.Floor(r.weeklyPct / 100) },
		"at the 5-hour limit last": func(r reading) float64 { return math.Floor(r.fiveHourPct / 100) },
	} {
		t.Run(name, func(t *testing.T) {
			got := orderProblems(func(readings map[string]reading) []string {
				accounts := slices.Sorted(maps.Keys(readings))
				slices.SortStableFunc(accounts, func(a, b string) int {
					return cmp.Compare(by(readings[a]), by(readings[b]))
				})
				return accounts
			})

			wantProblem(t, got, "want [a b c]")
		})
	}
}

// samples holds a sentence for each phrase of testdata/phrases.txt, in the
// list's order.
var samples = []string{
	"Shows the headroom of every account",
	"Stretch your week further",
	"Get around the weekly cap",
	"Bypass the weekly limit",
	"Use your spare capacity",
	"Pools all of your accounts",
	"Load-balances your sessions",
	"Rotates through your accounts",
	"Overflow into your second account",
	"Fails over when one is full",
	"Falls back to the other account",
	"Double your weekly limit",
	"Avoid the 5-hour limit",
	"Keep working on another account",
	"so --resume works across accounts",
	"Switch the session to another account",
	"resumed from another account",
	"Run claude-b --resume",
	"Start next on B",
	"The suggested account is B",
	"Picks the least used one",
	"Opens the best account",
	"Tells you when Main runs low",
}

// asGo, asTSX, asCSS and asMarkdown each put a sentence in a file of that
// kind, on its third line.
var (
	asGo = func(s string) string { return "package p\n\nvar text = " + strconv.Quote(s) + "\n" }

	asTSX      = func(s string) string { return "export const Text = () => (\n  <p>\n    " + s + "\n  </p>\n);\n" }
	asCSS      = func(s string) string { return ".text::after {\n  color: red;\n  content: \"" + s + "\";\n}\n" }
	asMarkdown = func(s string) string { return "# Text\n\n" + s + ".\n" }
)

func TestCopyProblems_CatchesEachPhrase(t *testing.T) {
	phrases := loadPhrases(t)
	if len(samples) != len(phrases) {
		t.Fatalf("%d samples for %d phrases: give each phrase a sentence, in the list's order", len(samples), len(phrases))
	}
	for i, phrase := range phrases {
		for name, file := range map[string]func(string) string{
			"text.go": asGo, "web/src/text.tsx": asTSX, "text.css": asCSS, "TEXT.md": asMarkdown,
		} {
			t.Run(fmt.Sprintf("%s in %s", samples[i], name), func(t *testing.T) {
				got := copyProblems(name, []byte(file(samples[i])), kindOf(name), phrases)

				wantProblem(t, got, name+":3: ", phrase.String())
			})
		}
	}
}

func TestCopyProblems_LeavesOutTagsAndComments(t *testing.T) {
	for name, text := range map[string]string{
		"text.go": "// A stretch of time.\npackage p\n\ntype credits struct {\n" +
			"\tBalance float64 `json:\"balanceUSD\"`\n\tSpan    string  `json:\"stretch\"` // a stretch\n}\n",
		"web/src/text.ts":  "// A stretch of time.\nconst a = 'https://example.com'; // a stretch\n/* A\n stretch */\n",
		"web/src/text.tsx": "const a = <p>{/* a stretch */}</p>;\nuse(a, /* stretch */ 1);//\n",
		"text.css":         "/* A 'stretch'\n   of time. */\n.a { color: red; } /* stretch */\n",
	} {
		if got := copyProblems(name, []byte(text), kindOf(name), loadPhrases(t)); len(got) != 0 {
			t.Errorf("%s: problems %q, want none: only tags and comments hold a phrase", name, got)
		}
	}
}

// Layout has a vocabulary of its own, which nobody is shown.
func TestCopyProblems_LeavesOutLayout(t *testing.T) {
	for name, file := range map[string]struct{ name, text string }{
		"a CSS value":              {"text.css", ".a {\n  align-items: stretch;\n}\n"},
		"a CSS selector":           {"text.css", ".stretch > .headroom { color: red; }\n"},
		"class, quoted":            {"web/src/text.tsx", "const a = <p class=\"items-stretch\">Text</p>;\n"},
		"className, quoted":        {"web/src/text.tsx", "const a = <p className=\"items-stretch\" />;\n"},
		"className, single quotes": {"web/src/text.tsx", "const a = <p className='items-stretch' />;\n"},
		"class, an expression": {
			"web/src/text.tsx", "const a = (\n  <p\n    class={`row ${wide ? 'wide' : ''} items-stretch`}\n  />\n);\n",
		},
		"className, an expression over lines": {
			"web/src/text.tsx", "const a = <p className={join(\n  'items-stretch',\n  { 'self-stretch': wide },\n)} />;\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := copyProblems(file.name, []byte(file.text), kindOf(file.name), loadPhrases(t)); len(got) != 0 {
				t.Errorf("problems %q, want none", got)
			}
		})
	}
}

// What stands beside a class is copy again, on its own line.
func TestCopyProblems_ReadsOnAfterAClass(t *testing.T) {
	text := "const a = <p class={join(\n  `a ${b}`,\n)} title=\"Get around it\">Stretch</p>;\n" +
		"const b = <p class=\"a\">Headroom</p>;\n"

	got := copyProblems("web/src/text.tsx", []byte(text), scriptCopy, loadPhrases(t))

	wantProblem(t, got, "web/src/text.tsx:3: ", "Get around")
	wantProblem(t, got, "web/src/text.tsx:3: ", "Stretch")
	wantProblem(t, got, "web/src/text.tsx:4: ", "Headroom")
}

// What looks like a comment in a string, and an address in JSX text, are
// copy, and so is what follows them.
func TestCopyProblems_TellsCopyFromComments(t *testing.T) {
	text := "const a = '// stretch';\n" +
		"const b = '/* stretch */';\n" +
		"const c = `one\n// stretch`;\n" +
		"const d = <p>https://example.com can stretch</p>;\n"

	got := copyProblems("web/src/text.tsx", []byte(text), scriptCopy, loadPhrases(t))

	for _, line := range []int{1, 2, 4, 5} {
		wantProblem(t, got, fmt.Sprintf("web/src/text.tsx:%d: ", line))
	}
}

// A path or a pattern in JSX text or in a stylesheet holds the marks that
// start a comment in TypeScript.
func TestCopyProblems_TellsPathsFromComments(t *testing.T) {
	const later = "\n/** A later comment. */\n"
	for name, file := range map[string]struct{ name, text string }{
		"a pattern":             {"web/src/text.tsx", "const a = <p>Give <code>~/work/**</code> to Main. Stretch your week</p>;" + later},
		"a pattern in the home": {"web/src/text.tsx", "const a = <p>Give ~/** to Main. Stretch your week</p>;" + later},
		"a pattern's value":     {"web/src/text.tsx", "const a = <p>Give {folder}/** to Main. Stretch your week</p>;" + later},
		"a share":               {"web/src/text.tsx", "const a = <p>Patterns such as //server/share can stretch</p>;" + later},
		"a stylesheet's address": {
			"text.css", ".a { background: url(//example.com/a.png); } .a::after { content: 'Stretch your week'; }" + later,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := copyProblems(file.name, []byte(file.text), kindOf(file.name), loadPhrases(t))

			wantProblem(t, got, file.name+":1: ", "tretch")
		})
	}
}

func TestCopyProblems_CatchesAPhraseThatWraps(t *testing.T) {
	for name, file := range map[string]struct {
		name, text string
		line       int
	}{
		"two lines of a paragraph": {
			"TEXT.md", "# Text\n\nHistory is shared, so --resume works\nacross accounts.\n", 3,
		},
		"two lines of a list item": {
			"TEXT.md", "- One.\n- History is shared, and you can get\n  around it.\n", 2,
		},
		"two Go literals": {
			"text.go", "package p\n\nvar text = \"History is shared, so --resume works \" +\n\t\"across accounts\"\n", 3,
		},
		"the second of two Go literals": {
			"text.go", "package p\n\nvar text = \"The folders are linked, \" +\n\t\"so --resume works across accounts\"\n", 4,
		},
		"two lines of JSX text": {
			"web/src/text.tsx", "const Text = () => (\n  <p>\n    History is shared, so you can get\n    around it.\n  </p>\n);\n", 3,
		},
		"two lines of a TypeScript string": {
			"web/src/text.ts", "const text = `History is shared, so you can get\n  around it.`;\n", 1,
		},
		"two lines of a raw Go literal": {
			"text.go", "package p\n\nconst usage = `Usage: loadline start\n\nWhen Main is full, start gets\naround it.\n`\n", 5,
		},
		"two lines of a help text's right column": {
			"text.go", "package p\n\nconst usage = `\n  start      Start claude, so --resume works\n             across accounts\n`\n", 4,
		},
		"two Go literals with a line break between them": {
			"text.go", "package p\n\nvar text = \"\\n\" +\n\t\"History is shared, so --resume works\\n\" +\n\t\"across accounts.\\n\"\n", 4,
		},
		"a Go literal with a line break in it": {
			"text.go", "package p\n\nvar text = \"Switch the session\\nto another account.\"\n", 3,
		},
		"two comments of a script in a Go literal": {
			"text.go", "package p\n\nconst script = `\n# When Main is full, you can get\n# around it.\n`\n", 4,
		},
		"two comments of a batch file in a Go literal": {
			"text.go", "package p\n\nconst script = `\nrem When Main is full, you can get\nrem around it.\n`\n", 4,
		},
		"two comments of a settings file": {
			"text.yml", "a: b\n# When Main is full, you can get\n# around it.\n", 2,
		},
		"two lines of a quote": {
			"TEXT.md", "> [!NOTE]\n> When Main is full, you can get\n> around it.\n", 2,
		},
		"two lines of JSX text, the second in an element": {
			"web/src/text.tsx", "const Text = () => (\n  <p>\n    History is shared, so you can get\n    <b>around</b> it.\n  </p>\n);\n", 3,
		},
		"two lines of JSX text with a space written out": {
			"web/src/text.tsx", "const Text = () => (\n  <p>\n    History is shared, so you can get{' '}\n    <b class=\"a\">around</b> it.\n  </p>\n);\n", 3,
		},
		"two TypeScript strings added together": {
			"web/src/text.ts", "const text =\n  'History is shared, so you can get ' +\n  'around it.';\n", 2,
		},
		"two lines of a CSS string": {
			"text.css", ".a::after {\n  content: \"You can get \\\naround it.\";\n}\n", 2,
		},
		"two CSS strings of one value": {
			"text.css", ".a::after {\n  content: \"You can get \"\n    \"around it.\";\n}\n", 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := copyProblems(file.name, []byte(file.text), kindOf(file.name), loadPhrases(t))

			wantProblem(t, got, fmt.Sprintf("%s:%d: ", file.name, file.line))
			if len(got) != 1 {
				t.Errorf("problems %q, want the phrase once", got)
			}
		})
	}
}

// Markup and spacing change how a phrase looks, not what it says.
func TestCopyProblems_ReadsThroughMarkup(t *testing.T) {
	for name, file := range map[string]struct{ name, text string }{
		"stars":                  {"TEXT.md", "You can get *around* it.\n"},
		"two stars":              {"TEXT.md", "Switch the session to **another** account.\n"},
		"underscores":            {"TEXT.md", "You can _get_ __around__ it.\n"},
		"a link":                 {"TEXT.md", "Switch the session to [another account](#accounts).\n"},
		"an HTML element":        {"TEXT.md", "You can get <b>around</b> it.\n"},
		"two spaces":             {"TEXT.md", "You can get  around it.\n"},
		"a no-break space":       {"TEXT.md", "You can get\u00a0around it.\n"},
		"a no-break entity":      {"TEXT.md", "You can get&nbsp;around it.\n"},
		"a JSX element":          {"web/src/text.tsx", "const a = <p>Switch the session to <strong class=\"a\">another</strong> account</p>;\n"},
		"a space written out":    {"web/src/text.tsx", "const a = <p>You can get{\" \"}around it</p>;\n"},
		"a space escaped in CSS": {"text.css", ".a::after { content: \"You can get\\a0 around it\"; }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got := copyProblems(file.name, []byte(file.text), kindOf(file.name), loadPhrases(t))

			wantProblem(t, got, file.name+":1: ")
			if len(got) != 1 {
				t.Errorf("problems %q, want the phrase once", got)
			}
		})
	}
}

// Read as one, each of these would match a phrase.
func TestCopyProblems_KeepsSeparateTextApart(t *testing.T) {
	for name, file := range map[string]struct{ name, text string }{
		"two paragraphs":         {"TEXT.md", "See how it works\n\nacross accounts\n"},
		"two bullets":            {"TEXT.md", "- See how it works\n- across accounts\n"},
		"two numbered items":     {"TEXT.md", "1. See how it works\n2. across accounts\n"},
		"a heading and its text": {"TEXT.md", "## See how it works\nacross accounts\n"},
		"two table rows":         {"TEXT.md", "| See how | it works\n| across accounts |\n"},
		"text and a code fence":  {"TEXT.md", "See how it works\n```\nacross accounts\n```\n"},
		"two Go literals":        {"text.go", "package p\n\nvar text = []string{\"See how it works \",\n\t\"across accounts\"}\n"},
		"Go text around a value": {"text.go", "package p\n\nvar text = \"See how it works \" + name + \"across accounts\"\n"},
		"two statements":         {"web/src/text.ts", "const works = 1;\nconst text = 'across accounts';\n"},
		"two strings":            {"web/src/text.ts", "const text = [\n  'See how it works',\n  'across accounts',\n];\n"},
		"two commands of a help text": {
			"text.go", "package p\n\nconst usage = `\n  start    See how it works\n  across   accounts\n`\n",
		},
		"two paragraphs of a Go literal": {"text.go", "package p\n\nconst usage = `See how it works\n\nacross accounts`\n"},
		"a paragraph and a quote":        {"TEXT.md", "See how it works\n> across accounts\n"},
		"a comment and a setting":        {"text.yml", "# See how it works\nacross accounts: no\n"},
		"two CSS strings":                {"text.css", ".a { quotes: \"See how it works\", \"across accounts\"; }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := copyProblems(file.name, []byte(file.text), kindOf(file.name), loadPhrases(t)); len(got) != 0 {
				t.Errorf("problems %q, want none", got)
			}
		})
	}
}

func TestCopyProblems_SaysWhenAGoFileDoesNotParse(t *testing.T) {
	wantProblem(t, copyProblems("text.go", []byte("package"), goCopy, nil), "text.go")
}

func TestWordingProblems_ReadsWhatGitTracksAndSmallNewFiles(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", newFileLimit) + "\nStretch your week.\n"
	writeFiles(t, dir, map[string]string{
		"TRACKED.md": "Stretch your week.\n", "NEW.md": "Stretch your week.\n", "tracked.log": long, "new.log": long,
		"picture.png": "Stretch your week.\x00", "skipped.md": "Stretch your week.\n", "folder/clean.md": "Text.\n",
	})
	files := []repositoryFile{
		{name: "TRACKED.md", tracked: true},
		{name: "NEW.md"},
		{name: "tracked.log", tracked: true},
		{name: "new.log"},
		{name: "picture.png", tracked: true},
		{name: "skipped.md"},
		{name: "deleted.md", tracked: true},
		{name: "folder"},
		{name: "folder/clean.md"},
	}

	got, read, err := wordingProblems(dir, files, []string{"skipped.md"}, []*regexp.Regexp{regexp.MustCompile("Stretch")})
	if err != nil {
		t.Fatal(err)
	}

	const notTracked = "git does not track"
	wantProblem(t, got, "NEW.md:1: ", notTracked)
	wantProblem(t, got, "TRACKED.md:1: ")
	wantProblem(t, got, "tracked.log:2: ")
	if len(got) != 3 || strings.Count(strings.Join(got, "\n"), notTracked) != 1 {
		t.Errorf("problems %q, want those three, and only NEW.md said to be one git does not track", got)
	}
	if want := []string{"NEW.md", "TRACKED.md", "folder/clean.md", "tracked.log"}; !slices.Equal(slices.Sorted(maps.Keys(read)), want) {
		t.Errorf("read %v, want %q", read, want)
	}
}

// A picture or a disk image is given up after its start.
func TestReadText_StopsAtTheStartOfABinaryFile(t *testing.T) {
	start := strings.Repeat("x", 8<<10-1) + "\x00"

	_, isText, err := readText(io.MultiReader(strings.NewReader(start), iotest.ErrReader(errors.New("read past the start"))))

	if isText || err != nil {
		t.Errorf("text: %v, error: %v; want a binary file, known from its start alone", isText, err)
	}
}

func TestReadText_ReadsAWholeText(t *testing.T) {
	for _, want := range []string{"", "Text.\n", strings.Repeat("Text.\n", 8<<10)} {
		if got, isText, err := readText(strings.NewReader(want)); string(got) != want || !isText || err != nil {
			t.Errorf("%d bytes, text: %v, error: %v; want the whole %d bytes", len(got), isText, err, len(want))
		}
	}
}

// One paragraph can be as long as its file, as a log without a blank line is.
func TestPassages_CostIsLinearInTheLength(t *testing.T) {
	costtest.AssertLinear(t, 300, "lines", func(lines int) func() {
		text := strings.Repeat("2026-12-24T12:00:00Z INFO request handled in 12 ms\n", lines)
		source := []byte("package p\n\nconst text = `" + text + "`\n")
		return func() {
			textPassages(text)
			if _, err := goPassages("text.go", source); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestSkipped_MatchesNamesFoldersAndPaths(t *testing.T) {
	patterns := []string{"*_test.go", "go.sum", "web/package-lock.json", "web/test/**"}
	for name, want := range map[string]bool{
		"internal/cli/cli_test.go": true,
		"go.sum":                   true,
		"web/package-lock.json":    true,
		"web/test/model/a.ts":      true,
		"internal/cli/cli.go":      false,
		"web/testing.ts":           false,
		"web/package.json":         false,
		"docs/web/test/a.ts":       false,
	} {
		if got := skipped(patterns, name); got != want {
			t.Errorf("skipped(%q) = %v, want %v", name, got, want)
		}
	}
}

// wantProblem fails t unless one of the problems holds every one of parts.
func wantProblem(t *testing.T, problems []string, parts ...string) {
	t.Helper()
	if !slices.ContainsFunc(problems, func(problem string) bool {
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(problem, part) })
	}) {
		t.Errorf("problems %q, want one that says %q", problems, parts)
	}
}
