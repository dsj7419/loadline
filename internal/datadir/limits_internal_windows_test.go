package datadir

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// lockedOutDir returns a data directory Secure made, and the folder above it,
// once the directory's own list is stored as sddl. The private list is
// put back when the test ends, so that the folder can be removed.
func lockedOutDir(t *testing.T, sddl string) (dir, top string) {
	t.Helper()
	top = t.TempDir()
	if err := fsperm.Private(top); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(top, "loadline")
	if err := secured(dir, top); err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessListAsIs(t, dir, sddl)
	t.Cleanup(func() { _ = fsperm.PassDown(dir) })
	return dir, top
}

// takeOverOfferTwoCommands is the tail a refusal of a data directory the user
// may not change ends with, where the folder above it is private: set
// LOADLINE_HOME, rename it, or have an administrator run the two commands.
func takeOverOfferTwoCommands(dir string) string {
	return "set LOADLINE_HOME to a folder of your own; or rename this one and run loadline install, which makes a new, " +
		"private one and leaves this one as it is; or, if this one is yours, have an administrator " +
		`run takeown /f "` + dir + `" /a and then icacls "` + dir + `" /reset, then run loadline install`
}

// listsUnchangeable makes every folder, for the rest of the test, one whose
// list this process may not change, as for a user who is not its owner: an
// account that is not elevated cannot give a folder another owner.
func listsUnchangeable(t *testing.T) {
	t.Helper()
	previous := canChangeList
	canChangeList = func(string) (bool, error) { return false, nil }
	t.Cleanup(func() { canChangeList = previous })
}

// ownedAs makes every folder's owner read, for the rest of the test, as
// owner says.
func ownedAs(t *testing.T, owner func(string) (string, error)) {
	t.Helper()
	previous := ownerName
	ownerName = owner
	t.Cleanup(func() { ownerName = previous })
}

// A data directory that keeps the user out, and whose list they may not
// change, as one an elevated shell made, which Administrators own, is
// refused, naming its owner and the tools an administrator can take it over
// and give it to the user with. A folder that gives this process nothing may
// not let it read its owner either, and the sentence then says so. Nothing is
// changed.
func TestSecure_RefusesALockedDataDirectoryItCannotChange(t *testing.T) {
	for name, tt := range map[string]struct {
		owner func(string) (string, error)
		says  string
	}{
		"owned by Administrators": {
			owner: func(string) (string, error) { return `BUILTIN\Administrators`, nil },
			says:  `it belongs to BUILTIN\Administrators`,
		},
		"its owner unreadable": {
			owner: func(string) (string, error) { return "", errors.New("access is denied") },
			says:  "its owner cannot be read",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, top := lockedOutDir(t, "D:P")
			listsUnchangeable(t)
			ownedAs(t, tt.owner)
			before := fspermtest.Descriptor(t, dir)
			want := dir + " keeps you out, and Loadline cannot let you back in without widening who else may use it; " +
				tt.says + ": " + takeOverOfferTwoCommands(dir)

			for step, err := range map[string]error{"Secure": secured(dir, top), "Make": Make(dir), "Verify": Verify(dir, top)} {
				if err == nil || err.Error() != want {
					t.Errorf("%s = %v, want %q", step, err, want)
				}
			}
			if got, err := Check(dir, top); err != nil || got != want {
				t.Errorf("Check = %q, %v; want %q", got, err, want)
			}
			if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
				t.Errorf("the list of %s changed to %s; want it as it was, D:P", dir, fspermtest.AccessList(t, dir))
			}
		})
	}
}

// A data directory the user may list and write to, but whose list they may
// not change, as one Administrators or SYSTEM own that gives the user Modify
// alone, does not keep them out, but cannot be made private either. It is
// refused with a sentence that says so, and its list is left as it was. The
// dashboard's browser profile in it, with nothing wrong with it, does not
// stand in for the data directory's own permissions.
func TestSecure_RefusesADataDirectoryItMayListButNotChange(t *testing.T) {
	for name, withProfile := range map[string]bool{"without the browser profile": false, "with the browser profile": true} {
		t.Run(name, func(t *testing.T) {
			dir, top := lockedOutDir(t, "D:P(A;OICI;0x1301bf;;;"+fspermtest.UserSID(t)+")")
			if withProfile {
				if err := PrepareBrowserProfile(filepath.Join(dir, browserProfile)); err != nil {
					t.Fatal(err)
				}
			}
			listsUnchangeable(t)
			ownedAs(t, func(string) (string, error) { return `BUILTIN\Administrators`, nil })
			before := fspermtest.Descriptor(t, dir)
			want := dir + ` cannot be made private, since you may not change who may use it; it belongs to BUILTIN\Administrators: ` +
				takeOverOfferTwoCommands(dir)

			for step, err := range map[string]error{"Secure": secured(dir, top), "Make": Make(dir), "Verify": Verify(dir, top)} {
				if err == nil || err.Error() != want {
					t.Errorf("%s = %v, want %q", step, err, want)
				}
			}
			if got, err := Check(dir, top); err != nil || got != want {
				t.Errorf("Check = %q, %v; want %q", got, err, want)
			}
			if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
				t.Errorf("the list of %s changed to %s; want it as it was", dir, fspermtest.AccessList(t, dir))
			}
		})
	}
}

// A data directory that is private already needs no change, so one whose
// list the user may not change, as one Administrators own, is taken as it
// is.
func TestSecure_TakesAPrivateDataDirectoryItMayNotChange(t *testing.T) {
	top := t.TempDir()
	if err := fsperm.Private(top); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(top, "loadline")
	if err := secured(dir, top); err != nil {
		t.Fatal(err)
	}
	listsUnchangeable(t)

	for step, err := range map[string]error{"Secure": secured(dir, top), "Make": Make(dir), "Verify": Verify(dir, top)} {
		if err != nil {
			t.Errorf("%s = %v, want the private data directory taken", step, err)
		}
	}
	if got, err := Check(dir, top); err != nil || got != "" {
		t.Errorf("Check = %q, %v; want \"\"", got, err)
	}
}

// Loadline's own files that are private already need no change either.
func TestSecure_TakesPrivateFilesOfLoadlinesItMayNotChange(t *testing.T) {
	dir := home(t)
	if err := Make(dir); err != nil {
		t.Fatal(err)
	}
	listsUnchangeable(t)

	for step, err := range map[string]error{"Secure": secured(dir, filepath.Dir(dir)), "Verify": Verify(dir, filepath.Dir(dir))} {
		if err != nil {
			t.Errorf("%s = %v, want the private files taken", step, err)
		}
	}
}
