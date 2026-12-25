package fspermtest

import (
	"os"
	"os/exec"
	"testing"
)

// Junction makes link a directory junction to target, as any user may in a
// folder they can create directories in, and takes it away when the test ends.
// If Windows refuses, the test is skipped, except in CI, whose log does not
// show skips: there it fails, so that no check is lost without a word.
func Junction(tb testing.TB, link, target string) {
	tb.Helper()
	//nolint:gosec // G204: the paths are the test's own temporary folders
	if out, err := exec.CommandContext(tb.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		if os.Getenv("CI") == "true" {
			tb.Fatalf("mklink /J: %v %s", err, out)
		}
		tb.Skipf("mklink /J: %v %s", err, out)
	}
	tb.Cleanup(func() { _ = os.Remove(link) })
}
