//go:build !windows

package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/vartest"
)

// ownedByUID makes path, for the rest of the test, read as owned by uid: an
// account that is not root cannot give a folder another owner.
func ownedByUID(t *testing.T, path string, uid uint32) {
	t.Helper()
	previous := ownerOf
	ownerOf = func(p string) (uint32, error) {
		if samePath(p, path) {
			return uid, nil
		}
		return previous(p)
	}
	t.Cleanup(func() { ownerOf = previous })
}

func TestRefuseSudo_RefusesRootInAFolderOfTheUserWhoCalledSudo(t *testing.T) {
	const user, other = 54321, 54322
	for name, tt := range map[string]struct {
		euid   int
		caller string // what sudo says, "" without sudo
		owner  uint32
		want   bool
	}{
		"sudo":                                {caller: "54321", owner: user, want: true},
		"sudo, in root's folder":              {caller: "54321", owner: 0},
		"sudo, in another user's folder":      {caller: "54321", owner: other},
		"sudo by root":                        {caller: "0", owner: 0},
		"root without sudo":                   {owner: user},
		"sudo to an account that is not root": {euid: other, caller: "54321", owner: user},
	} {
		t.Run(name, func(t *testing.T) {
			vartest.Set(t, &geteuid, func() int { return tt.euid })
			t.Setenv("SUDO_UID", tt.caller)
			roots, folder := t.TempDir(), t.TempDir()
			ownedByUID(t, roots, 0)
			ownedByUID(t, folder, tt.owner)
			want := ""
			if tt.want {
				want = folder + " belongs to the account with user ID 54321, and with sudo its files would become root's: run loadline uninstall without sudo"
			}

			for _, last := range []string{folder, filepath.Join(folder, "not", "there yet")} {
				got := ""
				if err := RefuseSudo("uninstall", roots, last); err != nil {
					got = err.Error()
				}

				if got != want {
					t.Errorf("RefuseSudo of %s = %q, want %q", last, got, want)
				}
			}
		})
	}
}

// A folder of the user's needs every right of its owner. One of root's that the
// user may not change serves them as long as they can list it.
func TestEntryPrivate_JudgesAFolderByItsOwner(t *testing.T) {
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "no mode keeps root out")
	}
	for _, tt := range []struct {
		mode        fs.FileMode
		own, others bool
	}{{0o700, true, true}, {0o555, false, true}, {0o500, false, true}, {0o300, false, false}, {0, false, false}} {
		for owner, want := range map[string]bool{"the user": tt.own, "root": tt.others} {
			t.Run(fmt.Sprintf("%#o of %s", tt.mode, owner), func(t *testing.T) {
				folder := filepath.Join(t.TempDir(), "bin")
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(folder, tt.mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })
				if owner == "root" {
					ownedByUID(t, folder, 0)
				}

				if got, err := EntryPrivate(folder); err != nil || got != want {
					t.Errorf("EntryPrivate = %t, %v; want %t", got, err, want)
				}
			})
		}
	}
}

func TestMovableAncestor_RefusesAFolderThatBelongsToAnotherAccount(t *testing.T) {
	const stranger = 4242
	for _, where := range []string{"the data directory", "the folder that holds it", "a folder further up"} {
		t.Run(where, func(t *testing.T) {
			top := t.TempDir()
			dir := filepath.Join(top, "tools", "inner", "loadline")
			if err := MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			owned := map[string]string{
				"the data directory":       dir,
				"the folder that holds it": filepath.Dir(dir),
				"a folder further up":      filepath.Dir(filepath.Dir(dir)),
			}[where]
			ownedByUID(t, owned, stranger)

			got, err := MovableAncestor(dir, top)

			if want := owned + " belongs to "; err != nil || !strings.HasPrefix(got.Problem, want) {
				t.Errorf("MovableAncestor = %+v, %v; want it to start %q", got, err, want)
			}
		})
	}
}

func TestMovableAncestor_TakesFoldersRootOwns(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "tools", "loadline")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	ownedByUID(t, filepath.Dir(dir), 0)

	if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
		t.Errorf("MovableAncestor = %+v, %v; want none (uid %d runs the test)", got, err, os.Getuid())
	}
}

func TestForeignOwner_NeverSaysAnAccountIsGone(t *testing.T) {
	const unnamed = 4242424
	dir := t.TempDir()
	ownedByUID(t, dir, unnamed)

	got, err := ForeignOwner(dir)

	if want := (Owner{Name: "the account with user ID 4242424"}); err != nil || got != want {
		t.Errorf("ForeignOwner of a folder user ID %d owns = %+v, %v; want %+v", unnamed, got, err, want)
	}
}

func TestCloseAdvice_GivesTheCommandThatMakesTheFolderPass(t *testing.T) {
	top := t.TempDir()
	folder := filepath.Join(top, "ann's tools")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o777); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(folder, "loadline")
	found, err := MovableAncestor(dir, top)
	if err != nil || found.Folder != folder {
		t.Fatalf("MovableAncestor = %+v, %v; want %s refused, or the test proves nothing", found, err, folder)
	}

	command, given := strings.CutPrefix(CloseAdvice(found), "take that right away with ")

	if want := "chmod go-w '" + top + `/ann'\''s tools'`; !given || command != want {
		t.Fatalf("CloseAdvice = %q; want it to give %q", CloseAdvice(found), want)
	}
	//nolint:gosec // G204: the command names the test's own temporary folder
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", command, err, out)
	}
	if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
		t.Errorf("after %s, MovableAncestor = %+v, %v; want none", command, got, err)
	}
}

