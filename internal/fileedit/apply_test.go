package fileedit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/costtest"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

var applyTime = time.Date(2026, 11, 21, 9, 30, 5, 0, time.UTC)

const backupSuffix = ".loadline-20261121-093005.bak"

func TestApply_BackupAndAtomicRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	out := filetest.Read(t, "../install/testdata/settings_owner.out.json")
	filetest.Write(t, path, original)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	backup, err := fileedit.Apply(t.Context(), path, original, out, applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if want := path + backupSuffix; backup != want {
		t.Errorf("backup = %s, want %s", backup, want)
	}
	if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
		t.Error("the backup does not hold the original bytes")
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, out) {
		t.Error("the settings file does not hold the new bytes")
	}
	if got, want := filetest.Names(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q and no temporary files", got, want)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{path, backup} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Errorf("%s has mode %o, want the original 640 narrowed to the owner, 600", p, got)
			}
		}
	}
}

func TestPrivateMode(t *testing.T) {
	for mode, want := range map[fs.FileMode]fs.FileMode{
		0o644: 0o600,
		0o640: 0o600,
		0o666: 0o600,
		0o600: 0o600,
		0o755: 0o700,
		0o444: 0o400,
		0o777: 0o700,
		0o000: 0o000,
	} {
		if got := fileedit.PrivateMode(mode); got != want {
			t.Errorf("PrivateMode(%o) = %o, want %o", mode, got, want)
		}
	}
}

func TestApply_RefusesWhenFileChangedSincePlan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	out := filetest.Read(t, "../install/testdata/settings_owner.out.json")
	edited := bytes.Replace(original, []byte(`"opus"`), []byte(`"sonnet"`), 1)
	filetest.Write(t, path, edited)

	backup, err := fileedit.Apply(t.Context(), path, original, out, applyTime)

	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if backup != "" {
		t.Errorf("backup = %q, want none", backup)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, edited) {
		t.Error("Apply overwrote the newer edit")
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("dir holds %q, want only settings.json", got)
	}
}

func TestApply_CreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	out := filetest.Read(t, "../install/testdata/settings_empty.out.json")

	backup, err := fileedit.Apply(t.Context(), path, nil, out, applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if backup != "" {
		t.Errorf("backup = %q, want none for a new file", backup)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, out) {
		t.Error("the new settings file does not hold the planned bytes")
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("dir holds %q, want only settings.json", got)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("new file has mode %o, want 600 because it holds the token", got)
		}
	}
}

func TestApply_RefusesWhenMissingFileAppeared(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	filetest.Write(t, path, []byte(`{"model": "opus"}`))

	_, err := fileedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime)

	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if got := filetest.Read(t, path); string(got) != `{"model": "opus"}` {
		t.Errorf("Apply overwrote a file that appeared after the plan: %s", got)
	}
}

func TestApply_RefusesMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "settings.json")

	if _, err := fileedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime); err == nil {
		t.Error("Apply created a settings file in a directory that does not exist")
	}
}

// One second holds up to a hundred backups: <stamp>.bak, then <stamp>-2.bak
// to <stamp>-100.bak. The hundredth is one of Apply's own, kept and pruned
// like the rest, and there is no hundred and first.
func TestApply_MakesUpToAHundredBackupsInOneSecond(t *testing.T) {
	const stamp = ".loadline-20261121-093005"
	original := []byte(`{"model": "opus"}`)
	settingsWithBackups := func(t *testing.T, backups int) (dir, path string) {
		t.Helper()
		dir = t.TempDir()
		path = filepath.Join(dir, "settings.json")
		filetest.Write(t, path, original)
		filetest.Write(t, path+stamp+".bak", original)
		for n := 2; n <= backups; n++ {
			filetest.Write(t, fmt.Sprintf("%s%s-%d.bak", path, stamp, n), original)
		}
		return dir, path
	}

	// Apply takes milliseconds here. A search for a free name that never
	// ended would hold the suite until its timeout.
	apply := func(path string) (backup string, err error) {
		costtest.Within(10*time.Second, "Apply", func() { backup, err = fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime) })
		return backup, err
	}

	t.Run("the hundredth", func(t *testing.T) {
		dir, path := settingsWithBackups(t, 99)

		backup, err := apply(path)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}

		if want := path + stamp + "-100.bak"; backup != want {
			t.Errorf("backup = %s, want %s", backup, want)
		}
		want := []string{
			"settings.json",
			"settings.json" + stamp + "-100.bak",
			"settings.json" + stamp + "-98.bak",
			"settings.json" + stamp + "-99.bak",
		}
		if got := filetest.Names(t, dir); !slices.Equal(got, want) {
			t.Errorf("dir holds %q, want %q: the new backup and the two newest others", got, want)
		}
	})
	t.Run("a hundred and first", func(t *testing.T) {
		_, path := settingsWithBackups(t, 100)

		_, err := apply(path)

		if err == nil || !strings.Contains(err.Error(), "100 backups") {
			t.Errorf("Apply = %v, want it to refuse a hundred and first backup", err)
		}
		if got := filetest.Read(t, path); !bytes.Equal(got, original) {
			t.Errorf("settings hold %s, want them left as they were", got)
		}
	})
}

