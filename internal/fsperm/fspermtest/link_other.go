//go:build !windows

package fspermtest

import "testing"

// LinkFolder makes link a symbolic link to the folder target, the stand-in on
// these systems for a Windows directory junction: one folder reached under a
// second name.
func LinkFolder(tb testing.TB, link, target string) {
	tb.Helper()
	Symlink(tb, link, target)
}
