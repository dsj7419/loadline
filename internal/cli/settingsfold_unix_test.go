//go:build !windows

package cli

import (
	"os"
	"testing"
)

// linkDir makes link a symbolic link to the folder target, the Unix stand-in
// for a Windows junction: one folder reached under a second name.
func linkDir(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// linkFile makes link a symbolic link to the file target.
func linkFile(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