func TestApply_KeepsEarlierBackupFromTheSameSecond(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	first := []byte(`{"model": "opus"}`)
	second := []byte(`{"model": "sonnet"}`)
	filetest.Write(t, path, first)

	firstBackup, err := fileedit.Apply(t.Context(), path, first, second, applyTime)
	if err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	secondBackup, err := fileedit.Apply(t.Context(), path, second, first, applyTime)
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}

	if firstBackup == secondBackup {
		t.Fatalf("both applies wrote the backup %s", firstBackup)
	}
	if got := filetest.Read(t, firstBackup); !bytes.Equal(got, first) {
		t.Errorf("first backup holds %s, want %s", got, first)
	}
	if got := filetest.Read(t, secondBackup); !bytes.Equal(got, second) {
		t.Errorf("second backup holds %s, want %s", got, second)
	}
}

func TestApply_WritesThroughASymlink(t *testing.T) {
	dotfiles := t.TempDir()
	target := filepath.Join(dotfiles, "settings.json")
	link := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, target, original)
	fspermtest.Symlink(t, link, target)

	if _, err := fileedit.Apply(t.Context(), link, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("Apply replaced the symlink with a regular file")
	}
	if got := filetest.Read(t, target); string(got) != `{}` {
		t.Errorf("link target holds %s, want the new settings", got)
	}
	if got := filetest.Names(t, dotfiles); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("link target's dir holds %q, want only settings.json", got)
	}
}

// A hard link is no link to follow: nothing is made beside the file's other
// name.
func TestApply_WritesAHardLinkedFileAtItsOwnName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	elsewhere := t.TempDir()
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, filepath.Join(elsewhere, "settings.json"), original)
	if err := os.Link(filepath.Join(elsewhere, "settings.json"), path); err != nil {
		skiptest.OutsideCI(t, "cannot create hard links here: %v", err)
	}

	if _, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := filetest.Read(t, path); string(got) != `{}` {
		t.Errorf("%s holds %s, want the new settings", path, got)
	}
	if got, want := filetest.Names(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
	if got := filetest.Names(t, elsewhere); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the other link's dir holds %q, want only settings.json", got)
	}
	if got := filetest.Read(t, filepath.Join(elsewhere, "settings.json")); !bytes.Equal(got, original) {
		t.Errorf("the other link holds %s, want the original settings it had", got)
	}
}

// Where the system cannot say where a file is, such as on a volume without a
// drive letter that the path names by its GUID name, the file's ID tells that
// filepath.EvalSymlinks leads to it.
func TestApply_WritesAFileTheSystemCannotPlace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		linkedFile bool
	}{
		{name: "plain file"},
		{name: "linked file", linkedFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fileedit.SetFinalPath(t, func(path string) (string, error) {
				return "", fmt.Errorf("resolve %s: %w", path, fspath.ErrNoDriveLetter)
			})
			path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
			original := []byte(`{"model": "opus"}`)
			written := path
			if tc.linkedFile {
				written = filepath.Join(pathtest.RealTempDir(t), "settings.json")
				filetest.Write(t, written, original)
				fspermtest.Symlink(t, path, written)
			} else {
				filetest.Write(t, path, original)
			}

			backup, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %s, want %s", backup, want)
			}
			if got := filetest.Read(t, written); string(got) != `{}` {
				t.Errorf("%s holds %s, want the new settings", written, got)
			}
		})
	}
}

