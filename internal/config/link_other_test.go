//go:build !windows

package config_test

import (
	"os"
	"testing"
)

// linkTo makes link lead to the folder target.
func linkTo(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
