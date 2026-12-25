package jsonedit_test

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

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

var applyTime = time.Date(2026, 11, 21, 9, 30, 5, 0, time.UTC)

const backupSuffix = ".loadline-20261121-093005.bak"

// realTempDir returns a new temporary directory whose path is already the real
// one, with every link followed and, on Windows, each short 8.3 name in its
// long form. Apply names the real file it acts on, so a test that builds an
// expected path or message from its temporary directory has to start from that
// spelling: a CI runner's temporary folder has a second one (a short 8.3 name,
// or /var beside /private/var) that t.TempDir does not resolve. It is cleaned
// up as t.TempDir's directory is.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// Resolve it the way Apply resolves the path it is given (linkTarget):
	// EvalSymlinks, which expands a short 8.3 name and follows a symlink, and
	// the system's own answer (FinalPath) where EvalSymlinks cannot, as above
	// a junction.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved, err = fsperm.FinalPath(dir)
	}
	if err != nil {
		t.Fatalf("resolve the temporary directory %s: %v", dir, err)
	}
	return resolved
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()

	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// dirEntries lists the names in dir, sorted.
func dirEntries(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// symlink makes link a symbolic link to target. Where the user may make
// none, as on Windows without the privilege, the test is skipped, except in
// CI (which sets CI=true), whose runners may make them: a skip there would
// pass unseen.
func symlink(t *testing.T, target, link string) {
	t.Helper()

	err := os.Symlink(target, link)
	switch {
	case err == nil:
	case os.Getenv("CI") == "true":
		t.Fatalf("cannot create symlinks in CI: %v", err)
	default:
		t.Skipf("cannot create symlinks here: %v", err)
	}
}

func TestApply_BackupAndAtomicRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	out := readFile(t, "../install/testdata/settings_owner.out.json")
	writeFile(t, path, original)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	backup, err := jsonedit.Apply(t.Context(), path, original, out, applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if want := path + backupSuffix; backup != want {
		t.Errorf("backup = %s, want %s", backup, want)
	}
	if got := readFile(t, backup); !bytes.Equal(got, original) {
		t.Error("the backup does not hold the original bytes")
	}
	if got := readFile(t, path); !bytes.Equal(got, out) {
		t.Error("the settings file does not hold the new bytes")
	}
	if got, want := dirEntries(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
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

// Settings and their backups hold the ingest token, so whatever the file's
// mode, group and others lose every permission and the owner keeps theirs.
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
		if got := jsonedit.PrivateMode(mode); got != want {
			t.Errorf("PrivateMode(%o) = %o, want %o", mode, got, want)
		}
	}
}

func TestApply_RefusesWhenFileChangedSincePlan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	out := readFile(t, "../install/testdata/settings_owner.out.json")
	edited := bytes.Replace(original, []byte(`"opus"`), []byte(`"sonnet"`), 1)
	writeFile(t, path, edited)

	backup, err := jsonedit.Apply(t.Context(), path, original, out, applyTime)

	if !errors.Is(err, jsonedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if backup != "" {
		t.Errorf("backup = %q, want none", backup)
	}
	if got := readFile(t, path); !bytes.Equal(got, edited) {
		t.Error("Apply overwrote the newer edit")
	}
	if got := dirEntries(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("dir holds %q, want only settings.json", got)
	}
}

func TestApply_CreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	out := readFile(t, "../install/testdata/settings_empty.out.json")

	backup, err := jsonedit.Apply(t.Context(), path, nil, out, applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if backup != "" {
		t.Errorf("backup = %q, want none for a new file", backup)
	}
	if got := readFile(t, path); !bytes.Equal(got, out) {
		t.Error("the new settings file does not hold the planned bytes")
	}
	if got := dirEntries(t, dir); !slices.Equal(got, []string{"settings.json"}) {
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
	writeFile(t, path, []byte(`{"model": "opus"}`))

	_, err := jsonedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime)

	if !errors.Is(err, jsonedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if got := readFile(t, path); string(got) != `{"model": "opus"}` {
		t.Errorf("Apply overwrote a file that appeared after the plan: %s", got)
	}
}

func TestApply_RefusesMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "settings.json")

	if _, err := jsonedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime); err == nil {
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
		writeFile(t, path, original)
		writeFile(t, path+stamp+".bak", original)
		for n := 2; n <= backups; n++ {
			writeFile(t, fmt.Sprintf("%s%s-%d.bak", path, stamp, n), original)
		}
		return dir, path
	}

	// Apply takes milliseconds here. A search for a free name that never
	// ended would hold the suite until its timeout.
	apply := func(path string) (backup string, err error) {
		within(10*time.Second, "Apply", func() { backup, err = jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime) })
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
		if got := dirEntries(t, dir); !slices.Equal(got, want) {
			t.Errorf("dir holds %q, want %q: the new backup and the two newest others", got, want)
		}
	})
	t.Run("a hundred and first", func(t *testing.T) {
		_, path := settingsWithBackups(t, 100)

		_, err := apply(path)

		if err == nil || !strings.Contains(err.Error(), "100 backups") {
			t.Errorf("Apply = %v, want it to refuse a hundred and first backup", err)
		}
		if got := readFile(t, path); !bytes.Equal(got, original) {
			t.Errorf("settings hold %s, want them left as they were", got)
		}
	})
}

