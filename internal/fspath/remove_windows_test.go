package fspath_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// deletable are what DeleteOpened deletes, each made at path, in an empty folder.
var deletable = map[string]func(t *testing.T, path string){
	"a folder": func(t *testing.T, path string) {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	},
	"a link": func(t *testing.T, path string) {
		t.Helper()
		target := filepath.Join(filepath.Dir(path), "shared")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		filetest.Write(t, filepath.Join(target, "notes.txt"), []byte("x"))
		fspermtest.Junction(t, path, target)
	},
	"one name of a file": func(t *testing.T, path string) {
		t.Helper()
		file := filepath.Join(filepath.Dir(path), "history.jsonl")
		filetest.Write(t, file, []byte("x"))
		if err := os.Link(file, path); err != nil {
			t.Fatal(err)
		}
	},
}

// deletions are the ways to delete, by whether each is the older one.
var deletions = map[string]bool{"the newer way": false, "the older way": true}

// toDelete makes what put does in an empty folder, and has it deleted by the older
// way if older says so.
func toDelete(t *testing.T, put func(t *testing.T, path string), older bool) (path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "skills")
	put(t, path)
	if older {
		refused := fspath.RefuseTheNewerDeletion(t)
		t.Cleanup(func() {
			if *refused == 0 {
				t.Error("the newer way was never tried, so the test proves nothing")
			}
		})
	}
	return path
}

// deleteAt opens path itself and has that deleted.
func deleteAt(t *testing.T, path string) error {
	t.Helper()
	handle, err := fspath.OpenItself(path, windows.DELETE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	return fspath.DeleteOpened(handle)
}

func TestDeleteOpened_WhileAnotherProgramHasItOpen(t *testing.T) {
	for what, put := range deletable {
		for way, older := range deletions {
			t.Run(what+", "+way, func(t *testing.T) {
				path := toDelete(t, put, older)
				top := filepath.Dir(path)
				want := filetest.Tree(t, top)
				delete(want, filepath.Base(path))
				other, err := fspath.OpenItself(path, windows.FILE_READ_ATTRIBUTES)
				if err != nil {
					t.Fatal(err)
				}

				err = deleteAt(t, path)
				whileOpen := slices.Contains(filetest.Names(t, top), filepath.Base(path))
				_ = windows.CloseHandle(other)

				if err != nil || whileOpen != older {
					t.Errorf("DeleteOpened = %v, and the name was there until the other program let go: %t; want nil, and %t", err, whileOpen, older)
				}
				filetest.WantTree(t, top, want)
			})
		}
	}
}

func TestDeleteOpened_OfWhatIsReadOnly(t *testing.T) {
	for what, put := range deletable {
		for way, older := range deletions {
			t.Run(what+", "+way, func(t *testing.T) {
				path := toDelete(t, put, older)
				name, err := windows.UTF16PtrFromString(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_READONLY); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_NORMAL) })
				want := filetest.Tree(t, filepath.Dir(path))
				if !older {
					delete(want, filepath.Base(path))
				}

				if err := deleteAt(t, path); errors.Is(err, windows.ERROR_ACCESS_DENIED) != older || !older && err != nil {
					t.Errorf("DeleteOpened = %v; want ERROR_ACCESS_DENIED: %t", err, older)
				}

				filetest.WantTree(t, filepath.Dir(path), want)
			})
		}
	}
}

func TestDeleteOpened_KeepsAFolderThatHoldsAnything(t *testing.T) {
	for way, older := range deletions {
		t.Run(way, func(t *testing.T) {
			path := toDelete(t, deletable["a folder"], older)
			filetest.Write(t, filepath.Join(path, "notes.txt"), []byte("x"))
			want := filetest.Tree(t, path)

			if err := deleteAt(t, path); !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
				t.Errorf("DeleteOpened = %v; want ERROR_DIR_NOT_EMPTY", err)
			}

			filetest.WantTree(t, path, want)
		})
	}
}
