package projectmap

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/domain"
)

const (
	accountA = domain.ConfigDir("/home/example/.claude")
	accountB = domain.ConfigDir("/home/example/.claude-b")
)

// abs puts a path that begins with one slash on drive D: on Windows, where it
// is not absolute without a drive, and returns every other path as it is.
func abs(path string) string {
	if runtime.GOOS == "windows" && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") {
		return "D:" + path
	}
	return path
}

// to assigns the folders pattern matches to account.
func to(account domain.ConfigDir, pattern string) Entry {
	return Entry{Path: pattern, Pattern: abs(pattern), Account: account}
}

func mustNew(tb testing.TB, entries ...Entry) *Map {
	tb.Helper()

	m, err := New(entries)
	if err != nil {
		tb.Fatalf("New(%+v): %v", entries, err)
	}
	return m
}

func TestResolve(t *testing.T) {
	inHome := Entry{Path: "~/code/work", Pattern: abs("/home/example/code/work"), Account: accountA}
	type row struct {
		name    string
		entries []Entry
		dir     string
		want    string // the Path of the entry that matches, or "" for none
	}
	rows := []row{
		{name: "the folder itself", entries: []Entry{inHome}, dir: "/home/example/code/work", want: "~/code/work"},
		{name: "a folder below", entries: []Entry{inHome}, dir: "/home/example/code/work/api/src", want: "~/code/work"},
		{name: "a longer name", entries: []Entry{inHome}, dir: "/home/example/code/workshop"},
		{name: "a folder above", entries: []Entry{inHome}, dir: "/home/example/code"},
		{name: "the dir is cleaned", entries: []Entry{inHome}, dir: "/home/example/code/x/../work//api/", want: "~/code/work"},

		{name: "** matches no segment", entries: []Entry{to(accountA, "/work/**")}, dir: "/work", want: "/work/**"},
		{name: "** matches one segment", entries: []Entry{to(accountA, "/work/**")}, dir: "/work/x", want: "/work/**"},
		{name: "** between names, two segments", entries: []Entry{to(accountA, "/**/vendor")}, dir: "/x/y/vendor/z", want: "/**/vendor"},
		{name: "** between names, no segment", entries: []Entry{to(accountA, "/**/vendor")}, dir: "/vendor", want: "/**/vendor"},
		{name: "** between names, name missing", entries: []Entry{to(accountA, "/**/vendor")}, dir: "/x/y/vendors"},
		{name: "** takes a name that comes twice", entries: []Entry{to(accountA, "/**/a/b")}, dir: "/a/a/b", want: "/**/a/b"},

		{name: "* within a segment", entries: []Entry{to(accountA, "/work/*-site")}, dir: "/work/acme-site/src", want: "/work/*-site"},
		{name: "* matches nothing too", entries: []Entry{to(accountA, "/work/*-site")}, dir: "/work/-site", want: "/work/*-site"},
		{name: "* stops at a separator", entries: []Entry{to(accountA, "/work/*-site")}, dir: "/work/a/b-site"},
		{name: "* needs a segment", entries: []Entry{to(accountA, "/work/*")}, dir: "/work"},
		{name: "* gives back what the rest needs", entries: []Entry{to(accountA, "/*ab*c")}, dir: "/aabab-c", want: "/*ab*c"},
		{name: "* with the end missing", entries: []Entry{to(accountA, "/*ab*c")}, dir: "/aabab-cd"},

		{name: "? is one rune", entries: []Entry{to(accountA, "/caf?")}, dir: "/caf\u00e9", want: "/caf?"},
		{name: "? is not two runes", entries: []Entry{to(accountA, "/caf?")}, dir: "/caf\u00e9s"},
		{name: "? is not none", entries: []Entry{to(accountA, "/caf?")}, dir: "/caf"},
		{name: "? after * is a whole rune", entries: []Entry{to(accountA, "/*??")}, dir: "/\u00e9"},

		{name: "other special characters are plain", entries: []Entry{to(accountA, "/[ab]{c}")}, dir: "/a{c}"},
		{name: "other special characters match themselves", entries: []Entry{to(accountA, "/[ab]{c}")}, dir: "/[ab]{c}", want: "/[ab]{c}"},

		{
			name:    "longest literal wins, listed last",
			entries: []Entry{to(accountA, "/work/**"), to(accountB, "/work/client/**")},
			dir:     "/work/client/x", want: "/work/client/**",
		},
		{
			name:    "longest literal wins, listed first",
			entries: []Entry{to(accountB, "/work/client/**"), to(accountA, "/work/**")},
			dir:     "/work/client/x", want: "/work/client/**",
		},
		{
			name:    "a longer literal that does not match",
			entries: []Entry{to(accountA, "/work/**"), to(accountB, "/work/client/**")},
			dir:     "/work/other", want: "/work/**",
		},
		{
			name:    "wildcards are not literal",
			entries: []Entry{to(accountA, "/w/?????"), to(accountB, "/w/a*")},
			dir:     "/w/abcde", want: "/w/a*",
		},
		{
			name:    "literal runes count, not bytes",
			entries: []Entry{to(accountA, "/\u00e9\u00e9*"), to(accountB, "/\u00e9?ab")},
			dir:     "/\u00e9\u00e9ab", want: "/\u00e9?ab",
		},
		{
			name:    "tie goes to the first listed",
			entries: []Entry{to(accountA, "/w/a*"), to(accountB, "/w/?x")},
			dir:     "/w/ax", want: "/w/a*",
		},
		{
			name:    "tie goes to the first listed, the other way round",
			entries: []Entry{to(accountB, "/w/?x"), to(accountA, "/w/a*")},
			dir:     "/w/ax", want: "/w/?x",
		},
		{
			name:    "one more letter wins over the order",
			entries: []Entry{to(accountA, "/w/*"), to(accountB, "/w/?x")},
			dir:     "/w/ax", want: "/w/?x",
		},
		{
			name:    "a second ** in a row adds nothing literal",
			entries: []Entry{to(accountA, "/work/*/api"), to(accountB, "/work/**/**/api")},
			dir:     "/work/x/api", want: "/work/*/api",
		},

		{name: "a relative pattern", entries: []Entry{to(accountA, "srv/acme")}, dir: "/srv/acme"},
		{name: "a relative **", entries: []Entry{to(accountA, "**")}, dir: "/srv/acme"},
		{name: "a relative dir", entries: []Entry{to(accountA, "/**"), to(accountB, "srv/**")}, dir: "srv/acme"},
		{name: "the current dir", entries: []Entry{to(accountA, "/**"), to(accountB, "**")}, dir: "."},
		{name: "an empty dir", entries: []Entry{to(accountA, "/**"), to(accountB, "/*"), to(accountB, "**")}, dir: ""},
		{name: "no entries", dir: "/srv/acme"},
	}
	if runtime.GOOS == "windows" {
		work := []Entry{to(accountA, "D:/work/**")}
		share := []Entry{to(accountA, `\\server\share\**`)}
		rows = append(
			rows,
			row{name: "backslashes, small drive letter", entries: work, dir: `d:\work\X`, want: "D:/work/**"},
			row{name: "capitals and a trailing slash", entries: work, dir: "D:/WORK/x/", want: "D:/work/**"},
			row{name: "mixed case", entries: work, dir: `D:\Work\x`, want: "D:/work/**"},
			row{name: "a folder on a share", entries: share, dir: `\\server\share\proj`, want: `\\server\share\**`},
			row{name: "another share", entries: share, dir: `\\server\share-old\proj`},
			row{name: "a share on any server", entries: []Entry{to(accountA, "//*/shared")}, dir: `\\files\shared\proj`, want: "//*/shared"},
			row{name: "a share on any server and a folder on a drive", entries: []Entry{to(accountA, "//*/shared")}, dir: `D:\shared\proj`},
			row{name: "any drive and a share", entries: []Entry{to(accountA, "?:/shared")}, dir: `\\f:\shared\proj`},
			row{name: "another drive", entries: []Entry{to(accountA, "D:/")}, dir: `E:\work`},
			row{name: "any drive", entries: []Entry{to(accountA, "?:/work")}, dir: `E:\work\x`, want: "?:/work"},
			row{name: "a dir relative to its drive", entries: []Entry{to(accountA, "D:/**")}, dir: `D:work`},
			row{name: "the same names without the server", entries: share, dir: `\server\share\proj`},
		)
	} else {
		rows = append(
			rows,
			row{name: "letter case counts", entries: []Entry{to(accountA, "/srv/acme/code/**")}, dir: "/srv/acme/Code"},
			row{
				name:    "folders whose names differ in case",
				entries: []Entry{to(accountA, "/srv/acme/code/**"), to(accountB, "/srv/acme/Code/**")},
				dir:     "/srv/acme/Code/api", want: "/srv/acme/Code/**",
			},
			row{name: "a backslash is part of a name", entries: []Entry{to(accountA, `/srv/acme\*`)}, dir: `/srv/acme\code`, want: `/srv/acme\*`},
			row{name: "? is one byte that is no rune", entries: []Entry{to(accountA, "/srv/?")}, dir: "/srv/\xff", want: "/srv/?"},
			row{name: "bytes that are no runes differ", entries: []Entry{to(accountA, "/srv/\xfe")}, dir: "/srv/\xff"},
		)
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			var want Match
			for _, e := range tc.entries {
				if e.Path == tc.want {
					want = Match{Path: e.Path, Account: e.Account}
				}
			}

			got, found := mustNew(t, tc.entries...).Resolve(abs(tc.dir))

			if got != want || found != (tc.want != "") {
				t.Errorf("Resolve(%q) = %+v, %t, want %+v, %t", abs(tc.dir), got, found, want, tc.want != "")
			}
		})
	}
}

