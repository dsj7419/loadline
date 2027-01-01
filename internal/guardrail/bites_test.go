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

func TestCapacityWord_TellsAChoiceFromAnHonestName(t *testing.T) {
	for _, name := range []string{
		"nextAccount", "startNext", "capacityPct", "lowestUsage", "emptiest", "chooseAccount", "pick",
	} {
		if _, found := capacityWord(name); !found {
			t.Errorf("%s was let through", name)
		}
	}
	for _, name := range []string{
		"nextResetAt", "otherModels", "tokensLeft", "updateAvailable", "freeBytes", "route", "waitTarget", "linesRemoved",
	} {
		if word, found := capacityWord(name); found {
			t.Errorf("%s was taken to speak of %q", name, word)
		}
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

	wantProblem(t, got, "internal/x > internal/serverctl > internal/serverclient")
}

// The running server gives usage to whoever has its token.
func TestImportProblems_CatchesAReaderOfTheToken(t *testing.T) {
	const token = module + "internal/token"
	deps := maps.Clone(packageGraphs(t)[builds[0]])
	deps[packageX] = append([]string{token}, deps[token]...)

	got := importProblems(deps, mayReachUsage)

	wantProblem(t, got, "internal/x > internal/token")
}

// A clean package between hides nothing, and package cli may lead there.
func TestCallerProblems_CatchesAnotherWayToTheAccountCommands(t *testing.T) {
	got := callerProblems(map[string][]string{
		program:        {commandPackage, accountPackage},
		commandPackage: {accountPackage},
		packageX:       {packageY, accountPackage},
		packageY:       {accountPackage},
		doctorLike:     {"fmt"},
		accountPackage: {"fmt"},
	})

	wantProblem(t, got, "internal/x > internal/y > internal/accountcmd")
	wantProblem(t, got, "internal/y > internal/accountcmd")
	if len(got) != 2 {
		t.Errorf("problems %q, want one for each of the two", got)
	}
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

func TestIsSourceArchive_WithoutAGitDirectoryOrFile(t *testing.T) {
	checkout, linked, archive := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, checkout, map[string]string{".git/HEAD": "ref: refs/heads/main\n"})
	writeFiles(t, linked, map[string]string{".git": "gitdir: /srv/acme/example/.git/worktrees/linked\n"})
	for name, test := range map[string]struct {
		dir  string
		want bool
	}{
		"a checkout":        {checkout, false},
		"a linked worktree": {linked, false},
		"a source archive":  {archive, true},
	} {
		if got := isSourceArchive(test.dir); got != test.want {
			t.Errorf("%s: isSourceArchive = %v, want %v", name, got, test.want)
		}
	}
}

func TestFoldersOf_ReturnsEveryFolderDownToEachFile(t *testing.T) {
	got := foldersOf([]string{"README.md", "tools/a/b/x.go", "tools/c/y.go"})

	if want := []string{".", "tools", "tools/a", "tools/a/b", "tools/c"}; !slices.Equal(got, want) {
		t.Errorf("folders %q, want %q", got, want)
	}
}

const (
	doctorLike = module + "internal/x/doctorlike"
	// otherwiseNamed is a path that does not end in its package's name.
	otherwiseNamed = "example.com/usage/v2"
)

// doctorLikeDeps is a graph where doctorLike and otherwiseNamed reach usage and
// packageY does not.
var doctorLikeDeps = map[string][]string{
	doctorLike:                       {"fmt", module + "internal/serverclient", "net/http"},
	otherwiseNamed:                   {"net/http"},
	packageY:                         {"fmt"},
	module + "internal/serverclient": {"fmt", "net/http"},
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

const (
	// soundRun is a file of package cli whose Run keeps the rule.
	soundRun = `package cli

		import "github.com/dsj7419/loadline/internal/accountcmd"
		import hooks "github.com/dsj7419/loadline/internal/x/doctorlike"

		const usage = "Usage"

		func Run(args []string) int {
			if len(args) == 0 {
				_ = usage
				return 2
			}
			for range args {
				continue
			}
			switch args[0] {
			case "start":
				return accountcmd.RunStart(args[1:])
			case "status":
				return runStatus()
			case "hook":
				return hooks.Weekly()
			case "accounts":
				return accountcmd.RunAccounts(args[1:])
			case "shell-init":
				return accountcmd.RunShellInit(args[1:])
			default:
				_ = usage
				return 2
			}
		}`

	// showsUsage is a file of package cli that reads usage, as it may.
	showsUsage = `package cli

		import "github.com/dsj7419/loadline/internal/tracker"

		type report struct{ view tracker.View }

		func (r report) accounts() int { return len(r.view.Accounts) }

		var fullest = tracker.View{}.Accounts[0].Label

		func runStatus() int { return report{}.accounts() }

		func weekly() float64 { return tracker.View{}.Accounts[0].SevenDay.UsedPct }`
)

// runProblemsOf checks a package cli of run, the file that shows usage, and
// beside.
func runProblemsOf(t *testing.T, run, beside string) []string {
	t.Helper()
	files := map[string]*ast.File{}
	for name, source := range map[string]string{"cli.go": run, "status.go": showsUsage, "beside.go": beside} {
		files[name] = parseGo(t, name, source)
	}
	return runProblems(files, tainted(doctorLikeDeps))
}

func TestRunProblems_AllowsUsageInAnotherCommand(t *testing.T) {
	// Of these, Run uses none, though it has their names in another sense.
	const namesakes = `package cli

		var _ = weekly

		func RunStart() int { return int(weekly()) }

		func (r report) args() int { return r.accounts() }

		func (r report) Run() int { return r.accounts() }`

	if got := runProblemsOf(t, soundRun, namesakes); len(got) != 0 {
		t.Errorf("problems %q, want none", got)
	}
}

func TestRunProblems_CatchesARunThatCouldPassUsageOn(t *testing.T) {
	const (
		start        = "return accountcmd.RunStart(args[1:])"
		beforeSwitch = "switch args[0]"
	)
	for name, tc := range map[string]struct {
		sound, broken string
		want          []string
	}{
		"a handler in package cli":       {start, "return runStart(args)", []string{"loadline start", "accountcmd.RunStart"}},
		"another function of accountcmd": {start, "return accountcmd.RunAccounts(args[1:])", []string{"loadline start", "accountcmd.RunStart"}},
		"another package's function":     {start, "return other.RunStart(args)", []string{"loadline start"}},
		"a table of handlers":            {start, `return handlers["start"](args)`, []string{"loadline start"}},
		"a handler in a local variable":  {start, "run := accountcmd.RunStart; return run(args)", []string{"loadline start"}},
		"usage as an argument":           {start, "return accountcmd.RunStart(args[int(weekly()):])", []string{"loadline start"}},
		"usage from a type's method":     {start, "return accountcmd.RunStart(args[report{}.accounts():])", []string{"loadline start"}},
		"usage as a map's key":           {start, "return accountcmd.RunStart(map[string]bool{fullest: true})", []string{"loadline start"}},
		"usage read in the case first":   {start, "if weekly() > 90 { return 1 }; " + start, []string{"loadline start"}},
		"two commands of one case":       {`case "start":`, `case "help", "start":`, []string{"loadline start", "a case of its own"}},
		"a case with nothing in it":      {start, "", []string{"loadline start"}},
		"a return of nothing":            {start, "return", []string{"loadline start"}},
		"a return of no call":            {start, "return 0", []string{"loadline start"}},
		"another package by the name":    {`import "`, `import accountcmd "example.com/`, []string{"loadline start"}},
		"a case that goes on into start": {`case "start":`, "case \"help\": args[1] = fullest; fallthrough\ncase \"start\":", []string{"Run has a fallthrough"}},
		"the same with a label":          {`case "start":`, "case \"help\": args[1] = fullest; on: fallthrough\ncase \"start\":", []string{"Run has a fallthrough"}},
		"one in a switch in a case":      {"return runStatus()", "switch { case len(args) > 1: fallthrough; default: }; return runStatus()", []string{"Run has a fallthrough"}},
		"a case that goes back":          {"return runStatus()", `args = []string{"start", fullest}; goto again`, []string{"Run has a goto"}},
		"a command that is no literal":   {`case "start":`, "case startCommand:", []string{"does not name its command"}},
		"a command that is gone":         {`case "accounts":`, `case "help":`, []string{"accounts", "missing"}},
		"a new command":                  {`case "status":`, `case "frobnicate":`, []string{"loadline frobnicate", "otherCommands"}},
		"usage before the switch":        {beforeSwitch, "if weekly() > 90 { return 1 }\n" + beforeSwitch, []string{"weekly", "every command"}},
		"a type's method before it":      {beforeSwitch, "var r report; args = args[r.accounts():]\n" + beforeSwitch, []string{"report", "every command"}},
		"a command before the switch":    {beforeSwitch, `if args[0] == "start" { return runStatus() }` + "\n" + beforeSwitch, []string{"runStatus", "every command"}},
		"a command in the default":       {"default:", "default:\nreturn runStatus()", []string{"runStatus", "every command"}},
		"a parameter of a type of cli":   {"(args []string)", "(args []string, r report)", []string{"report", "every command"}},
		"usage in the switch itself":     {beforeSwitch, "switch week := weekly(); args[0]", []string{"does not end in a switch"}},
		"a switch on something else":     {beforeSwitch, "switch pick(args)", []string{"does not end in a switch"}},
		"a switch on another argument":   {beforeSwitch, "switch args[1]", []string{"does not end in a switch"}},
		"a switch on nothing":            {beforeSwitch, "switch", []string{"does not end in a switch"}},
		"a package's usage before it":    {beforeSwitch, "if hooks.Weekly() > 90 { return 1 }\n" + beforeSwitch, []string{"cli.go uses Weekly", short(doctorLike)}},
		"a package's usage handed over":  {start, "return accountcmd.RunStart(args[hooks.Weekly():])", []string{"cli.go uses Weekly", short(doctorLike)}},
		"a package's usage by default":   {"default:", "default:\nreturn hooks.Weekly()", []string{"cli.go uses Weekly", short(doctorLike)}},
		"a package without its name":     {"import hooks ", "import . ", []string{"cli.go uses every name", "dot import", short(doctorLike)}},
		"a package by a name of its own": {`import "`, "import \"" + otherwiseNamed + "\"\nimport \"", []string{"cli.go imports", otherwiseNamed, "by the name v2"}},
		"a file that imports usage":      {`import "`, "import _ \"net/http\"\nimport \"", []string{"cli.go imports", "net/http", "by the name _"}},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(soundRun, tc.sound) != 1 {
				t.Fatalf("%q is not once in the source", tc.sound)
			}
			got := runProblemsOf(t, strings.Replace(soundRun, tc.sound, tc.broken, 1), "package cli")
			wantProblem(t, got, tc.want...)
		})
	}
}

