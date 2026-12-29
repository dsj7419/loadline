package fsperm_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// sharedRoot returns a new directory inside one that lets every signed-in
// user modify what is below it, as LOADLINE_HOME on a second drive does.
func sharedRoot(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	fspermtest.Permissive(t, parent)
	root := filepath.Join(parent, "loadline")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPrivate_AdmitsOnlyTheUserSystemAndAdministrators(t *testing.T) {
	root := sharedRoot(t)
	if others := fspermtest.Others(t, root, fspermtest.Any); len(others) == 0 {
		t.Fatalf("%s admits nobody else before Private, so the test proves nothing", root)
	}

	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	if others := fspermtest.Others(t, root, fspermtest.Any); len(others) > 0 {
		t.Errorf("%s admits %s, want only the user, SYSTEM and Administrators", root, strings.Join(others, ", "))
	}
	if !fspermtest.Protected(t, root) {
		t.Errorf("%s still takes what its parent passes down", root)
	}
}

func TestPrivate_ReplacesWhatExistingFilesInherited(t *testing.T) {
	root := sharedRoot(t)
	files := []string{
		filepath.Join(root, "token"),
		filepath.Join(root, "spool", "event.json"),
		filepath.Join(root, "bin", "loadline.exe"),
	}
	for _, path := range files {
		write(t, path)
	}

	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	for _, path := range append(files, filepath.Join(root, "spool"), filepath.Join(root, "bin")) {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s after Private, want what it inherited replaced", path, strings.Join(others, ", "))
		}
	}
}

func TestPrivate_WhatIsCreatedLaterInheritsIt(t *testing.T) {
	root := sharedRoot(t)
	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	later := filepath.Join(root, "spool", "bad", "event.json")
	write(t, later)

	for _, path := range []string{later, filepath.Dir(later)} {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s, want it to inherit the private access list", path, strings.Join(others, ", "))
		}
	}
	data, err := os.ReadFile(later)
	if err != nil || string(data) != "x" {
		t.Errorf("read %s back = %q, %v; want the user to keep full access", later, data, err)
	}
}

func TestPrivate_MissingDirFails(t *testing.T) {
	err := fsperm.Private(filepath.Join(t.TempDir(), "missing"))

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Private = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// moveIn writes a file in a folder that lets every signed-in user modify
// what is created below it and moves it to path, which keeps what it
// inherited there: its access list is then not what the folder at path
// passes down, which shows whether anything rewrote it since.
func moveIn(t *testing.T, path string) {
	t.Helper()
	outside := filepath.Join(sharedRoot(t), filepath.Base(path))
	write(t, outside)
	if err := os.Rename(outside, path); err != nil {
		t.Fatal(err)
	}
	if others := fspermtest.Others(t, path, fspermtest.Any); len(others) == 0 {
		t.Fatalf("%s admits nobody else, so the test proves nothing", path)
	}
}

// Applying a list to a folder makes Windows apply it to everything the
// folder holds again, rewriting what each file inherited, files another
// Loadline process is writing at that moment among them. A folder that has
// the private list already is left as it is.
func TestPrivate_ChangesNothingInAFolderThatIsPrivateAlready(t *testing.T) {
	root := filepath.Join(t.TempDir(), "loadline")
	if err := fsperm.MkdirAll(root); err != nil {
		t.Fatal(err)
	}
	inFlight := filepath.Join(root, ".token-1234")
	moveIn(t, inFlight)
	before := fspermtest.AccessList(t, inFlight)

	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	if after := fspermtest.AccessList(t, inFlight); !after.Equal(before) {
		t.Errorf("Private of the private %s rewrote the access list of %s from %s to %s", root, inFlight, before, after)
	}
}

// A folder that keeps nothing of what its parent passes down has the
// private list only when it has that list itself. Any other list of its
// own is replaced with it.
func TestPrivate_ReplacesAnyOtherListOfTheFoldersOwn(t *testing.T) {
	user := fspermtest.UserSID(t)
	reference := filepath.Join(t.TempDir(), "reference")
	if err := os.Mkdir(reference, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(reference); err != nil {
		t.Fatal(err)
	}
	want := fspermtest.AccessList(t, reference)

	for name, list := range map[string]string{
		"one more entry":        "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FR;;;AU)",
		"another trustee":       "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;AU)",
		"fewer rights":          "D:P(A;OICI;FR;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)",
		"nothing passed down":   "D:P(A;;FA;;;" + user + ")(A;;FA;;;SY)(A;;FA;;;BA)",
		"a denial, not a grant": "D:P(D;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)",
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessList(t, root, list)

			if err := fsperm.Private(root); err != nil {
				t.Fatalf("Private: %v", err)
			}

			if got := fspermtest.AccessList(t, root); !got.Equal(want) {
				t.Errorf("after Private, %s, which had %s, has %s; want %s", root, list, got, want)
			}
		})
	}
}

// A folder with the private entries that still takes what its parent
// passes down is not private either: it takes whatever its parent passes
// down later.
func TestPrivate_ProtectsAFolderWithThePrivateEntriesThatStillInherits(t *testing.T) {
	user := fspermtest.UserSID(t)
	// A parent that passes nothing down, so that the folder's list holds
	// the private entries alone.
	parent := t.TempDir()
	fspermtest.SetAccessList(t, parent, "D:P(A;;FA;;;"+user+")")
	root := filepath.Join(parent, "loadline")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessList(t, root, "D:(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")

	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	if !fspermtest.Protected(t, root) {
		t.Errorf("%s still takes what its parent passes down after Private", root)
	}
}

// Windows refuses to open a file whose deletion is pending, which another
// process deleting it causes for a moment, with "access denied". Making
// the folder private passes over such a file.
func TestPrivate_TakesAFolderWhileAFileInItIsBeingDeleted(t *testing.T) {
	root := sharedRoot(t)
	going := filepath.Join(root, "spool", "1-0000000a.json")
	write(t, going)
	fspermtest.DeletePending(t, going)

	if err := fsperm.Private(root); err != nil {
		t.Errorf("Private: %v", err)
	}
}

// Every way of looking at a file whose deletion is pending is refused in a
// way Transient takes for one that may pass, and once the file is gone, the
// answer is that it does not exist, which is no refusal.
func TestTransient_IsHowWindowsRefusesAFileBeingDeleted(t *testing.T) {
	going := filepath.Join(t.TempDir(), ".token-1234")
	write(t, going)
	release := fspermtest.DeletePending(t, going)

	_, inspectErr := fsperm.Inspect(going)
	_, exposureErr := fsperm.Exposure(going)
	for name, err := range map[string]error{
		"Inspect":       inspectErr,
		"Exposure":      exposureErr,
		"ClearExplicit": fsperm.ClearExplicit(going),
	} {
		if !fsperm.Transient(err) {
			t.Errorf("%s of a file being deleted = %v, want a refusal Transient takes", name, err)
		}
	}

	release()
	_, err := fsperm.Inspect(going)
	if !errors.Is(err, fs.ErrNotExist) || fsperm.Transient(err) {
		t.Errorf("Inspect of the deleted file = %v, want fs.ErrNotExist, which is not transient", err)
	}
}

func TestTransient_TakesOnlyARefusalThatMayPass(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"access denied":            {&fs.PathError{Op: "open", Path: "token", Err: windows.ERROR_ACCESS_DENIED}, true},
		"sharing violation":        {fmt.Errorf("read the access list of token: %w", windows.ERROR_SHARING_VIOLATION), true},
		"not found":                {&fs.PathError{Op: "open", Path: "token", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		"invalid parameter":        {windows.ERROR_INVALID_PARAMETER, false},
		"an error of another kind": {errors.New("access denied"), false},
		"none":                     {nil, false},
	} {
		if got := fsperm.Transient(tt.err); got != tt.want {
			t.Errorf("%s: Transient(%v) = %t, want %t", name, tt.err, got, tt.want)
		}
	}
}

// Held takes the three ways Windows refuses to rename over, or open, a file
// another process holds: a sharing violation, a lock violation and the access
// denied a rename over a file a reader holds open fails with. It leaves every
// other error alone.
func TestHeld_TakesEveryRefusalThatComesFromAHold(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"sharing violation":        {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_SHARING_VIOLATION}, true},
		"lock violation":           {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_LOCK_VIOLATION}, true},
		"access denied":            {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_ACCESS_DENIED}, true},
		"not found":                {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		"invalid parameter":        {windows.ERROR_INVALID_PARAMETER, false},
		"an error of another kind": {errors.New("sharing violation"), false},
		"none":                     {nil, false},
	} {
		if got := fsperm.Held(tt.err); got != tt.want {
			t.Errorf("%s: Held(%v) = %t, want %t", name, tt.err, got, tt.want)
		}
	}
}

