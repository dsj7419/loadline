package jsonedit

import "testing"

// PrivateMode exposes the mode Apply gives files and backups, whose bits the
// Windows tests cannot observe on disk.
var PrivateMode = privateMode

// SetBeforeRecheck runs f, for the rest of the test, just before Apply reads
// the file one last time ahead of replacing it.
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
