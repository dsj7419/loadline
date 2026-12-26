// Package pathtest resolves a directory to its real path for tests that build
// an expected path or message from it. It wraps filepath.EvalSymlinks and
// fsperm.FinalPath, so it imports fsperm; it is kept apart from fspermtest for
// that reason, as fsperm's own tests import fspermtest and importing fsperm
// from there would form a cycle.
package pathtest

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// RealDir returns dir resolved to its real path, the way code that acts on a
// file resolves the path it is given: EvalSymlinks, which expands a short 8.3
// name and follows a symlink, and the system's own answer (FinalPath) where
// EvalSymlinks cannot, as above a junction. A test that builds an expected
// path or message from a directory has to start from that spelling, since a
// CI runner's temporary folder has a second one (a short 8.3 name, or /var
// beside /private/var) that the directory as handed out does not resolve.
func RealDir(tb testing.TB, dir string) string {
	tb.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved, err = fsperm.FinalPath(dir)
	}
	if err != nil {
		tb.Fatalf("resolve %s: %v", dir, err)
	}
	return resolved
}

// RealTempDir returns a new temporary directory whose path is already the real
// one, as RealDir resolves it. It is cleaned up as the directory from TempDir
// is.
func RealTempDir(tb testing.TB) string {
	tb.Helper()
	return RealDir(tb, tb.TempDir())
}
