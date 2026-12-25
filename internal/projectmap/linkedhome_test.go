package projectmap

import (
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/costtest"
)

// A folder in a home directory that is a link has two paths. Each row asks for
// both, and for one path that must stay as it is without the link.
func TestMap_WithLinkedHome(t *testing.T) {
	type row struct {
		name        string
		named, real string // the home directory's two paths
		pattern     string
		both        [2]string // two paths of one folder, which the pattern matches
		outside     string    // a folder the pattern must not match
	}
	rows := []row{
		{
			name: "a folder in it", named: "/home/example", real: "/var/home/example",
			pattern: "/home/example/work", both: [2]string{"/home/example/work/api", "/var/home/example/work/api"}, outside: "/var/home/work",
		},
		{
			name: "a pattern with the real path", named: "/home/example", real: "/var/home/example",
			pattern: "/var/home/example/work", both: [2]string{"/home/example/work", "/var/home/example/work"}, outside: "/home/work",
		},
		{
			name: "the home directory itself", named: "/home/example", real: "/var/home/example",
			pattern: "/home/example", both: [2]string{"/home/example", "/var/home/example"}, outside: "/var/home",
		},
		{
			name: "beside a folder whose name begins like the link", named: "/home/example", real: "/var/home/example",
			pattern: "/home/example2", both: [2]string{"/home/example2", "/home/example2/x"}, outside: "/var/home/example2",
		},
		{
			name: "beside a folder whose name begins like the real one", named: "/home/example", real: "/var/home/example",
			pattern: "/var/home/example2", both: [2]string{"/var/home/example2", "/var/home/example2/x"}, outside: "/home/example2",
		},
		{
			name: "the link leads to a root", named: "/home/example", real: "/",
			pattern: "/home/example/work", both: [2]string{"/home/example/work", "/work"}, outside: "/home/work",
		},
		{
			name: "the link is a root", named: "/", real: "//files/homes/example",
			pattern: "/work", both: [2]string{"/work/api", "//files/homes/example/work/api"}, outside: "//files/homes/work",
		},
		{
			name: "the link leads to a folder above it, which it is in twice", named: "/home/example", real: "/home",
			pattern: "/home/work", both: [2]string{"/home/example/example/work", "/home/example/work"}, outside: "/work",
		},
	}
	if runtime.GOOS == "windows" {
		rows = append(rows, row{
			name: "letter case and separators", named: `d:\HOME\Example\`, real: "D:/Var/home/example/",
			pattern: "D:/home/EXAMPLE/work", both: [2]string{`D:\Home\example\Work`, "d:/VAR/home/Example//work/"}, outside: `D:\work`,
		})
	} else {
		// Two leading slashes are one here, and / holds every folder.
		rows = slices.DeleteFunc(rows, func(r row) bool { return r.named == "/" })
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			m := mustNew(t, to(accountA, tc.pattern)).WithLinkedHome(abs(tc.named), abs(tc.real))
			for _, dir := range tc.both {
				if got, found := m.Resolve(abs(dir)); !found || got.Path != tc.pattern {
					t.Errorf("Resolve(%q) = %+v, %t, want %q", dir, got, found, tc.pattern)
				}
			}
			if got, found := m.Resolve(abs(tc.outside)); found {
				t.Errorf("Resolve(%q) = %+v, want no match", tc.outside, got)
			}
		})
	}
}

func TestMap_WithLinkedHomeLeavesTheMapAsItIs(t *testing.T) {
	m := mustNew(t, to(accountA, "/home/example/work"), to(accountA, "/**/harbor-client"), to(accountB, "/var/home/example"))

	// In the Map it returns, the second pattern has more characters than the last.
	m.WithLinkedHome(abs("/home/example"), abs("/var/home/example"))

	if got, _ := m.Resolve(abs("/var/home/example/harbor-client")); got.Path != "/var/home/example" {
		t.Errorf("Resolve = %+v, want the pattern with the most characters, as before", got)
	}
	m = mustNew(t, to(accountA, "/home/example/work"))
	m.WithLinkedHome(abs("/home/example"), abs("/var/home/example"))
	if got, found := m.Resolve(abs("/var/home/example/work")); found {
		t.Errorf("Resolve = %+v, want no match", got)
	}
	// Otherwise each entry would be compared with one path twice.
	if m.WithLinkedHome(abs("/home/example"), abs("/home//example/")) != m {
		t.Error("a home directory that is no link gives another Map")
	}
	var none *Map
	if got, found := none.WithLinkedHome(abs("/home/example"), abs("/x")).Resolve(abs("/x")); found {
		t.Errorf("Resolve of a nil Map = %+v, want no match", got)
	}
}

// A path can go through a link to a folder above it again and again. Each time
// must not cost a look at the whole path.
func TestMap_WithLinkedHomeTakesAsLongAsThePathIs(t *testing.T) {
	m := mustNew(t, to(accountA, "/home/work")).WithLinkedHome(abs("/home/example"), abs("/home"))
	costtest.AssertLinear(t, 1000, "names of the path", func(size int) func() {
		dir := abs("/home" + strings.Repeat("/example", size) + "/work")
		return func() {
			if _, found := m.Resolve(dir); !found {
				t.Fatalf("a path of %d names belongs to no entry", size)
			}
		}
	})
}

func TestSegments_InComparesTheRoot(t *testing.T) {
	if split("/home/example/work").in(split("home/example")) {
		t.Error("an absolute path is in a relative folder")
	}
}

// The literal characters of a pattern count as if it began with the path the home
// directory goes by, so the narrower of two patterns wins, whichever of the two
// paths each begins with, and however long that is.
func TestMap_WithLinkedHomeRanksByOnePath(t *testing.T) {
	const short, long = "/home/example", "/var/home/example"
	for _, tc := range []struct {
		name          string
		first, second string // the patterns, in the order listed
		want          string // the one that /work/ab in the home directory belongs to
	}{
		{name: "the narrower one has the short path", first: long + "/work", second: short + "/work/ab", want: short + "/work/ab"},
		{name: "the narrower one has the long path", first: short + "/work", second: long + "/work/ab", want: long + "/work/ab"},
		{name: "the same folder, the short path listed first", first: short + "/work", second: long + "/work", want: short + "/work"},
		{name: "the same folder, the long path listed first", first: long + "/work", second: short + "/work", want: long + "/work"},
	} {
		for _, home := range [][2]string{{short, long}, {long, short}} {
			m := mustNew(t, to(accountA, tc.first), to(accountB, tc.second)).WithLinkedHome(abs(home[0]), abs(home[1]))
			for _, dir := range home {
				if got, _ := m.Resolve(abs(dir + "/work/ab/x")); got.Path != tc.want {
					t.Errorf("%s, home %q: Resolve in %q = %+v, want %q", tc.name, home, dir, got, tc.want)
				}
			}
		}
	}
}

// linkedHomes are home directories to try: the path each goes by, and the one
// it leads to.
func linkedHomes() [][2]string {
	homes := [][2]string{
		{"/home/example", "/var/home/example"},
		{"/home/example-long-name", "/p/ex"},
		{"/home/example", "/home/example2"},
		{"/home/example", "/x/home/example/y"},
		{"/home/example", "/"},
		{"/home/example", "/home"},
	}
	if runtime.GOOS == "windows" {
		homes = append(homes, [2]string{"U:/", "/home/example"}, [2]string{"/home/example", "//files/homes/example"})
	}
	return homes
}

// For any patterns, both paths of a folder get one answer: of the entries that
// match either path, the one with the most literal characters, counted as if
// each pattern began with the path the home directory goes by. A folder outside
// the home directory, and every folder when that is no link, gets what the
// patterns alone give it.
func TestMap_BothPathsOfAFolderGetOneAnswer(t *testing.T) {
	//nolint:gosec // G404: the sets only need to be many, and the same in each run
	random := rand.New(rand.NewPCG(20261224, 27))
	pick := func(from []string) string { return from[random.IntN(len(from))] }
	homes := linkedHomes()
	starts := []string{"/**", "/*", "/*/*", "/home", "/home/**", "/var/home/*", "/x"}
	tails := []string{"", "/work", "/work/client", "/client", "/w*", "/**/client", "/*/client", "/work/**", "/**", "/wor?", "/client/api"}
	folders := []string{"", "/work", "/work/client", "/client", "/work/client/api", "/x/client", "/notes", "/home/work", "/example/client"}

	sets, linkMattered := 0, 0
	for range 20000 {
		home := homes[random.IntN(len(homes))]
		named, physical := abs(home[0]), abs(home[1])
		var entries []Entry
		for range 1 + random.IntN(4) {
			entries = append(entries, to(accountA, pick(append(starts, named, named, physical))+pick(tails)))
		}
		plain, err := New(entries)
		if err != nil {
			continue // two are duplicates
		}
		sets++
		linked, unlinked := plain.WithLinkedHome(named, physical), plain.WithLinkedHome(named, named)
		// place is the place in entries of the one that dir belongs to, or -1.
		place := func(m *Map, dir string) int {
			match, _ := m.Resolve(dir)
			return slices.IndexFunc(entries, func(e Entry) bool { return e.Path == match.Path })
		}
		best := func(dirs ...string) int {
			found, most := -1, -1
			for i, entry := range entries {
				alone := mustNew(t, entry)
				if _, matches := alone.ResolveFirst(dirs...); !matches {
					continue
				}
				if below, inHome := strings.CutPrefix(entry.Pattern, physical+"/"); inHome {
					entry.Pattern = named + "/" + below
				} else if entry.Pattern == physical {
					entry.Pattern = named
				}
				if literals := mustNew(t, entry).rules[0].pattern.literals(); literals > most {
					found, most = i, literals
				}
			}
			return found
		}
		for _, folder := range folders {
			byTarget, byLink := filepath.Join(physical, folder), filepath.Join(named, folder)
			if place(unlinked, byLink) != place(plain, byLink) || place(unlinked, byTarget) != place(plain, byTarget) {
				t.Fatalf("%+v: %q or %q has another answer with a home that is no link", entries, byLink, byTarget)
			}
			got := place(linked, byLink)
			if other := place(linked, byTarget); other != got {
				t.Fatalf("%+v, home %q: %q belongs to %d and %q to %d", entries, home, byLink, got, byTarget, other)
			}
			// Where one of the home directory's paths is in the other, a folder
			// can have more paths than these two.
			nested := split(named).in(split(physical)) || split(physical).in(split(named))
			if !nested {
				if want := best(byLink, byTarget); got != want {
					t.Fatalf("%+v, home %q: %q belongs to %d, want %d", entries, home, byLink, got, want)
				}
			}
			if got != place(plain, byTarget) {
				linkMattered++
			}
			outside := abs("/srv" + folder)
			if !nested && place(linked, outside) != place(plain, outside) {
				t.Fatalf("%+v, home %q: %q has another answer, though it is not in the home directory", entries, home, outside)
			}
		}
	}
	if sets < 10000 || linkMattered < 1000 {
		t.Errorf("only %d sets were taken, and the link mattered for %d folders", sets, linkMattered)
	}
}

// Of two patterns without wildcards in the home directory that both match a
// folder, the one that names the deeper folder wins, and of two that name the
// same one, the first listed. It makes no difference which of the home
// directory's paths each begins with.
func TestMap_TheDeeperFolderInALinkedHomeWins(t *testing.T) {
	//nolint:gosec // G404: the sets only need to be many, and the same in each run
	random := rand.New(rand.NewPCG(27, 20261224))
	homes := linkedHomes()
	names := []string{"a", "work", "client", "harbor-api", "a-name-longer-than-any-home-directory"}
	for range 20000 {
		home := homes[random.IntN(len(homes))]
		below := make([]string, 5)
		for i := range below {
			below[i] = names[random.IntN(len(names))]
		}
		depths, starts := [2]int{random.IntN(5), random.IntN(5)}, [2]int{random.IntN(2), random.IntN(2)}
		var entries []Entry
		for i, depth := range depths {
			path := filepath.Join(abs(home[starts[i]]), filepath.Join(below[:depth]...))
			entries = append(entries, Entry{Path: path, Pattern: path, Account: accountA})
		}
		m, err := New(entries)
		if err != nil {
			continue // they are one pattern
		}
		m = m.WithLinkedHome(abs(home[0]), abs(home[1]))

		want := entries[0]
		if depths[1] > depths[0] {
			want = entries[1]
		}
		for _, start := range home {
			dir := filepath.Join(abs(start), filepath.Join(below...))
			if got, _ := m.Resolve(dir); got.Path != want.Path {
				t.Fatalf("%+v, home %q: Resolve(%q) = %+v, want %q", entries, home, dir, got, want.Path)
			}
		}
	}
}