func TestCloseAdvice_GivesNoCommandThatWouldNotHelp(t *testing.T) {
	top := t.TempDir()
	roots := filepath.Join(top, "root's")
	ownedByUID(t, roots, 0)
	for name, found := range map[string]Movable{
		"another account owns the folder": {Folder: top, Owner: Owner{Name: "bob"}},
		"the folder is gone":              {Folder: filepath.Join(top, "gone")},
		"the path has a variable in it":   {Folder: ownFolder(t, top, "$work")},
		"the path has a backslash in it":  {Folder: ownFolder(t, top, `back\slash`)},
	} {
		if got, want := CloseAdvice(found), "take that right away"; got != want {
			t.Errorf("%s: CloseAdvice = %q, want %q", name, got, want)
		}
	}
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "root may change the mode of its own folders")
	}
	if got, want := CloseAdvice(Movable{Folder: roots}), "take that right away"; got != want {
		t.Errorf("root owns the folder: CloseAdvice = %q, want %q", got, want)
	}
}

// ownFolder makes a folder of this name in top and returns it.
func ownFolder(t *testing.T, top, name string) string {
	t.Helper()
	folder := filepath.Join(top, name)
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return folder
}

// Only a folder's owner, or root, may change its mode.
func TestCanChangeList_TellsTheOwnerAndRootFromOthers(t *testing.T) {
	dir := t.TempDir()
	if got, err := CanChangeList(dir); err != nil || !got {
		t.Errorf("CanChangeList of a folder of the user's = %t, %v; want true", got, err)
	}
	ownedByUID(t, dir, 4242)
	if got, err := CanChangeList(dir); err != nil || got != (os.Geteuid() == 0) {
		t.Errorf("CanChangeList of a folder of another account's = %t, %v; want %t", got, err, os.Geteuid() == 0)
	}
}

func TestOwnerName_NamesRootToo(t *testing.T) {
	dir := t.TempDir()
	ownedByUID(t, dir, 0)

	if got, err := OwnerName(dir); err != nil || got != accountName(0) || got == "" {
		t.Errorf("OwnerName = %q, %v; want %q", got, err, accountName(0))
	}
	if got, err := ForeignOwner(dir); err != nil || got != (Owner{}) {
		t.Errorf("ForeignOwner = %+v, %v; want none", got, err)
	}
}

// lockedOutFolder makes a folder of mode 0000 in a temporary folder, which
// the test end puts back to 0700, so that the folder can be removed.
func lockedOutFolder(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "root may list any folder, whatever its mode")
	}
	dir := filepath.Join(t.TempDir(), "loadline")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

// checkAfterAnswers makes the check RegainList makes once it has changed the
// mode answer listable and err, for the rest of the test. The check before it
// is the real one.
func checkAfterAnswers(t *testing.T, listable bool, err error) {
	t.Helper()
	previous := canList
	asked := 0
	canList = func(dir string) (bool, error) {
		asked++
		if asked == 1 {
			return previous(dir)
		}
		return listable, err
	}
	t.Cleanup(func() { canList = previous })
}

func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// When the check after the new mode fails, RegainList cannot tell whether the
// mode helps, and puts the old one back.
func TestRegainList_PutsTheModeBackWhenTheCheckAfterFails(t *testing.T) {
	dir := lockedOutFolder(t)
	failed := errors.New("the check failed")
	checkAfterAnswers(t, false, failed)

	changed, err := RegainList(dir)

	if changed || !errors.Is(err, failed) {
		t.Errorf("RegainList = %t, %v; want false and %v", changed, err, failed)
	}
	if got := modeOf(t, dir); got != 0 {
		t.Errorf("after RegainList, the mode is %#o; want 0 as it was", got)
	}
}

// When the mode cannot be put back, RegainList says so in one sentence that
// names the folder and keeps every cause, and reports the mode changed: the
// owner keeps every right on it.
func TestRegainList_SaysInOneSentenceWhenItCannotPutTheModeBack(t *testing.T) {
	for name, checkErr := range map[string]error{"still not listable": nil, "the check failed": errors.New("the check failed")} {
		t.Run(name, func(t *testing.T) {
			dir := lockedOutFolder(t)
			checkAfterAnswers(t, false, checkErr)
			refused := errors.New("the file system refused")
			previous := chmod
			changes := 0
			chmod = func(path string, mode fs.FileMode) error {
				changes++
				if changes == 2 {
					return refused
				}
				return previous(path, mode)
			}
			t.Cleanup(func() { chmod = previous })

			changed, err := RegainList(dir)

			if !changed || !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), "put back the mode of "+dir) ||
				strings.Contains(err.Error(), "\n") {
				t.Errorf("RegainList = %t, %q; want true and one sentence that starts with putting back the mode of %s, for %v",
					changed, err, dir, refused)
			}
			if checkErr != nil && !errors.Is(err, checkErr) {
				t.Errorf("RegainList = %v, want it to keep %v too", err, checkErr)
			}
			if got := modeOf(t, dir); got != 0o700 {
				t.Errorf("after RegainList, the mode is %#o; want 0700, which it could not take back", got)
			}
		})
	}
}
