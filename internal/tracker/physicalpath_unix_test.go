//go:build !windows

package tracker_test

import (
	"os"
	"path/filepath"
	"testing"
)

var links = []link{{name: "symbolic link", to: symlinkTo}}

func symlinkTo(t *testing.T, folder, top string) string {
	t.Helper()
	path := filepath.Join(top, "shortcut")
	if err := os.Symlink(folder, path); err != nil {
		t.Fatal(err)
	}
	return path
}