// Two paths that lead to nothing are not two paths to one file.
func TestApply_RefusesAFileThatGoesAwayWhileTheSystemCannotPlaceIt(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	asked := 0
	fileedit.SetFinalPath(t, func(path string) (string, error) {
		// The second question comes after filepath.EvalSymlinks has found the file.
		if asked++; asked == 2 {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
		return "", fmt.Errorf("resolve %s: %w", path, fspath.ErrNoDriveLetter)
	})

	backup, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

	want := path + ": its real path cannot be found, so nothing was written to it: the volume has no drive letter"
	if err == nil || err.Error() != want || backup != "" {
		t.Errorf("Apply = %q, %v; want only the error %q", backup, err, want)
	}
	if got := filetest.Names(t, filepath.Dir(path)); len(got) != 0 {
		t.Errorf("the folder holds %q, want nothing", got)
	}
}

// Where filepath.EvalSymlinks leads to the file that was read, Apply writes
// there. What the system says serves only to compare: whether the two lead to
// one file, and whether the path leads elsewhere by now. Here it names a file
// elsewhere each time, and that one goes untouched.
func TestApply_WritesWhereEvalSymlinksLeadsNotWhereTheSystemSays(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
	elsewhere := t.TempDir()
	decoy := filepath.Join(elsewhere, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	filetest.Write(t, decoy, original)
	fileedit.SetFinalPath(t, func(string) (string, error) { return decoy, nil })

	if _, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := filetest.Read(t, path); string(got) != `{}` {
		t.Errorf("%s holds %s, want the new settings", path, got)
	}
	if got := filetest.Read(t, decoy); !bytes.Equal(got, original) {
		t.Errorf("%s, where the system would have led, holds %s, want it untouched", decoy, got)
	}
	if got := filetest.Names(t, elsewhere); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("%s holds %q, want only settings.json", elsewhere, got)
	}
}

func TestApply_RefusesWhenFileWasDeletedSincePlan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")

	backup, err := fileedit.Apply(t.Context(), path, original, filetest.Read(t, "../install/testdata/settings_owner.out.json"), applyTime)

	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan for a file deleted after the plan", err)
	}
	if backup != "" {
		t.Errorf("backup = %q, want none", backup)
	}
	if got := filetest.Names(t, dir); len(got) != 0 {
		t.Errorf("dir holds %q, want the deleted settings file left deleted", got)
	}
}

