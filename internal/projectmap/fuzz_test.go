package projectmap

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/pathkey"
)

// FuzzResolve holds Resolve against two plain statements of what a pattern
// matches, one for patterns without wildcards and one for all of them, and
// checks that an entry that does not match dir has no say.
func FuzzResolve(f *testing.F) {
	for _, seed := range [][3]string{
		{"/work/**", "/work/client/**", "/work/client/x"},
		{"/w/*", "/w/?x", "/w/ax"},
		{"/home/*/w*", "/**/client", "work/client"},
		{"/**/vendor", "/x/", "/x/y/vendor/z"},
		{"/srv/acme", "/srv/*/code", "/srv/acme/x/../code/"},
		{"/", "/*", "/srv"},
		{"**", "srv", "srv/acme"},
		{`\\files\shared`, `\\files\shared\*`, `\\files\shared\acme`},
		{`\\?\D:\work`, `D:\`, `D:\`},
		{"/*a*b?c", "/caf\u00e9", "/caf\u00e9"},
		{"/a/**/**/b", "/a/**/b/**/b", "/a/b/a/b"},
		{"/\u0130*", "/\xff?", "/\u0130\xff"},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}

	f.Fuzz(func(t *testing.T, pattern, other, dir string) {
		first, second := to(accountA, pattern), to(accountB, other)
		below := dir
		pattern, dir = first.Pattern, abs(dir)
		m, err := New([]Entry{first})
		if err != nil {
			var entryErr *EntryError
			if !errors.As(err, &entryErr) || entryErr.Index != 0 {
				t.Fatalf("New(%q): %v, want an *EntryError for entry 0", pattern, err)
			}
			return
		}

		// A .. could lead out of the home directory, to two different folders.
		if !strings.Contains(below, "..") {
			linked := m.WithLinkedHome(abs("/home/example"), abs("/var/home/example"))
			byLink, foundByLink := linked.Resolve(abs("/home/example/" + below))
			byTarget, foundByTarget := linked.Resolve(abs("/var/home/example/" + below))
			if byLink != byTarget || foundByLink != foundByTarget {
				t.Errorf("pattern %q: %q has the answers %+v and %+v by the two paths of the home directory", pattern, below, byLink, byTarget)
			}
		}

		got, found, steps := m.resolve(dir)

		if again, foundAgain := m.Resolve(dir); again != got || foundAgain != found {
			t.Errorf("pattern %q: Resolve(%q) = %+v, %t, and then %+v, %t", pattern, dir, got, found, again, foundAgain)
		}
		if limit := stepLimit([]Entry{first}, pathkey.Key(dir)); steps > limit {
			t.Errorf("pattern %q: Resolve(%q) took %d steps, want at most %d", pattern, dir, steps, limit)
		}
		bothAbs := filepath.IsAbs(pattern) && filepath.IsAbs(dir)
		if !strings.ContainsAny(pathkey.Key(pattern), "*?") {
			if want := bothAbs && strings.HasPrefix(spelledOut(dir), spelledOut(pattern)); found != want {
				t.Errorf("pattern %q: Resolve(%q) found %t, want %t", pattern, dir, found, want)
			}
		}
		if utf8.ValidString(pattern) && utf8.ValidString(dir) {
			if want := bothAbs && asRegexp(t, pattern).MatchString(spelledOut(dir)); found != want {
				t.Errorf("pattern %q: Resolve(%q) found %t, want %t", pattern, dir, found, want)
			}
		}

		alone, err := New([]Entry{second})
		if err != nil {
			return
		}
		if _, matches := alone.Resolve(dir); matches {
			return
		}
		for _, entries := range [][]Entry{{first, second}, {second, first}} {
			both, err := New(entries)
			if err != nil {
				continue // the two are duplicates
			}
			if with, foundWith := both.Resolve(dir); with != got || foundWith != found {
				t.Errorf("pattern %q: Resolve(%q) = %+v, %t, but %+v, %t beside %q, which does not match",
					pattern, dir, got, found, with, foundWith, other)
			}
		}
	})
}

// spelledOut is the key of path as one string in which every segment ends in
// a slash, the kind of its root, if it has one, among them: root1/srv/acme/
// for /srv/acme, root2/files/shared/ for \\files\shared and root0/d:/ for D:\.
func spelledOut(path string) string {
	key := filepath.ToSlash(pathkey.Key(path))
	below := strings.TrimLeft(key, "/")
	out := fmt.Sprintf("root%d/", len(key)-len(below))
	for name := range strings.FieldsFuncSeq(below, func(r rune) bool { return r == '/' }) {
		out += name + "/"
	}
	return out
}

// asRegexp is pattern as a regular expression that a path spelledOut matches
// when the pattern matches it, or a folder above it.
func asRegexp(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()

	var expr strings.Builder
	expr.WriteString("^")
	for segment := range strings.SplitSeq(strings.TrimSuffix(spelledOut(pattern), "/"), "/") {
		switch segment {
		case "**":
			expr.WriteString("(?:[^/]+/)*")
		case "*":
			expr.WriteString("[^/]+/")
		default:
			plain := regexp.QuoteMeta(segment)
			plain = strings.ReplaceAll(plain, `\*`, "[^/]*")
			plain = strings.ReplaceAll(plain, `\?`, "[^/]")
			expr.WriteString(plain + "/")
		}
	}
	re, err := regexp.Compile(expr.String())
	if err != nil {
		t.Fatalf("pattern %q as a regular expression: %v", pattern, err)
	}
	return re
}
