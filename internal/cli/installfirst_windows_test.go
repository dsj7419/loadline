package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/cli/daemontest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/store"
)

// lockOutOfAll keeps the user out of the data directory, and out of the folder
// of the installed program and the program by lists of their own, as
// icacls /inheritance:r /T leaves them.
func lockOutOfAll(t *testing.T, paths config.Paths) {
	t.Helper()
	program := filepath.FromSlash(selfinstall.Path(paths.DataDir))
	for _, path := range []string{program, filepath.Dir(program)} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		fspermtest.SetAccessListAsIs(t, path, "D:P")
		t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })
	}
	fspermtest.LockOut(t, paths.DataDir)
}

// serveUntilReady is the part of a process that runs serve until it listens.
// It trusts the folders above the one that trustVar names.
const (
	serveUntilReady = "serve until ready"
	trustVar        = "LOADLINE_TEST_TRUST"
)

func init() {
	parts[serveUntilReady] = func() int {
		paths, err := config.DefaultPaths()
		if err != nil {
			return tell(err)
		}
		listened, err := serveUntilListening(context.Background(), cli.ServeOptions{
			Paths: paths, Home: paths.DataDir, Platform: config.Platform{TrustFrom: os.Getenv(trustVar)}, NoOpen: true,
		})
		if err != nil || !listened {
			return tell(fmt.Errorf("listened: %t, error: %w", listened, err))
		}
		return 0
	}
}

func tell(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// A hook starts the installed program many times a day. It is not compared with
// itself: here that would fail, as the file cannot be read.
func TestServe_TheInstalledProgramStartsWithoutAComparison(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), filepath.Join(home, "no-claude"))
	filetest.Write(t, filepath.Join(home, "config.json"), []byte(contents))
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	daemontest.PutOldHistory(t, paths)
	daemontest.InstallThis(t, paths)
	program := filepath.FromSlash(selfinstall.Path(paths.DataDir))
	fspermtest.Unreadable(t, program)
	cmd := exec.CommandContext(t.Context(), program) //nolint:gosec // G204: a copy of this test binary
	cmd.Env = append(append(os.Environ(), exetest.As(t, serveUntilReady)...), fmt.Sprintf("%s=%s", trustVar, cli.SealedPlatform.TrustFrom))

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("the installed program's serve: %v\n%s", err, out)
	}
	if !store.SchemaStays(t.Context(), paths.DBFile) {
		t.Error("the installed program left the history as it was")
	}
}