func TestExposure_NamesWhoElseTheAccessListAdmits(t *testing.T) {
	root := sharedRoot(t)

	exposure, err := fsperm.Exposure(root)
	if err != nil {
		t.Fatalf("Exposure: %v", err)
	}

	users := fspermtest.AuthenticatedUsers(t)
	if !strings.HasPrefix(exposure, "its access list also admits ") || !strings.Contains(exposure, users) {
		t.Errorf("Exposure = %q, want it to say the access list also admits %s", exposure, users)
	}
}

func TestExposure_IsEmptyOncePrivate(t *testing.T) {
	root := sharedRoot(t)
	if err := fsperm.Private(root); err != nil {
		t.Fatalf("Private: %v", err)
	}

	exposure, err := fsperm.Exposure(root)
	if err != nil || exposure != "" {
		t.Errorf("Exposure = %q, %v; want \"\" for a private directory", exposure, err)
	}
}

// A null access list, as a file system without access control gives, or a
// tool that resets one, lets everyone do anything.
func TestExposure_NoAccessListAdmitsEveryone(t *testing.T) {
	dir := t.TempDir()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, nil, nil); err != nil {
		t.Fatalf("give %s a null access list: %v", dir, err)
	}

	exposure, err := fsperm.Exposure(dir)

	if want := "it has no access list, which admits everyone"; err != nil || exposure != want {
		t.Errorf("Exposure = %q, %v; want %q", exposure, err, want)
	}
}

// Windows keeps allow entries of several kinds, each laying its trustee out
// in its own way, and lets the trustee of any of them in. Exposure names
// the trustee of each.
func TestExposure_NamesWhoEveryKindOfAllowEntryAdmits(t *testing.T) {
	for name, entry := range map[string]fspermtest.Entry{
		"plain":                              {},
		"object, with no object type":        {Kind: fspermtest.Object},
		"object, with an object type":        {Kind: fspermtest.Object, ObjectType: true},
		"object, with an inherited type":     {Kind: fspermtest.Object, InheritedObjectType: true},
		"object, with both types":            {Kind: fspermtest.Object, ObjectType: true, InheritedObjectType: true},
		"callback":                           {Kind: fspermtest.Callback},
		"callback object":                    {Kind: fspermtest.CallbackObject},
		"callback object, with both types":   {Kind: fspermtest.CallbackObject, ObjectType: true, InheritedObjectType: true},
		"compound, through a trusted server": {Kind: fspermtest.Compound},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "loadline")
			if err := fsperm.MkdirAll(root); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(root, "token")
			write(t, file)
			entry.Mask = fspermtest.FullControl
			fspermtest.SetEntry(t, file, entry)

			exposure, err := fsperm.Exposure(file)

			if users := fspermtest.AuthenticatedUsers(t); err != nil || exposure != "its access list also admits "+users {
				t.Errorf("Exposure = %q, %v; want it to say the access list also admits %s", exposure, err, users)
			}
		})
	}
}

// An inheritable entry for CREATOR GROUP lets in the primary group of each
// account that creates a file below, which other accounts are often in
// too. One for CREATOR OWNER lets in only the creator, who is the user in a
// folder only the user may write to.
func TestExposure_NamesCreatorGroupButNotCreatorOwner(t *testing.T) {
	user := fspermtest.UserSID(t)
	for placeholder, want := range map[string]bool{"CG": true, "CO": false} {
		t.Run(placeholder, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessList(t, root, "D:P(A;OICIIO;FA;;;"+placeholder+")(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")

			exposure, err := fsperm.Exposure(root)

			if err != nil || (exposure != "") != want {
				t.Errorf("Exposure of a folder with an inheritable entry for %s = %q, %v; want it named: %t", placeholder, exposure, err, want)
			}
		})
	}
}

// An object entry that lets every signed-in user delete a folder above the
// data directory lets them move it aside, as a plain one does.
func TestMovableAncestor_CountsEveryKindOfAllowEntry(t *testing.T) {
	for name, kind := range map[string]byte{"plain": 0, "object": fspermtest.Object, "compound": fspermtest.Compound} {
		t.Run(name, func(t *testing.T) {
			top := pathtest.PrivateTop(t)
			tools := filepath.Join(top, "tools")
			if err := os.Mkdir(tools, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetEntry(t, tools, fspermtest.Entry{Kind: kind, Mask: windows.DELETE, Protected: true})
			t.Cleanup(func() { fspermtest.SetAccessList(t, tools, "D:(A;OICI;FA;;;WD)") })

			got, err := fsperm.MovableAncestor(filepath.Join(tools, "loadline"), top)

			if want := tools + " lets " + fspermtest.AuthenticatedUsers(t) + " delete or rename it"; err != nil || got.Problem != want {
				t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, want)
			}
		})
	}
}

// broughtIn writes a file in a folder whose list is the protected one
// sddl describes, and moves it into root, which keeps what it inherited
// there.
func broughtIn(t *testing.T, root, sddl string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessList(t, source, sddl)
	file := filepath.Join(source, "loadline.log")
	write(t, file)
	moved := filepath.Join(root, "loadline.log")
	if err := os.Rename(file, moved); err != nil {
		t.Fatal(err)
	}
	return moved
}

// storedAsIs makes a file, or a folder, at path and stores the access list
// sddl describes on it exactly as written.
func storedAsIs(t *testing.T, path string, folder bool, sddl string) string {
	t.Helper()
	if folder {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		write(t, path)
	}
	fspermtest.SetAccessListAsIs(t, path, sddl)
	// So that the temporary folder can be removed whatever the list.
	t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })
	return path
}

// withEntries makes a file at path and stores the raw entries on it exactly
// as they are.
func withEntries(t *testing.T, path string, entries ...[]byte) string {
	t.Helper()
	write(t, path)
	fspermtest.SetEntriesAsIs(t, path, false, entries...)
	// So that the temporary folder can be removed whatever the list.
	t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })
	return path
}

