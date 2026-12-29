package domain_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/install"
)

// Claude Code sends only the hooks install wires, and of those with a matcher
// only the ones it names. A rule here for anything else would never run, and a
// hook wired for no rule would start a process each time for nothing. Any word
// a rule compares a hook with is written in this package, so the test tries
// each of them on Apply rather than keep a list of its own.
func TestApply_ActsOnTheHooksInstallWiresAndNoOthers(t *testing.T) {
	wired := wiredHooks(t)
	acted := actedOn(ownWords(t))

	for _, name := range slices.Sorted(maps.Keys(acted)) {
		matched, ok := wired[name]
		if !ok {
			t.Errorf("Apply acts on %s, which install does not wire", name)
			continue
		}
		if matched == nil {
			continue
		}
		for _, detail := range acted[name] {
			if !slices.Contains(matched, detail) {
				t.Errorf("Apply acts on %s for %q, which install's matcher leaves out", name, detail)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(wired)) {
		if acted[name] == nil {
			t.Errorf("install wires %s, which Apply does not act on", name)
		}
		for _, detail := range wired[name] {
			if !slices.Contains(acted[name], detail) {
				t.Errorf("install wires %s for %q, which Apply does not act on", name, detail)
			}
		}
	}
}

// wiredHooks returns the hooks install adds to empty settings, each with what
// its matcher lets through, or nil when it has none and all come through.
func wiredHooks(t *testing.T) map[string][]string {
	t.Helper()
	planned, _, _, err := install.Plan([]byte(`{}`), install.Options{
		Exe: "/opt/loadline/bin/loadline", Port: 1, Token: "token", Shell: claudeshell.Bash,
	})
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks map[string][]struct{ Matcher string }
	}
	if err := json.Unmarshal(planned, &settings); err != nil {
		t.Fatal(err)
	}
	wired := map[string][]string{}
	for name, groups := range settings.Hooks {
		if len(groups) != 1 {
			t.Fatalf("install adds %d groups for %s, want one", len(groups), name)
		}
		wired[name] = nil
		if groups[0].Matcher != "" {
			wired[name] = strings.Split(groups[0].Matcher, "|")
		}
	}
	return wired
}

// ownWords returns every string in this package's code, each once.
func ownWords(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if word, err := strconv.Unquote(lit.Value); err == nil {
					words = append(words, word)
				}
			}
			return true
		})
	}
	slices.Sort(words)
	return slices.Compact(words)
}

// actedOn returns the words that Apply knows as a hook's name, each with the
// words it knows in that hook's other fields.
func actedOn(words []string) map[string][]string {
	acted := map[string][]string{}
	for _, name := range words {
		for _, detail := range words {
			if actsOn(name, detail) {
				acted[name] = append(acted[name], detail)
			}
		}
	}
	return acted
}

// actsOn reports whether a hook called name, with detail in each field that a
// matcher or a rule can go by, leaves some session other than a hook that
// nothing knows would.
func actsOn(name, detail string) bool {
	for state := domain.StateStarting; state <= domain.StateEnded; state++ {
		s := sessionIn(state, 10)
		s.Subagents = 1
		for _, agent := range []string{"", "agent-7"} {
			h := hook(20, name)
			h.Source, h.Reason, h.NotificationType, h.ToolName, h.AgentID = detail, detail, detail, detail, agent
			unknown := h
			unknown.Name = "no hook Claude Code has"
			if domain.Apply(s, h) != domain.Apply(s, unknown) {
				return true
			}
		}
	}
	return false
}