func TestMap_ResolveFirst(t *testing.T) {
	m := mustNew(t, to(accountA, "/srv/acme/**"), to(accountB, "/mnt/drive"))
	acme, drive := Match{Path: "/srv/acme/**", Account: accountA}, Match{Path: "/mnt/drive", Account: accountB}

	for _, tc := range []struct {
		name string
		dirs []string
		want Match // the zero Match for none
	}{
		{name: "both match", dirs: []string{"/srv/acme/x", "/mnt/drive"}, want: acme},
		{name: "both match, the other way round", dirs: []string{"/mnt/drive", "/srv/acme/x"}, want: drive},
		{name: "only the first matches", dirs: []string{"/srv/acme/x", "/mnt/other"}, want: acme},
		{name: "only the second matches", dirs: []string{"/srv/other", "/mnt/drive"}, want: drive},
		{name: "neither matches", dirs: []string{"/srv/other", "/mnt/other"}},
		{name: "the first is not known", dirs: []string{"", "/mnt/drive"}, want: drive},
		{name: "one dir", dirs: []string{"/srv/acme"}, want: acme},
		{name: "no dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dirs := make([]string, len(tc.dirs))
			for i, dir := range tc.dirs {
				dirs[i] = abs(dir)
			}
			got, found := m.ResolveFirst(dirs...)
			if got != tc.want || found != (tc.want != Match{}) {
				t.Errorf("ResolveFirst(%q) = %+v, %t, want %+v, %t", dirs, got, found, tc.want, tc.want != Match{})
			}
		})
	}

	var none *Map
	if got, found := none.ResolveFirst(abs("/srv/acme")); found {
		t.Errorf("ResolveFirst of a nil Map = %+v, want none", got)
	}
}

