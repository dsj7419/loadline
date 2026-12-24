package guardrail

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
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
