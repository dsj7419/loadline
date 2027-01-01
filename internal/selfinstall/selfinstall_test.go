package selfinstall_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/selfinstall"
)

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "loadline.exe"
	}
	return "loadline"
}

func writeBinary(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "source-binary")
	filetest.Write(t, path, []byte(content))
	return path
}

func selfInstall(t *testing.T, src, dataDir string) string {
	t.Helper()

	got, err := selfinstall.Install(src, dataDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	return got
}

func TestSelfInstall_CopiesTheBinary(t *testing.T) {
	dataDir := t.TempDir()
	src := writeBinary(t, "loadline v1")

	got := selfInstall(t, src, dataDir)

	target := filepath.Join(dataDir, "bin", binaryName())
	if want := filepath.ToSlash(target); got != want {
		t.Errorf("Install = %s, want %s", got, want)
	}
	if strings.Contains(got, `\`) {
		t.Errorf("Install = %s, want forward slashes", got)
	}
	if content := filetest.Read(t, target); string(content) != "loadline v1" {
		t.Errorf("installed binary holds %q", content)
	}
	if entries := filetest.Names(t, filepath.Dir(target)); !slices.Equal(entries, []string{binaryName()}) {
		t.Errorf("bin dir holds %q, want only the binary", entries)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o100 == 0 {
			t.Errorf("installed binary has mode %o, want it executable", info.Mode().Perm())
		}
	}
}

func TestSelfInstall_InstalledPathNamesTheTarget(t *testing.T) {
	dataDir := t.TempDir()

	planned := selfinstall.Path(dataDir)
	got := selfInstall(t, writeBinary(t, "loadline"), dataDir)

	if planned != got {
		t.Errorf("Path = %s, Install = %s, want them equal", planned, got)
	}
}

func TestSelfInstall_SkipsAnIdenticalTarget(t *testing.T) {
	dataDir := t.TempDir()
	src := writeBinary(t, "loadline v1")
	target := filepath.Join(dataDir, "bin", binaryName())
	selfInstall(t, src, dataDir)
	old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}

	selfInstall(t, src, dataDir)

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("target was rewritten at %s although it was identical", info.ModTime())
	}
}

func TestSelfInstall_ReplacesAnOlderBinary(t *testing.T) {
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	selfInstall(t, writeBinary(t, "loadline v1"), dataDir)

	selfInstall(t, writeBinary(t, "loadline v2, which is longer"), dataDir)

	if content := filetest.Read(t, target); string(content) != "loadline v2, which is longer" {
		t.Errorf("installed binary holds %q, want v2", content)
	}
	if entries := filetest.Names(t, filepath.Dir(target)); !slices.Equal(entries, []string{binaryName()}) {
		t.Errorf("bin dir holds %q, want only the binary", entries)
	}
}

func TestSelfInstall_ReplacesABinaryOfTheSameSize(t *testing.T) {
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	selfInstall(t, writeBinary(t, "loadline v1"), dataDir)

	selfInstall(t, writeBinary(t, "loadline v2"), dataDir)

	if content := filetest.Read(t, target); !bytes.Equal(content, []byte("loadline v2")) {
		t.Errorf("installed binary holds %q, want v2", content)
	}
}

func TestPlanSelfInstall(t *testing.T) {
	dataDir := t.TempDir()
	src := writeBinary(t, "loadline v2")
	for _, tt := range []struct {
		installed string // "" for none
		want      selfinstall.Pending
	}{
		{"", selfinstall.Add},
		{"loadline v1", selfinstall.Replace},
		{"loadline v2", selfinstall.Nothing},
	} {
		if tt.installed != "" {
			selfInstall(t, writeBinary(t, tt.installed), dataDir)
		}

		got, err := selfinstall.Plan(src, dataDir)

		if got != tt.want || err != nil {
			t.Errorf("with %q installed: Plan = %d, %v; want %d", tt.installed, got, err, tt.want)
		}
		content, err := os.ReadFile(filepath.Join(dataDir, "bin", binaryName()))
		if string(content) != tt.installed || (err != nil) != (tt.installed == "") {
			t.Errorf("with %q installed: planning left %q (%v)", tt.installed, content, err)
		}
	}

	if _, err := selfinstall.Plan(filepath.Join(t.TempDir(), "missing"), dataDir); err == nil {
		t.Error("Plan succeeded without a source binary")
	}
}

func TestSelfInstall_MissingSourceFails(t *testing.T) {
	dataDir := t.TempDir()

	if _, err := selfinstall.Install(filepath.Join(t.TempDir(), "missing"), dataDir); err == nil {
		t.Fatal("Install succeeded without a source binary")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "bin", binaryName())); err == nil {
		t.Error("Install left a target behind")
	}
}

// A source that opens but cannot be read, as a directory does, must fail the
// install and leave nothing in bin: an empty file in the binary's place would
// break every hook.
func TestSelfInstall_ReportsACopyThatFails(t *testing.T) {
	dataDir := t.TempDir()
	unreadable := t.TempDir()

	got, err := selfinstall.Install(unreadable, dataDir)

	if err == nil {
		t.Errorf("Install = %q, want an error for a source that cannot be read", got)
	}
	if entries := filetest.Names(t, filepath.Join(dataDir, "bin")); len(entries) != 0 {
		t.Errorf("bin holds %q after a failed copy, want nothing", entries)
	}
}

// The binary's folder must be what the data directory's check takes for
// Loadline's own.
func TestInstalledPath_TheDataDirectoryOwnsItsFolder(t *testing.T) {
	bin := filepath.Base(filepath.Dir(filepath.FromSlash(selfinstall.Path(t.TempDir()))))

	if !datadir.Owns(bin) {
		t.Errorf("datadir.Owns(%q) = false, want true", bin)
	}
}

// The copy of the binary belongs to its install until it is moved in, and
// the preparation of the data directory, which other installs and the
// server run meanwhile, must know it for one.
func TestSelfInstall_WritesFirstToAFileTheDataDirectoryLeavesToItsWriter(t *testing.T) {
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	var temps []string
	selfinstall.SetRename(t, func(from, to string) error {
		if to == target {
			temps = append(temps, from)
		}
		return os.Rename(from, to)
	})

	selfInstall(t, writeBinary(t, "loadline v1"), dataDir)

	if len(temps) != 1 || filepath.Dir(temps[0]) != filepath.Dir(target) || !datadir.Temporary(filepath.Base(temps[0])) {
		t.Errorf("Install wrote the binary first to %q, want one file beside %s that datadir.Temporary takes", temps, target)
	}
}

// asideLayout fills a data directory's bin folder with the binaries upgrades
// moved aside, which are the regular files named loadline.exe.old and
// loadline.exe.old-<n> for n from 1 to 100, among things that only look like
// them. It returns the data directory, those binaries in the order of their
// names, and everything else bin and the folder beside it hold, with its
// content ("" for a folder or a link).
func asideLayout(t *testing.T) (dataDir string, aside []string, others map[string]string) {
	t.Helper()

	dataDir = t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	aside = []string{target + ".old", target + ".old-1", target + ".old-7", target + ".old-100"}
	for _, path := range aside {
		filetest.Write(t, path, []byte("a binary an upgrade replaced"))
	}

	outside := filepath.Join(dataDir, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	others = map[string]string{
		target:              "the installed binary",
		target + ".old-x":   "not a number",
		target + ".old-0":   "numbered from 1",
		target + ".old-101": "past the last name",
		target + ".older":   "another name",
		filepath.Join(dataDir, "bin", "notes.txt"):  "the user's",
		filepath.Join(target+".old-2", "inside"):    "in a folder",
		filepath.Join(outside, binaryName()+".old"): "where a link leads",
	}
	if err := os.Mkdir(target+".old-2", 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range others {
		filetest.Write(t, path, []byte(content))
	}
	others[target+".old-2"] = ""
	link(t, target+".old-3", filepath.Join(outside, binaryName()+".old"))
	others[target+".old-3"] = ""
	return dataDir, aside, others
}

// link makes path a symbolic link to target. Where the user may make none,
// as on Windows outside Developer Mode, it makes a directory junction to
// target's folder, or to target when it is one, which Lstat takes for a link
// all the same.
func link(t *testing.T, path, target string) {
	t.Helper()

	err := os.Symlink(target, path)
	if err == nil {
		return
	}
	if runtime.GOOS != "windows" {
		t.Fatalf("link %s to %s: %v", path, target, err)
	}
	if info, statErr := os.Stat(target); statErr != nil || !info.IsDir() {
		target = filepath.Dir(target)
	}
	if err := fslink.LinkDir(path, target); err != nil {
		t.Fatal(err)
	}
}

// assertUntouched fails unless every entry of others is still there, each
// file with its content.
func assertUntouched(t *testing.T, others map[string]string) {
	t.Helper()

	for path, content := range others {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s is gone: %v", path, err)
			continue
		}
		if content == "" {
			continue
		}
		if got := filetest.Read(t, path); string(got) != content {
			t.Errorf("%s holds %q, want %q", path, got, content)
		}
	}
}

func TestRemoveAside_RemovesOnlyTheBinariesAnUpgradeMovedAside(t *testing.T) {
	dataDir, aside, others := asideLayout(t)

	removed, err := selfinstall.RemoveAside(dataDir)

	if err != nil || !slices.Equal(removed, aside) {
		t.Errorf("RemoveAside = %q, %v; want %q and no error", removed, err, aside)
	}
	for _, path := range aside {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
	assertUntouched(t, others)
}

// An install that is killed while it copies leaves its copy behind. A young one
// may be another install's, which is still writing it.
func TestRemoveAside_RemovesTheOldCopyOfAKilledInstall(t *testing.T) {
	dataDir := t.TempDir()
	bin := filepath.Join(dataDir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	made := func(name string, age time.Duration) {
		t.Helper()
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("a copy"), 0o600); err != nil {
			t.Fatal(err)
		}
		then := time.Now().Add(-age)
		if err := os.Chtimes(path, then, then); err != nil {
			t.Fatal(err)
		}
	}
	made(".loadline-1001.tmp", time.Hour+time.Minute)
	made(".loadline-1002.tmp", time.Hour-time.Minute)
	made("notes.tmp", 48*time.Hour)
	made(binaryName(), 48*time.Hour)

	removed, err := selfinstall.RemoveAside(dataDir)

	if err != nil || len(removed) != 0 {
		t.Errorf("RemoveAside = %q, %v; want no binary of an upgrade and no error", removed, err)
	}
	entries, err := os.ReadDir(bin)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if want := []string{".loadline-1002.tmp", binaryName(), "notes.tmp"}; !slices.Equal(left, want) {
		t.Errorf("bin holds %q, want %q", left, want)
	}
}

// A dry run of install names what RemoveAside would remove, and must not
// remove it.
func TestAsideBinaries_FindsWhatRemoveAsideRemovesAndChangesNothing(t *testing.T) {
	dataDir, aside, others := asideLayout(t)

	found, err := selfinstall.Aside(dataDir)

	if err != nil || !slices.Equal(found, aside) {
		t.Errorf("Aside = %q, %v; want %q and no error", found, err, aside)
	}
	for _, path := range aside {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("Aside removed %s: %v", path, err)
		}
	}
	assertUntouched(t, others)
}

func TestRemoveAside_FindsNothingWithoutABinFolder(t *testing.T) {
	dataDir := t.TempDir()

	removed, err := selfinstall.RemoveAside(dataDir)

	if err != nil || len(removed) != 0 {
		t.Errorf("RemoveAside = %q, %v; want nothing removed and no error", removed, err)
	}
	if entries := filetest.Names(t, dataDir); len(entries) != 0 {
		t.Errorf("RemoveAside left %q in the data directory, want nothing", entries)
	}
}

func TestRemoveAside_RefusesABinFolderThatIsALink(t *testing.T) {
	dataDir := t.TempDir()
	elsewhere := t.TempDir()
	theirs := filepath.Join(elsewhere, binaryName()+".old")
	filetest.Write(t, theirs, []byte("someone else's"))
	link(t, filepath.Join(dataDir, "bin"), elsewhere)

	found, findErr := selfinstall.Aside(dataDir)
	removed, removeErr := selfinstall.RemoveAside(dataDir)

	for name, err := range map[string]error{"Aside": findErr, "RemoveAside": removeErr} {
		if err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Errorf("%s: err = %v, want the bin folder refused as a link", name, err)
		}
	}
	if len(found) != 0 || len(removed) != 0 {
		t.Errorf("found %q and removed %q through a link, want nothing", found, removed)
	}
	if content := filetest.Read(t, theirs); string(content) != "someone else's" {
		t.Errorf("%s holds %q after RemoveAside", theirs, content)
	}
}

func TestRemoveAside_ReportsWhatItCannotRemoveAndRemovesTheRest(t *testing.T) {
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	filetest.Write(t, target+".old", []byte("a binary an upgrade replaced"))
	filetest.Write(t, target+".old-1", []byte("another"))
	failure := errors.New("the disk is failing")
	selfinstall.SetRemove(t, func(path string) error {
		if path == target+".old" {
			return &fs.PathError{Op: "remove", Path: path, Err: failure}
		}
		return os.Remove(path)
	})

	removed, err := selfinstall.RemoveAside(dataDir)

	if !errors.Is(err, failure) || !strings.Contains(err.Error(), target+".old") {
		t.Errorf("err = %v, want the failure, naming %s.old", err, target)
	}
	if !slices.Equal(removed, []string{target + ".old-1"}) {
		t.Errorf("RemoveAside removed %q, want %s.old-1", removed, target)
	}
	if _, err := os.Lstat(target + ".old"); err != nil {
		t.Errorf("the binary that could not be removed is gone: %v", err)
	}
}

func TestRemoveAside_TakesABinaryRemovedMeanwhileForNoFailure(t *testing.T) {
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "bin", binaryName())
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	filetest.Write(t, target+".old", []byte("a binary an upgrade replaced"))
	selfinstall.SetRemove(t, func(path string) error {
		if err := os.Remove(path); err != nil {
			return err
		}
		return os.Remove(path)
	})

	removed, err := selfinstall.RemoveAside(dataDir)

	if err != nil || len(removed) != 0 {
		t.Errorf("RemoveAside = %q, %v; want nothing it removed and no error", removed, err)
	}
}
