package jsonedit_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/rootcause"
)

// A home folder or a Claude Code config folder reached through a junction,
// as when a profile or a dotfiles folder is moved to another drive, takes the
// settings just as a folder reached directly does: the file the junction
// leads to is written, and its backup goes beside it. A settings file that
// is itself a symbolic link below such a junction is written through, and
// its backup goes beside the link, as for a link with no junction above it.
// Making a symbolic link takes a privilege that a junction does not, so
// those rows skip without it, outside CI.
func TestApply_WritesThroughAJunctionAbove(t *testing.T) {
	for _, tc := range []struct {
		name string
		// junctioned is the folder, below the test's root, that a junction
		// stands for.
		junctioned string
		linkedFile bool
	}{
		{name: "config folder", junctioned: filepath.Join("home", ".claude")},
		{name: "home folder", junctioned: "home"},
		{name: "config folder and linked file", junctioned: filepath.Join("home", ".claude"), linkedFile: true},
		{name: "home folder and linked file", junctioned: "home", linkedFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			moved := filepath.Join(root, "moved")
			// configDir is where the config folder really is.
			configDir := filepath.Join(moved, "home", ".claude")
			link := filepath.Join(root, tc.junctioned)
			for _, dir := range []string{configDir, filepath.Dir(link)} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			fspermtest.Junction(t, link, filepath.Join(moved, tc.junctioned))
			original := []byte(`{"model": "opus"}`)
			out := []byte(`{}`)
			settings := filepath.Join(configDir, "settings.json")
			// written is the file Apply must write: settings, or the file
			// it links to.
			written := settings
			dotfiles := filepath.Join(root, "dotfiles")
			if tc.linkedFile {
				if err := os.MkdirAll(dotfiles, 0o700); err != nil {
					t.Fatal(err)
				}
				written = filepath.Join(dotfiles, "settings.json")
				filetest.Write(t, written, original)
				fspermtest.Symlink(t, settings, written)
			} else {
				filetest.Write(t, settings, original)
			}
			path := filepath.Join(root, "home", ".claude", "settings.json")

			backup, err := jsonedit.Apply(t.Context(), path, original, out, applyTime)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %s, want %s", backup, want)
			}
			if got := filetest.Read(t, written); !bytes.Equal(got, out) {
				t.Errorf("%s holds %s, want the new settings", written, got)
			}
			if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			if got, want := filetest.Names(t, configDir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
				t.Errorf("the config folder holds %q, want %q and no temporary files", got, want)
			}
			if !tc.linkedFile {
				return
			}
			if got := filetest.Names(t, dotfiles); !slices.Equal(got, []string{"settings.json"}) {
				t.Errorf("the link target's folder holds %q, want only settings.json", got)
			}
			info, err := os.Lstat(settings)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Error("Apply replaced the symlink with a regular file")
			}
		})
	}
}

// Where filepath.EvalSymlinks fails at a junction and the system cannot say
// where the file is either, as for a junction to a volume without a drive
// letter, Apply writes nothing, and the system's reason is the one it gives:
// EvalSymlinks' own, "The system cannot find the path specified.", would not
// say why.
func TestApply_GivesTheSystemsReasonWhenNeitherWayResolves(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "moved", "claude")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".claude")
	fspermtest.Junction(t, link, configDir)
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, filepath.Join(configDir, "settings.json"), original)
	path := filepath.Join(link, "settings.json")
	systemsReason := fmt.Errorf("resolve %s: %w", path, fsperm.ErrNoDriveLetter)
	jsonedit.SetFinalPath(t, func(string) (string, error) { return "", systemsReason })

	backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

	if backup != "" || !errors.Is(err, fsperm.ErrNoDriveLetter) || err.Error() != systemsReason.Error() {
		t.Errorf("Apply = %q, %v; want no backup and the error %q", backup, err, systemsReason)
	}
	if got := filetest.Read(t, filepath.Join(configDir, "settings.json")); !bytes.Equal(got, original) {
		t.Errorf("the settings file holds %s, want it untouched", got)
	}
	if got := filetest.Names(t, configDir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the config folder holds %q, want only settings.json", got)
	}
}

