package fspath_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestFollow_TellsWhatAPathLeadsTo(t *testing.T) {
	for _, tt := range []struct {
		name string
		// lead makes path lead to one of the two.
		lead   func(t *testing.T, path, folder, file string)
		toFile bool
	}{
		{name: "a link to a folder", lead: func(t *testing.T, path, folder, _ string) {
			t.Helper()
			fspermtest.LinkFolder(t, path, folder)
		}},
		{name: "a link to a link", lead: func(t *testing.T, path, folder, _ string) {
			t.Helper()
			fspermtest.LinkFolder(t, path+"-2", folder)
			fspermtest.LinkFolder(t, path, path+"-2")
		}},
		{name: "a link to a file", toFile: true, lead: func(t *testing.T, path, _, file string) {
			t.Helper()
			fspermtest.Symlink(t, path, file)
		}},
		{name: "a second name of a file", toFile: true, lead: func(t *testing.T, path, _, file string) {
			t.Helper()
			if err := os.Link(file, path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			path, folder, file := filepath.Join(top, "path"), filepath.Join(top, "folder"), filepath.Join(top, "file")
			if err := errors.Join(os.Mkdir(folder, 0o700), os.WriteFile(file, nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			tt.lead(t, path, folder, file)
			target := folder
			if tt.toFile {
				target = file
			}
			want, err := fspath.Inspect(target)
			if err != nil {
				t.Fatal(err)
			}

			for _, from := range []string{path, target} {
				if got, err := fspath.Follow(from); err != nil || got != want {
					t.Errorf("Follow(%s) = %+v, %v; want %+v", from, got, err, want)
				}
			}
		})
	}
}

func TestFollow_FailsWhereAPathLeadsNowhere(t *testing.T) {
	top := t.TempDir()
	gone, broken, other := filepath.Join(top, "gone"), filepath.Join(top, "broken"), filepath.Join(top, "other")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkFolder(t, broken, gone)
	fspermtest.LinkFolder(t, other, broken)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{gone, broken} {
		if got, err := fspath.Follow(path); !errors.Is(err, fs.ErrNotExist) || got != (fspath.Entry{}) {
			t.Errorf("Follow(%s) = %+v, %v; want fs.ErrNotExist", path, got, err)
		}
	}

	if err := os.Rename(other, gone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(gone) })
	if got, err := fspath.Follow(broken); err == nil || errors.Is(err, fs.ErrNotExist) || got != (fspath.Entry{}) {
		t.Errorf("Follow of a link in a circle = %+v, %v; want another error than fs.ErrNotExist", got, err)
	}
}