func TestApply_KeepsEarlierBackupFromTheSameSecond(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	first := []byte(`{"model": "opus"}`)
	second := []byte(`{"model": "sonnet"}`)
	writeFile(t, path, first)

	firstBackup, err := jsonedit.Apply(t.Context(), path, first, second, applyTime)
	if err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	secondBackup, err := jsonedit.Apply(t.Context(), path, second, first, applyTime)
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}

	if firstBackup == secondBackup {
		t.Fatalf("both applies wrote the backup %s", firstBackup)
	}
	if got := readFile(t, firstBackup); !bytes.Equal(got, first) {
		t.Errorf("first backup holds %s, want %s", got, first)
	}
	if got := readFile(t, secondBackup); !bytes.Equal(got, second) {
		t.Errorf("second backup holds %s, want %s", got, second)
	}
}

func TestApply_WritesThroughASymlink(t *testing.T) {
	dotfiles := t.TempDir()
	target := filepath.Join(dotfiles, "settings.json")
	link := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	writeFile(t, target, original)
	symlink(t, target, link)

	if _, err := jsonedit.Apply(t.Context(), link, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("Apply replaced the symlink with a regular file")
	}
	if got := readFile(t, target); string(got) != `{}` {
		t.Errorf("link target holds %s, want the new settings", got)
	}
	if got := dirEntries(t, dotfiles); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("link target's dir holds %q, want only settings.json", got)
	}
}

// A hard link is no link to follow: a settings file that shares its data
// with a file elsewhere is written at its own name, the one it was given by,
// and nothing is made beside the other.
func TestApply_WritesAHardLinkedFileAtItsOwnName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	elsewhere := t.TempDir()
	original := []byte(`{"model": "opus"}`)
	writeFile(t, filepath.Join(elsewhere, "settings.json"), original)
	if err := os.Link(filepath.Join(elsewhere, "settings.json"), path); err != nil {
		t.Skipf("cannot create hard links here: %v", err)
	}

	if _, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := readFile(t, path); string(got) != `{}` {
		t.Errorf("%s holds %s, want the new settings", path, got)
	}
	if got, want := dirEntries(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
	if got := dirEntries(t, elsewhere); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the other link's dir holds %q, want only settings.json", got)
	}
	if got := readFile(t, filepath.Join(elsewhere, "settings.json")); !bytes.Equal(got, original) {
		t.Errorf("the other link holds %s, want the original settings it had", got)
	}
}

