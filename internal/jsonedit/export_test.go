package jsonedit

import "testing"

// PrivateMode exposes the mode Apply gives files and backups, whose bits the
// Windows tests cannot observe on disk.
var PrivateMode = privateMode

// SetBeforeRecheck runs f, for the rest of the test, before each of Apply's
// tries to replace the file, just before it reads the file again.
func SetBeforeRecheck(t *testing.T, f func()) {
	t.Helper()

	previous := testHookBeforeRecheck
	testHookBeforeRecheck = f
	t.Cleanup(func() { testHookBeforeRecheck = previous })
}

// SetFinalPath replaces, for the rest of the test, how Apply asks the system
// where a file is, so a test can make it fail to say.
func SetFinalPath(t *testing.T, f func(path string) (string, error)) {
	t.Helper()

	previous := finalPath
	finalPath = f
	t.Cleanup(func() { finalPath = previous })
}

// SetRename replaces, for the rest of the test, the rename that puts the new
// file in place, so a test can make it fail.
func SetRename(t *testing.T, f func(from, to string) error) {
	t.Helper()

	previous := rename
	rename = f
	t.Cleanup(func() { rename = previous })
}
