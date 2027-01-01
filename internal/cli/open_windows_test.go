package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/selfinstall"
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
