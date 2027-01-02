package fspath_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/pathtest"
)

func TestRemoveFolder_RemovesOnlyTheEmptyFolderThatWasLookedAt(t *testing.T) {
	for name, tt := range map[string]struct {
		meanwhile func(t *testing.T, path string)
		missing   bool // as the error says
		stays     bool
		removed   bool
	}{
		"the same folder": {removed: true},
		"another folder in its place": {meanwhile: func(t *testing.T, path string) {
			t.Helper()
			// A file system can give a new folder the ID of one that has gone.
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, missing: true, stays: true},
		"gone": {meanwhile: func(t *testing.T, path string) {
			t.Helper()
			filetest.Remove(t, path)
		}, missing: true},
		"no longer empty": {meanwhile: func(t *testing.T, path string) {
			t.Helper()
			filetest.Write(t, filepath.Join(path, "token"), []byte("x"))
		}, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			judged := pathtest.FolderID(t, path)
			if tt.meanwhile != nil {
				tt.meanwhile(t, path)
			}

			err := fspath.RemoveFolder(path, judged)

			if (err == nil) != tt.removed || errors.Is(err, fs.ErrNotExist) != tt.missing {
				t.Errorf("RemoveFolder = %v; want it removed: %t, or said to be missing: %t", err, tt.removed, tt.missing)
			}
			if there, err := fspath.Exists(path); err != nil || there != tt.stays {
				t.Errorf("afterwards %s is there: %t, %v; want %t", path, there, err, tt.stays)
			}
		})
	}
}