// Apply resolves a settings file as filepath.EvalSymlinks does, as it always
// has, and asks the system where the file is only when that fails. So a file
// is still written where the system cannot say, such as on a volume without
// a drive letter that the path names by its GUID name.
func TestApply_WritesAFileTheSystemCannotPlace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		linkedFile bool
	}{
		{name: "plain file"},
		{name: "linked file", linkedFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jsonedit.SetFinalPath(t, func(path string) (string, error) {
				return "", fmt.Errorf("resolve %s: %w", path, fsperm.ErrNoDriveLetter)
			})
			path := filepath.Join(t.TempDir(), "settings.json")
			original := []byte(`{"model": "opus"}`)
			written := path
			if tc.linkedFile {
				written = filepath.Join(t.TempDir(), "settings.json")
				writeFile(t, written, original)
				symlink(t, written, path)
			} else {
				writeFile(t, path, original)
			}

			backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %s, want %s", backup, want)
			}
			if got := readFile(t, written); string(got) != `{}` {
				t.Errorf("%s holds %s, want the new settings", written, got)
			}
		})
	}
}

// Where filepath.EvalSymlinks resolves a settings file, Apply writes where it
// leads, as it always has. What the system says serves only to notice that the
// path leads elsewhere by now: here it names a file elsewhere from the start,
// and that one goes untouched.
func TestApply_WritesWhereEvalSymlinksLeadsNotWhereTheSystemSays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	elsewhere := t.TempDir()
	decoy := filepath.Join(elsewhere, "settings.json")
	original := []byte(`{"model": "opus"}`)
	writeFile(t, path, original)
	writeFile(t, decoy, original)
	jsonedit.SetFinalPath(t, func(string) (string, error) { return decoy, nil })

	if _, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := readFile(t, path); string(got) != `{}` {
		t.Errorf("%s holds %s, want the new settings", path, got)
	}
	if got := readFile(t, decoy); !bytes.Equal(got, original) {
		t.Errorf("%s, where the system would have led, holds %s, want it untouched", decoy, got)
	}
	if got := dirEntries(t, elsewhere); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("%s holds %q, want only settings.json", elsewhere, got)
	}
}

func TestApply_RefusesWhenFileWasDeletedSincePlan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")

	backup, err := jsonedit.Apply(t.Context(), path, original, readFile(t, "../install/testdata/settings_owner.out.json"), applyTime)

	if !errors.Is(err, jsonedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan for a file deleted after the plan", err)
	}
	if backup != "" {
		t.Errorf("backup = %q, want none", backup)
	}
	if got := dirEntries(t, dir); len(got) != 0 {
		t.Errorf("dir holds %q, want the deleted settings file left deleted", got)
	}
}

// An editor can save the file while Apply writes its backup and the new
// copy; the bytes are checked once more just before the rename. The backup may
// then be the only copy of what the editor replaced, so it stays, and the
// error says where.
func TestApply_RefusesAnEditJustBeforeTheRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	writeFile(t, path, original)
	edited := []byte(`{"model": "sonnet"}`)
	jsonedit.SetBeforeRecheck(t, func() { writeFile(t, path, edited) })

	backup, err := jsonedit.Apply(t.Context(), path, original, readFile(t, "../install/testdata/settings_owner.out.json"), applyTime)

	if !errors.Is(err, jsonedit.ErrChangedSincePlan) {
		t.Fatalf("err = %v, want ErrChangedSincePlan", err)
	}
	if want := path + ": the file changed after it was read (what it held before is kept in " + path + backupSuffix + ")"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if want := path + backupSuffix; backup != want {
		t.Errorf("backup = %q, want %q", backup, want)
	}
	if got := readFile(t, path+backupSuffix); !bytes.Equal(got, original) {
		t.Errorf("the backup holds %s, want the original settings", got)
	}
	if got := readFile(t, path); !bytes.Equal(got, edited) {
		t.Errorf("settings hold %s, want the edit kept", got)
	}
	if got, want := dirEntries(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q and no temporary file left", got, want)
	}
}

// errNoRename is why a rename fails in the tests that make one fail for good.
var errNoRename = errors.New("the disk is full")

