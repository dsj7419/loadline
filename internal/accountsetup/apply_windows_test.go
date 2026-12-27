package accountsetup

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// setReadOnly gives path the read-only attribute until the test ends.
func setReadOnly(t *testing.T, path string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_NORMAL) })
}

func isReadOnly(t *testing.T, path string) bool {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attributes, err := windows.GetFileAttributes(name)
	if err != nil {
		t.Fatal(err)
	}
	return attributes&windows.FILE_ATTRIBUTE_READONLY != 0
}

// Every name of a file has its attributes, so taking away a name that was only
// tried must not clear the mark of the main account's history.
func TestApply_LeavesReadOnlyHistoriesReadOnly(t *testing.T) {
	l := usedByHand(t)
	main, account := filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)
	setReadOnly(t, main)
	setReadOnly(t, account)
	before := filetest.Tree(t, l.Home)

	applied := mustApply(t, mustPlanSteps(t, l))

	moved := filepath.Join(l.Folder, movedTo(t, applied))
	t.Cleanup(func() {
		if name, err := windows.UTF16PtrFromString(moved); err == nil {
			_ = windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_NORMAL)
		}
	})
	for _, path := range []string{main, moved} {
		if !isReadOnly(t, path) {
			t.Errorf("%s is not read-only any more", path)
		}
	}
	wantFilesKept(t, l.Home, before)
	wantShared(t, l)
}

// Explorer marks a folder read-only that has a view of its own.
func TestApply_ReplacesAReadOnlyEmptyFolder(t *testing.T) {
	l := usedByHand(t)
	path := filepath.Join(l.Folder, "skills")
	setReadOnly(t, path)
	mustApply(t, mustPlanSteps(t, l))
	wantShared(t, l)
}

func TestApply_LeavesAReadOnlyFolderThatIsNotEmptyReadOnly(t *testing.T) {
	l := usedByHand(t)
	path := filepath.Join(l.Folder, "skills")
	fileAt(t, filepath.Join(path, "desktop.ini"), "mine")
	setReadOnly(t, path)
	before := filetest.Tree(t, l.Home)

	_, err := Apply(t.Context(), []Step{{Op: RemoveEmptyDir, Path: path}})

	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Apply = %v; want an error that names %s", err, path)
	}
	filetest.WantTree(t, l.Home, before)
	if !isReadOnly(t, path) {
		t.Errorf("%s is not read-only any more", path)
	}
}

// A program can hold the shared history in a way that keeps its name. Another
// name of it can be given and taken all the same, and none is left behind.
func TestApply_SharesAHistoryThatAProgramHolds(t *testing.T) {
	l := usedByHand(t)
	name, err := windows.UTF16PtrFromString(filepath.Join(l.Main, historyFile))
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	_, err = Apply(t.Context(), mustPlanSteps(t, l))
	_ = windows.CloseHandle(held)

	if err != nil {
		t.Errorf("Apply = %v", err)
	}
	wantShared(t, l)
	for name := range filetest.Tree(t, l.Folder) {
		if strings.HasSuffix(name, ".tmp") {
			t.Errorf("%s was left behind", name)
		}
	}
}

// A folder that the system will not open for the user is no link that leads
// nowhere, and what it holds is theirs. The user is refused by name here, so
// that it makes no difference whether the test runs elevated.
func TestPlan_NeverTellsToRemoveARealFolder(t *testing.T) {
	for _, name := range []string{".", "projects"} {
		t.Run(name, func(t *testing.T) {
			l := newHome(t)
			setUp(t, l)
			path := filepath.Join(l.Main, name)
			user := fspermtest.UserSID(t)
			t.Cleanup(func() { fspermtest.SetAccessList(t, path, "D:P(A;OICI;FA;;;"+user+")") })
			fspermtest.SetAccessList(t, path, "D:P(D;;FA;;;"+user+")(A;OICI;FA;;;SY)")

			setup, err := Plan(l, OSFS{}, testNow)

			want := Setup{Conflicts: []Conflict{{Path: path, Problem: "cannot be opened by Loadline (open " + path + ": Access is denied.). Nothing was changed."}}}
			if err != nil || !reflect.DeepEqual(setup, want) {
				t.Errorf("Plan = %+v, %v; want %+v", setup, err, want)
			}
		})
	}
}
