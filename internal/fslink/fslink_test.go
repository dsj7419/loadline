package fslink

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// symlink makes link a symbolic link to target. Where the user may make
// none, as on Windows without the privilege, the test is skipped, except in
// CI (which sets CI=true), whose runners may make them: a skip there would
// pass unseen.
func symlink(t *testing.T, target, link string) {
	t.Helper()

	err := os.Symlink(target, link)
	switch {
	case err == nil:
	case os.Getenv("CI") == "true":
		t.Fatalf("cannot create symlinks in CI: %v", err)
	default:
		t.Skipf("cannot create symlinks here, as Windows lets only an administrator or a developer: %v", err)
	}
}

// mustLinkDir makes link lead to the folder target, or ends the test.
func mustLinkDir(t *testing.T, link, target string) {
	t.Helper()
	if err := LinkDir(link, target); err != nil {
		t.Fatalf("LinkDir(%s, %s): %v", link, target, err)
	}
}

// folderAt makes path a folder that holds a file and a folder with a file.
func folderAt(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "harbor-api"), 0o700); err != nil {
		t.Fatal(err)
	}
	fileAt(t, filepath.Join(path, "notes.md"))
	fileAt(t, filepath.Join(path, "harbor-api", "history.jsonl"))
}

// fileAt makes path a file that holds its own name.
func fileAt(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// emptyFolderAt makes path an empty folder.
func emptyFolderAt(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// removeAt takes path, a link or an empty folder, away by its name.
func removeAt(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// tree describes everything in top, no link followed: what each path is, and
// what a file holds or where a link leads.
func tree(t *testing.T, top string) map[string]string {
	t.Helper()
	found := map[string]string{}
	files := os.DirFS(top)
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path := filepath.Join(top, filepath.FromSlash(name))
		switch {
		case entry.IsDir():
			found[path] = "a folder"
		case entry.Type().IsRegular():
			data, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			found[path] = "a file that holds " + string(data)
		default:
			target, err := fs.ReadLink(files, name)
			if err != nil {
				return err
			}
			found[path] = "a link to " + target
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// wantTree checks that top holds what want, an earlier tree of it, says.
func wantTree(t *testing.T, top string, want map[string]string) {
	t.Helper()
	if got := tree(t, top); !maps.Equal(got, want) {
		t.Errorf("%s now holds\n%v\nwant\n%v", top, got, want)
	}
}

// afterTheLook runs swap once path has been inspected, and before anything is
// done about what it was found to be.
func afterTheLook(t *testing.T, path string, swap func()) {
	t.Helper()
	previous := inspect
	inspect = func(p string) (fsperm.Entry, error) {
		entry, err := previous(p)
		if p == path {
			swap()
		}
		return entry, err
	}
	t.Cleanup(func() { inspect = previous })
}

func TestLinkDir_WritesLandInTheTarget(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)

	mustLinkDir(t, link, target)

	fileAt(t, filepath.Join(link, "written.md"))
	if got, err := os.ReadFile(filepath.Join(target, "written.md")); err != nil || string(got) != "written.md" {
		t.Errorf("written through the link, the target holds %q, %v; want the file", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(link, "harbor-api", "history.jsonl")); err != nil || string(got) != "history.jsonl" {
		t.Errorf("read through the link: %q, %v; want the target's file", got, err)
	}
}

// Whatever has the link's name already stays as it is, a link that leads
// somewhere else included, even when it leads nowhere any more.
func TestLinkDir_RefusesAnExistingPath(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T, top, path string)
	}{
		{"a file", func(t *testing.T, _, path string) { t.Helper(); fileAt(t, path) }},
		{"an empty folder", func(t *testing.T, _, path string) { t.Helper(); emptyFolderAt(t, path) }},
		{"a folder with files", func(t *testing.T, _, path string) { t.Helper(); folderAt(t, path) }},
		{"a link to another folder", func(t *testing.T, top, path string) {
			t.Helper()
			folderAt(t, filepath.Join(top, "other"))
			mustLinkDir(t, path, filepath.Join(top, "other"))
		}},
		{"a link that leads nowhere", func(t *testing.T, top, path string) {
			t.Helper()
			emptyFolderAt(t, filepath.Join(top, "gone"))
			mustLinkDir(t, path, filepath.Join(top, "gone"))
			removeAt(t, filepath.Join(top, "gone"))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)
			tt.make(t, top, link)
			before := tree(t, top)

			if err := LinkDir(link, target); !errors.Is(err, fs.ErrExist) {
				t.Errorf("LinkDir = %v; want fs.ErrExist", err)
			}
			wantTree(t, top, before)
		})
	}
}

func TestLinkDir_RefusesATargetThatIsNoFolder(t *testing.T) {
	top := t.TempDir()
	file := filepath.Join(top, "notes.md")
	fileAt(t, file)
	before := tree(t, top)

	if err := LinkDir(filepath.Join(top, "skills"), filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LinkDir to a missing folder = %v; want fs.ErrNotExist", err)
	}
	if err := LinkDir(filepath.Join(top, "skills"), file); !errors.Is(err, errNotAFolder) {
		t.Errorf("LinkDir to a file = %v; want errNotAFolder", err)
	}
	wantTree(t, top, before)
}

func TestTarget_OfAJunctionAndASymlink(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make makes link lead to target, a folder in top.
		make func(t *testing.T, link, target string)
	}{
		{"what LinkDir makes", mustLinkDir},
		{"an absolute symbolic link", func(t *testing.T, link, target string) { t.Helper(); symlink(t, target, link) }},
		{"a link that leads nowhere", func(t *testing.T, link, target string) {
			t.Helper()
			mustLinkDir(t, link, target)
			if err := os.RemoveAll(target); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)
			tt.make(t, link, target)

			if got, err := Target(link); err != nil || got != target {
				t.Errorf("Target = %q, %v; want %q", got, err, target)
			}
		})
	}
}