// exactly returns path as Windows takes it letter for letter. Without the
// prefix, Windows drops a blank or a dot at the end of a path, and a dot, but
// no blank, at the end of a folder's name inside it.
func exactly(path string) string { return `\\?\` + path }

// makeFolders makes each folder under its exact name, and removes it under that
// name when the test ends.
func makeFolders(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(exactly(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(exactly(dir)) })
	}
}

// Looked at by itself, the folder "acct " on the way to "acct \work\settings.json"
// is the folder "acct" beside it.
func TestApply_ReplacesTheFileItReadBelowAFolderWhoseNameEndsInABlank(t *testing.T) {
	original, out := []byte(`{"model": "opus"}`), []byte(`{}`)
	others := []byte(`{"model": "sonnet"}`)
	for _, tc := range []struct {
		name string
		// below is the folder that holds the settings, in "acct ".
		below string
		// beside makes what the folder beside "acct " holds; nil makes no
		// such folder.
		beside func(t *testing.T, beside, settings string)
		// link has a junction to "acct " stand for it in the path.
		link bool
	}{
		{name: "nothing beside it", below: "work"},
		{name: "an empty folder beside it", below: "work", beside: func(*testing.T, string, string) {}},
		{
			name: "a folder beside it without the file", below: "work",
			beside: func(t *testing.T, beside, _ string) {
				t.Helper()
				makeFolders(t, filepath.Join(beside, "work"))
			},
		},
		{
			name: "a folder beside it with a file of its own", below: "work",
			beside: func(t *testing.T, beside, _ string) {
				t.Helper()
				makeFolders(t, filepath.Join(beside, "work"))
				filetest.Write(t, filepath.Join(beside, "work", "settings.json"), others)
			},
		},
		{
			name: "a folder beside it with another name of the file", below: "work",
			beside: func(t *testing.T, beside, settings string) {
				t.Helper()
				makeFolders(t, filepath.Join(beside, "work"))
				if err := os.Link(settings, filepath.Join(beside, "work", "settings.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "the settings right in it",
			beside: func(t *testing.T, beside, _ string) {
				t.Helper()
				filetest.Write(t, filepath.Join(beside, "settings.json"), others)
			},
		},
		{
			name: "through a junction", below: "work", link: true,
			beside: func(t *testing.T, beside, _ string) {
				t.Helper()
				makeFolders(t, filepath.Join(beside, "work"))
				filetest.Write(t, filepath.Join(beside, "work", "settings.json"), others)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			top := pathtest.RealTempDir(t)
			beside := filepath.Join(top, "acct")
			dir := filepath.Join(top, "acct ", tc.below)
			makeFolders(t, dir)
			settings := exactly(filepath.Join(dir, "settings.json"))
			filetest.Write(t, settings, original)
			var besideWas map[string]string
			if tc.beside != nil {
				makeFolders(t, beside)
				tc.beside(t, beside, settings)
				besideWas = filetest.Tree(t, beside)
			}
			path := filepath.Join(dir, "settings.json")
			if tc.link {
				link := filepath.Join(top, "link")
				fspermtest.Junction(t, link, exactly(filepath.Join(top, "acct ")))
				path = filepath.Join(link, tc.below, "settings.json")
			}

			backup, err := jsonedit.Apply(t.Context(), path, original, out, applyTime)
			if err != nil {
				t.Errorf("Apply: %v", err)
			}

			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %q, want %q", backup, want)
			}
			if got, want := filetest.Names(t, exactly(dir)), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
				t.Errorf("the folder holds %q, want %q", got, want)
			}
			if got := filetest.Read(t, settings); !bytes.Equal(got, out) {
				t.Errorf("the file holds %s, want the new settings", got)
			}
			if got := filetest.Read(t, path+backupSuffix); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			if tc.beside != nil {
				filetest.WantTree(t, beside, besideWas)
			} else if _, err := os.Lstat(beside); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("look at %s = %v, want no such folder", beside, err)
			}
		})
	}
}

// A settings file that is a link can lead below such a folder from an ordinary
// one. EvalSymlinks loses the blank only once it has followed the link.
func TestApply_WritesThroughASymlinkToAFileBelowAFolderWhoseNameEndsInABlank(t *testing.T) {
	original := []byte(`{"model": "opus"}`)
	top := pathtest.RealTempDir(t)
	config, dir, beside := filepath.Join(top, "config"), filepath.Join(top, "acct ", "work"), filepath.Join(top, "acct", "work")
	makeFolders(t, config, dir, beside)
	written, path := filepath.Join(dir, "settings.json"), filepath.Join(config, "settings.json")
	filetest.Write(t, written, original)
	filetest.Write(t, filepath.Join(beside, "settings.json"), []byte(`{"model": "sonnet"}`))
	fspermtest.Symlink(t, path, written)
	besideWas := filetest.Tree(t, beside)

	if _, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
		t.Errorf("Apply: %v", err)
	}

	filetest.WantTree(t, dir, map[string]string{".": "a folder", "settings.json": filetest.FileOf(`{}`)})
	filetest.WantTree(t, beside, besideWas)
	if got, err := os.Readlink(path); err != nil || got != written {
		t.Errorf("the settings file leads to %q, %v; want it to stay a link to %s", got, err, written)
	}
}

// wantRefused fails unless Apply made no backup and its error names the file at
// path once, before reason. A caller that names the file itself prints only the
// root cause, so that has to be the whole reason.
func wantRefused(t *testing.T, backup string, err error, path, reason string) {
	t.Helper()
	if want := path + ": " + reason; backup != "" || err == nil || err.Error() != want {
		t.Errorf("Apply = %q, %v; want no backup and the error %q", backup, err, want)
	}
	if err == nil {
		return
	}
	if got := rootcause.Of(err).Error(); got != reason {
		t.Errorf("the root cause is %q, want %q", got, reason)
	}
}

// Where a junction leads to a folder whose name ends in a dot, the path that
// Windows gives for a file below it names the folder without the dot.
func TestApply_RefusesAFileItHasNoOtherPathTo(t *testing.T) {
	original := []byte(`{"model": "opus"}`)
	top := pathtest.RealTempDir(t)
	dir, beside, link := filepath.Join(top, "acct.", "work"), filepath.Join(top, "acct"), filepath.Join(top, "link")
	makeFolders(t, dir, filepath.Join(beside, "work"))
	filetest.Write(t, exactly(filepath.Join(dir, "settings.json")), original)
	filetest.Write(t, filepath.Join(beside, "work", "settings.json"), original)
	fspermtest.Junction(t, link, exactly(filepath.Join(top, "acct.")))
	path := filepath.Join(link, "work", "settings.json")
	besideWas := filetest.Tree(t, beside)

	backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

	wantRefused(t, backup, err, path, "the system gives "+filepath.Join(dir, "settings.json")+" as its path, which does not lead to it, so nothing was written to it")
	if got := filetest.Names(t, exactly(dir)); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the folder holds %q, want only settings.json", got)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, original) {
		t.Errorf("the file holds %s, want it untouched", got)
	}
	filetest.WantTree(t, beside, besideWas)
}

// On a volume that the system cannot place a file on, the file's ID tells it
// from the one beside it.
func TestApply_RefusesAnotherFileThanItReadWhereTheSystemCannotPlaceIt(t *testing.T) {
	original := []byte(`{"model": "opus"}`)
	top := pathtest.RealTempDir(t)
	dir, beside := filepath.Join(top, "acct ", "work"), filepath.Join(top, "acct", "work")
	makeFolders(t, dir, beside)
	path := filepath.Join(dir, "settings.json")
	filetest.Write(t, path, original)
	filetest.Write(t, filepath.Join(beside, "settings.json"), original)
	was, besideWas := filetest.Tree(t, dir), filetest.Tree(t, beside)
	jsonedit.SetFinalPath(t, func(path string) (string, error) {
		return "", fmt.Errorf("resolve %s: %w", path, fsperm.ErrNoDriveLetter)
	})

	backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

	if !errors.Is(err, fsperm.ErrNoDriveLetter) {
		t.Errorf("Apply = %v, want an error that wraps fsperm.ErrNoDriveLetter", err)
	}
	wantRefused(t, backup, err, path, "its real path cannot be found, so nothing was written to it: the volume has no drive letter")
	filetest.WantTree(t, dir, was)
	filetest.WantTree(t, beside, besideWas)
}

// What Apply removes is beside the file it writes. The same names stand for
// other files in the folder without the blank.
func TestApply_TidiesUpOnlyInTheFolderOfTheFile(t *testing.T) {
	const (
		crashed, writing = ".settings.json.loadline-1111.tmp", ".settings.json.loadline-2222.tmp"
		oldest, older    = "settings.json.loadline-20261101-000000.bak", "settings.json.loadline-20261102-000000.bak"
		newer, newest    = "settings.json.loadline-20261103-000000.bak", "settings.json.loadline-20261104-000000.bak"
	)
	for name, link := range map[string]bool{"given by its name": false, "through a junction": true} {
		t.Run(name, func(t *testing.T) {
			top := pathtest.RealTempDir(t)
			dir, beside := filepath.Join(top, "acct "), filepath.Join(top, "acct")
			makeFolders(t, dir, beside)
			original := []byte(`{"model": "opus"}`)
			write := func(dir string, age time.Duration, names ...string) {
				for _, name := range names {
					file := filepath.Join(exactly(dir), name)
					filetest.Write(t, file, original)
					if err := os.Chtimes(file, applyTime.Add(-age), applyTime.Add(-age)); err != nil {
						t.Fatal(err)
					}
				}
			}
			write(dir, 2*time.Hour, "settings.json", crashed, oldest, older, newer)
			write(dir, time.Minute, writing)
			write(beside, 2*time.Hour, "settings.json", writing, older, newer, newest)
			besideWas := filetest.Tree(t, beside)
			path := filepath.Join(dir, "settings.json")
			if link {
				fspermtest.Junction(t, filepath.Join(top, "link"), exactly(dir))
				path = filepath.Join(top, "link", "settings.json")
			}

			if _, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
				t.Errorf("Apply: %v", err)
			}

			want := []string{writing, "settings.json", older, newer, "settings.json" + backupSuffix}
			if got := filetest.Names(t, exactly(dir)); !slices.Equal(got, want) {
				t.Errorf("the folder holds %q, want %q", got, want)
			}
			filetest.WantTree(t, beside, besideWas)
		})
	}
}
