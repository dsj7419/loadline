package fileedit

import (
	"context"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/vartest"
)

// PrivateMode exposes the mode Apply gives files and backups, whose bits the
// Windows tests cannot observe on disk.
var PrivateMode = privateMode

// SetBeforeRecheck runs f, for the rest of the test, before each of Apply's
// tries to replace the file, just before it reads the file again.
func SetBeforeRecheck(t *testing.T, f func()) {
	t.Helper()
	vartest.Set(t, &testHookBeforeRecheck, f)
}

// Apply edits the file at path, which held original, or was missing where that is
// nil.
func Apply(ctx context.Context, path string, original, out []byte, now time.Time) (string, error) {
	return File{Path: path, Content: original, place: placeOf(path)}.Apply(ctx, out, now)
}

// SetPlace replaces, for the rest of the test, where a file's path is said to lead.
func SetPlace(t *testing.T, f func(path string) string) {
	t.Helper()
	vartest.Set(t, &placeOf, f)
}

// SetFinalPath replaces, for the rest of the test, how Apply asks the system
// where a file is, so a test can make it fail to say.
func SetFinalPath(t *testing.T, f func(path string) (string, error)) {
	t.Helper()
	vartest.Set(t, &finalPath, f)
}

// SetRename replaces, for the rest of the test, the rename that puts the new
// file in place, so a test can make it fail.
func SetRename(t *testing.T, f func(from, to string) error) {
	t.Helper()
	vartest.Set(t, &rename, f)
}