// What an edit is for is the file that was read. Another one that the path leads
// to by now can hold the same.
func TestApply_ChangesOnlyTheFileThatWasRead(t *testing.T) {
	relink := func(link func(tb testing.TB, link, target string), name string) func(t *testing.T, top string) {
		return func(t *testing.T, top string) {
			t.Helper()
			path := filepath.Join(top, name)
			filetest.Remove(t, path)
			link(t, path, filepath.Join(top, "second", strings.TrimPrefix(name, "link")))
		}
	}
	for name, tc := range map[string]struct {
		// path is that of the file, from a folder with the folders first and
		// second, the link to first and settings.json, a link to the one there.
		path    string
		missing bool // in both folders
		then    func(t *testing.T, top string)
		changes bool
	}{
		"its folder leads elsewhere":                       {path: "link/settings.json", then: relink(fspermtest.LinkFolder, "link")},
		"its folder leads elsewhere, and there is no file": {path: "link/settings.json", missing: true, then: relink(fspermtest.LinkFolder, "link")},
		"it leads elsewhere":                               {path: "settings.json", then: relink(fspermtest.Symlink, "settings.json")},
		"another ordinary folder took its folder's place": {path: "first/settings.json", changes: true, then: func(t *testing.T, top string) {
			t.Helper()
			if err := errors.Join(os.Rename(filepath.Join(top, "first"), filepath.Join(top, "moved")),
				os.Rename(filepath.Join(top, "second"), filepath.Join(top, "first"))); err != nil {
				t.Fatal(err)
			}
		}},
		"its folder is made": {path: "new/settings.json", missing: true, changes: true, then: func(t *testing.T, top string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(top, "new"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			for _, folder := range []string{"first", "second"} {
				if err := os.Mkdir(filepath.Join(top, folder), 0o700); err != nil {
					t.Fatal(err)
				}
				if !tc.missing {
					filetest.Write(t, filepath.Join(top, folder, "settings.json"), []byte(`{"model": "opus"}`))
				}
			}
			fspermtest.LinkFolder(t, filepath.Join(top, "link"), filepath.Join(top, "first"))
			if tc.path == "settings.json" {
				fspermtest.Symlink(t, filepath.Join(top, tc.path), filepath.Join(top, "first", "settings.json"))
			}
			path := filepath.Join(top, filepath.FromSlash(tc.path))
			file, err := fileedit.ReadWhenFree(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			tc.then(t, top)
			before := filetest.Tree(t, top)

			_, err = file.Apply(t.Context(), []byte(`{}`), applyTime)

			if tc.changes {
				if got := filetest.Read(t, path); err != nil || string(got) != `{}` {
					t.Errorf("Apply = %v, and the file holds %s; want the new settings", err, got)
				}
				return
			}
			if want := path + ": the file changed after it was read"; !errors.Is(err, fileedit.ErrChangedSincePlan) || err.Error() != want {
				t.Errorf("Apply = %v, want %s", err, want)
			}
			filetest.WantTree(t, top, before)
		})
	}
}

// The last look before the edit goes by the path, and what is replaced was found by
// it before.
func TestApply_ChangesNoFileThatThePathLedToForAMoment(t *testing.T) {
	top := t.TempDir()
	for _, folder := range []string{"first", "second"} {
		if err := os.Mkdir(filepath.Join(top, folder), 0o700); err != nil {
			t.Fatal(err)
		}
		filetest.Write(t, filepath.Join(top, folder, "settings.json"), []byte(`{"model": "opus"}`))
	}
	link := filepath.Join(top, "link")
	leadTo := func(folder string) {
		filetest.Remove(t, link)
		fspermtest.LinkFolder(t, link, filepath.Join(top, folder))
	}
	fspermtest.LinkFolder(t, link, filepath.Join(top, "first"))
	path := filepath.Join(link, "settings.json")
	file, err := fileedit.ReadWhenFree(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	before := filetest.Tree(t, filepath.Join(top, "second"))
	fileedit.SetFinalPath(t, func(path string) (string, error) {
		leadTo("second")
		defer leadTo("first")
		return fspath.FinalPath(path)
	})

	_, err = file.Apply(t.Context(), []byte(`{}`), applyTime)

	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		t.Errorf("Apply = %v; want ErrChangedSincePlan", err)
	}
	filetest.WantTree(t, filepath.Join(top, "second"), before)
}

// Where the system cannot say where a file is, what it holds has to do. That it
// could say so once is a change.
func TestApply_GoesByTheContentAloneWhereTheSystemNeverSaysWhereTheFileIs(t *testing.T) {
	const unknown = ""
	for name, tc := range map[string]struct {
		then, now string
		changes   bool
	}{
		"never":                {unknown, unknown, true},
		"only when it is read": {"D:/work/settings.json", unknown, false},
		"only afterwards":      {unknown, "D:/work/settings.json", false},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			filetest.Write(t, path, []byte(`{"model": "opus"}`))
			fileedit.SetPlace(t, func(string) string { return tc.then })
			file, err := fileedit.ReadWhenFree(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			fileedit.SetPlace(t, func(string) string { return tc.now })

			_, err = file.Apply(t.Context(), []byte(`{}`), applyTime)

			if tc.changes != (err == nil) || !tc.changes && !errors.Is(err, fileedit.ErrChangedSincePlan) {
				t.Errorf("Apply = %v; want it made: %t", err, tc.changes)
			}
		})
	}
}

func TestApply_RefusesAFileThatNobodyRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)

	_, err := fileedit.File{Path: path, Content: original}.Apply(t.Context(), []byte(`{}`), applyTime)

	if got := filetest.Read(t, path); !errors.Is(err, fileedit.ErrChangedSincePlan) || !bytes.Equal(got, original) {
		t.Errorf("Apply = %v, and the file holds %s; want ErrChangedSincePlan, and %s", err, got, original)
	}
}

