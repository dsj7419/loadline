// Package pathtest gives tests the paths and folders that take fspath or fsperm
// to work out: a directory's real path, a private folder to build in, a folder's
// identity on disk, and the platform's spelling of an absolute path. It is
// kept apart from fspermtest because their own tests import that one, and
// importing either from there would form a cycle.
package pathtest

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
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
		resolved, err = fspath.FinalPath(dir)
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

// PrivateTop returns a temporary folder made private, which the tests take,
// with every folder above it, for one nobody else can move aside, so that
// only what they build below it is judged, and not what the machine's own
// temporary folder passes down.
func PrivateTop(t *testing.T) string {
	t.Helper()
	top := t.TempDir()
	if err := fsperm.Private(top); err != nil {
		t.Fatal(err)
	}
	return top
}

// FolderID is path's identity on disk, which changes when a folder is removed
// and created again but not when its list is put right in place.
func FolderID(t *testing.T, path string) fspath.FileID {
	t.Helper()
	entry, err := fspath.Inspect(path)
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return entry.ID
}

// Rooted puts a path that begins with a slash on drive D: on Windows, where
// it is not absolute without a drive.
func Rooted(path string) string {
	if runtime.GOOS == "windows" {
		return "D:" + path
	}
	return path
}
