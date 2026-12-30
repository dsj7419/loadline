//go:build !windows

package fspermtest

import (
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// IsSharingViolation is false everywhere but Windows, where an open file can
// refuse other opens.
func IsSharingViolation(error) bool { return false }

// Unreadable keeps the test itself from reading the file at path, which its
// folder still lists, until the test ends. It skips the test, except in CI, for
// root, whom no mode keeps out.
func Unreadable(tb testing.TB, path string) {
	tb.Helper()
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(tb, "no mode keeps root out")
	}
	if err := os.Chmod(path, 0o100); err != nil { //nolint:gosec // G302: the program stays one that can be run
		tb.Fatal(err)
	}
}
