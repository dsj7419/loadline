package guardrail

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
)

// forbidden are the packages that hold usage, or through which a program
// could ask the running server for it.
var forbidden = []string{
	module + "internal/accounts",
	module + "internal/otlp",
	module + "internal/poll",
	module + "internal/protocol",
	module + "internal/server",
	module + "internal/serverclient",
	module + "internal/store",
	module + "internal/token",
	module + "internal/tracker",
	"database/sql",
	"modernc.org/sqlite",
	"net/http",
}

// mayReachUsage are the packages allowed to reach a forbidden one. Every
// other package of the module, a new one included, may not.
var mayReachUsage = map[string]bool{
	program:                      true,
	module + "internal/accounts": true,
	// Its commands show what the running server tells them, and serve runs one.
	commandPackage: true,
	// The server collects usage, keeps its history and shows it.
	module + "internal/daemon": true,
	// It shows a test what a real server shows, and nothing but tests leads to it.
	module + "internal/daemon/daemontest": true,
	module + "internal/doctor":            true,
	module + "internal/otlp":              true,
	module + "internal/poll":              true,
	module + "internal/protocol":          true,
	// It hands the server what Claude Code tells a hook or the status line, the
	// use of the limits included.
	module + "internal/relay":  true,
	module + "internal/server": true,
	// It stands in for the server in tests, and none of its answers holds usage.
	module + "internal/server/servertest": true,
	module + "internal/serverclient":      true,
	// It asks the running server to stop and who it is, and none of the answers
	// holds usage. The diagnostics tell when some last came in. It drops them:
	// only whether the server refused the token counts.
	module + "internal/serverctl": true,
	// An envelope, which it writes to disk and reads back, can hold a status line
	// with the use of the limits. Only hooks leave one there, and theirs hold none.
	module + "internal/spool":   true,
	module + "internal/store":   true,
	module + "internal/tracker": true,
}

// build is a system and a processor, by their GOOS and GOARCH, with cgo or
// without it.
type build struct {
	system, processor string
	cgo               bool
}

func (b build) String() string {
	name := b.system + "/" + b.processor
	if b.cgo {
		name += " with cgo"
	}
	return name
}

// builds are those Loadline is released for, as .goreleaser.yaml lists them,
// and the same with cgo. A release is built without it, but go install turns
// it on where there is a C compiler.
var builds = []build{
	{system: "darwin", processor: "amd64"},
	{system: "darwin", processor: "amd64", cgo: true},
	{system: "darwin", processor: "arm64"},
	{system: "darwin", processor: "arm64", cgo: true},
	{system: "linux", processor: "amd64"},
	{system: "linux", processor: "amd64", cgo: true},
	{system: "linux", processor: "arm64"},
	{system: "linux", processor: "arm64", cgo: true},
	{system: "windows", processor: "amd64"},
	{system: "windows", processor: "amd64", cgo: true},
	{system: "windows", processor: "arm64"},
	{system: "windows", processor: "arm64", cgo: true},
}

func TestPackages_OnlyTheAllowedReachUsage(t *testing.T) {
	reportOnce(t, func(deps map[string][]string) []string {
		problems := importProblems(deps, mayReachUsage)
		// A package renamed here but not in forbidden would no longer be guarded.
		for _, pkg := range forbidden {
			if _, found := deps[pkg]; !found {
				problems = append(problems, fmt.Sprintf("the module no longer uses %s: name what took its place in forbidden", pkg))
			}
		}
		return problems
	})
}

func TestPackages_OnlyCLILeadsToTheAccountCommands(t *testing.T) {
	reportOnce(t, callerProblems)
}

// reportOnce fails t with each problem that check finds in the graph of any of
// builds, and names the builds that have it.
func reportOnce(t *testing.T, check func(deps map[string][]string) []string) {
	t.Helper()
	graphs := packageGraphs(t)
	in := map[string][]string{} // The builds that have each problem.
	for _, b := range builds {
		for _, problem := range check(graphs[b]) {
			in[problem] = append(in[problem], b.String())
		}
	}
	for _, problem := range slices.Sorted(maps.Keys(in)) {
		t.Errorf("%s (%s)", problem, strings.Join(in[problem], ", "))
	}
}

// defaultSettings undo what else on a machine can change the build tags, and
// with them the files that are read. GOFLAGS is replaced as a whole: it can
// also ask for the race detector, which some of builds do not have. An empty
// setting gives way to one saved with go env -w, so only GOEXPERIMENT, which
// has no value that stands for its default, is empty.
var defaultSettings = []string{"GOFLAGS=-tags=", "GOAMD64=v1", "GOARM64=v8.0", "GOFIPS140=off", "GOEXPERIMENT="}

// packageGraphs returns the graphs of this module.
func packageGraphs(t *testing.T) map[build]map[string][]string {
	t.Helper()
	// Has the go command run these tests again once a package is added.
	repositoryFiles(t)
	graphs, err := ownGraphs()
	if err != nil {
		t.Fatal(err)
	}
	return graphs
}

// ownGraphs asks the go command for the graphs once, whichever tests run.
var ownGraphs = sync.OnceValues(func() (map[build]map[string][]string, error) { return moduleGraphs(root) })

// moduleGraphs returns, for each of builds, what every package of the module
// in dir, and every package it is built from, depends on, directly or not.
func moduleGraphs(dir string) (map[build]map[string][]string, error) {
	lists, errs := make([]map[string][]string, len(builds)), make([]error, len(builds))
	// Side by side, since each takes a good part of a second.
	var listing sync.WaitGroup
	for i, b := range builds {
		listing.Go(func() { lists[i], errs[i] = listPackages(dir, b) })
	}
	listing.Wait()

	graphs := map[build]map[string][]string{}
	for i, b := range builds {
		if errs[i] != nil {
			return nil, fmt.Errorf("read the imports for %s: %w", b, errs[i])
		}
		graphs[b] = lists[i]
	}
	return graphs, nil
}

// listPackages returns the graph of the module in dir as it is built for b,
// which takes no C compiler.
func listPackages(dir string, b build) (map[string][]string, error) {
	cmd := exec.CommandContext(context.Background(), "go", "list", "-deps", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "./...")
	cmd.Dir = dir
	cgo := "0"
	if b.cgo {
		cgo = "1"
	}
	cmd.Env = append(os.Environ(), "GOOS="+b.system, "GOARCH="+b.processor, "CGO_ENABLED="+cgo)
	cmd.Env = append(cmd.Env, defaultSettings...)
	list, err := output(cmd)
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
}

// importProblems reports each package of the module that reaches a forbidden
// one without being in allow.
func importProblems(deps map[string][]string, allow map[string]bool) []string {
	var problems []string
	for _, pkg := range slices.Sorted(maps.Keys(deps)) {
		// The slash lets in a package in the module's root.
		if !strings.HasPrefix(pkg+"/", module) || allow[pkg] {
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

// callerProblems reports each package that leads to accountPackage, other than
// cli and the program. Many of them may reach usage, and could hand some to the
// command they call.
func callerProblems(deps map[string][]string) []string {
	var problems []string
	for _, pkg := range slices.Sorted(maps.Keys(deps)) {
		if pkg != commandPackage && pkg != program && slices.Contains(deps[pkg], accountPackage) {
			problems = append(problems, fmt.Sprintf(
				"%s may not lead to the commands that start or set up an account, which only package cli may call: %s", short(pkg), chain(deps, pkg, accountPackage)))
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