// The key of a root ends in a separator, as that of no other folder does, and
// the key of a share's root has one only when the path was written with it.
func TestMap_ARootIsOneFolderHoweverWritten(t *testing.T) {
	type row struct {
		name      string
		spellings []string
		dirs      []string // the root first, a folder below it last
		below     string   // matches each folder in the root
	}
	rows := []row{
		{name: "slash", spellings: []string{"/", "/**", "/**/**"}, dirs: []string{"/", "/srv", "/srv/acme"}, below: "/*"},
	}
	if runtime.GOOS == "windows" {
		rows = append(
			rows,
			row{
				name:      "drive",
				spellings: []string{`D:\`, "d:/", "D:/**", `d:\\`},
				dirs:      []string{`D:\`, "d:/", `D:\work`, "d:/work/acme"},
				below:     "D:/*",
			},
			row{
				name:      "share",
				spellings: []string{`\\files\shared`, `\\files\shared\`, "//Files/Shared/", `\\files\shared\**`, `\\files\\shared`},
				dirs:      []string{`\\files\shared`, `\\files\shared\`, "//Files/Shared/acme", `\\files\shared\acme\code`},
				below:     `\\files\shared\*`,
			},
		)
	}
	for _, root := range rows {
		t.Run(root.name, func(t *testing.T) {
			for i, spelling := range root.spellings {
				for _, other := range root.spellings[i+1:] {
					if _, err := New([]Entry{to(accountA, spelling), to(accountB, other)}); !errors.Is(err, ErrDuplicatePattern) {
						t.Errorf("New(%q, %q) = %v, want %v", spelling, other, err, ErrDuplicatePattern)
					}
				}

				alone := mustNew(t, to(accountA, spelling))
				for _, dir := range root.dirs {
					if got, found := alone.Resolve(abs(dir)); !found || got.Account != accountA {
						t.Errorf("%q: Resolve(%q) = %+v, %t, want a match", spelling, dir, got, found)
					}
				}

				// root/* has more literal characters, as /work/* has than /work.
				both := mustNew(t, to(accountA, spelling), to(accountB, root.below))
				for dir, want := range map[string]domain.ConfigDir{root.dirs[0]: accountA, root.dirs[len(root.dirs)-1]: accountB} {
					if got, _ := both.Resolve(abs(dir)); got.Account != want {
						t.Errorf("%q and %q: Resolve(%q) = %+v, want account %q", spelling, root.below, dir, got, want)
					}
				}
			}
		})
	}
}

func TestResolve_NilMap(t *testing.T) {
	var m *Map

	if got, found := m.Resolve("/srv/acme"); found {
		t.Errorf("Resolve on a nil Map = %+v, want no match", got)
	}
	if got := m.Patterns(accountA); len(got) != 0 {
		t.Errorf("Patterns on a nil Map = %q, want none", got)
	}
}

func TestNew_Errors(t *testing.T) {
	good := to(accountA, "/work")
	type row struct {
		name    string
		entries []Entry
		index   int
		want    error
	}
	rows := []row{
		{name: "empty", entries: []Entry{good, to(accountB, "")}, index: 1, want: ErrEmptyPattern},
		{name: "** at the end of a name", entries: []Entry{to(accountB, "/work/a**")}, want: ErrDoubleStarInSegment},
		{name: "** at the start of a name", entries: []Entry{good, to(accountB, "/**.git/x")}, index: 1, want: ErrDoubleStarInSegment},
		{name: "three stars", entries: []Entry{good, to(accountB, "/***")}, index: 1, want: ErrDoubleStarInSegment},
		{name: "dot", entries: []Entry{good, to(accountB, "/./x")}, index: 1, want: ErrDotSegment},
		{name: "dot dot", entries: []Entry{good, to(accountB, "/x/../y")}, index: 1, want: ErrDotSegment},
		{name: "dot dot at the end", entries: []Entry{good, to(accountB, "/x/..")}, index: 1, want: ErrDotSegment},
		{name: "escape", entries: []Entry{good, to(accountB, "/x\x1b[31m")}, index: 1, want: ErrControlCharacter},
		{name: "C1 control", entries: []Entry{good, to(accountB, "/x\u009b31m")}, index: 1, want: ErrControlCharacter},
		{name: "too long", entries: []Entry{good, to(accountB, "/"+strings.Repeat("x", 1025-len(abs("/"))))}, index: 1, want: ErrPatternTooLong},
		{name: "duplicate", entries: []Entry{to(accountA, "/x"), good, to(accountB, "/x")}, index: 2, want: ErrDuplicatePattern},
		{name: "duplicate for the same account", entries: []Entry{to(accountA, "/x"), to(accountA, "/x")}, index: 1, want: ErrDuplicatePattern},
		{name: "duplicate but for a trailing **", entries: []Entry{to(accountA, "/x"), to(accountB, "/x/**")}, index: 1, want: ErrDuplicatePattern},
		{name: "duplicate but for a trailing ** on a root", entries: []Entry{to(accountA, "/"), to(accountB, "/**")}, index: 1, want: ErrDuplicatePattern},
		{name: "duplicate but for two trailing **", entries: []Entry{to(accountA, "/x/**/**"), to(accountB, "/x")}, index: 1, want: ErrDuplicatePattern},
		{name: "duplicate but for a second ** in a row", entries: []Entry{to(accountA, "/work/**/api"), to(accountB, "/work/**/**/api")}, index: 1, want: ErrDuplicatePattern},
		{name: "duplicate but for separators", entries: []Entry{to(accountA, "/x/y"), to(accountB, "/x//y/")}, index: 1, want: ErrDuplicatePattern},
		{name: "two bad entries", entries: []Entry{good, to(accountB, "/./x"), to(accountB, "")}, index: 1, want: ErrDotSegment},
	}
	if runtime.GOOS == "windows" {
		rows = append(
			rows,
			row{name: "dot dot between backslashes", entries: []Entry{to(accountB, `D:\x\..\y`)}, want: ErrDotSegment},
			row{name: "duplicate but for case", entries: []Entry{good, to(accountB, `d:\WORK`)}, index: 1, want: ErrDuplicatePattern},
		)
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			m, err := New(tc.entries)

			var entryErr *EntryError
			if !errors.As(err, &entryErr) || entryErr.Index != tc.index || !errors.Is(err, tc.want) {
				t.Errorf("New = %+v, %v, want entry %d refused: %v", m, err, tc.index, tc.want)
			}
		})
	}
}

func TestNew_Accepts(t *testing.T) {
	for name, entries := range map[string][]Entry{
		"none":                               nil,
		"the longest pattern, in runes":      {to(accountA, "/"+strings.Repeat("\u00e9", 1024-len(abs("/"))))},
		"names that begin with a dot":        {to(accountA, "/.config/..x/...")},
		"the same folder and those below it": {to(accountA, "/x"), to(accountB, "/x/*")},
		"the same names with and without /":  {to(accountA, "/srv"), to(accountB, "srv")},
		"every folder and every relative one": {
			to(accountA, "/**"), to(accountB, "**"),
		},
	} {
		if _, err := New(entries); err != nil {
			t.Errorf("%s: New: %v", name, err)
		}
	}
}

func TestPatterns_ForAccount(t *testing.T) {
	m := mustNew(
		t,
		Entry{Path: "~/code/*", Pattern: "/home/example/code/*", Account: accountA},
		Entry{Path: "/srv/acme/**", Pattern: "/srv/acme/**", Account: accountB},
		Entry{Path: "~/code/harbor-api", Pattern: "/home/example/code/harbor-api", Account: accountA},
	)

	for account, want := range map[domain.ConfigDir][]string{
		accountA:                  {"~/code/*", "~/code/harbor-api"},
		accountB:                  {"/srv/acme/**"},
		"/home/example/.claude-c": nil,
	} {
		if got := m.Patterns(account); !slices.Equal(got, want) {
			t.Errorf("Patterns(%q) = %q, want %q", account, got, want)
		}
	}
}

// stepLimit is the most steps Resolve may take for dir over entries: for each
// entry, one for every pair of a rune of the pattern and a rune of the path,
// counting the end of each as one more.
func stepLimit(entries []Entry, dir string) int {
	limit := 0
	for _, e := range entries {
		limit += (utf8.RuneCountInString(e.Pattern) + 1) * (utf8.RuneCountInString(dir) + 1)
	}
	return limit
}

// The limit alone would not show a step that is not counted.
func TestSegments_CoversCountsEachStep(t *testing.T) {
	covered, steps := split("**/a").covers(split("x/a"))

	// The ** is held against both names, and then the a, by one character each.
	if want := 2 + 2*(1+1); !covered || steps != want {
		t.Errorf("covers = %t in %d steps, want true in %d", covered, steps, want)
	}
}

// Each pattern is one that makes a careless matcher go back over the path
// again and again. The sizes grow, so that one whose cost runs away fails at
// the small ones, before it can keep the test from ending.
func TestResolve_TakesStepsInProportionToPatternAndPath(t *testing.T) {
	const (
		longestPattern = 1024
		longestPath    = 32767 // of any path Windows opens; Linux and macOS stop at 4096 and 1024 bytes
	)
	fill := func(start, repeated, end string, size int) string {
		start = abs(start)
		return start + strings.Repeat(repeated, (size-len(start)-len(end))/len(repeated)) + end
	}
	worst := map[string]struct{ start, repeated, end, path string }{
		"many *":                {start: "/", repeated: "*a", end: "b", path: "a"},
		"one * and a long rest": {start: "/*", repeated: "a", end: "b", path: "a"},
		"one * and many ?":      {start: "/*", repeated: "?", end: "b", path: "a"},
		"many **":               {start: "/", repeated: "**/a/", end: "b", path: "a/"},
		"many ** and *":         {start: "/", repeated: "**/*a*a/", end: "b", path: "aaaaaaaa/"},
	}
	for name, w := range worst {
		t.Run(name, func(t *testing.T) {
			for _, size := range []struct{ entries, pattern, path int }{
				{1, 24, 40},
				{1, 60, 300},
				{100, 200, 1500},
				{1, longestPattern, longestPath},
			} {
				entries := make([]Entry, 0, size.entries)
				for i := range size.entries {
					// A repeat of several runes leaves some lengths out, and so
					// some patterns alike, which New refuses.
					entries = append(entries, to(accountA, fill(w.start, w.repeated, w.end, size.pattern-i)))
				}
				entries = slices.Compact(entries)
				dir := fill("/", w.path, "", size.path)

				_, found, steps := mustNew(t, entries...).resolve(dir)

				if found {
					t.Fatalf("%d entries of %d runes matched, want patterns that fail at their end", len(entries), size.pattern)
				}
				if limit := stepLimit(entries, dir); steps > limit || steps < len(entries) {
					t.Fatalf("%d entries of %d runes, a path of %d: %d steps, want from %d to %d",
						len(entries), size.pattern, size.path, steps, len(entries), limit)
				}
			}
		})
	}
}

func BenchmarkResolve_100Entries(b *testing.B) {
	entries := make([]Entry, 0, 100)
	for i := range 50 {
		entries = append(entries, to(accountA, fmt.Sprintf("/work/client-%d/**", i)), to(accountB, fmt.Sprintf("/**/team-%d/*-site", i)))
	}
	m, dir := mustNew(b, entries...), abs("/work/harbor-api/services/orders/src")
	b.ReportAllocs()
	for b.Loop() {
		m.Resolve(dir)
	}
}
