//go:build !windows

package cli_test

import (
	"os"
	"testing"
)

// linkFolder makes link a symbolic link to target.
func linkFolder(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