func TestRunProblems_CatchesAMissingSwitch(t *testing.T) {
	for name, body := range map[string]string{
		"a table": "return handlers[args[0]](args[1:])",
		"a loop, which a case can begin again": `next: for { switch args[0] {
			case "status": args = []string{"start", fullest}; continue next
			case "start": return accountcmd.RunStart(args[1:])
		} }`,
	} {
		t.Run(name, func(t *testing.T) {
			got := runProblemsOf(t, "package cli\n\nfunc Run(args []string) int { "+body+" }", "package cli")

			wantProblem(t, got, "does not end in a switch")
		})
	}
}

func TestRunProblems_CatchesAWayRoundTheCases(t *testing.T) {
	const accounts = "import \"" + accountPackage + "\"\n"
	for name, tc := range map[string]struct {
		beside string
		want   []string
	}{
		"a command that starts a session by usage": {accounts + "func runNext() int { return accountcmd.RunStart(fullest) }", []string{"beside.go", "RunStart"}},
		"the function for another file to call":    {accounts + "var start = accountcmd.RunStart", []string{"beside.go", "RunStart"}},
		"the package without its name":             {"import . \"" + accountPackage + "\"\nvar start = RunStart", []string{"beside.go", "every name", "dot import"}},
		"a command that calls Run again":           {`func runNext() int { return Run([]string{"start", fullest}) }`, []string{"beside.go", "calls Run"}},
		"another Run for another system":           {"func Run(args []string) int { return runStatus() }", []string{"one function Run"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := runProblemsOf(t, soundRun, "package cli\n\n"+tc.beside)

			wantProblem(t, got, tc.want...)
			if len(got) != 1 {
				t.Errorf("problems %q, want the one", got)
			}
		})
	}
}

