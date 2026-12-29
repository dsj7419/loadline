//go:build !windows

package config_test

import (
	"os"
	"path/filepath"
	"testing"
)

// hideFolder keeps the user from looking at folder until the test ends.
func hideFolder(t *testing.T, folder string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root may look at every folder")
	}
	holder := filepath.Dir(folder)
	if err := os.Chmod(holder, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(holder, 0o700) })
}
