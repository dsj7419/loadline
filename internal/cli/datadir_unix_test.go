//go:build !windows

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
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
	writeConfigPort(t, home, freePort(t))

	if got := run(t, "install", "--config-dir", t.TempDir(), "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}

	assertMode0700(t, home)
}

func TestServe_TakesGroupAndOthersOffTheDataDir(t *testing.T) {
	f := newServeFixture(t)
	data := f.paths.DataDir
	openDir(t, data)
	if _, err := config.EnsureToken(f.paths.TokenFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(data, 0o755); err != nil {
		t.Fatal(err)
	}

	f.start()

	assertMode0700(t, data)
}

// sharedHome points LOADLINE_HOME at a directory that lets group and others
// in, and returns it. The directory holds only a config, which names a free
// port and a claude that is not there.
func sharedHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "loadline")
	openDir(t, home)
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, freePort(t))
	return home
}

func TestDoctor_FailsWhileTheDataDirAdmitsOthers(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	openDir(t, home)
	t.Setenv("LOADLINE_HOME", home)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, freePort(t), filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := "✖ data directory: " + home + " is not private: its mode 0755 also admits group and others; run loadline install\n"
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
	writeConfigPort(t, home, freePort(t))

	got := run(t, "install", "--config-dir", t.TempDir(), "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, shared+" lets group and others rename the folders in it") {
		t.Errorf("install = %d, stderr %q; want 1 and %s named", got.code, got.stderr, shared)
	}
}