// The backup of an edit that failed has nothing to go with, and may hold a
// secret, so it goes while the file still holds what it holds. Every older
// backup stays, however many there are. The error gives the reason that the
// rename gave, and calls no file read-only for being so.
func TestApply_AFailedEditTakesItsBackupWithIt(t *testing.T) {
	for name, mode := range map[string]fs.FileMode{"writable": 0o600, "read-only": 0o400} {
		t.Run(name, func(t *testing.T) {
			dir := realTempDir(t)
			path := filepath.Join(dir, "settings.json")
			original := []byte(`{"model": "opus"}`)
			writeFile(t, path, original)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			want := []string{"settings.json"}
			for _, stamp := range []string{"20261101-000000", "20261102-000000", "20261103-000000", "20261104-000000"} {
				older := "settings.json.loadline-" + stamp + ".bak"
				writeFile(t, filepath.Join(dir, older), []byte("x-loadline-token=secret"))
				want = append(want, older)
			}
			tries := 0
			jsonedit.SetRename(t, func(string, string) error { tries++; return errNoRename })

			backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

			if !errors.Is(err, errNoRename) || err.Error() != "replace "+path+": the disk is full" {
				t.Errorf("err = %v, want the reason that the rename gave", err)
			}
			if tries != 1 {
				t.Errorf("Apply tried %d renames, want no second one after an error that does not pass", tries)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none", backup)
			}
			if got := readFile(t, path); !bytes.Equal(got, original) {
				t.Errorf("the file holds %s, want it as it was", got)
			}
			if got := dirEntries(t, dir); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

// When an edit fails and the file no longer holds what its backup does, or
// cannot be read, the backup may be the only copy of that: it stays, and the
// error says where it is.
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
			dir := realTempDir(t)
			path := filepath.Join(dir, "settings.json")
			writeFile(t, path, original)
			jsonedit.SetRename(t, func(from, to string) error {
				if err := tc.change(from, to); err != nil {
					t.Errorf("change the file: %v", err)
				}
				return errNoRename
			})

			backup, err := jsonedit.Apply(t.Context(), path, original, out, applyTime)

			want := "replace " + path + ": the disk is full (what it held before is kept in " + path + backupSuffix + ")"
			if !errors.Is(err, errNoRename) || err.Error() != want {
				t.Errorf("err = %v, want %s", err, want)
			}
			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %q, want %q", backup, want)
			}
			if got := readFile(t, path+backupSuffix); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			if tc.want == nil {
				return
			}
			if got := readFile(t, path); !bytes.Equal(got, tc.want) {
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
			dir := realTempDir(t)
			path := filepath.Join(dir, "settings.json")
			writeFile(t, path, original)
			jsonedit.SetRename(t, func(string, string) error {
				if err := os.Rename(path+backupSuffix, filepath.Join(dir, "moved.json")); err != nil {
					t.Errorf("move the backup: %v", err)
				}
				switch {
				case tc.link:
					symlink(t, filepath.Join(dir, "moved.json"), path+backupSuffix)
				case tc.theirs != nil:
					writeFile(t, path+backupSuffix, tc.theirs)
				}
				writeFile(t, path, tc.settings)
				return errNoRename
			})

			backup, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime)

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
			if got := dirEntries(t, dir); !slices.Equal(got, want) {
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
				writeFile(t, path, original)
			}
			ctx, interrupt := context.WithCancel(t.Context())
			interrupt()

			if _, err := jsonedit.Apply(ctx, path, original, out, applyTime); err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if got := readFile(t, path); !bytes.Equal(got, out) {
				t.Errorf("the file holds %s, want the new settings", got)
			}
		})
	}
}

// A file that is not there is no failure to plan around: whoever plans an
// edit asks for fs.ErrNotExist.
func TestReadWhenFree_ReturnsWhatTheFileHoldsOrThatThereIsNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if got, err := jsonedit.ReadWhenFree(t.Context(), path); got != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadWhenFree = %q, %v; want fs.ErrNotExist", got, err)
	}
	writeFile(t, path, []byte(`{}`))
	if got, err := jsonedit.ReadWhenFree(t.Context(), path); string(got) != `{}` || err != nil {
		t.Errorf("ReadWhenFree = %q, %v; want what the file holds", got, err)
	}
}

