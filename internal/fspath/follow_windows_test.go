package fspath_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// Windows drops the blank at the end of the path that the system gives for such a
// folder.
func TestFollow_TellsAFolderWhoseNameEndsInABlankFromTheOneBesideIt(t *testing.T) {
	top := t.TempDir()
	beside, blank, link := filepath.Join(top, "acct"), filepath.Join(top, "acct "), filepath.Join(top, "link")
	for _, folder := range []string{beside, `\\?\` + blank} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if err := os.Remove(`\\?\` + blank); err != nil {
			t.Error(err)
		}
	})
	fspermtest.Junction(t, link, `\\?\`+blank)

	got, err := fspath.Follow(link)

	// With a separator after it, the blank is not at the end of the path.
	if want := pathtest.FolderID(t, blank+`\`); err != nil || got.ID != want || want == pathtest.FolderID(t, beside) {
		t.Errorf("Follow = %+v, %v; want %+v, and not the folder beside it", got, err, want)
	}
}

func TestFollow_IsRefusedAFolderThatKeepsTheUserOut(t *testing.T) {
	top := pathtest.PrivateTop(t)
	locked, unlisted, link := filepath.Join(top, "locked"), filepath.Join(top, "unlisted"), filepath.Join(top, "link")
	plainEntry(t, locked, true)
	plainEntry(t, unlisted, true)
	fspermtest.Junction(t, link, locked)
	fspermtest.SetAccessListAsIs(t, locked, "D:P")
	fspermtest.SetAccessListAsIs(t, unlisted, "D:P(A;;"+passOnly+";;;"+fspermtest.UserSID(t)+")")
	t.Cleanup(func() {
		_ = fsperm.PrivateHere(locked)
		_ = fsperm.PrivateHere(unlisted)
	})

	for _, path := range []string{locked, link} {
		if got, err := fspath.Follow(path); !errors.Is(err, fs.ErrPermission) || got != (fspath.Entry{}) {
			t.Errorf("Follow(%s) = %+v, %v; want fs.ErrPermission", path, got, err)
		}
	}
	if got, err := fspath.Follow(unlisted); err != nil || got.ID != pathtest.FolderID(t, unlisted) {
		t.Errorf("Follow of a folder that the user may not list = %+v, %v; want the folder", got, err)
	}
}
