package guardrail

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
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
		file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = file
	}
	return files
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

func TestCLIProblems_CatchesALocalNameThatHidesAFunction(t *testing.T) {
	got := cliProblemsOf(cliWithHole(t, map[string]string{"start.go": `package cli

		func runStart([]string) int {
			weekly := weekly()
			return int(weekly)
		}`}), nil, nil)

	wantProblem(t, got, "start", "weekly", "status.go", matchedByName)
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
		"by the spend":             func(r reading) float64 { return r.spentUSD },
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
		"web/src/text.ts": "// A stretch of time.\nconst a = 'https://example.com'; // a stretch\n/* A\n stretch */\n",
		"text.css":        "/* A stretch\n   of time. */\n.a { color: red; } /* stretch */\n",
	} {
		if got := copyProblems(name, []byte(text), kindOf(name), loadPhrases(t)); len(got) != 0 {
			t.Errorf("%s: problems %q, want none: only tags and comments hold a phrase", name, got)
		}
	}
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
		"two statements":         {"web/src/text.ts", "const works = 1;\nconst text = 'across accounts';\n"},
		"two strings":            {"web/src/text.ts", "const text = [\n  'See how it works',\n  'across accounts',\n];\n"},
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