// A relative target counts from the folder that holds the link. A path that
// goes through another link names that folder by another name, above which there
// is another folder with the target's name. Target says where the system
// follows the link to.
func TestTarget_OfARelativeSymlink(t *testing.T) {
	top := t.TempDir()
	holder := filepath.Join(top, "real", "account")
	folderAt(t, holder)
	folderAt(t, filepath.Join(top, "real", "shared"))
	folderAt(t, filepath.Join(top, "shared"))
	symlink(t, filepath.Join("..", "shared"), filepath.Join(holder, "skills"))
	mustLinkDir(t, filepath.Join(top, "alias"), holder)
	symlink(t, holder, filepath.Join(top, "symlink"))

	for _, folder := range []string{holder, filepath.Join(top, "alias"), filepath.Join(top, "symlink")} {
		link := filepath.Join(folder, "skills")
		got, err := Target(link)
		if err != nil || !filepath.IsAbs(got) {
			t.Errorf("Target(%s) = %q, %v; want an absolute path", link, got, err)
			continue
		}
		if !sameFolder(t, got, link) {
			t.Errorf("Target(%s) = %q, which is not where the system follows it to", link, got)
		}
	}
}

// sameFolder reports whether a and b, every link followed, are one folder.
func sameFolder(t *testing.T, a, b string) bool {
	t.Helper()
	first, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(first, second)
}

func TestTarget_RefusesAFolder(t *testing.T) {
	top := t.TempDir()
	folder, file := filepath.Join(top, "skills"), filepath.Join(top, "notes.md")
	folderAt(t, folder)
	fileAt(t, file)

	for _, path := range []string{folder, file} {
		if got, err := Target(path); !errors.Is(err, ErrNotALink) || got != "" {
			t.Errorf("Target(%s) = %q, %v; want ErrNotALink", path, got, err)
		}
	}
	if _, err := Target(filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotALink) {
		t.Errorf("Target of a missing path = %v; want fs.ErrNotExist alone", err)
	}
}

func TestRemoveLink_LeavesTheTarget(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make makes link lead to something in top.
		make func(t *testing.T, top, link string)
	}{
		{"what LinkDir makes", func(t *testing.T, top, link string) {
			t.Helper()
			folderAt(t, filepath.Join(top, "shared"))
			mustLinkDir(t, link, filepath.Join(top, "shared"))
		}},
		{"a symbolic link to a folder", func(t *testing.T, top, link string) {
			t.Helper()
			folderAt(t, filepath.Join(top, "shared"))
			symlink(t, filepath.Join(top, "shared"), link)
		}},
		{"a symbolic link to a file", func(t *testing.T, top, link string) {
			t.Helper()
			fileAt(t, filepath.Join(top, "notes.md"))
			symlink(t, filepath.Join(top, "notes.md"), link)
		}},
		{"a link to a link", func(t *testing.T, top, link string) {
			t.Helper()
			folderAt(t, filepath.Join(top, "shared"))
			mustLinkDir(t, filepath.Join(top, "first"), filepath.Join(top, "shared"))
			mustLinkDir(t, link, filepath.Join(top, "first"))
		}},
		{"a link that leads nowhere", func(t *testing.T, top, link string) {
			t.Helper()
			emptyFolderAt(t, filepath.Join(top, "gone"))
			mustLinkDir(t, link, filepath.Join(top, "gone"))
			removeAt(t, filepath.Join(top, "gone"))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			link := filepath.Join(top, "skills")
			tt.make(t, top, link)
			want := tree(t, top)
			delete(want, link)

			if err := RemoveLink(link); err != nil {
				t.Errorf("RemoveLink = %v", err)
			}
			wantTree(t, top, want)
		})
	}
}

