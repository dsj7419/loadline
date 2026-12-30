//go:build !windows

package cli_test

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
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