// A file or folder in a private folder holds nothing of its own when all it
// has is what that folder passes down, full control for the user, SYSTEM
// and Administrators, or when it is a folder with the private list itself.
// Anything else is its own.
func TestEntryPrivate_TakesOnlyWhatAPrivateFolderGives(t *testing.T) {
	user := fspermtest.UserSID(t)
	trusted := "(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	for name, tt := range map[string]struct {
		make func(t *testing.T, root string) string
		want bool
	}{
		"a file the folder made": {func(t *testing.T, root string) string {
			t.Helper()
			path := filepath.Join(root, "token")
			write(t, path)
			return path
		}, true},
		"a folder with the private list": {func(t *testing.T, root string) string {
			t.Helper()
			path := filepath.Join(root, "spool")
			if err := fsperm.MkdirAll(path); err != nil {
				t.Fatal(err)
			}
			return path
		}, true},
		"a file brought from a folder that passes the same down": {func(t *testing.T, root string) string {
			t.Helper()
			return broughtIn(t, root, "D:P(A;OICI;FA;;;"+user+")"+trusted)
		}, true},
		"an entry given explicitly": {func(t *testing.T, root string) string {
			t.Helper()
			path := filepath.Join(root, "token")
			write(t, path)
			fspermtest.SetAccessList(t, path, "D:(A;;FA;;;"+user+")")
			return path
		}, false},
		"another list of its own": {func(t *testing.T, root string) string {
			t.Helper()
			path := filepath.Join(root, "spool")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessList(t, path, "D:P(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)")
			return path
		}, false},
		"a denial brought from elsewhere": {func(t *testing.T, root string) string {
			t.Helper()
			return broughtIn(t, root, "D:P(D;OICIIO;CC;;;"+user+")(A;OICI;FA;;;"+user+")"+trusted)
		}, false},
		// Of the kind, rights and trustee of an entry the private folder
		// passes down, only its kind differs.
		"a denial of full control brought from elsewhere": {func(t *testing.T, root string) string {
			t.Helper()
			return broughtIn(t, root, "D:P(D;OICIIO;FA;;;SY)(A;OICI;FA;;;"+user+")"+trusted)
		}, false},
		"less than full control brought from elsewhere": {func(t *testing.T, root string) string {
			t.Helper()
			return broughtIn(t, root, "D:P(A;OICIIO;FR;;;"+user+")(A;;FA;;;"+user+")"+trusted)
		}, false},
		// Full control, as the private folder passes down, but for others.
		"an entry for others brought from elsewhere": {func(t *testing.T, root string) string {
			t.Helper()
			return broughtIn(t, root, "D:P(A;OICI;FA;;;AU)(A;OICI;FA;;;"+user+")"+trusted)
		}, false},
		// Entries stored as they are, as SetFileSecurity and backup tools
		// store them, each marked inherited, which are not what the folder
		// passes down.
		"a file without the user's entry": {func(t *testing.T, root string) string {
			t.Helper()
			return storedAsIs(t, filepath.Join(root, "token"), false, "D:AI(A;ID;FA;;;SY)(A;ID;FA;;;BA)")
		}, false},
		"a file with the user's entry twice for Administrators'": {func(t *testing.T, root string) string {
			t.Helper()
			return storedAsIs(t, filepath.Join(root, "token"), false, "D:AI(A;ID;FA;;;"+user+")(A;ID;FA;;;SY)(A;ID;FA;;;"+user+")")
		}, false},
		"a file with entries it would pass on": {func(t *testing.T, root string) string {
			t.Helper()
			return storedAsIs(t, filepath.Join(root, "token"), false, "D:AI(A;OICIID;FA;;;"+user+")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)")
		}, false},
		"a folder whose entries pass nothing on": {func(t *testing.T, root string) string {
			t.Helper()
			return storedAsIs(t, filepath.Join(root, "spool"), true, "D:AI(A;ID;FA;;;"+user+")(A;ID;FA;;;SY)(A;ID;FA;;;BA)")
		}, false},
		// Windows keeps two entries for one trustee when one has unused bytes
		// after its SID: three entries, then, without one of the three.
		"a file with SYSTEM's entry twice, once with room to spare": {func(t *testing.T, root string) string {
			t.Helper()
			return withEntries(t, filepath.Join(root, "token"),
				fspermtest.AllowEntry(t, "S-1-5-18", windows.INHERITED_ACE, fspermtest.FullControl, 0),
				fspermtest.AllowEntry(t, "S-1-5-18", windows.INHERITED_ACE, fspermtest.FullControl, 4),
				fspermtest.AllowEntry(t, "S-1-5-32-544", windows.INHERITED_ACE, fspermtest.FullControl, 0))
		}, false},
		"a file with the user's entry twice, once with room to spare": {func(t *testing.T, root string) string {
			t.Helper()
			return withEntries(t, filepath.Join(root, "token"),
				fspermtest.AllowEntry(t, user, windows.INHERITED_ACE, fspermtest.FullControl, 0),
				fspermtest.AllowEntry(t, user, windows.INHERITED_ACE, fspermtest.FullControl, 4),
				fspermtest.AllowEntry(t, "S-1-5-18", windows.INHERITED_ACE, fspermtest.FullControl, 0))
		}, false},
		// Only the folders Loadline makes have a list of their own. Stored as
		// it is, since SetNamedSecurityInfo drops what a file cannot pass on.
		"a file with the private list of its own": {func(t *testing.T, root string) string {
			t.Helper()
			return storedAsIs(t, filepath.Join(root, "token"), false, "D:P(A;OICI;FA;;;"+user+")"+trusted)
		}, false},
		"a folder made in it": {func(t *testing.T, root string) string {
			t.Helper()
			path := filepath.Join(root, "spool")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return path
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "loadline")
			if err := fsperm.MkdirAll(root); err != nil {
				t.Fatal(err)
			}
			path := tt.make(t, root)

			got, err := fsperm.EntryPrivate(path)

			if err != nil || got != tt.want {
				t.Errorf("EntryPrivate(%s), whose list is %s = %t, %v; want %t", path, fspermtest.AccessList(t, path), got, err, tt.want)
			}
		})
	}
}

func TestExposure_MissingPathFails(t *testing.T) {
	_, err := fsperm.Exposure(filepath.Join(t.TempDir(), "missing"))

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Exposure = %v, want an error that matches fs.ErrNotExist", err)
	}
}

func TestMkdirAll_CreatesEachMissingFolderPrivateFromTheStart(t *testing.T) {
	parent := t.TempDir()
	fspermtest.Permissive(t, parent)
	dir := filepath.Join(parent, "tools", "loadline", "bin")

	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	for _, path := range []string{filepath.Join(parent, "tools"), filepath.Join(parent, "tools", "loadline"), dir} {
		if !fspermtest.Protected(t, path) {
			t.Errorf("%s takes what its parent passes down, want a private access list of its own", path)
		}
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s, want only the user, SYSTEM and Administrators", path, strings.Join(others, ", "))
		}
	}
	later := filepath.Join(dir, "loadline.exe")
	write(t, later)
	if others := fspermtest.Others(t, later, fspermtest.Any); len(others) > 0 {
		t.Errorf("%s admits %s, want it to inherit the private access list", later, strings.Join(others, ", "))
	}
}

func TestMkdirAll_LeavesAnExistingFolderAsItIs(t *testing.T) {
	root := sharedRoot(t)

	if err := fsperm.MkdirAll(root); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if fspermtest.Protected(t, root) || len(fspermtest.Others(t, root, fspermtest.Any)) == 0 {
		t.Errorf("MkdirAll changed the access list of %s, which already existed", root)
	}
}

func TestMkdirAll_AFileInTheWayFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	write(t, file)

	if err := fsperm.MkdirAll(filepath.Join(file, "bin")); err == nil {
		t.Error("MkdirAll below a file succeeded, want an error")
	}
	if err := fsperm.MkdirAll(file); err == nil {
		t.Error("MkdirAll of a file succeeded, want an error")
	}
}