func TestRemoveLink_RefusesARealFolder(t *testing.T) {
	top := t.TempDir()
	empty, full, file := filepath.Join(top, "agents"), filepath.Join(top, "skills"), filepath.Join(top, "history.jsonl")
	emptyFolderAt(t, empty)
	folderAt(t, full)
	fileAt(t, file)
	// A second name of a file is no link to it: each is the file.
	second := filepath.Join(top, "second.jsonl")
	if err := os.Link(file, second); err != nil {
		t.Fatal(err)
	}
	before := tree(t, top)

	for _, path := range []string{empty, full, file, second} {
		if err := RemoveLink(path); !errors.Is(err, ErrNotALink) {
			t.Errorf("RemoveLink(%s) = %v; want ErrNotALink", path, err)
		}
	}
	if err := RemoveLink(filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("RemoveLink of a missing path = %v; want fs.ErrNotExist", err)
	}
	wantTree(t, top, before)
}

// A folder can take a link's name after RemoveLink looked at it. It stays,
// even when it is empty.
func TestRemoveLink_LeavesAFolderThatTookTheLinksPlace(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T, path string)
	}{
		{"an empty folder", emptyFolderAt},
		{"a folder with files", folderAt},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)
			mustLinkDir(t, link, target)
			var swapped map[string]string
			afterTheLook(t, link, func() {
				removeAt(t, link)
				tt.make(t, link)
				swapped = tree(t, top)
			})

			if err := RemoveLink(link); err == nil {
				t.Error("RemoveLink = nil; want an error")
			}
			if swapped == nil {
				t.Fatal("RemoveLink never looked at the path")
			}
			wantTree(t, top, swapped)
		})
	}
}

func TestRemoveName_LeavesTheFileUnderItsOtherName(t *testing.T) {
	top := t.TempDir()
	file, second := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl")
	fileAt(t, file)
	want := tree(t, top)
	if err := HardLink(second, file); err != nil {
		t.Fatal(err)
	}

	if err := RemoveName(second); err != nil {
		t.Errorf("RemoveName = %v", err)
	}
	wantTree(t, top, want)

	// Which name came first makes no difference.
	if err := HardLink(second, file); err != nil {
		t.Fatal(err)
	}
	if err := RemoveName(file); err != nil {
		t.Errorf("RemoveName of the first name = %v", err)
	}
	if got, err := os.ReadFile(second); err != nil || string(got) != "history.jsonl" {
		t.Errorf("the file holds %q, %v; want what it held", got, err)
	}
}

func TestRemoveName_RefusesTheOnlyName(t *testing.T) {
	top := t.TempDir()
	file, empty, full, link := filepath.Join(top, "history.jsonl"), filepath.Join(top, "agents"), filepath.Join(top, "skills"), filepath.Join(top, "link")
	fileAt(t, file)
	emptyFolderAt(t, empty)
	folderAt(t, full)
	mustLinkDir(t, link, full)
	before := tree(t, top)

	for _, path := range []string{file, empty, full, link} {
		if err := RemoveName(path); !errors.Is(err, ErrOnlyName) {
			t.Errorf("RemoveName(%s) = %v; want ErrOnlyName", path, err)
		}
	}
	if err := RemoveName(filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("RemoveName of a missing path = %v; want fs.ErrNotExist", err)
	}
	wantTree(t, top, before)
}

// A link that is followed would cost the file it leads to one of its names.
func TestRemoveName_LeavesTheTargetOfALink(t *testing.T) {
	top := t.TempDir()
	file, link := filepath.Join(top, "history.jsonl"), filepath.Join(top, "link.jsonl")
	fileAt(t, file)
	if err := HardLink(filepath.Join(top, "second.jsonl"), file); err != nil {
		t.Fatal(err)
	}
	symlink(t, file, link)
	before := tree(t, top)

	if err := RemoveName(link); !errors.Is(err, ErrOnlyName) {
		t.Errorf("RemoveName = %v; want ErrOnlyName", err)
	}
	wantTree(t, top, before)
}

