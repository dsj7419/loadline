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

// LinkAway makes link a symbolic link to a place that cannot be looked at. No
// drive goes away here as one does on Windows, so the link leads to itself.
func LinkAway(tb testing.TB, link string) {
	tb.Helper()
	Symlink(tb, link, link)
}
