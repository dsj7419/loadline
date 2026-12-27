package fspermtest

import "testing"

// LinkFolder makes link a directory link to the folder target, which has to be
// there already: on Windows a junction, which any user may make in a folder
// they can create folders in. The link is removed when the test ends.
func LinkFolder(tb testing.TB, link, target string) {
	tb.Helper()
	Junction(tb, link, target)
}