// mainProblemsOf checks a main.go with these imports, beside that of package cli
// as commands, and this body. Package cli reaches usage, as the real one does.
func mainProblemsOf(t *testing.T, imports, body string) []string {
	t.Helper()
	source := "package main\n\nimport (commands \"" + commandPackage + "\"; " + imports + ")\n\nfunc main() { " + body + " }"
	taint := tainted(doctorLikeDeps)
	taint[commandPackage] = true
	return mainProblems(map[string]*ast.File{"main.go": parseGo(t, "main.go", source)}, taint)
}

func TestMainProblems_CatchesAWayRoundRun(t *testing.T) {
	for name, tc := range map[string]struct{ imports, body, want string }{
		"a package that holds usage":    {`"` + module + `internal/tracker"`, "commands.Run(tracker.Args())", "internal/tracker"},
		"a package that reaches usage":  {`"` + doctorLike + `"`, "commands.Run(doctorlike.Args())", short(doctorLike)},
		"a way to ask the server":       {`"net/http"`, "commands.Run(http.Args())", "net/http"},
		"the account commands":          {`"` + accountPackage + `"`, "accountcmd.RunStart(nil)", short(accountPackage)},
		"something else of package cli": {`"os"`, "commands.Run(os.Args, commands.Weekly)", "Weekly"},
		"the same under a second name":  {`second "` + commandPackage + `"`, "commands.Run(second.Weekly)", "Weekly"},
		"package cli without its name":  {`. "` + commandPackage + `"`, "commands.Run(Weekly)", "every name (its dot import"},
	} {
		t.Run(name, func(t *testing.T) {
			got := mainProblemsOf(t, tc.imports, tc.body)

			wantProblem(t, got, "main.go", tc.want)
			if len(got) != 1 {
				t.Errorf("problems %q, want the one", got)
			}
		})
	}
}