func TestMovableAncestor_NamesTheNearestFolderOthersCanDeleteOrRename(t *testing.T) {
	top := pathtest.PrivateTop(t)
	fspermtest.Permissive(t, top)
	tools := filepath.Join(top, "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := fsperm.MovableAncestor(filepath.Join(tools, "loadline"), top)

	users := fspermtest.AuthenticatedUsers(t)
	if err != nil || !strings.HasPrefix(got.Problem, tools+" lets ") || !strings.Contains(got.Problem, users) || !strings.HasSuffix(got.Problem, " delete or rename it") {
		t.Errorf("MovableAncestor = %+v, %v; want %s named, as one %s can delete or rename", got, err, tools, users)
	}
	if got.Folder != tools || got.Owner != (fsperm.Owner{}) {
		t.Errorf("MovableAncestor = %+v; want the folder %s, for its access list rather than its owner", got, tools)
	}
}

func TestMovableAncestor_DeletingWhatAFolderHoldsCounts(t *testing.T) {
	top := pathtest.PrivateTop(t)
	shared := filepath.Join(top, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Grant(t, shared, windows.ACCESS_MASK(fileDeleteChild), windows.NO_INHERITANCE)

	got, err := fsperm.MovableAncestor(filepath.Join(shared, "loadline"), top)

	if err != nil || !strings.HasPrefix(got.Problem, shared+" lets ") || !strings.HasSuffix(got.Problem, " delete or rename the folders in it") {
		t.Errorf("MovableAncestor = %+v, %v; want %s named, as a folder whose entries others can delete or rename", got, err, shared)
	}
}

func TestMovableAncestor_FullControlCounts(t *testing.T) {
	top := pathtest.PrivateTop(t)
	tools := filepath.Join(top, "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Grant(t, tools, windows.GENERIC_ALL, windows.NO_INHERITANCE)

	got, err := fsperm.MovableAncestor(filepath.Join(tools, "loadline"), top)

	if err != nil || !strings.HasPrefix(got.Problem, tools+" lets ") {
		t.Errorf("MovableAncestor = %+v, %v; want %s named: GENERIC_ALL includes DELETE", got, err, tools)
	}
}

// An entry that only children inherit, such as a drive root's for
// Authenticated Users, grants nothing on the folder itself.
func TestMovableAncestor_AnEntryForChildrenOnlyDoesNotCount(t *testing.T) {
	top := pathtest.PrivateTop(t)
	root := filepath.Join(top, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Grant(t, root, windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT|windows.INHERIT_ONLY)

	got, err := fsperm.MovableAncestor(filepath.Join(root, "loadline"), top)

	if err != nil || got != (fsperm.Movable{}) {
		t.Errorf("MovableAncestor = %+v, %v; want none: the entry applies only below %s", got, err, root)
	}
}

func TestMovableAncestor_FoldersLoadlineCreatesPass(t *testing.T) {
	top := pathtest.PrivateTop(t)
	fspermtest.Permissive(t, top)
	home := filepath.Join(top, "tools", "loadline")
	if err := fsperm.MkdirAll(home); err != nil {
		t.Fatal(err)
	}

	got, err := fsperm.MovableAncestor(filepath.Join(home, "bin"), top)

	if err != nil || got != (fsperm.Movable{}) {
		t.Errorf("MovableAncestor = %+v, %v; want none for folders Loadline made private", got, err)
	}
}

// The default data directory, %LOCALAPPDATA%\loadline, must pass: the
// profile folders above it admit only the user, SYSTEM and Administrators,
// and the system drive's root lets others only add folders.
func TestMovableAncestor_TheDefaultDataDirectoryPasses(t *testing.T) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		t.Skip("%LOCALAPPDATA% is not set")
	}

	got, err := fsperm.MovableAncestor(filepath.Join(local, "loadline"), "")

	if err != nil || got != (fsperm.Movable{}) {
		t.Errorf("MovableAncestor of the default data directory = %+v, %v; want none", got, err)
	}
}

// A folder above the data directory that this account may pass through but
// not look at, with no right to read its attributes and inside a folder it
// may not list, as a folder someone else shared can be, is refused: Loadline
// cannot tell whether another user could move the data directory aside
// through it. "shared" here lets every signed-in user delete or rename what
// it holds, so an unseen one would go unjudged.
func TestMovableAncestor_RefusesAFolderTheUserCannotLookAt(t *testing.T) {
	top := pathtest.PrivateTop(t)
	open := filepath.Join(top, "dropbox", "shared")
	dir := filepath.Join(open, "loadline")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lookErr := fspermtest.Hide(t, open)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the data directory cannot be reached through it: %v", err)
	}

	_, err := fsperm.MovableAncestor(dir, top)

	// A permission denial, so the refusal both names the cause and adds how to grant access.
	cannotLookAt := ", above the data directory, cannot be looked at (" + leafOf(lookErr) + "), so Loadline cannot tell who may move the data directory aside: " +
		"set LOADLINE_HOME to a folder of your own, or have that folder's owner let you read its attributes"
	if want := open + cannotLookAt; err == nil || err.Error() != want {
		t.Errorf("MovableAncestor(%s) = %v; want it refused with %q", dir, err, want)
	}

	t.Run("where a junction leads", func(t *testing.T) {
		link := filepath.Join(top, "link")
		fspermtest.Junction(t, link, dir)
		below := filepath.Join(link, "loadline")

		_, err := fsperm.MovableAncestor(below, top)

		held := pathtest.RealDir(t, dir)
		want := below + " is really " + filepath.Join(held, "loadline") + ": " + filepath.Dir(held) + cannotLookAt
		if err == nil || err.Error() != want || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("MovableAncestor(%s) = %v; want it refused for want of permission with %q", below, err, want)
		}
	})
}

// An OWNER RIGHTS entry can keep a folder's owner from reading its permissions.
func TestMovableAncestor_SaysWhereALinkLeadsBeforeWhatItCannotRead(t *testing.T) {
	top := pathtest.PrivateTop(t)
	holder := filepath.Join(top, "theirs")
	target, link := filepath.Join(holder, "Local"), filepath.Join(top, "link")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Junction(t, link, target)
	fspermtest.SetAccessListAsIs(t, holder, "D:P(D;;RC;;;OW)(A;;FA;;;WD)")
	t.Cleanup(func() {
		// os.RemoveAll cannot open a folder whose permissions it may not read.
		_ = os.Remove(target)
		_ = os.Remove(holder)
	})
	held := pathtest.RealDir(t, target)
	_, unread := fsperm.ForeignOwner(filepath.Dir(held))
	if unread == nil {
		t.Fatalf("the user may read the owner of %s, so the test proves nothing", holder)
	}
	dir := filepath.Join(link, "loadline")

	got, err := fsperm.MovableAncestor(dir, top)

	want := dir + " is really " + filepath.Join(held, "loadline") + ": " + unread.Error()
	if got != (fsperm.Movable{}) || err == nil || err.Error() != want || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("MovableAncestor = %+v, %v;\nwant the error %s", got, err, want)
	}
}

// A folder whose name Windows rejects is refused with that cause, and without
// advice on permissions, which are not the problem.
func TestMovableAncestor_RefusesAFolderWhoseNameIsNotValid(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "a<b", "mid")
	_, statErr := os.Stat(folder)
	if statErr == nil || errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("os.Stat(%s) = %v; the test needs a name that Windows rejects", folder, statErr)
	}

	_, err := fsperm.MovableAncestor(filepath.Join(folder, "loadline"), "")

	want := folder + ", above the data directory, cannot be looked at (" + leafOf(statErr) +
		"), so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own"
	if err == nil || err.Error() != want {
		t.Errorf("MovableAncestor = %v; want it refused with %q", err, want)
	}
}

// No path in Windows holds a NUL.
func TestMovableAncestor_NamesAPathThatCannotBeMadeAbsolute(t *testing.T) {
	const dir = "D:\\work\\a\x00b"

	_, err := fsperm.MovableAncestor(dir, "")

	if want := "check the folders above " + dir + ": invalid argument"; err == nil || err.Error() != want {
		t.Errorf("MovableAncestor(%q) = %q; want %q", dir, err, want)
	}
}

// takenForOpen is the refusal of folder, a folder in top that Windows takes
// for the one named open there.
func takenForOpen(top, folder string) string {
	return `Windows drops the blanks and dots at the end of a name and takes "` + top + `\` + folder + `" for "` + top + `\open", ` +
		"so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own"
}

