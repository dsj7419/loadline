package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

// found is what checkDir can say of a dir.
type found string

const (
	there    found = "there"
	gone     found = "gone"
	noAnswer found = "cannot be looked at"
)

func foundBy(err error) found {
	switch {
	case err == nil:
		return there
	case errors.Is(err, errNoDir):
		return gone
	}
	return noAnswer
}

// dirCase builds an account's dir, or what is left of it, below top, a folder
// that is there, and returns its path.
type dirCase struct {
	build func(t *testing.T, top string) string
	want  found
}

func assertFound(t *testing.T, cases map[string]dirCase) {
	t.Helper()
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			dir := tt.build(t, t.TempDir())
			if err := checkDir(domain.ConfigDir(dir)); foundBy(err) != tt.want {
				t.Errorf("checkDir = %v, so the dir %s; want %s", err, foundBy(err), tt.want)
			}
		})
	}
}

func makeDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := filepath.Join(names...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func deleteDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
}

// chainOfLinks makes n links in top, each to the one before and the first to a
// folder that is then deleted, and returns the last.
func chainOfLinks(t *testing.T, top string, n int) string {
	t.Helper()
	target := makeDir(t, top, "accounts")
	last := target
	for i := range n {
		link := filepath.Join(top, strconv.Itoa(i))
		fspermtest.LinkFolder(t, link, last)
		last = link
	}
	deleteDir(t, target)
	return last
}

func TestCheckDir(t *testing.T) {
	assertFound(t, map[string]dirCase{
		"a folder": {func(t *testing.T, top string) string {
			t.Helper()
			return makeDir(t, top, "b")
		}, there},
		"a link to a folder": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "b")
			fspermtest.LinkFolder(t, link, makeDir(t, top, "accounts"))
			return link
		}, there},
		"a file": {func(t *testing.T, top string) string {
			t.Helper()
			return fileIn(t, top)
		}, gone},
		"no folder": {func(_ *testing.T, top string) string {
			return filepath.Join(top, "b")
		}, gone},
		"no folder, nor the one above": {func(_ *testing.T, top string) string {
			return filepath.Join(top, "accounts", "b")
		}, gone},
		"a file where the folder above should be": {func(t *testing.T, top string) string {
			t.Helper()
			return filepath.Join(fileIn(t, top), "b")
		}, gone},
		"a link whose target is deleted": {func(t *testing.T, top string) string {
			t.Helper()
			return chainOfLinks(t, top, 1)
		}, gone},
		"a folder below a link whose target is deleted": {func(t *testing.T, top string) string {
			t.Helper()
			return filepath.Join(chainOfLinks(t, top, 1), "b")
		}, gone},
		"links to links, the last target deleted": {func(t *testing.T, top string) string {
			t.Helper()
			return filepath.Join(chainOfLinks(t, top, 3), "b")
		}, gone},
		"no folder below a link that leads somewhere": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "linked")
			fspermtest.LinkFolder(t, link, makeDir(t, top, "accounts"))
			return filepath.Join(link, "b")
		}, gone},
		"a link to a place out of reach": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "b")
			fspermtest.LinkAway(t, link)
			return link
		}, noAnswer},
		"a folder below a link to a place out of reach": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "linked")
			fspermtest.LinkAway(t, link)
			return filepath.Join(link, "accounts", "b")
		}, noAnswer},
		"more links than are followed": {func(t *testing.T, top string) string {
			t.Helper()
			return chainOfLinks(t, top, 41)
		}, noAnswer},
		"a folder in one that keeps the user out": {func(t *testing.T, top string) string {
			t.Helper()
			locked := makeDir(t, top, "holder", "accounts")
			dir := makeDir(t, locked, "b")
			fspermtest.LockOut(t, locked)
			return dir
		}, noAnswer},
	})
}

// A drive that was away for the first look can be back by the time the file
// system answers.
func TestCheckDir_ADirThatComesBackMeanwhile(t *testing.T) {
	for name, tt := range map[string]struct {
		comeBack func(t *testing.T, folder string)
		want     found
	}{
		"as it was": {func(t *testing.T, folder string) {
			t.Helper()
			makeDir(t, folder, "b")
		}, there},
		"in a folder that keeps the user out": {func(t *testing.T, folder string) {
			t.Helper()
			makeDir(t, folder, "b")
			fspermtest.LockOut(t, folder)
		}, noAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			folder := makeDir(t, t.TempDir(), "holder", "accounts")
			vartest.Set(t, &linkTarget, func(path string) (string, error) {
				target, err := fslink.Target(path)
				if errors.Is(err, fslink.ErrNotALink) {
					tt.comeBack(t, folder)
				}
				return target, err
			})

			if err := checkDir(domain.ConfigDir(filepath.Join(folder, "b"))); foundBy(err) != tt.want {
				t.Errorf("checkDir = %v, so the dir %s; want %s", err, foundBy(err), tt.want)
			}
		})
	}
}

func fileIn(t *testing.T, top string) string {
	t.Helper()
	path := filepath.Join(top, "file")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// claude would create the dir, whether it is gone or only out of reach.
func TestProbeAccount_RunsNoClaudeWithoutTheDir(t *testing.T) {
	top := t.TempDir()
	away := filepath.Join(top, "away")
	fspermtest.LinkAway(t, away)
	probe := (&instance{}).probeAccount(claudecli.Client{R: noClaude{t}})
	for _, dir := range []string{filepath.Join(top, "deleted"), away} {
		if status, err := probe(t.Context(), domain.ConfigDir(dir)); err == nil {
			t.Errorf("the probe of %s = %+v, want an error", dir, status)
		}
	}
}
