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

// build is a system and a processor, by their GOOS and GOARCH.
type build struct{ system, processor string }

func (b build) String() string { return b.system + "/" + b.processor }

// builds are those Loadline is released for, as .goreleaser.yaml lists them.
var builds = []build{
	{system: "darwin", processor: "amd64"},
	{system: "darwin", processor: "arm64"},
	{system: "linux", processor: "amd64"},
	{system: "linux", processor: "arm64"},
	{system: "windows", processor: "amd64"},
	{system: "windows", processor: "arm64"},
}

func TestPackages_OnlyTheAllowedReachUsage(t *testing.T) {
	graphs := packageGraphs(t)
	for _, b := range builds {
		t.Run(b.String(), func(t *testing.T) {
			deps := graphs[b]
			// A package renamed here but not in forbidden would no longer be guarded.
			for _, pkg := range forbidden {
				if _, found := deps[pkg]; !found {
					t.Errorf("the module no longer uses %s: name what took its place in forbidden", pkg)
				}
			}
			for _, problem := range importProblems(deps, mayReachUsage) {
				t.Error(problem)
			}
		})
	}
}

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
	graphs := map[build]map[string][]string{}
	for _, b := range builds {
		deps, err := listPackages(dir, b)
		if err != nil {
			return nil, err
		}
		graphs[b] = deps
	}
	return graphs, nil
}

// listPackages returns the graph of the module in dir as a release for b is
// built: without cgo, and without the race detector, which GOFLAGS may ask for
// and which some of builds do not have.
func listPackages(dir string, b build) (map[string][]string, error) {
	cmd := exec.CommandContext(context.Background(), "go", "list", "-race=false", "-deps", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+b.system, "GOARCH="+b.processor, "CGO_ENABLED=0")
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