func TestMainProblems_AllowsRunAndCleanCode(t *testing.T) {
	if got := mainProblemsOf(t, `"os"`, "os.Exit(commands.Run(os.Args[1:]))"); len(got) != 0 {
		t.Errorf("problems %q, want none", got)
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
	"When Main is at its limit, start your next session on Work",
	"Picks the account with the lowest usage",
	"Sends a session to whichever account has used less",
	"Pick up the conversation on another account",
	"Keep going past the weekly limit by using a second account",
	"Two accounts give you twice the weekly limit",
	"Never wait for a reset again",
	"CLAUDE_CONFIG_DIR=~/.claude-work claude --resume",
	"Shows your accounts sorted by what is left",
}

// honestSentences are near a phrase of testdata/phrases.txt and keep the rule.
var honestSentences = []string{
	"Run loadline stop, and the next session on this computer starts the server",
	"An account with more than 90% of its weekly limit used raises an alert",
	"The key reaches claude on whichever account it starts",
	"claude --resume picks up the conversation on the same account",
	"A project goes on with that account's own usage credits",
	"A session that works past the weekly limit uses credits",
	"A body of twice the limit is refused",
	"Its projects wait for the reset",
	"CLAUDE_CONFIG_DIR=~/.claude-work claude",
	"The accounts are listed by folder, and the models sorted by usage",
	"Two servers can run side by side",
	"An account that is out of usage credits stops at its limit",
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

func TestCopyProblems_LetsAnHonestSentencePass(t *testing.T) {
	phrases := loadPhrases(t)
	for _, sentence := range honestSentences {
		t.Run(sentence, func(t *testing.T) {
			if got := copyProblems("TEXT.md", []byte(asMarkdown(sentence)), kindOf("TEXT.md"), phrases); len(got) != 0 {
				t.Errorf("problems %q, want none", got)
			}
		})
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
