//go:build !windows

package fspath_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
)

func TestIsNameSurrogate_TellsASymlinkFromAFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}

	// A symbolic link is the only link here, and it leads to another path.
	for path, want := range map[string]bool{link: true, file: false, dir: false} {
		if got, err := fspath.IsNameSurrogate(path); err != nil || got != want {
			t.Errorf("IsNameSurrogate(%s) = %v, %v; want %v", path, got, err, want)
		}
	}
}

// Only Windows says which folders a cloud service keeps in sync.
func TestSyncRoot_NeverAnswersUnderHere(t *testing.T) {
	root, provider, under, err := fspath.SyncRoot(t.TempDir())

	if under || root != "" || provider != "" || err != nil {
		t.Errorf("SyncRoot = %q, %q, %t, %v; want not under", root, provider, under, err)
	}
}

func TestInspect_TellsWhatAPathIs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(dir, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}

	got, err := fspath.Inspect(file)
	if err != nil || got.Link || got.Folder || got.Names != 2 {
		t.Errorf("Inspect(%s) = %+v, %v; want a file of two names", file, got, err)
	}
	if other, err := fspath.Inspect(filepath.Join(dir, "elsewhere")); err != nil || other.ID != got.ID {
		t.Errorf("Inspect of its second name = %+v, %v; want the same file as %+v", other, err, got)
	}
	if got, err := fspath.Inspect(link); err != nil || !got.Link || got.Reparse != fspath.NameSurrogate {
		t.Errorf("Inspect(%s) = %+v, %v; want a link to another path", link, got, err)
	}
	if folder, err := fspath.Inspect(dir); err != nil || !folder.Folder || folder.Link || folder.Reparse != fspath.NotReparse || folder.ID == got.ID {
		t.Errorf("Inspect(%s) = %+v, %v; want a folder, which is not the file", dir, folder, err)
	}
}
