package guardrail

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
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

	kinds := stringConstants(t, "AlertKind", filepath.Join(root, "internal", "domain"), filepath.Join(root, "internal", "tracker"))
	if !slices.Contains(kinds, string(domain.AlertNeedsYou)) {
		t.Fatalf("alert kinds %q, read from the source, lack %q", kinds, domain.AlertNeedsYou)
	}
	for _, kind := range kinds {
		if word, found := capacityWord(kind); found {
			t.Errorf("the alert kind %q speaks of %q: %s", kind, word, theRule)
		}
	}
}

func TestServer_AnswersWithNoCapacityChoiceNames(t *testing.T) {
	for _, problem := range jsonNameProblems(parseGoFiles(t, filepath.Join(root, "internal", "server"))) {
		t.Error(problem)
	}
}

// capacityWords are the words that, in the name of a field or an alert, speak
// of choosing an account by capacity.
var capacityWords = []string{
	"headroom", "suggest", "recommend", "rank", "best", "prefer", "switch",
	"handoff", "reroute", "fallback", "alternative", "spare", "leastused",
	"capacity", "lowest", "emptiest", "choose", "pick", "nextaccount", "startnext",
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
// holds one of capacityWords, or whose type leaves open what it holds.
func fieldProblems(t reflect.Type) []string {
	var problems []string
	seen := map[reflect.Type]bool{}
	var visit func(t reflect.Type, at string)
	visit = func(t reflect.Type, at string) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			visit(t.Elem(), at)
			return
		case reflect.Interface:
			problems = append(problems, fmt.Sprintf(
				"the view's field %s can hold any names, which cannot be checked: give it a type", strings.TrimSuffix(at, ".")))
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
					"the view's field %s speaks of %q: %s", at+name, word, theRule))
			}
			visit(field.Type, at+name+".")
		}
	}
	visit(t, "")
	return problems
}

// jsonNameProblems reports each JSON name in files that holds one of
// capacityWords: a struct tag's, or a string that is a map's key.
func jsonNameProblems(files map[string]*ast.File) []string {
	var problems []string
	for _, file := range slices.Sorted(maps.Keys(files)) {
		ast.Inspect(files[file], func(n ast.Node) bool {
			name := ""
			switch n := n.(type) {
			case *ast.Field:
				if n.Tag != nil {
					name, _, _ = strings.Cut(reflect.StructTag(unquoted(n.Tag)).Get("json"), ",")
				}
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.BasicLit); ok && key.Kind == token.STRING {
					name = unquoted(key)
				}
			}
			if word, found := capacityWord(name); found {
				problems = append(problems, fmt.Sprintf("the JSON name %s in %s speaks of %q: %s", name, file, word, theRule))
			}
			return true
		})
	}
	return problems
}

// stringConstants returns every value that the Go packages in dirs give the
// string type of that name: to a constant, or straight to a field or an
// argument.
func stringConstants(t *testing.T, typeName string, dirs ...string) []string {
	t.Helper()
	info := types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	for _, dir := range dirs {
		ownPackages{t}.check(dir, &info)
	}

	var values []string
	for _, expr := range info.Types {
		named, ok := expr.Type.(*types.Named)
		if ok && named.Obj().Name() == typeName && expr.Value != nil && expr.Value.Kind() == constant.String {
			values = append(values, constant.StringVal(expr.Value))
		}
	}
	slices.Sort(values)
	return slices.Compact(values)
}

// ownPackages has the type checker read this module's packages from their
// source. It does without the others, which declare none of the types that
// stringConstants looks for.
type ownPackages struct{ t *testing.T }

func (own ownPackages) Import(pkg string) (*types.Package, error) {
	dir, found := strings.CutPrefix(pkg, module)
	if !found {
		return nil, errors.New("not a package of this module")
	}
	return own.check(filepath.Join(root, filepath.FromSlash(dir)), nil), nil
}

func (own ownPackages) check(dir string, info *types.Info) *types.Package {
	files := parseGoFiles(own.t, dir)
	// What depends on another module or on the standard library is an error
	// here, and the checker goes on past it.
	config := types.Config{Importer: own, Error: func(error) {}}
	pkg, _ := config.Check(dir, positions, slices.Collect(maps.Values(files)), info)
	return pkg
}
