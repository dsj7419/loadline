package fsperm

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// fileDeleteChildRight is FILE_DELETE_CHILD, the right to delete or rename
// what a folder holds, which x/sys/windows does not name.
const fileDeleteChildRight = windows.ACCESS_MASK(0x40)

// exposedFolder returns a private folder the test created, so that only an
// entry a test adds lets anyone else in.
func exposedFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "loadline")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A right beyond reading and listing, held by anyone but the user, SYSTEM,
// Administrators or TrustedInstaller, is write access, however it is spelled.
// Reading and listing alone is not.
func TestOthersCouldWrite_CountsEveryRightBeyondReadingAndListing(t *testing.T) {
	for name, tt := range map[string]struct {
		mask windows.ACCESS_MASK
		want bool
	}{
		"write data":         {windows.FILE_WRITE_DATA, true},
		"append data":        {windows.FILE_APPEND_DATA, true},
		"write attributes":   {windows.FILE_WRITE_ATTRIBUTES, true},
		"write EA":           {windows.FILE_WRITE_EA, true},
		"delete":             {windows.DELETE, true},
		"delete child":       {fileDeleteChildRight, true},
		"change permissions": {windows.WRITE_DAC, true},
		"take ownership":     {windows.WRITE_OWNER, true},
		"modify":             {windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE, true},
		"full control":       {fileAllAccess, true},
		"generic write":      {windows.GENERIC_WRITE, true},
		"read data":          {windows.FILE_READ_DATA, false},
		"read EA":            {windows.FILE_READ_EA, false},
		"read attributes":    {windows.FILE_READ_ATTRIBUTES, false},
		"traverse":           {windows.FILE_EXECUTE, false},
		"read permissions":   {windows.READ_CONTROL, false},
		"read and list":      {readAndList, false},
		"generic read":       {windows.GENERIC_READ, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := exposedFolder(t)
			fspermtest.Grant(t, dir, tt.mask, windows.NO_INHERITANCE)

			got, err := OthersCouldWrite(dir)
			if err != nil || got != tt.want {
				t.Errorf("OthersCouldWrite with others granted %s = %t, %v; want %t", name, got, err, tt.want)
			}
		})
	}
}

// A private folder lets nobody else in, so nobody else could write to it.
func TestOthersCouldWrite_IsFalseForAPrivateFolder(t *testing.T) {
	dir := exposedFolder(t)

	if got, err := OthersCouldWrite(dir); err != nil || got {
		t.Errorf("OthersCouldWrite of a private folder = %t, %v; want false", got, err)
	}
}

// An entry that only what the folder holds inherits gives the folder itself
// nothing, so it is not write access to the folder.
func TestOthersCouldWrite_IgnoresAnInheritOnlyEntry(t *testing.T) {
	dir := exposedFolder(t)
	fspermtest.Grant(t, dir, fspermtest.Write, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT|windows.INHERIT_ONLY)

	if got, err := OthersCouldWrite(dir); err != nil || got {
		t.Errorf("OthersCouldWrite with an inherit-only write entry = %t, %v; want false", got, err)
	}
}

// A null access list, which a tool that resets one can leave, lets everyone
// do anything, write included.
func TestOthersCouldWrite_IsTrueWithNoAccessList(t *testing.T) {
	dir := t.TempDir()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, nil, nil); err != nil {
		t.Fatalf("give %s a null access list: %v", dir, err)
	}

	if got, err := OthersCouldWrite(dir); err != nil || !got {
		t.Errorf("OthersCouldWrite with no access list = %t, %v; want true", got, err)
	}
}

// SYSTEM, Administrators and TrustedInstaller are trusted with a file of
// Loadline's, so full control for any of them is not write access by someone
// else; the user and the system own the folders a data directory sits under.
func TestOthersCouldWrite_TrustsTheSystemAdministratorsAndTrustedInstaller(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, sid := range map[string]string{
		"SYSTEM":           "SY",
		"Administrators":   "BA",
		"TrustedInstaller": trustedInstallerSID,
	} {
		t.Run(name, func(t *testing.T) {
			dir := exposedFolder(t)
			fspermtest.SetAccessListAsIs(t, dir, "D:P(A;;FA;;;"+user+")(A;;FA;;;"+sid+")")

			if got, err := OthersCouldWrite(dir); err != nil || got {
				t.Errorf("OthersCouldWrite with full control for %s = %t, %v; want false", name, got, err)
			}
		})
	}
}

// OWNER RIGHTS gives its rights to whoever owns the folder, so a write right
// for it is the owner's own, not someone else's — however the owner may be
// kept from the folder in other ways.
func TestOthersCouldWrite_DoesNotCountOwnerRights(t *testing.T) {
	dir := exposedFolder(t)
	fspermtest.SetAccessListAsIs(t, dir, "D:P(A;;FA;;;"+fspermtest.UserSID(t)+")(A;;WD;;;OW)")

	if got, err := OthersCouldWrite(dir); err != nil || got {
		t.Errorf("OthersCouldWrite with a WRITE_DAC entry for OWNER RIGHTS = %t, %v; want false", got, err)
	}
}

// Another account with write access is someone else who could write.
func TestOthersCouldWrite_IsTrueForAnotherAccount(t *testing.T) {
	dir := exposedFolder(t)
	// A made-up account of this machine's own domain: any write right for it
	// is write access by someone the user is not.
	fspermtest.SetAccessListAsIs(t, dir, "D:P(A;;FA;;;"+fspermtest.UserSID(t)+")(A;;0x1301bf;;;S-1-5-21-1-2-3-1099)")

	if got, err := OthersCouldWrite(dir); err != nil || !got {
		t.Errorf("OthersCouldWrite with another account granted modify = %t, %v; want true", got, err)
	}
}

// OthersCouldWrite reports the error for a path it cannot read, rather than a
// false negative.
func TestOthersCouldWrite_FailsForAMissingPath(t *testing.T) {
	if _, err := OthersCouldWrite(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("OthersCouldWrite of a missing path = nil error, want it to fail")
	}
}
