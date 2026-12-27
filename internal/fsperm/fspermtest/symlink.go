package fspermtest

import (
	"os"
	"runtime"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// Symlink makes link a symbolic link to target, a file or a folder. Windows
// lets only an administrator or a developer make one, so there the test is
// skipped for anyone else, but not in CI, where a skip would pass unseen.
func Symlink(tb testing.TB, link, target string) {
	tb.Helper()
	err := os.Symlink(target, link)
	switch {
	case err == nil:
	case runtime.GOOS == "windows":
		skiptest.OutsideCI(tb, "cannot create symlinks here, as Windows lets only an administrator or a developer: %v", err)
	default:
		tb.Fatal(err)
	}
}
