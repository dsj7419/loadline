package fsperm

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// When the folders that really hold the data directory cannot be found, as
// on a file system that cannot say where a path leads, install and the
// server refuse it, and say what to do.
func TestMovableAncestor_SaysWhatToDoWhenThePathCannotBeResolved(t *testing.T) {
	previous := resolve
	resolve = func(string) (string, error) { return "", errors.New("the file system cannot say") }
	t.Cleanup(func() { resolve = previous })
	top := t.TempDir()

	_, err := MovableAncestor(filepath.Join(top, "loadline"), top)

	if err == nil || !strings.Contains(err.Error(), "the file system cannot say") ||
		!strings.HasSuffix(err.Error(), "set LOADLINE_HOME to a folder in your user profile") {
		t.Errorf("MovableAncestor = %v; want the reason and the advice", err)
	}
}

// A folder above the data directory that is not there yet is passed over, on
// every system: fs.ErrNotExist means "not made yet", and Loadline creates the
// folders it will use private. Only a folder that exists but cannot be looked
// at is refused.
func TestMovableAncestor_StillPassesOverAFolderNotMadeYet(t *testing.T) {
	top := t.TempDir()
	if err := Private(top); err != nil {
		t.Fatal(err)
	}

	got, err := MovableAncestor(filepath.Join(top, "notyet", "loadline"), top)

	if err != nil || got.Problem != "" {
		t.Errorf("MovableAncestor = %+v, %v; want it passed over a folder not made yet", got, err)
	}
}
