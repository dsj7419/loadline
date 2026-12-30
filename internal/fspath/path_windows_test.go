package fspath_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// A settings file below a home folder linked into a dotfiles repository by a
// junction is where the system opens it. filepath.EvalSymlinks cannot say
// where that is: it fails at the junction, which it takes for neither a
// folder nor a link.
func TestFinalPath_FollowsAJunctionOnTheWay(t *testing.T) {
	dir := t.TempDir()
	dotfiles := filepath.Join(dir, "dotfiles", "home")
	file := filepath.Join(dotfiles, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	filetest.Write(t, file, []byte("x"))
	home := filepath.Join(dir, "home")
	fspermtest.Junction(t, home, dotfiles)
	want, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}

	got, err := fspath.FinalPath(filepath.Join(home, ".claude", "settings.json"))

	if err != nil || got != want {
		t.Errorf("FinalPath = %q, %v; want %q", got, err, want)
	}
}

func TestInspect_TellsAJunctionFromAFolder(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin")
	fspermtest.Junction(t, link, target)
	file := filepath.Join(dir, "token")
	filetest.Write(t, file, []byte("x"))

	for path, want := range map[string]bool{link: true, target: false, file: false} {
		entry, err := fspath.Inspect(path)
		if err != nil || entry.Link != want {
			t.Errorf("Inspect(%s).Link = %v, %v; want %v", path, entry.Link, err, want)
		}
	}
	if _, err := fspath.Inspect(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Inspect of a missing path = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// What a path is, and how many names a file has, is read from what its
// folder's listing lets the user read, so even one whose own list keeps the
// user out is told: a file with a second name, and a junction.
func TestInspect_TellsWhatAPathIsEvenOneThatKeepsTheUserOut(t *testing.T) {
	root := filepath.Join(t.TempDir(), "loadline")
	if err := fsperm.MkdirAll(root); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "token")
	filetest.Write(t, file, []byte("x"))
	created, err := fspath.Inspect(file)
	if err != nil || created.Link || created.Folder || created.Names != 1 {
		t.Errorf("Inspect of a new file = %+v, %v; want a file of one name", created, err)
	}
	if got, err := fspath.Inspect(root); err != nil || !got.Folder || got.Link || got.ID == created.ID {
		t.Errorf("Inspect of a folder = %+v, %v; want a folder, which is not the file %+v", got, err, created)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.Link(file, elsewhere); err != nil {
		skiptest.OutsideCI(t, "cannot make a hard link here: %v", err)
	}
	if got, err := fspath.Inspect(elsewhere); err != nil || got.ID != created.ID {
		t.Errorf("Inspect of the file's second name = %+v, %v; want the file %+v", got, err, created)
	}
	link := filepath.Join(root, "bin")
	fspermtest.Junction(t, link, t.TempDir())
	for _, path := range []string{file, link} {
		fspermtest.SetAccessListAsIs(t, path, "D:P(A;;FA;;;SY)")
		t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })
	}
	if _, err := os.ReadFile(file); err == nil {
		t.Fatalf("%s can still be read, so the test proves nothing", file)
	}

	if got, err := fspath.Inspect(file); err != nil || got.Link || got.Folder || got.Names != 2 || got.ID != created.ID {
		t.Errorf("Inspect of a file with a second name that keeps the user out = %+v, %v; want the file %+v, of two names", got, err, created)
	}
	if got, err := fspath.Inspect(link); err != nil || !got.Link || got.Reparse != fspath.NameSurrogate {
		t.Errorf("Inspect of a junction that keeps the user out = %+v, %v; want a link that stands for another name", got, err)
	}
}

// maker makes path a file, or when folder is set, a folder, of some kind.
type maker func(t *testing.T, path string, folder bool)

