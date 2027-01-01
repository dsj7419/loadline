//go:build !windows

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
)

// movableFolder returns a folder that group and others may write to
// without the sticky bit, and so rename what it holds.
func movableFolder(t *testing.T) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o777); err != nil {
		t.Fatal(err)
	}
	return folder
}
