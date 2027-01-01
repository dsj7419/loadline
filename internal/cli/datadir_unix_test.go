//go:build !windows

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// openDir creates dir with mode 0755, as a user who made LOADLINE_HOME
// with mkdir would have it.
func openDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func assertMode0700(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("%s has mode %#o, want 0700", dir, got)
	}
}

func TestInstall_TakesGroupAndOthersOffTheDataDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	openDir(t, home)
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))

	if got := run(t, "install", "--config-dir", t.TempDir(), "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}

	assertMode0700(t, home)
}

// Making the data directory private changes its mode and no file's, so it does
// not let the user read a config whose own mode keeps them out.
func TestInstall_LeavesTheDataDirWithAConfigItsModeKeepsFromTheUser(t *testing.T) {
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "no mode keeps root out")
	}
	for name, flag := range map[string]string{"install": "--yes", "install --dry-run": "--dry-run"} {
		t.Run(name, func(t *testing.T) {
			home := sharedHome(t)
			path := filepath.Join(home, "config.json")
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			_, denied := os.ReadFile(path)

			got := run(t, "install", "--config-dir", t.TempDir(), flag)

			if want := fmt.Sprintf("loadline: read config %s: %v\n", path, denied); got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
			}
			if info, err := os.Stat(home); err != nil || info.Mode().Perm() != 0o755 {
				t.Errorf("%s is %v (%v), want its mode left at 0755", home, info, err)
			}
		})
	}
}

// A data directory whose own mode keeps the user from what it holds is one
// that install puts right.
func TestInstall_RepairsADataDirThatKeepsTheConfigFromTheUser(t *testing.T) {
	home := sharedHome(t)
	path := filepath.Join(home, "config.json")
	fspermtest.LockOut(t, home)
	_, denied := os.ReadFile(path)
	dir := t.TempDir()

	dry := run(t, "install", "--config-dir", dir, "--dry-run")

	if want := fmt.Sprintf("loadline: read config %s: %v; loadline install puts this right first, or says what keeps you out\n", path, denied); dry.code != 1 || dry.stderr != want {
		t.Errorf("the dry run = %d, stderr:\n%s\nwant 1 and:\n%s", dry.code, dry.stderr, want)
	}
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Errorf("install = %d, stderr %q; want 0", got.code, got.stderr)
	}
	assertMode0700(t, home)
}

func TestInstall_RepairsItsOwnFoldersThatKeepTheUserOut(t *testing.T) {
	home := sharedHome(t)
	folders := []string{filepath.Join(home, "bin"), filepath.Join(home, "spool")}
	for _, folder := range folders {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		fspermtest.LockOut(t, folder)
	}

	dir := t.TempDir()
	program := filepath.Join(home, "bin", "loadline")
	_, denied := os.Stat(program)

	dry := run(t, "install", "--config-dir", dir, "--dry-run")

	if want := fmt.Sprintf("loadline: read %s: %v; loadline install puts this right first, or says what keeps you out\n", program, denied); dry.code != 1 || dry.stderr != want {
		t.Errorf("the dry run = %d, stderr:\n%s\nwant 1 and:\n%s", dry.code, dry.stderr, want)
	}
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Errorf("install = %d, stderr %q; want 0", got.code, got.stderr)
	}
	for _, folder := range folders {
		assertMode0700(t, folder)
	}
}

// sharedHome points LOADLINE_HOME at a directory that lets group and others
// in, and returns it. The directory holds only a config, which names a free
// port and a claude that is not there.
func sharedHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "loadline")
	openDir(t, home)
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))
	return home
}

func TestDoctor_FailsWhileTheDataDirAdmitsOthers(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	openDir(t, home)
	t.Setenv("LOADLINE_HOME", home)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := "✖ data directory: " + home + " is not private: its mode 0755 also admits group and others; " +
		"run loadline install, then loadline token rotate with the same --config-dir flags as install, " +
		"since whoever it let in may have read the token\n"
	if got.code != 1 || !strings.Contains(got.stdout, want) {
		t.Errorf("doctor = %d, stdout:\n%s\nwant 1 and %q", got.code, got.stdout, want)
	}
}

func TestInstall_RefusesAFolderOthersCanWriteWithoutTheStickyBit(t *testing.T) {
	top := t.TempDir()
	t.Cleanup(cli.TrustFoldersFrom(top))
	shared := filepath.Join(top, "shared")
	openDir(t, shared)
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(shared, "loadline")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))

	got := run(t, "install", "--config-dir", t.TempDir(), "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, shared+" lets group and others rename the folders in it") {
		t.Errorf("install = %d, stderr %q; want 1 and %s named", got.code, got.stderr, shared)
	}
}