// An editor can save the file while Apply writes its backup and the new copy.
func TestApply_RefusesAnEditJustBeforeTheRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	filetest.Write(t, path, original)
	edited := []byte(`{"model": "sonnet"}`)
	fileedit.SetBeforeRecheck(t, func() { filetest.Write(t, path, edited) })

	backup, err := fileedit.Apply(t.Context(), path, original, filetest.Read(t, "../install/testdata/settings_owner.out.json"), applyTime)

	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if want := path + ": the file changed after it was read (what it held before is kept in " + path + backupSuffix + ")"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if want := path + backupSuffix; backup != want {
		t.Errorf("backup = %q, want %q", backup, want)
	}
	if got := filetest.Read(t, path+backupSuffix); !bytes.Equal(got, original) {
		t.Errorf("the backup holds %s, want the original settings", got)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, edited) {
		t.Errorf("settings hold %s, want the edit kept", got)
	}
	if got, want := filetest.Names(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q and no temporary file left", got, want)
	}
}

// errNoRename is why a rename fails in the tests that make one fail for good.
var errNoRename = errors.New("the disk is full")

// Every older backup stays, however many there are. The error gives the reason
// that the rename gave, and calls no file read-only for being so.
func TestApply_AFailedEditTakesItsBackupWithIt(t *testing.T) {
	for name, mode := range map[string]fs.FileMode{"writable": 0o600, "read-only": 0o400} {
		t.Run(name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			want := []string{"settings.json"}
			for _, stamp := range []string{"20261101-000000", "20261102-000000", "20261103-000000", "20261104-000000"} {
				older := "settings.json.loadline-" + stamp + ".bak"
				filetest.Write(t, filepath.Join(dir, older), []byte("x-loadline-token=secret"))
				want = append(want, older)
			}
			tries := 0
			fileedit.SetRename(t, func(string, string) error { tries++; return errNoRename })

			backup, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

			if !errors.Is(err, errNoRename) || err.Error() != "replace "+path+": the disk is full" {
				t.Errorf("err = %v, want the reason that the rename gave", err)
			}
			if tries != 1 {
				t.Errorf("Apply tried %d renames, want no second one after an error that does not pass", tries)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none", backup)
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, original) {
				t.Errorf("the file holds %s, want it as it was", got)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

func TestApply_AFailedEditOfAFileThatChangedKeepsItsBackup(t *testing.T) {
	original, out := []byte(`{"model": "opus"}`), []byte(`{}`)
	for _, tc := range []struct {
		name string
		// change is what happens to the file while the rename from its new
		// text at from fails.
		change func(from, path string) error
		want   []byte // nil where the file cannot be read
	}{
		{
			name:   "edited",
			change: func(_, path string) error { return os.WriteFile(path, []byte(`{"model": "sonnet"}`), 0o600) },
			want:   []byte(`{"model": "sonnet"}`),
		},
		{
			name:   "emptied",
			change: func(_, path string) error { return os.WriteFile(path, nil, 0o600) },
			want:   []byte{},
		},
		{
			// As on a network drive whose connection breaks before the
			// answer comes.
			name:   "replaced all the same",
			change: os.Rename,
			want:   out,
		},
		{
			name:   "removed",
			change: func(_, path string) error { return os.Remove(path) },
		},
		{
			name:   "a folder now",
			change: func(_, path string) error { return errors.Join(os.Remove(path), os.Mkdir(path, 0o700)) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			filetest.Write(t, path, original)
			fileedit.SetRename(t, func(from, to string) error {
				if err := tc.change(from, to); err != nil {
					t.Errorf("change the file: %v", err)
				}
				return errNoRename
			})

			backup, err := fileedit.Apply(t.Context(), path, original, out, applyTime)

			want := "replace " + path + ": the disk is full (what it held before is kept in " + path + backupSuffix + ")"
			if !errors.Is(err, errNoRename) || err.Error() != want {
				t.Errorf("err = %v, want %s", err, want)
			}
			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %q, want %q", backup, want)
			}
			if got := filetest.Read(t, path+backupSuffix); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			if tc.want == nil {
				return
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, tc.want) {
				t.Errorf("the file holds %q, want %q left alone", got, tc.want)
			}
		})
	}
}

// Someone can move the backup away while Apply waits, and a file of theirs can
// have its name by the time the edit fails. That one is not Apply's to remove,
// even if it holds the same, and the error speaks of no backup.
func TestApply_AFailedEditRemovesNoFileThatHasItsBackupsName(t *testing.T) {
	original := []byte(`{"model": "opus"}`)
	for _, tc := range []struct {
		name string
		// theirs is what is at the backup's name afterwards, nil for nothing.
		theirs, settings []byte
		// link puts a link to the backup there instead.
		link bool
	}{
		{name: "nothing there", settings: original},
		{name: "a file of theirs there", theirs: original, settings: original},
		{name: "a file of theirs there, and the settings changed", theirs: original, settings: []byte(`{"model": "sonnet"}`)},
		{name: "a link of theirs there", theirs: original, settings: original, link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			filetest.Write(t, path, original)
			fileedit.SetRename(t, func(string, string) error {
				if err := os.Rename(path+backupSuffix, filepath.Join(dir, "moved.json")); err != nil {
					t.Errorf("move the backup: %v", err)
				}
				switch {
				case tc.link:
					fspermtest.Symlink(t, path+backupSuffix, filepath.Join(dir, "moved.json"))
				case tc.theirs != nil:
					filetest.Write(t, path+backupSuffix, tc.theirs)
				}
				filetest.Write(t, path, tc.settings)
				return errNoRename
			})

			backup, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

			if want := "replace " + path + ": the disk is full"; !errors.Is(err, errNoRename) || err.Error() != want {
				t.Errorf("err = %v, want %s", err, want)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none", backup)
			}
			want := []string{"moved.json", "settings.json"}
			if tc.theirs != nil {
				want = append(want, "settings.json"+backupSuffix)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

// An edit that has nothing to wait for takes milliseconds, so an interrupt
// does not end it halfway.
func TestApply_AnInterruptDoesNotStopAnEditThatNeedNotWait(t *testing.T) {
	for name, original := range map[string][]byte{"over a file": []byte(`{"model": "opus"}`), "where there is none": nil} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			out := []byte(`{}`)
			if original != nil {
				filetest.Write(t, path, original)
			}
			ctx, interrupt := context.WithCancel(t.Context())
			interrupt()

			if _, err := fileedit.Apply(ctx, path, original, out, applyTime); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if got := filetest.Read(t, path); !bytes.Equal(got, out) {
				t.Errorf("the file holds %s, want the new settings", got)
			}
		})
	}
}

// A file that is not there is no failure to plan around.
func TestReadWhenFree_ReturnsWhatTheFileHoldsOrThatThereIsNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if got, err := fileedit.ReadWhenFree(t.Context(), path); got.Path != path || got.Content != nil || err != nil {
		t.Errorf("ReadWhenFree = %+v, %v; want a file without content", got, err)
	}
	filetest.Write(t, path, []byte(`{}`))
	if got, err := fileedit.ReadWhenFree(t.Context(), path); got.Path != path || string(got.Content) != `{}` || err != nil {
		t.Errorf("ReadWhenFree = %+v, %v; want what the file holds", got, err)
	}
	// No content is not the same as no file.
	filetest.Write(t, path, nil)
	if got, err := fileedit.ReadWhenFree(t.Context(), path); got.Content == nil || len(got.Content) != 0 || err != nil {
		t.Errorf("ReadWhenFree = %+v, %v; want empty content", got, err)
	}
}

// A temporary file that a crashed Apply left behind can hold the token.
func TestApply_RemovesItsOwnOldLeftovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	filetest.Write(t, path, original)
	leftovers := map[string]time.Duration{
		".settings.json.loadline-1111.tmp": 2 * time.Hour,
		".settings.json.loadline-2222.tmp": 10 * time.Minute,
		".settings.json.loadline-5555.tmp": time.Hour,
		".other.json.loadline-3333.tmp":    2 * time.Hour,
		"settings.json.loadline-4444.tmp":  2 * time.Hour,
	}
	for name, age := range leftovers {
		p := filepath.Join(dir, name)
		filetest.Write(t, p, []byte("x-loadline-token=secret"))
		if err := os.Chtimes(p, applyTime.Add(-age), applyTime.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := fileedit.Apply(t.Context(), path, original, filetest.Read(t, "../install/testdata/settings_owner.out.json"), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		".other.json.loadline-3333.tmp",
		".settings.json.loadline-2222.tmp",
		"settings.json",
		"settings.json" + backupSuffix,
		"settings.json.loadline-4444.tmp",
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}

func TestApply_KeepsOnlyTheNewestThreeBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	filetest.Write(t, path, original)
	older := []string{
		"settings.json.loadline-20251231-235959.bak",
		"settings.json.loadline-20261120-080000.bak",
		"settings.json.loadline-20261121-093004.bak",
		"settings.json.loadline-20261121-093004-2.bak",
		"settings.json.loadline-20261121-093004-10.bak",
	}
	others := []string{
		"settings.json.bak",
		"settings.json.loadline-mine.bak",
		"settings.json.loadline-20261121-0930.bak",
		"settings.json.loadline-20261399-000000.bak",
		"settings.json.loadline-20261121-093003-1.bak",
		"settings.json.loadline-20261121-093003-02.bak",
		"settings.json.loadline-20261121-093003-101.bak",
		"settings.json.loadline-20261121-093003.bak.old",
		"settings.json.loadline-20261121-093004",
		"other.json.loadline-20200101-000000.bak",
		"Xsettings.json.loadline-20200101-000000.bak",
	}
	for _, name := range append(slices.Clone(older), others...) {
		filetest.Write(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}
	if err := os.Mkdir(filepath.Join(dir, "settings.json.loadline-20200101-000000.bak"), 0o700); err != nil {
		t.Fatal(err)
	}

	backup, err := fileedit.Apply(t.Context(), path, original, filetest.Read(t, "../install/testdata/settings_owner.out.json"), applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := append([]string{
		"settings.json",
		filepath.Base(backup),
		"settings.json.loadline-20200101-000000.bak",
		"settings.json.loadline-20261121-093004-10.bak",
		"settings.json.loadline-20261121-093004-2.bak",
	}, others...)
	slices.Sort(want)
	if got := filetest.Names(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}

func TestApply_CreatingTheFileKeepsOnlyTheNewestThreeBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	for _, name := range []string{
		"settings.json.loadline-20261101-000000.bak",
		"settings.json.loadline-20261102-000000.bak",
		"settings.json.loadline-20261103-000000.bak",
		"settings.json.loadline-20261104-000000.bak",
	} {
		filetest.Write(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}

	if _, err := fileedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		"settings.json",
		"settings.json.loadline-20261102-000000.bak",
		"settings.json.loadline-20261103-000000.bak",
		"settings.json.loadline-20261104-000000.bak",
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}

// A write refused before Apply has made its backup leaves the backups as they
// are, and one refused later adds its own.
func TestApply_ARefusedWriteRemovesNoBackup(t *testing.T) {
	backups := []string{
		"settings.json.loadline-20261101-000000.bak",
		"settings.json.loadline-20261102-000000.bak",
		"settings.json.loadline-20261103-000000.bak",
		"settings.json.loadline-20261104-000000.bak",
	}
	original := []byte(`{"model": "opus"}`)
	edited := []byte(`{"model": "sonnet"}`)
	tests := map[string]struct {
		change func(t *testing.T, path string)
		made   []string // the backup of the refused write
	}{
		"changed before Apply": {change: func(t *testing.T, path string) {
			t.Helper()
			filetest.Write(t, path, edited)
		}},
		"changed just before the rename": {
			change: func(t *testing.T, path string) {
				t.Helper()
				filetest.Write(t, path, original)
				fileedit.SetBeforeRecheck(t, func() { filetest.Write(t, path, edited) })
			},
			made: []string{"settings.json" + backupSuffix},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			for _, backup := range backups {
				filetest.Write(t, filepath.Join(dir, backup), []byte("x-loadline-token=secret"))
			}
			tt.change(t, path)

			if _, err := fileedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); !errors.Is(err, fileedit.ErrChangedSincePlan) {
				t.Fatalf("Apply = %v, want ErrChangedSincePlan", err)
			}

			if got, want := filetest.Names(t, dir), slices.Concat([]string{"settings.json"}, backups, tt.made); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

func TestApply_KeepsTheBackupItJustMade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := filetest.Read(t, "../install/testdata/settings_owner.in.json")
	filetest.Write(t, path, original)
	for _, name := range []string{
		"settings.json.loadline-20991231-235957.bak",
		"settings.json.loadline-20991231-235958.bak",
		"settings.json.loadline-20991231-235959.bak",
	} {
		filetest.Write(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}

	backup, err := fileedit.Apply(t.Context(), path, original, filetest.Read(t, "../install/testdata/settings_owner.out.json"), applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		"settings.json",
		filepath.Base(backup),
		"settings.json.loadline-20991231-235958.bak",
		"settings.json.loadline-20991231-235959.bak",
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}
