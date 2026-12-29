package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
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

// failsAt is read, but for the folder at path, where it fails with err.
func failsAt[T any](read func(string) (T, error), path string, err error) func(string) (T, error) {
	return func(asked string) (T, error) {
		if samePath(asked, path) {
			var none T
			return none, err
		}
		return read(asked)
	}
}

// Whoever owns a folder may move it, so one whose owner cannot be read is
// refused. Only a refused read is something that the owner can change.
func TestMovableAncestor_SaysWhyItCannotTellWhoOwnsAFolder(t *testing.T) {
	const cannotTell = ", so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own"
	for _, tt := range []struct {
		cause  error
		advice string
	}{
		{fs.ErrPermission, ", or have that folder's owner let you read its permissions"},
		{errors.New("the disk is gone"), ""},
	} {
		top := t.TempDir()
		if err := Private(top); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(top, "tools", "inner", "loadline")
		if err := MkdirAll(dir); err != nil {
			t.Fatal(err)
		}
		for folder, which := range map[string]string{
			dir:                             "the data directory",
			filepath.Dir(dir):               "above the data directory",
			filepath.Dir(filepath.Dir(dir)): "above the data directory",
		} {
			t.Run(tt.cause.Error()+", "+filepath.Base(folder), func(t *testing.T) {
				previous := ownerOf
				ownerOf = failsAt(previous, folder, fmt.Errorf("read it: %w", tt.cause))
				t.Cleanup(func() { ownerOf = previous })

				got, err := MovableAncestor(dir, top)

				want := "the owner of " + folder + ", " + which + ", cannot be read (" + tt.cause.Error() + ")" + cannotTell + tt.advice
				if got != (Movable{}) || err == nil || err.Error() != want || !errors.Is(err, tt.cause) {
					t.Errorf("MovableAncestor = %+v, %v;\nwant the error %s", got, err, want)
				}
			})
		}
	}
}

// The right that lets Windows give a folder's owner gives its access list too,
// so no folder at hand gives only the first.
func TestByList_SaysWhenItCannotReadWhoMayMoveAFolder(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "tools")
	refused := fmt.Errorf("read the access list of %s: %w", folder, fs.ErrPermission)

	got, err := byList(folder, func(string) (string, error) { return "", refused })

	want := "the permissions of " + folder + ", above the data directory, cannot be read (permission denied), " +
		"so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own, " +
		"or have that folder's owner let you read its permissions"
	if got != (Movable{}) || err == nil || err.Error() != want || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("byList = %+v, %v;\nwant the error %s", got, err, want)
	}
}
