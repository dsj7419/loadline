package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// A dotfiles tool can point a config folder, or the settings file itself,
// elsewhere while the question waits. That another file holds the same does not
// make it the one that was shown.
func TestEditingSettings_ChangesOnlyTheFileThatWasShown(t *testing.T) {
	relink := func(link func(tb testing.TB, link, target string), path, target string) func(t *testing.T) {
		return func(t *testing.T) {
			t.Helper()
			filetest.Remove(t, path)
			link(t, path, target)
		}
	}
	for name, tc := range map[string]struct {
		// prepare gives the config folder in top, beside the folders first and
		// second, and what happens while the question waits.
		prepare func(t *testing.T, top string) (dir string, meanwhile func(t *testing.T))
		// missing says that neither folder has settings yet.
		missing bool
		changes bool
	}{
		"the folder leads elsewhere": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := filepath.Join(top, "config")
				fspermtest.LinkFolder(t, dir, filepath.Join(top, "first"))
				return dir, relink(fspermtest.LinkFolder, dir, filepath.Join(top, "second"))
			},
		},
		"the folder leads elsewhere, with no settings in either": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := filepath.Join(top, "config")
				fspermtest.LinkFolder(t, dir, filepath.Join(top, "first"))
				return dir, relink(fspermtest.LinkFolder, dir, filepath.Join(top, "second"))
			},
			missing: true,
		},
		"a link took the folder's place": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := filepath.Join(top, "first")
				return dir, func(t *testing.T) {
					t.Helper()
					rename(t, dir, filepath.Join(top, "moved"))
					fspermtest.LinkFolder(t, dir, filepath.Join(top, "second"))
				}
			},
		},
		"the file leads elsewhere": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := t.TempDir()
				path := filepath.Join(dir, "settings.json")
				fspermtest.Symlink(t, path, filepath.Join(top, "first", "settings.json"))
				return dir, relink(fspermtest.Symlink, path, filepath.Join(top, "second", "settings.json"))
			},
		},
		"the folder is a link as before": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := filepath.Join(top, "config")
				fspermtest.LinkFolder(t, dir, filepath.Join(top, "first"))
				return dir, func(*testing.T) {}
			},
			changes: true,
		},
		"another ordinary folder took its place": {
			prepare: func(t *testing.T, top string) (string, func(t *testing.T)) {
				t.Helper()
				dir := filepath.Join(top, "first")
				return dir, func(t *testing.T) {
					t.Helper()
					rename(t, dir, filepath.Join(top, "moved"))
					rename(t, filepath.Join(top, "second"), dir)
				}
			},
			changes: true,
		},
	} {
		for _, command := range []string{"install", "uninstall"} {
			if tc.missing && command == "uninstall" {
				continue
			}
			t.Run(command+", "+name, func(t *testing.T) {
				_, installed := sandbox(t, ownerSettings)
				if command == "uninstall" {
					if got := run(t, "install", "--config-dir", installed, "--yes"); got.code != 0 {
						t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
					}
				}
				top := t.TempDir()
				for _, name := range []string{"first", "second"} {
					folder := filepath.Join(top, name)
					if err := os.Mkdir(folder, 0o700); err != nil {
						t.Fatal(err)
					}
					if !tc.missing {
						writeSettings(t, folder, readSettings(t, installed))
					}
				}
				dir, meanwhile := tc.prepare(t, top)
				var before map[string]string
				var stdout, stderr bytes.Buffer

				code := cli.Run(t.Context(), []string{command, "--config-dir", dir}, console.IO{
					In: lateAnswer{
						meanwhile: func() { meanwhile(t); before = filetest.Tree(t, top) },
						answer:    strings.NewReader("y\n"),
					},
					Out: &stdout, Err: &stderr,
				}, cli.SealedPlatform)

				if tc.changes {
					if code != 0 || stderr.String() != "" || !edited(t, command, dir) {
						t.Errorf("%s = %d, stderr %q, edited: %t; want 0, none, and the settings edited", command, code, stderr.String(), edited(t, command, dir))
					}
					return
				}
				want := "loadline: " + filepath.Join(dir, "settings.json") +
					": the settings file changed after it was read; nothing was written to it, so run the command again\n"
				if code != 1 || stderr.String() != want {
					t.Errorf("%s = %d, stderr %q\nwant 1 and %q", command, code, stderr.String(), want)
				}
				filetest.WantTree(t, top, before)
			})
		}
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}
