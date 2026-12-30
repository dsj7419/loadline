package accountsetup

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

func TestClassify(t *testing.T) {
	inFolder := func(name string, change func(t *testing.T, path string)) func(t *testing.T, l Layout) string {
		return func(t *testing.T, l Layout) string {
			t.Helper()
			setUp(t, l)
			path := filepath.Join(l.Folder, name)
			filetest.Remove(t, path)
			change(t, path)
			return l.Folder
		}
	}
	for _, tt := range []struct {
		name string
		// make returns the folder that is classified.
		make func(t *testing.T, l Layout) string
		want Sharing
	}{
		{"the main account's folder", func(_ *testing.T, l Layout) string { return l.Main }, SharingMain},
		{"the main account's folder, not there yet", func(t *testing.T, l Layout) string {
			t.Helper()
			moveTo(t, l.Main, filepath.Join(l.Home, "kept"))
			return l.Main
		}, SharingMain},
		{"a link to the main account's folder", func(t *testing.T, l Layout) string {
			t.Helper()
			linkAt(t, l.Folder, l.Main)
			return l.Folder
		}, SharingMain},
		{"an account that is set up", func(t *testing.T, l Layout) string {
			t.Helper()
			setUp(t, l)
			useAccount(t, l)
			return l.Folder
		}, SharingShared},
		{"an account that is set up, by another name of the home directory", func(t *testing.T, l Layout) string {
			t.Helper()
			setUp(t, l)
			alias := filepath.Join(filepath.Dir(l.Home), "alias")
			linkAt(t, alias, l.Home)
			return filepath.Join(alias, filepath.Base(l.Folder))
		}, SharingShared},
		{"a link missing", inFolder("skills", func(*testing.T, string) {}), SharingIncomplete},
		{"a folder of its own where a link was", inFolder("file-history", func(t *testing.T, path string) { t.Helper(); folderAt(t, path) }), SharingIncomplete},
		{"a history of its own", inFolder(historyFile, func(t *testing.T, path string) { t.Helper(); fileAt(t, path, "mine") }), SharingIncomplete},
		{"a CLAUDE.md of its own", inFolder(memoryFile, func(t *testing.T, path string) { t.Helper(); fileAt(t, path, "mine") }), SharingIncomplete},
		{"a link that leads nowhere", func(t *testing.T, l Layout) string {
			t.Helper()
			setUp(t, l)
			moveTo(t, filepath.Join(l.Main, "skills"), filepath.Join(l.Home, "skills"))
			return l.Folder
		}, SharingIncomplete},
		{"one link and nothing else", func(t *testing.T, l Layout) string {
			t.Helper()
			useAccount(t, l)
			linkAt(t, filepath.Join(l.Folder, "agents"), filepath.Join(l.Main, "agents"))
			return l.Folder
		}, SharingIncomplete},
		{"an account that shares nothing", func(t *testing.T, l Layout) string {
			t.Helper()
			useAccount(t, l)
			folderAt(t, filepath.Join(l.Folder, "skills"))
			fileAt(t, filepath.Join(l.Folder, historyFile), "mine")
			fileAt(t, filepath.Join(l.Folder, memoryFile), "mine")
			return l.Folder
		}, SharingOwnFiles},
		{"an empty folder", func(t *testing.T, l Layout) string { t.Helper(); folderAt(t, l.Folder); return l.Folder }, SharingOwnFiles},
		{"no folder", func(_ *testing.T, l Layout) string { return l.Folder }, SharingMissing},
		{"a file", func(t *testing.T, l Layout) string { t.Helper(); fileAt(t, l.Folder, "mine"); return l.Folder }, SharingMissing},
		{"a link that leads nowhere as the folder", func(t *testing.T, l Layout) string {
			t.Helper()
			deadLinkAt(t, l.Folder, filepath.Join(l.Home, "gone"))
			return l.Folder
		}, SharingMissing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newHome(t)
			folder := tt.make(t, l)
			before := filetest.Tree(t, l.Home)

			if got := Classify(l.Home, folder, OSFS{}); got != tt.want {
				t.Errorf("Classify = %d; want %d", got, tt.want)
			}
			filetest.WantTree(t, l.Home, before)
		})
	}
}

// Before claude ran for the first time there is no folder to compare, and the
// path alone tells that it is the main account's.
func TestClassify_TheMainFolderByAnotherLetterCase(t *testing.T) {
	skiptest.OnlyOn(t, "windows", "elsewhere Loadline takes two letter cases for two folders")
	l := layoutIn(t.TempDir())
	if got := Classify(l.Home, strings.ToUpper(l.Main), OSFS{}); got != SharingMain {
		t.Errorf("Classify = %d; want SharingMain, %d", got, SharingMain)
	}
}

// What cannot be looked at is not known to be shared, and is there all the
// same.
func TestClassify_WhatCannotBeRead(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	f.change(filepath.Join(l.Folder, "skills"), func(e *fakeEntry) { e.followErr = fs.ErrPermission })
	if got := Classify(l.Home, l.Folder, f); got != SharingIncomplete {
		t.Errorf("with a link that cannot be followed, Classify = %d; want SharingIncomplete, %d", got, SharingIncomplete)
	}

	f, l = fakeHome(t)
	f.folder(l.Folder)
	f.change(l.Folder, func(e *fakeEntry) { e.followErr = os.ErrPermission })
	if got := Classify(l.Home, l.Folder, f); got != SharingUnknown {
		t.Errorf("with a folder that cannot be looked at, Classify = %d; want SharingUnknown, %d", got, SharingUnknown)
	}
}