// Windows drops blanks and dots at the end of a path, but not in the middle of
// one. So a folder above the data directory can have a name by which another
// folder is looked at, while the path of the data directory leads through it.
func TestMovableAncestor_RefusesAFolderThatWindowsTakesForAnother(t *testing.T) {
	const open, beside = `open `, `open`
	for _, tt := range []struct {
		name, dir string
		made      []string // the folders that are there
		shared    string   // the one that every signed-in user may move, and what it holds
	}{
		{name: "others may move it", dir: open + `\loadline`, made: []string{open + `\loadline`}, shared: open},
		{name: "others may move it, and the other one is private", dir: open + `\loadline`, made: []string{open + `\loadline`, beside}, shared: open},
		{name: "it is private", dir: open + `\loadline`, made: []string{open + `\loadline`}},
		{name: "it is private, and others may move the other one", dir: open + `\loadline`, made: []string{open + `\loadline`, beside}, shared: beside},
		{name: "it is not there yet", dir: open + `\loadline`},
		{name: "it is not there yet, and others may move the other one", dir: open + `\loadline`, made: []string{beside}, shared: beside},
		{name: "it is two folders above", dir: open + `\inner\loadline`, made: []string{open + `\inner\loadline`}, shared: open},
		{name: "it ends in two dots", dir: `open..\loadline`, made: []string{`open..\loadline`}, shared: `open..`},
		{name: "it ends in a dot and a blank", dir: `open. \loadline`, made: []string{`open. \loadline`}, shared: `open. `},
		{name: "it is the data directory", dir: open + `\`, made: []string{open}, shared: open},
	} {
		for form, prefix := range map[string]string{"": "", ", by an extended-length path": `\\?\`} {
			t.Run(tt.name+form, func(t *testing.T) {
				plain := pathtest.PrivateTop(t)
				for _, folder := range tt.made {
					if err := os.MkdirAll(`\\?\`+plain+`\`+folder, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if tt.shared != "" {
					fspermtest.Grant(t, `\\?\`+plain+`\`+tt.shared, windows.DELETE|fileDeleteChild, windows.NO_INHERITANCE)
				}
				top := prefix + plain

				got, err := fsperm.MovableAncestor(top+`\`+tt.dir, top)

				folder, _, _ := strings.Cut(tt.dir, `\`)
				if want := takenForOpen(top, folder); got != (fsperm.Movable{}) || err == nil || err.Error() != want {
					t.Errorf("MovableAncestor = %+v, %v;\nwant the error %s", got, err, want)
				}
			})
		}
	}
}

// Windows takes the name of a device for the device, in whatever folder.
func TestMovableAncestor_RefusesAFolderThatWindowsTakesForADevice(t *testing.T) {
	top := pathtest.PrivateTop(t)

	got, err := fsperm.MovableAncestor(filepath.Join(top, "NUL", "loadline"), top)

	want := `Windows takes "` + top + `\NUL" for "\\.\NUL", ` +
		"so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own"
	if got != (fsperm.Movable{}) || err == nil || err.Error() != want {
		t.Errorf("MovableAncestor = %+v, %v;\nwant the error %s", got, err, want)
	}
}

// The path that the system resolves has each name as it is on disk.
func TestMovableAncestor_RefusesALinkToAFolderThatWindowsTakesForAnother(t *testing.T) {
	for name, tt := range map[string]struct{ target, dir, really string }{
		"below it": {target: `open \Local`, dir: `link\loadline`, really: `open \Local\loadline`},
		// The separator keeps the blank.
		"to itself": {target: `open \`, dir: `link`, really: `open `},
	} {
		t.Run(name, func(t *testing.T) {
			top := pathtest.PrivateTop(t)
			if err := os.MkdirAll(`\\?\`+top+`\open \Local`, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.Grant(t, `\\?\`+top+`\open `, windows.DELETE, windows.NO_INHERITANCE)
			fspermtest.Junction(t, filepath.Join(top, "link"), `\\?\`+top+`\`+tt.target)
			dir := filepath.Join(top, tt.dir)

			got, err := fsperm.MovableAncestor(dir, top)

			held := pathtest.RealDir(t, top)
			want := dir + " is really " + held + `\` + tt.really + ": " + takenForOpen(held, "open ")
			if got != (fsperm.Movable{}) || err == nil || err.Error() != want {
				t.Errorf("MovableAncestor = %+v, %v;\nwant the error %s", got, err, want)
			}
		})
	}
}

// fileDeleteChild is FILE_DELETE_CHILD: the right to delete, and so to
// rename, what a folder holds, whatever their own access lists say.
const fileDeleteChild = 0x40

func TestClearExplicit_LeavesOnlyWhatThePrivateFolderPassesDown(t *testing.T) {
	dir := pathtest.PrivateTop(t)
	file := filepath.Join(dir, "token")
	write(t, file)
	fspermtest.Grant(t, file, fspermtest.Read, windows.NO_INHERITANCE)
	sub := filepath.Join(dir, "bin")
	if err := fsperm.MkdirAll(sub); err != nil {
		t.Fatal(err)
	}
	fspermtest.Grant(t, sub, fspermtest.Write, windows.NO_INHERITANCE)

	for _, path := range []string{file, sub} {
		if err := fsperm.ClearExplicit(path); err != nil {
			t.Fatalf("ClearExplicit(%s): %v", path, err)
		}
	}

	for _, path := range []string{file, sub} {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s, want only what its private folder passes down", path, strings.Join(others, ", "))
		}
		if fspermtest.Protected(t, path) {
			t.Errorf("%s keeps an access list of its own, want it to take its folder's", path)
		}
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "x" {
		t.Errorf("read %s back = %q, %v; want the user to keep full access", file, data, err)
	}
}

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
	write(t, file)
	home := filepath.Join(dir, "home")
	fspermtest.Junction(t, home, dotfiles)
	want, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}

	got, err := fsperm.FinalPath(filepath.Join(home, ".claude", "settings.json"))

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
	write(t, file)

	for path, want := range map[string]bool{link: true, target: false, file: false} {
		entry, err := fsperm.Inspect(path)
		if err != nil || entry.Link != want {
			t.Errorf("Inspect(%s).Link = %v, %v; want %v", path, entry.Link, err, want)
		}
	}
	if _, err := fsperm.Inspect(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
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
	write(t, file)
	created, err := fsperm.Inspect(file)
	if err != nil || created.Link || created.Folder || created.Names != 1 {
		t.Errorf("Inspect of a new file = %+v, %v; want a file of one name", created, err)
	}
	if got, err := fsperm.Inspect(root); err != nil || !got.Folder || got.Link || got.ID == created.ID {
		t.Errorf("Inspect of a folder = %+v, %v; want a folder, which is not the file %+v", got, err, created)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.Link(file, elsewhere); err != nil {
		t.Skipf("cannot make a hard link here: %v", err)
	}
	if got, err := fsperm.Inspect(elsewhere); err != nil || got.ID != created.ID {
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

	if got, err := fsperm.Inspect(file); err != nil || got.Link || got.Folder || got.Names != 2 || got.ID != created.ID {
		t.Errorf("Inspect of a file with a second name that keeps the user out = %+v, %v; want the file %+v, of two names", got, err, created)
	}
	if got, err := fsperm.Inspect(link); err != nil || !got.Link || got.Reparse != fsperm.NameSurrogate {
		t.Errorf("Inspect of a junction that keeps the user out = %+v, %v; want a link that stands for another name", got, err)
	}
}

// maker makes path a file, or when folder is set, a folder, of some kind.
type maker func(t *testing.T, path string, folder bool)

func plainEntry(t *testing.T, path string, folder bool) {
	t.Helper()
	if !folder {
		write(t, path)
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
		reparse                fsperm.ReparseKind
		tag                    uint32
	}{
		{name: "an ordinary one", make: plainEntry, reparse: fsperm.NotReparse},
		{name: "a junction", make: junctionTo, foldersOnly: true, reparse: fsperm.NameSurrogate, tag: windows.IO_REPARSE_TAG_MOUNT_POINT},
		{name: "a symbolic link", make: symlinkTo, reparse: fsperm.NameSurrogate, tag: windows.IO_REPARSE_TAG_SYMLINK},
		{name: "a Linux symbolic link", make: planted(fspermtest.TagLXSymlink), reparse: fsperm.NameSurrogate, tag: fspermtest.TagLXSymlink},
		{name: "a third party's link", make: planted(fspermtest.TagThirdPartySurrogate), reparse: fsperm.NameSurrogate, tag: fspermtest.TagThirdPartySurrogate},
		{name: "a cloud file", make: planted(fspermtest.TagOneDrive), reparse: fsperm.CloudFile, tag: fspermtest.TagOneDrive},
		{name: "a deduplicated file", make: planted(fspermtest.TagDedup), filesOnly: true, reparse: fsperm.Deduplicated, tag: fspermtest.TagDedup},
		{name: "a folder with the deduplication tag", make: planted(fspermtest.TagDedup), foldersOnly: true, reparse: fsperm.OtherReparse, tag: fspermtest.TagDedup},
		{name: "an app execution alias", make: planted(fspermtest.TagAppExecLink), reparse: fsperm.OtherReparse, tag: fspermtest.TagAppExecLink},
		{name: "a third party's reparse point", make: planted(fspermtest.TagThirdParty), reparse: fsperm.OtherReparse, tag: fspermtest.TagThirdParty},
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
				link := tt.reparse != fsperm.NotReparse && tt.reparse != fsperm.Deduplicated
				surrogate := tt.reparse == fsperm.NameSurrogate

				got, err := fsperm.Inspect(path)

				if err != nil || got.Reparse != tt.reparse || got.Tag != tt.tag || got.Link != link || got.Folder != folder {
					t.Errorf("Inspect = %+v, %v; want kind %v, tag 0x%08X, link %t, folder %t", got, err, tt.reparse, tt.tag, link, folder)
				}
				if got, err := fsperm.IsNameSurrogate(path); err != nil || got != surrogate {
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
		got, provider, under, err := fsperm.SyncRoot(path)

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
		root, provider, under, err := fsperm.SyncRoot(path)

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
		got, provider, under, err := fsperm.SyncRoot(path)

		switch {
		case wantUnder && (err != nil || !under || provider != testProvider || !fspermtest.SameFolder(t, got, root)):
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want under %s, of %s", path, got, provider, under, err, root, testProvider)
		case !wantUnder && (under || got != "" || provider != ""):
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want not under", path, got, provider, under, err)
		}
	}
}

// PrivateHere makes the folder private and changes nothing it holds.
func TestPrivateHere_PassesNothingDownToWhatTheFolderHolds(t *testing.T) {
	root := sharedRoot(t)
	file := filepath.Join(root, "token")
	write(t, file)
	before := fspermtest.AccessList(t, file)

	if err := fsperm.PrivateHere(root); err != nil {
		t.Fatalf("PrivateHere: %v", err)
	}

	if others := fspermtest.Others(t, root, fspermtest.Any); len(others) > 0 || !fspermtest.Protected(t, root) {
		t.Errorf("%s admits %v (protected: %t), want the private list", root, others, fspermtest.Protected(t, root))
	}
	if after := fspermtest.AccessList(t, file); !after.Equal(before) {
		t.Errorf("PrivateHere changed the access list of %s, which %s holds, from %s to %s", file, root, before, after)
	}
}

// Only the list Private gives counts: protected, with the three entries and
// nothing else. The same entries passed down from a private folder above do
// not, since that folder may change them.
func TestDirPrivate_TellsTheListPrivateGives(t *testing.T) {
	root := sharedRoot(t)
	if private, err := fsperm.DirPrivate(root); err != nil || private {
		t.Errorf("DirPrivate of a folder that lets everyone in = %t, %v; want false", private, err)
	}
	if err := fsperm.Private(root); err != nil {
		t.Fatal(err)
	}
	if private, err := fsperm.DirPrivate(root); err != nil || !private {
		t.Errorf("DirPrivate once Private ran = %t, %v; want true", private, err)
	}
	inner := filepath.Join(root, "spool")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if private, err := fsperm.DirPrivate(inner); err != nil || private {
		t.Errorf("DirPrivate of a folder that inherits the private list = %t, %v; want false", private, err)
	}
	fspermtest.Grant(t, root, windows.FILE_GENERIC_READ, windows.NO_INHERITANCE)
	if private, err := fsperm.DirPrivate(root); err != nil || private {
		t.Errorf("DirPrivate with one more entry = %t, %v; want false", private, err)
	}
	if _, err := fsperm.DirPrivate(filepath.Join(root, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("DirPrivate of a missing folder = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// PassDown passes the private list down whatever the folder has: a file it
// holds takes the list then, even when the folder had it already.
func TestPassDown_PassesTheListDownEvenWhenTheFolderHasItAlready(t *testing.T) {
	root := sharedRoot(t)
	file := filepath.Join(root, "token")
	write(t, file)
	if err := fsperm.PrivateHere(root); err != nil {
		t.Fatal(err)
	}
	if others := fspermtest.Others(t, file, fspermtest.Any); len(others) == 0 {
		t.Fatalf("%s admits nobody else, so the test proves nothing: %s", file, fspermtest.AccessList(t, file))
	}

	if err := fsperm.PassDown(root); err != nil {
		t.Fatalf("PassDown: %v", err)
	}

	if others := fspermtest.Others(t, file, fspermtest.Any); len(others) > 0 {
		t.Errorf("%s admits %v, want the list %s passes down", file, others, root)
	}
	if private, err := fsperm.DirPrivate(root); err != nil || !private {
		t.Errorf("DirPrivate = %t, %v; want true", private, err)
	}
}

// lockedFolder makes a folder in a private temporary folder and stores the
// access list sddl on it exactly as written. The private list is put back
// when the test ends, where the list lets it be, so that the folder can be
// removed.
func lockedFolder(t *testing.T, sddl string) string {
	t.Helper()
	dir := filepath.Join(pathtest.PrivateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessListAsIs(t, dir, sddl)
	t.Cleanup(func() { _ = fsperm.PassDown(dir) })
	return dir
}

// openOnly lets its trustee open a folder and read its attributes and its
// access list, but not list what it holds.
const openOnly = "0x120080"

// listEntry is the entry RegainList adds: one for the user alone, on the
// folder itself and passed on to nothing, that lets them open the folder as
// a listing does, list what it holds and pass through it.
func listEntry(t *testing.T) fspermtest.ACE {
	t.Helper()
	user, err := windows.StringToSid(fspermtest.UserSID(t))
	if err != nil {
		t.Fatal(err)
	}
	return fspermtest.ACE{
		Type: windows.ACCESS_ALLOWED_ACE_TYPE,
		Mask: windows.FILE_LIST_DIRECTORY | windows.FILE_READ_EA | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES |
			windows.SYNCHRONIZE | windows.READ_CONTROL,
		SID: user,
	}
}

func TestListable_TellsWhetherTheUserMayListAFolder(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct {
		list string
		want bool
	}{
		"private":                    {list: "D:P(A;OICI;FA;;;" + user + ")", want: true},
		"read and list only":         {list: "D:P(A;;0x1200a9;;;" + user + ")", want: true},
		"a list that gives nothing":  {list: "D:P"},
		"open but not list":          {list: "D:P(A;;" + openOnly + ";;;" + user + ")"},
		"listing denied to everyone": {list: fspermtest.DenyListing(t)},
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, tt.list)

			if got, err := fsperm.Listable(dir); err != nil || got != tt.want {
				t.Errorf("Listable(%s), whose list is %s = %t, %v; want %t", dir, tt.list, got, err, tt.want)
			}
		})
	}
	if _, err := fsperm.Listable(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Listable of a missing folder = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// Its owner may always read and change a folder's list, whatever the list
// says, unless an OWNER RIGHTS entry says what the owner may do instead. An
// elevated process may as Administrators, which own what it creates.
func TestCanChangeList_TellsWhetherTheUserMayChangeAFoldersList(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct {
		list string
		want bool
	}{
		"a list that gives nothing":                 {list: "D:P", want: true},
		"open but not list":                         {list: "D:P(A;;" + openOnly + ";;;" + user + ")", want: true},
		"listing denied to everyone":                {list: fspermtest.DenyListing(t), want: true},
		"owner rights withheld, reading left to it": {list: "D:P(A;;0x1200a9;;;OW)"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, tt.list)

			if got, err := fsperm.CanChangeList(dir); err != nil || got != tt.want {
				t.Errorf("CanChangeList(%s), whose list is %s = %t, %v; want %t", dir, tt.list, got, err, tt.want)
			}
		})
	}
	if _, err := fsperm.CanChangeList(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("CanChangeList of a missing folder = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// A folder whose list keeps its owner from listing it gets one entry more,
// for the user alone, and they may list it then. Nobody else gains anything.
func TestRegainList_LetsTheUserListAFolderThatKeepsThemOut(t *testing.T) {
	for name, list := range map[string]string{
		"a list that gives nothing": "D:P",
		"open but not list":         "D:P(A;;" + openOnly + ";;;" + fspermtest.UserSID(t) + ")",
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, list)
			before := fspermtest.AccessList(t, dir)

			changed, err := fsperm.RegainList(dir)

			if err != nil || !changed {
				t.Fatalf("RegainList(%s), whose list is %s = %t, %v; want it changed", dir, list, changed, err)
			}
			if listable, err := fsperm.Listable(dir); err != nil || !listable {
				t.Errorf("after RegainList, Listable = %t, %v; want true", listable, err)
			}
			after := fspermtest.AccessList(t, dir)
			want := append(slices.Clone(before.Entries), listEntry(t))
			if !slices.EqualFunc(after.Entries, want, fspermtest.ACE.Equal) || after.Protected != before.Protected {
				t.Errorf("after RegainList, %s holds %s; want %s and the entry for the user", dir, after, before)
			}
			if others := fspermtest.Others(t, dir, fspermtest.Any); len(others) > 0 {
				t.Errorf("after RegainList, %s admits %v too", dir, others)
			}
		})
	}
}

// The entry goes after every entry given to the folder explicitly, and so
// after each denial among them, which it cannot override then, and before
// what the folder inherits. Whether the list is protected, and whether
// Windows worked out what it inherits, stays as it was.
func TestRegainList_KeepsEntryOrderAndControlBits(t *testing.T) {
	user := fspermtest.UserSID(t)
	mine := "(A;;" + openOnly + ";;;" + user + ")"
	for name, tt := range map[string]struct {
		list string
		at   int
	}{
		"protected and worked out":   {list: "D:PAI(D;;FA;;;BG)" + mine + "(A;;FA;;;SY)", at: 3},
		"inheriting and worked out":  {list: "D:AI(D;;FA;;;BG)" + mine + "(A;;FA;;;SY)(A;ID;FA;;;SY)(A;OICIID;FR;;;BG)", at: 3},
		"inheriting, not worked out": {list: "D:" + mine + "(A;ID;FA;;;SY)", at: 1},
		"a denial after an inherited entry": {
			list: "D:AI" + mine + "(A;ID;FA;;;SY)(D;;FA;;;BG)", at: 3,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, tt.list)
			before := fspermtest.AccessList(t, dir)
			if !before.Equal(fspermtest.ParseList(t, tt.list)) {
				t.Fatalf("%s holds %s, not %s as written, so the test proves nothing", dir, before, tt.list)
			}

			if changed, err := fsperm.RegainList(dir); err != nil || !changed {
				t.Fatalf("RegainList = %t, %v; want it changed", changed, err)
			}

			after := fspermtest.AccessList(t, dir)
			want := slices.Concat(before.Entries[:tt.at], []fspermtest.ACE{listEntry(t)}, before.Entries[tt.at:])
			if !slices.EqualFunc(after.Entries, want, fspermtest.ACE.Equal) {
				t.Errorf("after RegainList, %s holds %s; want the entry for the user at %d in %s", dir, after, tt.at, before)
			}
			if after.Protected != before.Protected || after.AutoInherited != before.AutoInherited {
				t.Errorf("after RegainList, %s is protected %t, worked out %t; want %t and %t as before",
					dir, after.Protected, after.AutoInherited, before.Protected, before.AutoInherited)
			}
		})
	}
}

// Windows does not always report a list as the folder has it. One that it has
// not worked out inheritance for it reports as protected, or with the entries
// that match what the folder above passes down as inherited. RegainList
// stores the list the folder has, with the entry added, and not the list
// Windows reports.
func TestRegainList_KeepsAListThatWindowsReportsAsAnother(t *testing.T) {
	const same = "D:(A;OICI;FA;;;SY)"
	dir := lockedFolder(t, same)
	if got := fspermtest.AccessList(t, dir); got.Equal(fspermtest.ParseList(t, same)) {
		t.Fatalf("Windows reports %s as it is, so the test proves nothing", got)
	}

	if changed, err := fsperm.RegainList(dir); err != nil || !changed {
		t.Fatalf("RegainList = %t, %v; want it changed", changed, err)
	}

	want, err := windows.SecurityDescriptorFromString(same + "(A;;0x1200a9;;;" + fspermtest.UserSID(t) + ")")
	if err != nil {
		t.Fatal(err)
	}
	stored := fspermtest.Descriptor(t, dir)
	//nolint:gosec // G103: a self-relative security descriptor, as Windows stores it
	if got := (*windows.SECURITY_DESCRIPTOR)(unsafe.Pointer(&stored[0])).String(); got != want.String() {
		t.Errorf("after RegainList, %s holds %s, want %s", dir, got, want)
	}
}

// An allow entry cannot override a denial before it, so the entry does not
// let the user list a folder whose list denies them that. The list is put
// back exactly as it was, byte for byte: removing the denial would let in
// everyone else it keeps out.
func TestRegainList_PutsBackTheListWhenADenialKeepsTheUserOut(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, store := range map[string]func(t *testing.T, dir string){
		"as Windows writes it": func(t *testing.T, dir string) {
			t.Helper()
			fspermtest.SetAccessListAsIs(t, dir, fspermtest.DenyListing(t))
		},
		"inheriting and worked out": func(t *testing.T, dir string) {
			t.Helper()
			fspermtest.SetAccessListAsIs(t, dir, "D:AI(D;;CC;;;WD)(A;;FA;;;"+user+")(A;ID;FA;;;SY)")
		},
		"given explicitly what the folder above passes down, not worked out": func(t *testing.T, dir string) {
			t.Helper()
			fspermtest.SetAccessListAsIs(t, dir, "D:(D;;CC;;;WD)(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
		},
		"for many accounts": func(t *testing.T, dir string) {
			t.Helper()
			list := "D:P(D;;CC;;;WD)(A;OICI;FA;;;" + user + ")"
			for account := range 100 {
				list += fmt.Sprintf("(A;OICI;FR;;;S-1-5-21-1000000001-1000000002-1000000003-%d)", 1001+account)
			}
			fspermtest.SetAccessListAsIs(t, dir, list)
		},
		"with unused bytes after a SID": func(t *testing.T, dir string) {
			t.Helper()
			deny := fspermtest.AllowEntry(t, "S-1-1-0", 0, windows.FILE_LIST_DIRECTORY, 0)
			deny[0] = windows.ACCESS_DENIED_ACE_TYPE
			full := fspermtest.AllowEntry(t, user, windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE, fspermtest.FullControl, 8)
			fspermtest.SetEntriesAsIs(t, dir, true, deny, full)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, "D:P(A;OICI;FA;;;"+user+")")
			store(t, dir)
			before := fspermtest.Descriptor(t, dir)

			changed, err := fsperm.RegainList(dir)

			if changed || !errors.Is(err, fsperm.ErrStillLocked) {
				t.Errorf("RegainList(%s), whose list is %s = %t, %v; want %v", dir, fspermtest.AccessList(t, dir), changed, err, fsperm.ErrStillLocked)
			}
			if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
				t.Errorf("after RegainList, the list of %s is %x; want it as it was, %x", dir, after, before)
			}
		})
	}
}

// A folder whose list the user may not change cannot be taken back, and is
// left as it is.
func TestRegainList_LeavesAFolderTheUserMayNotChange(t *testing.T) {
	dir := lockedFolder(t, "D:P(A;;"+openOnly+";;;OW)")
	before := fspermtest.Descriptor(t, dir)

	changed, err := fsperm.RegainList(dir)

	if changed || !errors.Is(err, fsperm.ErrStillLocked) {
		t.Errorf("RegainList = %t, %v; want %v", changed, err, fsperm.ErrStillLocked)
	}
	if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
		t.Errorf("after RegainList, the list of %s is %x; want it as it was, %x", dir, after, before)
	}
}

func TestRegainList_ChangesNothingInAFolderTheUserMayList(t *testing.T) {
	dir := filepath.Join(pathtest.PrivateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	before := fspermtest.Descriptor(t, dir)

	if changed, err := fsperm.RegainList(dir); changed || err != nil {
		t.Errorf("RegainList = %t, %v; want false, nil", changed, err)
	}
	if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
		t.Errorf("after RegainList, the list of %s is %x; want it as it was, %x", dir, after, before)
	}
}

// Doctor tells beforehand, changing nothing, whether the entry RegainList
// adds would let the user list the folder: a denial before it keeps it from
// that when it applies to the user, and only then. A denial of reading the
// folder's attributes, and nothing else, does not where the user may list the
// folder above, which gives them the attributes of all it holds.
func TestListableOnceRegained_TellsWhetherTheEntryWouldLetTheUserIn(t *testing.T) {
	const denyReadAttributes = "D:P(D;;LO;;;WD)"
	for name, tt := range map[string]struct {
		list string
		// above is the list of the folder above, private when empty.
		above string
		want  bool
	}{
		"a list that gives nothing":        {list: "D:P", want: true},
		"open but not list":                {list: "D:P(A;;" + openOnly + ";;;" + fspermtest.UserSID(t) + ")", want: true},
		"a denial for guests":              {list: "D:P(D;;FA;;;BG)", want: true},
		"listing denied to everyone":       {list: fspermtest.DenyListing(t)},
		"listing denied, then inherited":   {list: "D:AI(D;;CC;;;WD)(A;ID;FA;;;SY)"},
		"a denial for everyone, inherited": {list: "D:AI(A;ID;FA;;;SY)(D;ID;CC;;;WD)", want: true},
		"deny read-attributes to everyone, nothing else": {
			list: denyReadAttributes, want: true,
		},
		"the same, in a folder the user cannot list": {
			list: denyReadAttributes, above: "D:P(A;;" + openOnly + ";;;" + fspermtest.UserSID(t) + ")",
		},
		"the same, in a folder that gives the user its listing alone": {
			list: denyReadAttributes, above: "D:P(A;;CC;;;" + fspermtest.UserSID(t) + ")", want: true,
		},
		// The folder above gives nothing else a listing asks for.
		"deny reading extended attributes to everyone, nothing else": {list: "D:P(D;;SW;;;WD)"},
		"deny synchronizing to everyone, nothing else":               {list: "D:P(D;;0x100000;;;WD)"},
		// A folder without an access list admits everyone already, and
		// RegainList has no entry to add to it.
		"no access list at all": {list: "D:NO_ACCESS_CONTROL"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := lockedFolder(t, tt.list)
			if tt.above != "" {
				above := filepath.Dir(dir)
				fspermtest.SetAccessListAsIs(t, above, tt.above)
				t.Cleanup(func() { _ = fsperm.PassDown(above) })
			}
			before := fspermtest.Descriptor(t, dir)

			got, err := fsperm.ListableOnceRegained(dir)

			if err != nil || got != tt.want {
				t.Errorf("ListableOnceRegained(%s), whose list is %s = %t, %v; want %t", dir, tt.list, got, err, tt.want)
			}
			if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
				t.Errorf("ListableOnceRegained changed the list of %s to %x from %x", dir, after, before)
			}
			// What it tells is what RegainList, which opens the folder, does.
			if changed, err := fsperm.RegainList(dir); changed != tt.want || err != nil && !errors.Is(err, fsperm.ErrStillLocked) {
				t.Errorf("RegainList(%s), whose list is %s = %t, %v; want %t", dir, tt.list, changed, err, tt.want)
			}
		})
	}
}

// The entry goes after the denials a folder was given explicitly, and before
// those it inherited. Where Windows has not worked out what a folder
// inherits, it reports entries as inherited that the folder was given
// explicitly, when the folder above passes the same down. The answer must be
// the one RegainList comes to, which goes by the list the folder has.
func TestListableOnceRegained_AgreesWithRegainListWhereWindowsReportsAnotherList(t *testing.T) {
	user := fspermtest.UserSID(t)
	trio := "(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	dir := lockedFolder(t, "D:P"+trio)
	above := filepath.Dir(dir)
	fspermtest.SetAccessListAsIs(t, above, "D:P(D;OICIIO;CC;;;WD)"+trio)
	t.Cleanup(func() { _ = fsperm.PrivateHere(above) })
	const denied = "D:(D;OICI;CC;;;WD)"
	fspermtest.SetAccessListAsIs(t, dir, denied+trio)
	if got := fspermtest.AccessList(t, dir); got.Equal(fspermtest.ParseList(t, denied+trio)) {
		t.Fatalf("Windows reports %s as it is, so the test proves nothing", got)
	}

	if got, err := fsperm.ListableOnceRegained(dir); err != nil || got {
		t.Errorf("ListableOnceRegained = %t, %v; want false", got, err)
	}
	if changed, err := fsperm.RegainList(dir); changed || !errors.Is(err, fsperm.ErrStillLocked) {
		t.Errorf("RegainList = %t, %v; want %v", changed, err, fsperm.ErrStillLocked)
	}
}

// OwnerName names whoever owns a folder: a folder the test makes belongs to
// its account, or to Administrators when it runs elevated.
func TestOwnerName_NamesTheOwnerOfAFolder(t *testing.T) {
	dir := lockedFolder(t, "D:P")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	var owners []string
	for _, sid := range []*windows.SID{user.User.Sid, admins} {
		account, domain, _, err := sid.LookupAccount("")
		if err != nil {
			t.Fatal(err)
		}
		owners = append(owners, domain+`\`+account)
	}

	if got, err := fsperm.OwnerName(dir); err != nil || !slices.Contains(owners, got) {
		t.Errorf("OwnerName(%s) = %q, %v; want one of %q", dir, got, err, owners)
	}
	if _, err := fsperm.OwnerName(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OwnerName of a missing folder = %v, want an error that matches fs.ErrNotExist", err)
	}
}

// The advice gives a command to paste only for a path no shell an
// administrator may paste it into reads as another: cmd expands %VAR% and,
// with delayed expansion, !VAR!, PowerShell expands $name and `-escapes
// inside double quotes and takes typographic double quotes for quotes, and a
// control character ends or changes the line. A format character, such as a
// bidirectional override or a zero-width space, shows the path otherwise
// than the command acts on it. A path holding any of those gets the tool's
// name and what to reset instead.
func TestResetAdvice_QuotesThePathOrNamesTheTool(t *testing.T) {
	for _, dir := range []string{
		`D:\tools\loadline`, `D:\shared tools\loadline`, `D:\R&D\loadline`, `D:\it's\loadline`, `D:\Zoë Ōta 山田\loadline`,
	} {
		if got, want := fsperm.ResetAdvice(dir), `reset it with icacls "`+dir+`" /reset`; got != want {
			t.Errorf("ResetAdvice(%q) = %q, want %q", dir, got, want)
		}
	}
	for _, dir := range []string{
		`D:\"quoted"\loadline`, `D:\%USERPROFILE%\loadline`, `D:\$work\loadline`, `D:\wow!\loadline`, "D:\\`tick\\loadline",
		`D:\“left\loadline`, `D:\right”\loadline`, `D:\„low\loadline`, "D:\\bell\a\\loadline", "D:\\line\nbreak\\loadline",
		"D:\\right\u202eto left\\loadline", "D:\\isolated\u2066part\u2069\\loadline", "D:\\zero\u200bwidth\\loadline",
	} {
		if got, want := fsperm.ResetAdvice(dir), "reset the permissions of "+dir+" with icacls"; got != want {
			t.Errorf("ResetAdvice(%q) = %q, want %q", dir, got, want)
		}
	}
}
