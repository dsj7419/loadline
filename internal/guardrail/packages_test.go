package guardrail

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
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
