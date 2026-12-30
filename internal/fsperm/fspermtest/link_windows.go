package fspermtest

import "testing"

// LinkFolder makes link a directory link to the folder target, which has to be
// there already: on Windows a junction, which any user may make in a folder
// they can create folders in. The link is removed when the test ends.
func LinkFolder(tb testing.TB, link, target string) {
	tb.Helper()
	Junction(tb, link, target)
}

// LinkAway makes link a directory link to a place that cannot be looked at: on
// Windows a folder on a drive that is not there, which the system reports as not
// found. The link is removed when the test ends.
func LinkAway(tb testing.TB, link string) {
	tb.Helper()
	JunctionHolding(tb, link, `\??\`+AwayDrive(tb)+"accounts")
}
