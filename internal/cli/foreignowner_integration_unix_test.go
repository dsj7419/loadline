//go:build !windows

package cli_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// Whoever owns a folder can always change its mode, so a data directory that
// another account owns is never the user's alone. Install, the server and
// doctor refuse it, naming the account.
func TestIntegration_InstallServeAndDoctorRefuseAForeignDataDirectory(t *testing.T) {
	dir, owner := foreignDir(t)
	t.Setenv("LOADLINE_HOME", dir)
	// The folder's config, which the test may not write, names no claude, so
	// doctor would run the one it finds on PATH.
	t.Setenv("PATH", t.TempDir())

	assertRefusedByAll(t, dir+" belongs to "+owner+", who can give themselves the right to delete or rename it")
}

// The chown command that the refusal gives leaves the program in bin to root, so
// install then meets one that the user may not read.
func TestIntegration_TheAdviceForABinOfRootsLeadsToAWorkingInstall(t *testing.T) {
	skiptest.OnlyWith(t, "LOADLINE_IT_SUDO", "set it where sudo asks for no password, as CONTRIBUTING.md shows")
	home := sharedHome(t)
	dir := t.TempDir()
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q; want 0", got.code, got.stderr)
	}
	bin := filepath.Join(home, "bin")
	program := filepath.Join(bin, "loadline")
	sudoChown(t, "0", bin)
	t.Cleanup(func() { sudoChown(t, strconv.Itoa(os.Getuid()), bin) })
	if _, err := os.Stat(program); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("looking at %s gives %v, want it refused: the test would prove nothing", program, err)
	}

	line := assertRefusedByAll(t, bin+" does not let you both read and change who may use it")

	_, advice, _ := strings.Cut(line, "have an administrator give it to you with ")
	command, rest, found := strings.Cut(advice, ", which keeps what it holds; then run loadline install")
	if !found || !strings.HasPrefix(command, "sudo chown ") || rest != "\n" {
		t.Fatalf("doctor says %q, want it to end in a sudo chown command and loadline install", line)
	}
	if out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", command).CombinedOutput(); err != nil { //nolint:gosec // G204: the command that the test checks
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install, once %s was run, = %d, stderr %q; want 0", command, got.code, got.stderr)
	}

	if file, err := os.Open(program); err != nil {
		t.Errorf("the installed program cannot be read: %v", err)
	} else {
		_ = file.Close()
	}
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 || got.stdout != "Already installed.\n" {
		t.Errorf("install again = %d, stdout %q, stderr %q; want 0 and nothing left to do", got.code, got.stdout, got.stderr)
	}
	doctor := run(t, "doctor", "--config-dir", dir)
	if line := dataDirectoryLine(doctor.stdout); !strings.HasPrefix(line, "✔ ") {
		t.Errorf("doctor says %q of the data directory, want no fault", line)
	}
}

// sudoChown makes the account with the user ID uid the owner of folder and all
// that it holds.
func sudoChown(t *testing.T, uid, folder string) {
	t.Helper()
	// The test's own context has ended by the time of a cleanup.
	out, err := exec.CommandContext(context.WithoutCancel(t.Context()), "sudo", "-n", "chown", "-R", uid, folder).CombinedOutput() //nolint:gosec // G204: a folder that the test made
	if err != nil {
		t.Errorf("sudo chown -R %s %s: %v\n%s", uid, folder, err, out)
	}
}

// foreignDir returns the folder LOADLINE_IT_FOREIGN_DIR names, which another
// account owns, as sudo install -d -o nobody makes one, and which holds a
// config.json that names a free port. It returns the account too, by its user
// name, or by its user ID when no account here has that ID.
func foreignDir(t *testing.T) (dir, owner string) {
	t.Helper()
	named := skiptest.OnlyWith(t, "LOADLINE_IT_FOREIGN_DIR", "set it to a folder another account owns, as CONTRIBUTING.md shows")
	if !filepath.IsAbs(named) {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR (%s) is not an absolute path, which LOADLINE_HOME must be", named)
	}
	info, err := os.Lstat(named)
	if err != nil {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR (%s) names no folder: %v", named, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR (%s) names no folder whose owner can be read", named)
	}
	switch {
	case stat.Uid == 0:
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR (%s) names a folder of root, whom Loadline trusts, not of another account", named)
	case int64(stat.Uid) == int64(os.Getuid()):
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR (%s) names a folder of yours, not of another account", named)
	}
	assertOffTheDefaultPort(t, filepath.Join(named, "config.json"))
	id := strconv.FormatUint(uint64(stat.Uid), 10)
	owner = "the account with user ID " + id
	if account, err := user.LookupId(id); err == nil {
		owner = account.Username
	}
	return filepath.Clean(named), owner
}

// assertOffTheDefaultPort fails the test unless path is a config that loads and
// names a valid port of its own. Doctor asks the port it finds there whether a
// server runs on it, so a config that named a port a real Loadline listens on
// would have it contact that server, which no test may do. The config must
// name its own port: a config that names none leaves the port to the platform,
// which here is a sealed one nothing listens on, never a developer's own default.
func assertOffTheDefaultPort(t *testing.T, path string) {
	t.Helper()
	// Load takes a missing config for the defaults, so it is looked for first.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR names a folder without a config (%v); write one there that names a free port, as CONTRIBUTING.md shows", err)
	}
	cfg, err := config.Load(path, "")
	if err != nil {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR names a folder whose config cannot be read: %v", err)
	}
	if err := config.ValidatePort(cfg.Port); err != nil {
		t.Fatalf("LOADLINE_IT_FOREIGN_DIR names no free port of its own (%v); name one there, as CONTRIBUTING.md shows", err)
	}
}