func TestHardLink_SameFile(t *testing.T) {
	top := t.TempDir()
	target, link, other := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl"), filepath.Join(top, "other.jsonl")
	fileAt(t, target)
	// Another file that holds the same is not the same file.
	if err := os.WriteFile(other, []byte(filepath.Base(target)), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := HardLink(link, target); err != nil {
		t.Fatalf("HardLink = %v", err)
	}

	if same, err := SameFile(link, target); err != nil || !same {
		t.Errorf("SameFile of a file's two names = %v, %v; want true", same, err)
	}
	if same, err := SameFile(other, target); err != nil || same {
		t.Errorf("SameFile of two files = %v, %v; want false", same, err)
	}
	if err := os.WriteFile(link, []byte("a prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "a prompt" {
		t.Errorf("written under one name, the file holds %q, %v under the other; want the same", got, err)
	}
	if same, err := SameFile(target, filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) || same {
		t.Errorf("SameFile with a missing file = %v, %v; want fs.ErrNotExist", same, err)
	}
}

// SameFile follows no link: a link to a folder is not that folder.
func TestSameFile_OfALinkAndItsTarget(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	mustLinkDir(t, link, target)

	if same, err := SameFile(link, target); err != nil || same {
		t.Errorf("SameFile = %v, %v; want false", same, err)
	}
}

func TestHardLink_RefusesAnExistingPath(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl")
	fileAt(t, target)
	fileAt(t, link)
	before := tree(t, top)

	if err := HardLink(link, target); !errors.Is(err, fs.ErrExist) {
		t.Errorf("HardLink = %v; want fs.ErrExist", err)
	}
	wantTree(t, top, before)
}

// A folder has one name, and a hard link to a link would be a second link on
// some systems and a name of its target on others.
func TestHardLink_RefusesATargetThatIsNoOrdinaryFile(t *testing.T) {
	top := t.TempDir()
	folder, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, folder)
	mustLinkDir(t, link, folder)
	before := tree(t, top)

	for target, want := range map[string]error{folder: errTargetIsAFolder, link: errTargetIsALink} {
		err := HardLink(filepath.Join(top, "second"), target)
		if !errors.Is(err, want) || errors.Is(err, ErrHardLinkUnsupported) {
			t.Errorf("HardLink to %s = %v; want %v", target, err, want)
		}
	}
	if err := HardLink(filepath.Join(top, "second"), filepath.Join(top, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("HardLink to a missing file = %v; want fs.ErrNotExist", err)
	}
	wantTree(t, top, before)
}

func TestHardLink_UnsupportedIsReported(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl")
	fileAt(t, target)
	before := tree(t, top)
	previous := createHardLink
	t.Cleanup(func() { createHardLink = previous })

	for _, refusal := range hardLinkRefusals {
		createHardLink = func(oldname, newname string) error {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: refusal.err}
		}
		err := HardLink(link, target)
		if !errors.Is(err, refusal.err) {
			t.Errorf("HardLink = %v; want it to wrap the system's own %v", err, refusal.err)
		}
		if got := errors.Is(err, ErrHardLinkUnsupported); got != refusal.unsupported {
			t.Errorf("HardLink = %v, which wraps ErrHardLinkUnsupported: %v; want %v", err, got, refusal.unsupported)
		}
		// No symbolic link stands in for the hard link.
		wantTree(t, top, before)
	}
}

// hardLinkRefusal is an error the system gives for a hard link, and whether
// it says that the file system can make none.
type hardLinkRefusal struct {
	err         error
	unsupported bool
}

// A relative path, the empty one too, names whatever the working folder makes
// of it. Here each would name something the call could act on.
func TestEveryCall_RefusesARelativePath(t *testing.T) {
	top := t.TempDir()
	folderAt(t, filepath.Join(top, "shared"))
	fileAt(t, filepath.Join(top, "history.jsonl"))
	mustLinkDir(t, filepath.Join(top, "skills"), filepath.Join(top, "shared"))
	if err := os.Link(filepath.Join(top, "history.jsonl"), filepath.Join(top, "first.jsonl")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(top)
	before := tree(t, top)
	folder, file := filepath.Join(top, "shared"), filepath.Join(top, "history.jsonl")

	for name, call := range map[string]func() error{
		"LinkDir at a relative path":  func() error { return LinkDir("agents", folder) },
		"LinkDir to a relative path":  func() error { return LinkDir(filepath.Join(top, "agents"), "shared") },
		"HardLink at a relative path": func() error { return HardLink("second.jsonl", file) },
		"HardLink to a relative path": func() error { return HardLink(filepath.Join(top, "second.jsonl"), "history.jsonl") },
		"RemoveLink":                  func() error { return RemoveLink("skills") },
		"RemoveName":                  func() error { return RemoveName("history.jsonl") },
		"Target":                      func() error { _, err := Target("skills"); return err },
		"SameFile, the first path":    func() error { _, err := SameFile("history.jsonl", file); return err },
		"SameFile, the second path":   func() error { _, err := SameFile(file, "history.jsonl"); return err },
	} {
		if err := call(); !errors.Is(err, errRelative) {
			t.Errorf("%s = %v; want errRelative", name, err)
		}
	}
	// Windows takes the empty path for the working folder, which is a link here.
	t.Chdir(filepath.Join(top, "skills"))
	if err := RemoveLink(""); !errors.Is(err, errRelative) {
		t.Errorf("RemoveLink of the empty path = %v; want errRelative", err)
	}
	wantTree(t, top, before)
}
