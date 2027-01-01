package claudecli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// A path with a drive and no root, or a root and no drive, is not absolute:
// it depends on the drive's working folder, or on the drive of the working
// folder.
func TestLocate_RefusesAPathWithoutItsDriveOrRoot(t *testing.T) {
	work := t.TempDir()
	shim := shimIn(t, work)
	t.Chdir(work)
	drive := filepath.VolumeName(shim)
	rooted := strings.TrimPrefix(shim, drive)

	for _, configured := range []string{drive + "claude", drive + "claude.cmd", rooted, filepath.ToSlash(rooted)} {
		if got, err := Locate(configured); got != "" || !errors.Is(err, ErrRelativeClaudePath) {
			t.Errorf("Locate(%q) = %q, %v; want ErrRelativeClaudePath", configured, got, err)
		}
	}
}

// For a path without an extension os/exec runs the program that has one,
// whatever is at the path itself.
func TestLocate_AProgramBesideAFolderOfItsName(t *testing.T) {
	shim := shimIn(t, t.TempDir())
	configured := strings.TrimSuffix(shim, filepath.Ext(shim))
	if err := os.Mkdir(configured, 0o700); err != nil {
		t.Fatal(err)
	}

	if got, err := Locate(configured); got != configured || err != nil {
		t.Errorf("Locate(%q) = %q, %v; want the path as it is", configured, got, err)
	}
}

// A path that ends in .cmd is refused without a look at it, which can take long
// when it is on a server: a look would find the folder here.
func TestLocate_RefusesABatchFileThatCmdExeWouldMisread(t *testing.T) {
	shim, folder := shimIn(t, t.TempDir(), "R&D"), filepath.Join(t.TempDir(), "claude.cmd")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(shim))
	lookup{}.set(t)

	for _, configured := range []string{"", shim, strings.TrimSuffix(shim, filepath.Ext(shim)), `\\?\` + folder} {
		if got, err := Locate(configured); got != "" || !errors.Is(err, batchfile.ErrUnsafe) {
			t.Errorf("Locate(%q) = %q, %v; want ErrUnsafe", configured, got, err)
		}
	}
}

func TestLocate_WindowsLooksInTheWorkingFolderFirst(t *testing.T) {
	work := t.TempDir()
	shimIn(t, work)
	onPath := shimIn(t, t.TempDir())
	none := t.TempDir()

	for _, l := range lookups {
		for _, configured := range []string{"", "claude", "claude.cmd"} {
			t.Run(l.name+", claudePath "+configured, func(t *testing.T) {
				t.Chdir(work)
				l.set(t)

				t.Setenv("PATH", filepath.Dir(onPath))
				got, err := Locate(configured)
				if l.skipWorkDir && (got != onPath || err != nil) {
					t.Errorf("with a claude on PATH too, Locate = %q, %v; want %q", got, err, onPath)
				}
				if !l.skipWorkDir && (got != "" || !errors.Is(err, ErrClaudeInWorkDir)) {
					t.Errorf("with a claude on PATH too, Locate = %q, %v; want ErrClaudeInWorkDir", got, err)
				}

				t.Setenv("PATH", none)
				want := ErrClaudeInWorkDir
				if l.skipWorkDir {
					want = exec.ErrNotFound
				}
				if got, err := Locate(configured); got != "" || !errors.Is(err, want) {
					t.Errorf("with none on PATH, Locate = %q, %v; want %v", got, err, want)
				}
			})
		}
	}
}

// A claude that PATH names by an absolute entry is the one the user chose.
func TestLocate_TakesTheClaudeOnPATHWhileInItsFolder(t *testing.T) {
	onPath := shimIn(t, t.TempDir())
	t.Chdir(filepath.Dir(onPath))
	t.Setenv("PATH", filepath.Dir(onPath))
	lookup{}.set(t)

	if got, err := Locate(""); got != onPath || err != nil {
		t.Errorf("Locate = %q, %v; want %q", got, err, onPath)
	}
}

// On Windows os/exec passes over an empty entry of PATH.
func TestLocate_PassesOverAnEmptyPATHEntry(t *testing.T) {
	work := t.TempDir()
	shimIn(t, work)
	onPath := shimIn(t, t.TempDir())
	t.Chdir(work)
	t.Setenv("PATH", pathOf("", filepath.Dir(onPath)))
	lookup{skipWorkDir: true}.set(t)

	if got, err := Locate(""); got != onPath || err != nil {
		t.Errorf("Locate = %q, %v; want %q", got, err, onPath)
	}
}
