//go:build !windows

package fspermtest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// LockOut keeps the user out of dir, a folder the test created, until the test
// ends, as the function of this name for Windows does. It skips the test,
// except in CI, for root, whom no mode keeps out.
func LockOut(tb testing.TB, dir string) {
	tb.Helper()
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(tb, "no mode keeps root out")
	}
	if err := os.Chmod(dir, 0); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a folder needs the execute bit
			tb.Error(err)
		}
	})
}

// Hide keeps the user from looking at folder, which the test created in a folder
// of its own, until the test ends, and returns how os.Stat fails there.
func Hide(tb testing.TB, folder string) error {
	tb.Helper()
	LockOut(tb, filepath.Dir(folder))
	_, err := os.Stat(folder)
	return err
}
