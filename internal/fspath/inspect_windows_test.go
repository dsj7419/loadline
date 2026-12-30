package fspath_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// passOnly lets its trustee pass through a folder and look at the folder
// itself, but not list what it holds.
const passOnly = "0x1200a0"

// inAFolderTheUserMayNotList makes path with plant, in a folder of the
// user's, tells what it is, and then stores the list sddl on path itself and
// one on the folder that lets the user pass through it alone. Neither list
// gives the right to read the attributes of path then. Both folders can be
// removed again when the test ends.
func inAFolderTheUserMayNotList(t *testing.T, name, sddl string, plant func(path string)) (path string, was fspath.Entry) {
	t.Helper()
	holder := filepath.Join(pathtest.PrivateTop(t), "holder")
	if err := fsperm.MkdirAll(holder); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(holder, name)
	plant(path)
	was, err := fspath.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessListOfItself(t, path, sddl)
	fspermtest.SetAccessListAsIs(t, holder, "D:P(A;;"+passOnly+";;;"+fspermtest.UserSID(t)+")")
	t.Cleanup(func() {
		_ = fsperm.PrivateHere(holder)
		_ = fsperm.PrivateHere(path)
	})
	if _, err := os.Lstat(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("Lstat(%s) = %v, want it refused, or the test proves nothing", path, err)
	}
	return path, was
}

// A path in a folder the user may pass through but not list, whose own list
// gives them nothing, does not let them read its attributes, and Inspect is
// refused. Its owner may still read its permissions, and that is enough to
// tell what it is: a folder, a file and how many names it has, or a link.
func TestInspectAsOwner_TellsWhatAPathIsThatNoListLetsTheUserLookAt(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, path string){
		"a folder": func(t *testing.T, path string) {
			t.Helper()
			plainEntry(t, path, true)
		},
		"a file": func(t *testing.T, path string) {
			t.Helper()
			plainEntry(t, path, false)
		},
		"a file with two names": func(t *testing.T, path string) {
			t.Helper()
			plainEntry(t, path, false)
			if err := os.Link(path, path+"-2"); err != nil {
				skiptest.OutsideCI(t, "cannot make a hard link here: %v", err)
			}
		},
		"a junction": func(t *testing.T, path string) {
			t.Helper()
			fspermtest.Junction(t, path, t.TempDir())
		},
		"a cloud file": func(t *testing.T, path string) {
			t.Helper()
			planted(fspermtest.TagOneDrive)(t, path, false)
		},
		"a deduplicated file": func(t *testing.T, path string) {
			t.Helper()
			planted(fspermtest.TagDedup)(t, path, false)
		},
		"a folder with a deduplicated file's tag": func(t *testing.T, path string) {
			t.Helper()
			planted(fspermtest.TagDedup)(t, path, true)
		},
		"a folder with a tag that is not Microsoft's": func(t *testing.T, path string) {
			t.Helper()
			planted(fspermtest.TagThirdParty)(t, path, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path, was := inAFolderTheUserMayNotList(t, "loadline", "D:P", func(path string) { plant(t, path) })

			if got, err := fspath.Inspect(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) || got != (fspath.Entry{}) {
				t.Errorf("Inspect = %+v, %v; want access denied", got, err)
			}
			if got, err := fspath.InspectAsOwner(path); err != nil || got != was {
				t.Errorf("InspectAsOwner = %+v, %v; want %+v, as before its list and its folder's kept the user out", got, err, was)
			}
		})
	}
}

// One that does not let even its owner read its permissions, as an OWNER
// RIGHTS entry can say, cannot be told, and the refusal names it.
func TestInspectAsOwner_IsRefusedAPathThatGivesItsOwnerNothing(t *testing.T) {
	path, _ := inAFolderTheUserMayNotList(t, "loadline", "D:P(A;;CC;;;OW)", func(path string) { plainEntry(t, path, true) })

	if got, err := fspath.InspectAsOwner(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), path) {
		t.Errorf("InspectAsOwner = %+v, %v; want access denied, naming %s", got, err, path)
	}
}

// Windows refuses every look at a file whose deletion is pending, whichever
// right it asks for, so that a refusal can tell such a file from one that is
// there and keeps the user out.
func TestInspect_IsRefusedAFileThatIsBeingDeleted(t *testing.T) {
	path := filepath.Join(pathtest.PrivateTop(t), "token")
	plainEntry(t, path, false)
	release := fspermtest.DeletePending(t, path)

	for name, look := range map[string]func(string) (fspath.Entry, error){"Inspect": fspath.Inspect, "InspectAsOwner": fspath.InspectAsOwner} {
		if got, err := look(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) || got != (fspath.Entry{}) {
			t.Errorf("%s of a file being deleted = %+v, %v; want access denied", name, got, err)
		}
	}
	release()
	for name, look := range map[string]func(string) (fspath.Entry, error){"Inspect": fspath.Inspect, "InspectAsOwner": fspath.InspectAsOwner} {
		if got, err := look(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s of a deleted file = %+v, %v; want fs.ErrNotExist", name, got, err)
		}
	}
}