// A temporary file that a crashed Apply left behind can hold the token, so
// the next Apply removes those an hour old or older. Newer ones may belong to
// an Apply still running, and other files are not Loadline's.
func TestApply_RemovesItsOwnOldLeftovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	writeFile(t, path, original)
	leftovers := map[string]time.Duration{
		".settings.json.loadline-1111.tmp": 2 * time.Hour,
		".settings.json.loadline-2222.tmp": 10 * time.Minute,
		".settings.json.loadline-5555.tmp": time.Hour,
		".other.json.loadline-3333.tmp":    2 * time.Hour,
		"settings.json.loadline-4444.tmp":  2 * time.Hour,
	}
	for name, age := range leftovers {
		p := filepath.Join(dir, name)
		writeFile(t, p, []byte("x-loadline-token=secret"))
		if err := os.Chtimes(p, applyTime.Add(-age), applyTime.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := jsonedit.Apply(t.Context(), path, original, readFile(t, "../install/testdata/settings_owner.out.json"), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		".other.json.loadline-3333.tmp",
		".settings.json.loadline-2222.tmp",
		"settings.json",
		"settings.json" + backupSuffix,
		"settings.json.loadline-4444.tmp",
	}
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}

// Every backup holds the token the settings held, so Apply keeps only the
// newest three of those it made of a file. It knows its own by their names,
// and leaves every other file alone, however alike its name.
func TestApply_KeepsOnlyTheNewestThreeBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	writeFile(t, path, original)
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
		"other.json.loadline-20200101-000000.bak",
		"Xsettings.json.loadline-20200101-000000.bak",
	}
	for _, name := range append(slices.Clone(older), others...) {
		writeFile(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}
	if err := os.Mkdir(filepath.Join(dir, "settings.json.loadline-20200101-000000.bak"), 0o700); err != nil {
		t.Fatal(err)
	}

	backup, err := jsonedit.Apply(t.Context(), path, original, readFile(t, "../install/testdata/settings_owner.out.json"), applyTime)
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
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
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
		writeFile(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}

	if _, err := jsonedit.Apply(t.Context(), path, nil, []byte(`{}`), applyTime); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		"settings.json",
		"settings.json.loadline-20261102-000000.bak",
		"settings.json.loadline-20261103-000000.bak",
		"settings.json.loadline-20261104-000000.bak",
	}
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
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
			writeFile(t, path, edited)
		}},
		"changed just before the rename": {
			change: func(t *testing.T, path string) {
				t.Helper()
				writeFile(t, path, original)
				jsonedit.SetBeforeRecheck(t, func() { writeFile(t, path, edited) })
			},
			made: []string{"settings.json" + backupSuffix},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			for _, backup := range backups {
				writeFile(t, filepath.Join(dir, backup), []byte("x-loadline-token=secret"))
			}
			tt.change(t, path)

			if _, err := jsonedit.Apply(t.Context(), path, original, []byte(`{}`), applyTime); !errors.Is(err, jsonedit.ErrChangedSincePlan) {
				t.Fatalf("Apply = %v, want ErrChangedSincePlan", err)
			}

			if got, want := dirEntries(t, dir), slices.Concat([]string{"settings.json"}, backups, tt.made); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

// A clock that was set back leaves backups that look newer than the one
// Apply makes now, which it reports and so must keep.
func TestApply_KeepsTheBackupItJustMade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := readFile(t, "../install/testdata/settings_owner.in.json")
	writeFile(t, path, original)
	for _, name := range []string{
		"settings.json.loadline-20991231-235957.bak",
		"settings.json.loadline-20991231-235958.bak",
		"settings.json.loadline-20991231-235959.bak",
	} {
		writeFile(t, filepath.Join(dir, name), []byte("x-loadline-token=secret"))
	}

	backup, err := jsonedit.Apply(t.Context(), path, original, readFile(t, "../install/testdata/settings_owner.out.json"), applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	want := []string{
		"settings.json",
		filepath.Base(backup),
		"settings.json.loadline-20991231-235958.bak",
		"settings.json.loadline-20991231-235959.bak",
	}
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}
