//go:build !windows

package accountsetup

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
)

// modeOf is the mode of path, a link not followed.
func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// An account's folder holds its sign-in, and the history what was typed.
func TestApply_LetsNobodyElseIn(t *testing.T) {
	l := newHome(t)
	filetest.Remove(t, filepath.Join(l.Main, historyFile))
	filetest.Remove(t, filepath.Join(l.Main, "commands", "dock.md"))
	filetest.Remove(t, filepath.Join(l.Main, "commands"))

	mustApply(t, mustPlanSteps(t, l))

	for path, want := range map[string]fs.FileMode{
		l.Folder:                             0o700,
		filepath.Join(l.Main, historyFile):   0o600,
		filepath.Join(l.Folder, memoryFile):  0o600,
		filepath.Join(l.Folder, historyFile): 0o600,
		filepath.Join(l.Main, "commands"):    0o700,
	} {
		if got := modeOf(t, path); got != want {
			t.Errorf("%s has mode %#o; want %#o", path, got, want)
		}
	}
}

func TestApply_LeavesTheModesOfWhatWasThere(t *testing.T) {
	l := usedByHand(t)
	modes := map[string]fs.FileMode{
		l.Folder: 0o755,
		l.Main:   0o750,
		filepath.Join(l.Folder, ".credentials.json"): 0o640,
		filepath.Join(l.Folder, historyFile):         0o644,
	}
	for path, mode := range modes {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	applied := mustApply(t, mustPlanSteps(t, l))

	modes[filepath.Join(l.Folder, movedTo(t, applied))] = modes[filepath.Join(l.Folder, historyFile)]
	delete(modes, filepath.Join(l.Folder, historyFile))
	for path, want := range modes {
		if got := modeOf(t, path); got != want {
			t.Errorf("%s has mode %#o; want %#o, as before", path, got, want)
		}
	}
}

// The user made these links by hand, as a shell completes them. While what
// they lead to is still to be made, only the path they hold tells where that
// is. A link before a ".." in it is followed first, so the path cannot be
// tidied by its text.
func TestPlan_ReadsTheTargetOfALinkThatLeadsNowhereYet(t *testing.T) {
	for _, tt := range []struct {
		name, target string
		right        bool
	}{
		{"a slash at the end", "HOME/.claude/agents/", true},
		{"two slashes at the end", "HOME/.claude/agents//", true},
		{"a dot at the end", "HOME/.claude/agents/.", true},
		{"a relative path", "../.claude/agents", true},
		{"a relative path with a slash at the end", "../.claude/agents/", true},
		{"a detour through a folder", "HOME/.claude/skills/../agents", true},
		{"a detour through a link that ends in the main folder", "HOME/in/../agents/", true},
		{"a detour through a link that ends elsewhere", "HOME/.claude/out/../agents", false},
		{"another name", "HOME/.claude/agents/pilot", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newHome(t)
			setUp(t, l)
			account := filepath.Join(l.Folder, "agents")
			moveTo(t, filepath.Join(l.Main, "agents"), filepath.Join(l.Home, "agents"))
			folderAt(t, filepath.Join(l.Home, "elsewhere", "deep"))
			linkAt(t, filepath.Join(l.Main, "out"), filepath.Join(l.Home, "elsewhere", "deep"))
			linkAt(t, filepath.Join(l.Home, "in"), filepath.Join(l.Main, "skills"))
			filetest.Remove(t, account)
			if err := os.Symlink(strings.Replace(tt.target, "HOME", l.Home, 1), account); err != nil {
				t.Fatal(err)
			}

			setup := mustPlan(t, l)

			want := Setup{Steps: []Step{{Op: MakeDir, Path: filepath.Join(l.Main, "agents"), Mode: 0o700}}}
			if tt.right && !reflect.DeepEqual(setup, want) {
				t.Errorf("Plan = %+v; want %+v", setup, want)
			}
			if !tt.right && (len(setup.Conflicts) != 1 || setup.Conflicts[0].Path != account) {
				t.Errorf("Plan = %+v; want one conflict, at %s", setup, account)
			}
			if tt.right {
				mustApply(t, setup.Steps)
				if got := Classify(l.Home, l.Folder, OSFS{}); got != SharingShared {
					t.Errorf("Classify = %d; want SharingShared, %d", got, SharingShared)
				}
			}
		})
	}
}