func plainEntry(t *testing.T, path string, folder bool) {
	t.Helper()
	if !folder {
		filetest.Write(t, path, []byte("x"))
		return
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// planted makes path a file or folder that holds a reparse point with tag.
func planted(tag uint32) maker {
	return func(t *testing.T, path string, folder bool) {
		t.Helper()
		plainEntry(t, path, folder)
		fspermtest.PlantReparsePoint(t, path, tag)
	}
}

// Inspect reads what kind of reparse point a path is from its tag. Every
// kind but a deduplicated file is a link, which Loadline refuses among its
// own files; only one that stands for another name leads to a path doctor
// can name. A deduplicated file is the ordinary file it was. Deduplication
// makes files alone reparse points, so a folder with its tag is of a kind
// Loadline does not know.
func TestInspect_SortsReparsePointsByKind(t *testing.T) {
	targets := t.TempDir()
	targetFile, targetFolder := filepath.Join(targets, "target.txt"), filepath.Join(targets, "target")
	plainEntry(t, targetFile, false)
	plainEntry(t, targetFolder, true)
	symlinkTo := func(t *testing.T, path string, folder bool) {
		t.Helper()
		target := targetFile
		if folder {
			target = targetFolder
		}
		fspermtest.Symlink(t, path, target)
	}
	// A junction is a folder.
	junctionTo := func(t *testing.T, path string, _ bool) {
		t.Helper()
		fspermtest.Junction(t, path, targetFolder)
	}

	for _, tt := range []struct {
		name                   string
		make                   maker
		filesOnly, foldersOnly bool
		reparse                fspath.ReparseKind
		tag                    uint32
	}{
		{name: "an ordinary one", make: plainEntry, reparse: fspath.NotReparse},
		{name: "a junction", make: junctionTo, foldersOnly: true, reparse: fspath.NameSurrogate, tag: windows.IO_REPARSE_TAG_MOUNT_POINT},
		{name: "a symbolic link", make: symlinkTo, reparse: fspath.NameSurrogate, tag: windows.IO_REPARSE_TAG_SYMLINK},
		{name: "a Linux symbolic link", make: planted(fspermtest.TagLXSymlink), reparse: fspath.NameSurrogate, tag: fspermtest.TagLXSymlink},
		{name: "a third party's link", make: planted(fspermtest.TagThirdPartySurrogate), reparse: fspath.NameSurrogate, tag: fspermtest.TagThirdPartySurrogate},
		{name: "a cloud file", make: planted(fspermtest.TagOneDrive), reparse: fspath.CloudFile, tag: fspermtest.TagOneDrive},
		{name: "a deduplicated file", make: planted(fspermtest.TagDedup), filesOnly: true, reparse: fspath.Deduplicated, tag: fspermtest.TagDedup},
		{name: "a folder with the deduplication tag", make: planted(fspermtest.TagDedup), foldersOnly: true, reparse: fspath.OtherReparse, tag: fspermtest.TagDedup},
		{name: "an app execution alias", make: planted(fspermtest.TagAppExecLink), reparse: fspath.OtherReparse, tag: fspermtest.TagAppExecLink},
		{name: "a third party's reparse point", make: planted(fspermtest.TagThirdParty), reparse: fspath.OtherReparse, tag: fspermtest.TagThirdParty},
	} {
		for _, folder := range []bool{false, true} {
			if (tt.foldersOnly && !folder) || (tt.filesOnly && folder) {
				continue
			}
			// No comma in the name: the junction's path, which holds it, is
			// passed to cmd, which takes a comma for a separator.
			name := tt.name + " as a file"
			if folder {
				name = tt.name + " as a folder"
			}
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "token")
				tt.make(t, path, folder)
				link := tt.reparse != fspath.NotReparse && tt.reparse != fspath.Deduplicated
				surrogate := tt.reparse == fspath.NameSurrogate

				got, err := fspath.Inspect(path)

				if err != nil || got.Reparse != tt.reparse || got.Tag != tt.tag || got.Link != link || got.Folder != folder {
					t.Errorf("Inspect = %+v, %v; want kind %v, tag 0x%08X, link %t, folder %t", got, err, tt.reparse, tt.tag, link, folder)
				}
				if got, err := fspath.IsNameSurrogate(path); err != nil || got != surrogate {
					t.Errorf("IsNameSurrogate = %t, %v; want %t", got, err, surrogate)
				}
			})
		}
	}
}

// testProvider names the cloud service of the sync roots the tests register.
const testProvider = "Example Drive"

// syncRootIn makes a folder in parent and registers it as a sync root of
// testProvider.
func syncRootIn(t *testing.T, parent string) string {
	t.Helper()
	root := filepath.Join(parent, "Cloud")
	plainEntry(t, root, true)
	fspermtest.RegisterSyncRoot(t, root, testProvider)
	return root
}

// Windows says a path is in a sync root by where it is, not by anything the
// cloud service did to it: the root itself, a folder made there that the
// service never turned into a placeholder, and a path not made yet there,
// which would be made in that folder, are all under it. SyncRoot names the
// root and the service.
func TestSyncRoot_AnswersForAFolderTheEngineHasNotConverted(t *testing.T) {
	root := syncRootIn(t, t.TempDir())
	plain := filepath.Join(root, "plain")
	plainEntry(t, plain, true)

	for _, path := range []string{root, plain, filepath.Join(plain, "not", "made", "yet")} {
		got, provider, under, err := fspath.SyncRoot(path)

		if err != nil || !under || provider != testProvider || !fspermtest.SameFolder(t, got, root) {
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want under %s, of %s", path, got, provider, under, err, root, testProvider)
		}
	}
}

// A folder in no sync root is not under one, whatever Windows answers for
// it, which depends on whether the cloud filter serves its volume.
func TestSyncRoot_AnswersNotUnderForAFolderInNoSyncRoot(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{dir, filepath.Join(dir, "not", "made", "yet")} {
		root, provider, under, err := fspath.SyncRoot(path)

		if under || root != "" || provider != "" {
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want not under", path, root, provider, under, err)
		}
	}
}

// Windows answers for where a path really is, each link on the way followed,
// which is where the files of a data directory there would go: a junction
// from outside a sync root into it is under the root, and one from inside it
// out of it is not.
func TestSyncRoot_AnswersForWhereALinkLeads(t *testing.T) {
	base := t.TempDir()
	root := syncRootIn(t, base)
	inside, outside := filepath.Join(root, "plain"), filepath.Join(base, "outside")
	plainEntry(t, inside, true)
	plainEntry(t, outside, true)
	intoRoot, outOfRoot := filepath.Join(base, "into"), filepath.Join(root, "out")
	fspermtest.Junction(t, intoRoot, inside)
	fspermtest.Junction(t, outOfRoot, outside)

	for path, wantUnder := range map[string]bool{
		intoRoot: true, filepath.Join(intoRoot, "loadline"): true,
		outOfRoot: false, filepath.Join(outOfRoot, "loadline"): false,
	} {
		got, provider, under, err := fspath.SyncRoot(path)

		switch {
		case wantUnder && (err != nil || !under || provider != testProvider || !fspermtest.SameFolder(t, got, root)):
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want under %s, of %s", path, got, provider, under, err, root, testProvider)
		case !wantUnder && (under || got != "" || provider != ""):
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want not under", path, got, provider, under, err)
		}
	}
}
