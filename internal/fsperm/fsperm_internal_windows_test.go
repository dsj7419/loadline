package fsperm

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// An access list can hold generic rights, which Windows turns into what they
// stand for on a file. The folder checks must count them the same.
func TestFileRights_CountsGenericRightsAsWhatTheyStandFor(t *testing.T) {
	tests := []struct {
		name string
		mask windows.ACCESS_MASK
		want windows.ACCESS_MASK
		not  windows.ACCESS_MASK
	}{
		{name: "all", mask: windows.GENERIC_ALL, want: windows.DELETE | fileDeleteChild},
		{name: "write", mask: windows.GENERIC_WRITE, want: windows.FILE_WRITE_DATA, not: windows.DELETE | fileDeleteChild},
		{name: "read", mask: windows.GENERIC_READ, want: windows.FILE_READ_DATA, not: windows.DELETE},
		{name: "execute", mask: windows.GENERIC_EXECUTE, want: windows.FILE_EXECUTE, not: windows.DELETE},
		{name: "specific", mask: windows.DELETE, want: windows.DELETE, not: windows.GENERIC_ALL},
	}
	for _, tt := range tests {
		got := fileRights(tt.mask)
		if got&tt.want != tt.want || got&tt.not != 0 {
			t.Errorf("fileRights(%s) = %#x, want %#x in it and none of %#x", tt.name, got, tt.want, tt.not)
		}
	}
}

// ownedBySID makes path, for the rest of the test, read as owned by sid: an
// account that is not elevated cannot give a folder another owner. The walk
// asks for a folder's owner by the names it was given, and again as the
// system resolves them, which spells a short 8.3 name in full; both name
// path.
func ownedBySID(t *testing.T, path string, sid *windows.SID) {
	t.Helper()
	owned, err := Resolved(path)
	if err != nil {
		t.Fatal(err)
	}
	previous := ownerOf
	ownerOf = func(p string) (*windows.SID, error) {
		if asked, err := Resolved(p); err == nil && samePath(asked, owned) {
			return sid, nil
		}
		return previous(p)
	}
	t.Cleanup(func() { ownerOf = previous })
}

// The owner of a folder may always change its permissions, and so give
// themselves the right to delete or rename it, or what it holds. A data
// directory, or a folder above it, owned by anyone but the user, SYSTEM,
// Administrators or TrustedInstaller is refused.
func TestMovableAncestor_RefusesAFolderThatBelongsToSomeoneElse(t *testing.T) {
	users := fspermtest.WellKnown(t, windows.WinAuthenticatedUserSid)
	for _, where := range []string{"the data directory", "the folder that holds it", "a folder further up"} {
		t.Run(where, func(t *testing.T) {
			top := t.TempDir()
			if err := Private(top); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(top, "tools", "inner", "loadline")
			if err := MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			owned := map[string]string{
				"the data directory":       dir,
				"the folder that holds it": filepath.Dir(dir),
				"a folder further up":      filepath.Dir(filepath.Dir(dir)),
			}[where]
			ownedBySID(t, owned, users)

			got, err := MovableAncestor(dir, top)

			if want := owned + " belongs to " + accountName(users) + ", who"; err != nil || !strings.HasPrefix(got.Problem, want) {
				t.Errorf("MovableAncestor = %+v, %v; want it to start %q", got, err, want)
			}
			if want := (Owner{Name: accountName(users)}); got.Folder != owned || got.Owner != want {
				t.Errorf("MovableAncestor = %+v; want the folder %s, and its owner %+v", got, owned, want)
			}
		})
	}
}

// sidOf parses text, a SID in its S-1-… form.
func sidOf(t *testing.T, text string) *windows.SID {
	t.Helper()
	sid, err := windows.StringToSid(text)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

// After a profile was moved or restored, its folders can keep as their owner
// the SID of an account this computer no longer has. ForeignOwner says an
// owner is gone only when that is sure. This computer names its own accounts
// itself, and never gives a new one an old one's RID, so a SID of its own
// account domain, plus one RID, that it cannot name is gone. One of another
// domain may be an account whose domain controller does not answer right
// now, and an account it can name may still sign in.
func TestForeignOwner_TellsAnAccountThisComputerNoLongerHas(t *testing.T) {
	domain, err := machineDomain()
	if err != nil {
		t.Fatal(err)
	}
	gone := domain.String() + "-4242"
	for _, tt := range []struct {
		name, sid string
		want      Owner
	}{
		{"an account of this computer's own that it no longer has", gone, Owner{Name: gone, Gone: true}},
		{"an account of another domain", "S-1-5-21-1-2-3-4242", Owner{Name: "S-1-5-21-1-2-3-4242 (an account this computer cannot name right now)"}},
		{"Guests", "S-1-5-32-546", Owner{Name: accountName(sidOf(t, "S-1-5-32-546"))}},
		{"a SID below this computer's domain that is none of its accounts", gone + "-1", Owner{Name: gone + "-1 (an account this computer cannot name right now)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			ownedBySID(t, dir, sidOf(t, tt.sid))

			got, err := ForeignOwner(dir)

			if err != nil || got != tt.want {
				t.Errorf("ForeignOwner of a folder %s owns = %+v, %v; want %+v", tt.sid, got, err, tt.want)
			}
		})
	}
}

// lookUpAs makes ForeignOwner name each owner with lookup, for the rest of
// the test.
func lookUpAs(t *testing.T, lookup func(*windows.SID) (account, domain string, use uint32, err error)) {
	t.Helper()
	previous := lookupAccount
	lookupAccount = lookup
	t.Cleanup(func() { lookupAccount = previous })
}

// The answers no computer at hand gives on cue. An account Windows says was
// deleted is gone, of whichever domain, and named by its SID when Windows
// gives it no name. One of this computer's own that it cannot look up for
// another reason than that no account answers to it, or any whose
// computer's own account domain cannot be told, may still exist.
func TestForeignOwner_SaysAnAccountIsGoneOnlyWhenWindowsIsSure(t *testing.T) {
	domain, err := machineDomain()
	if err != nil {
		t.Fatal(err)
	}
	gone := domain.String() + "-4242"
	const elsewhere = "S-1-5-21-1-2-3-4242"
	cannotName := Owner{Name: gone + " (an account this computer cannot name right now)"}
	for _, tt := range []struct {
		name            string
		sid             string
		account, domain string
		use             uint32
		lookupErr       error
		domainFailed    bool
		want            Owner
	}{
		{name: "a deleted account of this computer's", sid: gone, account: "former", domain: "OLD-PC", use: windows.SidTypeDeletedAccount, want: Owner{Name: `OLD-PC\former`, Gone: true}},
		{name: "a deleted account of another domain", sid: elsewhere, account: "former", domain: "OLD-DOMAIN", use: windows.SidTypeDeletedAccount, want: Owner{Name: `OLD-DOMAIN\former`, Gone: true}},
		{name: "a deleted account Windows gives no name", sid: elsewhere, use: windows.SidTypeDeletedAccount, want: Owner{Name: elsewhere, Gone: true}},
		{name: "a user account", sid: gone, account: "former", domain: "OLD-PC", use: windows.SidTypeUser, want: Owner{Name: `OLD-PC\former`}},
		{name: "an account of its own it cannot look up right now", sid: gone, lookupErr: windows.ERROR_TRUSTED_RELATIONSHIP_FAILURE, want: cannotName},
		{name: "an account no account answers to, when its own domain cannot be told", sid: gone, lookupErr: windows.ERROR_NONE_MAPPED, domainFailed: true, want: cannotName},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lookUpAs(t, func(*windows.SID) (string, string, uint32, error) {
				if tt.lookupErr != nil {
					return "", "", 0, tt.lookupErr
				}
				return tt.account, tt.domain, tt.use, nil
			})
			if tt.domainFailed {
				previous := machineDomain
				machineDomain = func() (*windows.SID, error) { return nil, errors.New("this computer cannot be named") }
				t.Cleanup(func() { machineDomain = previous })
			}
			dir := t.TempDir()
			ownedBySID(t, dir, sidOf(t, tt.sid))

			got, err := ForeignOwner(dir)

			if err != nil || got != tt.want {
				t.Errorf("ForeignOwner = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// An account of this computer's own is its account domain's SID with one
// RID after it, and nothing else: not one more, nor a SID whose parts only
// start the same.
func TestAccountOfThisComputer_IsItsDomainPlusOneRID(t *testing.T) {
	previous := machineDomain
	machineDomain = func() (*windows.SID, error) { return windows.StringToSid("S-1-5-21-1-2-3") }
	t.Cleanup(func() { machineDomain = previous })
	for sid, want := range map[string]bool{
		"S-1-5-21-1-2-3-5":          true,
		"S-1-5-21-1-2-3-4294967295": true,
		"S-1-5-21-1-2-3":            false,
		"S-1-5-21-1-2-3-5-6":        false,
		"S-1-5-21-1-2-34-5":         false,
		"S-1-5-21-1-2-30":           false,
		"S-1-5-22-1-2-3-5":          false,
		"S-1-5-21-0-1-2-3-5":        false,
	} {
		if got := accountOfThisComputer(sidOf(t, sid)); got != want {
			t.Errorf("accountOfThisComputer(%s), of S-1-5-21-1-2-3 = %t; want %t", sid, got, want)
		}
	}
}

func TestMovableAncestor_TakesTheOwnersThatMayTakeAnyFolderAnyway(t *testing.T) {
	trustedInstaller, err := windows.StringToSid(trustedInstallerSID)
	if err != nil {
		t.Fatal(err)
	}
	for name, owner := range map[string]*windows.SID{
		"SYSTEM":           fspermtest.WellKnown(t, windows.WinLocalSystemSid),
		"Administrators":   fspermtest.WellKnown(t, windows.WinBuiltinAdministratorsSid),
		"TrustedInstaller": trustedInstaller,
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			if err := Private(top); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(top, "tools", "loadline")
			if err := MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			ownedBySID(t, dir, owner)
			ownedBySID(t, filepath.Dir(dir), owner)

			if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
				t.Errorf("MovableAncestor = %+v, %v; want none for folders %s owns", got, err, name)
			}
		})
	}
}

// A folder found among those that really hold the directory, through a
// junction, is named as the system resolves it, as is its owner, and the
// report says where the directory really is.
func TestMovableAncestor_NamesAFolderThatReallyHoldsTheDirectory(t *testing.T) {
	top := t.TempDir()
	if err := Private(top); err != nil {
		t.Fatal(err)
	}
	holder := filepath.Join(top, "real")
	target := filepath.Join(holder, "Local")
	profile := filepath.Join(top, "profile")
	for _, folder := range []string{target, profile} {
		if err := MkdirAll(folder); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(profile, "Local")
	fspermtest.Junction(t, local, target)
	dir := filepath.Join(local, "loadline")
	users := fspermtest.WellKnown(t, windows.WinAuthenticatedUserSid)
	ownedBySID(t, holder, users)

	got, err := MovableAncestor(dir, top)

	heldHolder, heldTarget := mustFinalPath(t, holder), mustFinalPath(t, target)
	want := Movable{
		Folder: heldHolder,
		Problem: dir + " is really " + filepath.Join(heldTarget, "loadline") + ", and " + heldHolder + " belongs to " + accountName(users) +
			", who can give themselves the right to delete or rename it, or what it holds",
		Owner: Owner{Name: accountName(users)},
	}
	if err != nil || got != want {
		t.Errorf("MovableAncestor = %+v, %v;\nwant %+v", got, err, want)
	}

	t.Run("no folder is trusted by a relative name, here that of the target", func(t *testing.T) {
		// Without a top, the folders above the temporary one are judged too.
		if got, err := MovableAncestor(dir, ""); err != nil || got != want {
			skiptest.OutsideCI(t, "a folder above %s is refused first (%+v, %v), so the test proves nothing", top, got, err)
		}
		t.Chdir(holder)

		got, err := MovableAncestor(dir, "Local")

		if err != nil || got != want {
			t.Errorf("MovableAncestor = %+v, %v;\nwant %+v", got, err, want)
		}
	})
}

// The path of a volume's root ends in a separator, and that of a share is as
// good without one.
func TestTakenForAnother_PassesEachFolderOfAnOrdinaryPath(t *testing.T) {
	for _, dir := range []string{
		`D:\loadline`, `D:\my work\v1.2\ x\.config\loadline`, `D:\ACMEWO~1\loadline`, `D:\nullify\loadline`,
		`\\server\share`, `\\server\share\loadline`, `\\server\share \work\loadline`,
		`\\?\D:\work\loadline`, `\\?\UNC\server\share\work\loadline`, `\\?\Volume{0a1b2c3d-0000-0000-0000-100000000000}\work\loadline`,
	} {
		for folder := dir; ; folder = filepath.Dir(folder) {
			if err := takenForAnother(folder); err != nil {
				t.Errorf("takenForAnother(%s) = %v; want none", folder, err)
			}
			if filepath.Dir(folder) == folder {
				break
			}
		}
	}
}

// A path that the system resolves can have a name that ends in a single dot,
// which Windows drops before a separator too.
func TestTakenForAnother_SaysWhyOfADotBeforeASeparator(t *testing.T) {
	err := takenForAnother(`D:\open.\loadline`)

	want := `Windows drops the blanks and dots at the end of a name and takes "D:\open.\loadline" for "D:\open\loadline"` + cannotTell
	if err == nil || err.Error() != want {
		t.Errorf("takenForAnother = %v; want %s", err, want)
	}
}

// A junction whose name differs from the folder it leads to only in letters
// that Unicode folds together, and NTFS keeps apart, leads into another
// folder all the same: the folders that really hold the directory are judged
// too, and the one that lets others in is found.
func TestMovableAncestor_JudgesTheFoldersThatReallyHoldTheDirectoryWhenTheirNameFoldsToTheLinks(t *testing.T) {
	for name, pair := range foldedNames {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			if err := Private(top); err != nil {
				t.Fatal(err)
			}
			given, holder := foldedFolders(t, top, pair)
			target := filepath.Join(holder, "Local")
			if err := MkdirAll(target); err != nil {
				t.Fatal(err)
			}
			local := filepath.Join(given, "Local")
			fspermtest.Junction(t, local, target)
			dir := filepath.Join(local, "loadline")
			fspermtest.Grant(t, holder, fileDeleteChild, windows.NO_INHERITANCE)

			got, err := MovableAncestor(dir, top)

			heldHolder := mustFinalPath(t, holder)
			want := Movable{
				Folder: heldHolder,
				Problem: dir + " is really " + filepath.Join(mustFinalPath(t, target), "loadline") + ", and " + heldHolder +
					" lets " + fspermtest.AuthenticatedUsers(t) + " delete or rename the folders in it",
			}
			if err != nil || got != want {
				t.Errorf("MovableAncestor = %+v, %v;\nwant %+v", got, err, want)
			}
		})
	}
}

func mustFinalPath(t *testing.T, path string) string {
	t.Helper()
	final, err := finalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return final
}

// OwnerName names the owners ForeignOwner leaves out too: a folder that keeps
// its user out and belongs to Administrators, as one made in an elevated
// shell does, is theirs to put right.
func TestOwnerName_NamesTheOwnersLoadlineTrustsToo(t *testing.T) {
	trustedInstaller, err := windows.StringToSid(trustedInstallerSID)
	if err != nil {
		t.Fatal(err)
	}
	for name, owner := range map[string]*windows.SID{
		"SYSTEM":           fspermtest.WellKnown(t, windows.WinLocalSystemSid),
		"Administrators":   fspermtest.WellKnown(t, windows.WinBuiltinAdministratorsSid),
		"TrustedInstaller": trustedInstaller,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ownedBySID(t, dir, owner)

			if got, err := OwnerName(dir); err != nil || got != accountName(owner) {
				t.Errorf("OwnerName = %q, %v; want %q", got, err, accountName(owner))
			}
		})
	}
}

// The folder the walk is told to trust is not judged, its owner included.
func TestMovableAncestor_DoesNotJudgeTheOwnerOfTheFolderItTrusts(t *testing.T) {
	top := t.TempDir()
	if err := Private(top); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(top, "loadline")
	ownedBySID(t, top, fspermtest.WellKnown(t, windows.WinAuthenticatedUserSid))

	if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
		t.Errorf("MovableAncestor = %+v, %v; want none", got, err)
	}
}

// GetFinalPathNameByHandle names a folder in the \\?\ form, which the walk
// and what it reports use without the prefix.
func TestDOSPath_TakesOffTheExtendedLengthPrefix(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\C:\Users\me\AppData\Local`: `C:\Users\me\AppData\Local`,
		`\\?\D:\`:                       `D:\`,
		`\\?\UNC\server\share\loadline`: `\\server\share\loadline`,
		`C:\plain`:                      `C:\plain`,
	} {
		if got := dosPath(in); got != want {
			t.Errorf("dosPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every volume has a GUID name, but only one with a drive letter, or a folder
// it is mounted in, has a DOS name for GetFinalPathNameByHandle to give. So a
// volume has no drive letter only when the path on its DOS name could not be
// had and the path on its GUID name could. When neither could, the file
// system cannot say where the path leads at all.
func TestNoDriveLetter(t *testing.T) {
	refused := errors.New("the file system cannot say")
	for _, tt := range []struct {
		name            string
		dosErr, guidErr error
		want            bool
	}{
		{"both names", nil, nil, false},
		{"the DOS name alone", nil, refused, false},
		{"the GUID name alone", windows.ERROR_PATH_NOT_FOUND, nil, true},
		{"neither name", windows.ERROR_PATH_NOT_FOUND, refused, false},
	} {
		if got := noDriveLetter(tt.dosErr, tt.guidErr); got != tt.want {
			t.Errorf("noDriveLetter(%v, %v), %s = %t, want %t", tt.dosErr, tt.guidErr, tt.name, got, tt.want)
		}
	}
}

// Some RAM disks, container mounts and network redirectors get no drive
// letter. The folders that really hold a data directory there cannot be
// found by a name Loadline judges, so it is refused, in words that say why
// and where to put it instead.
func TestMovableAncestor_SaysWhenTheVolumeHasNoDriveLetter(t *testing.T) {
	previous := resolve
	resolve = func(path string) (string, error) { return "", fmt.Errorf("resolve %s: %w", path, ErrNoDriveLetter) }
	t.Cleanup(func() { resolve = previous })
	top := t.TempDir()
	dir := filepath.Join(top, "loadline")

	got, err := MovableAncestor(dir, top)

	want := dir + " is on a volume Windows gives no drive letter to, as some RAM disks, container mounts and network redirectors are, " +
		"so Loadline cannot check the folders that hold it: set LOADLINE_HOME to a folder on a disk with a drive letter, such as one in your user profile"
	if got != (Movable{}) || err == nil || err.Error() != want || !errors.Is(err, ErrNoDriveLetter) {
		t.Errorf("MovableAncestor = %+v, %v; want the error %q, which wraps ErrNoDriveLetter", got, err, want)
	}
}

// The owner tests replace ownerOf, so the real reader runs elsewhere only on
// what the test's own account owns. These read real owners that are not it:
// the Windows folder is TrustedInstaller's, the folder of the user profiles
// SYSTEM's, and a file of the test's whose group is set apart from its
// owner reads as the test's account's still (as Administrators' when the
// test runs elevated).
func TestOwnerOf_ReadsTheRealOwner(t *testing.T) {
	trustedInstaller, err := windows.StringToSid(trustedInstallerSID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(t.TempDir(), "mine")
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	users := fspermtest.WellKnown(t, windows.WinBuiltinUsersSid)
	if err := windows.SetNamedSecurityInfo(mine, windows.SE_FILE_OBJECT, windows.GROUP_SECURITY_INFORMATION, nil, users, nil, nil); err != nil {
		t.Fatalf("give %s another group: %v", mine, err)
	}

	for path, owners := range map[string][]*windows.SID{
		os.Getenv("SystemRoot"):           {trustedInstaller},
		filepath.Dir(os.Getenv("PUBLIC")): {fspermtest.WellKnown(t, windows.WinLocalSystemSid)},
		mine:                              {user.User.Sid, fspermtest.WellKnown(t, windows.WinBuiltinAdministratorsSid)},
	} {
		got, err := ownerOf(path)
		if err != nil || !slices.ContainsFunc(owners, got.Equals) {
			t.Errorf("ownerOf(%s) = %v, %v; want one of %v", path, got, err, owners)
		}
	}
}

// writeFiles creates each of paths, holding a byte.
func writeFiles(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// replaceReadFileID makes Inspect read each file's ID with read, for the rest
// of the test.
func replaceReadFileID(t *testing.T, read func(windows.Handle) (FileID, error)) {
	t.Helper()
	previous := readFileID
	readFileID = read
	t.Cleanup(func() { readFileID = previous })
}

// ReFS gives each file a 128-bit ID, and two files' IDs can differ only above
// their low 64 bits. Inspect keeps the whole ID, and tells such files apart.
// No volume at hand numbers files so, so the IDs read are rewritten: the low
// 64 bits the same for every file, and above them, the low 64 bits the real
// IDs differ in.
func TestInspect_TellsApartIDsThatDifferOnlyAboveTheLow64Bits(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "token"), filepath.Join(dir, ".token-9")
	writeFiles(t, a, b)
	readTheVolumes := readFileID
	replaceReadFileID(t, func(handle windows.Handle) (FileID, error) {
		id, err := readTheVolumes(handle)
		if err != nil {
			return FileID{}, err
		}
		var rewritten [16]byte
		copy(rewritten[:8], "sharedlo")
		copy(rewritten[8:], id.id[:8])
		return FullFileID(id.volume, rewritten), nil
	})

	gotA, errA := Inspect(a)
	gotB, errB := Inspect(b)

	if errA != nil || errB != nil {
		t.Fatalf("Inspect = %v, %v", errA, errB)
	}
	if [8]byte(gotA.ID.id[:8]) != [8]byte(gotB.ID.id[:8]) {
		t.Fatalf("the IDs read differ in their low 64 bits, %+v and %+v, so the test proves nothing", gotA.ID, gotB.ID)
	}
	if gotA.ID == gotB.ID {
		t.Errorf("Inspect(%s).ID = Inspect(%s).ID = %+v; want two files told apart by the bits above the low 64", a, b, gotA.ID)
	}
	if again, err := Inspect(a); err != nil || again.ID != gotA.ID {
		t.Errorf("Inspect(%s) again = %+v, %v; want the same ID, %+v", a, again, err, gotA.ID)
	}
}

// indexOf returns the ID of path as its file index and the volume's 32-bit
// serial number give it.
func indexOf(t *testing.T, path string) FileID {
	t.Helper()
	handle, err := openItself(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		t.Fatal(err)
	}
	return indexFileID(uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32|uint64(info.FileIndexLow))
}

// NTFS gives every file its full ID: its file index widened to 128 bits,
// beside the volume's 64-bit serial number, whose low 32 bits are the serial
// number that comes with the index. Inspect reads that full ID there, each
// number where FILE_ID_INFO keeps it, rather than falling back.
func TestInspect_ReadsTheFullIDOnNTFS(t *testing.T) {
	dir := t.TempDir()
	if fileSystem := fileSystemOf(t, dir); fileSystem != "NTFS" {
		t.Skipf("%s is on %s, not NTFS", dir, fileSystem)
	}
	file := filepath.Join(dir, "token")
	writeFiles(t, file)
	index := indexOf(t, file)

	got, err := Inspect(file)

	if err != nil || got.ID.form != fullID || got.ID.id != index.id || got.ID.volume&0xffffffff != index.volume {
		t.Errorf("Inspect = %+v, %v; want the full ID, of the same numbers as the index %+v", got, err, index)
	}
}

// The full ID comes from a call that a volume refuses when it cannot give
// it, with an error that depends on its file system and driver. Whatever the
// refusal, Inspect reads the file index instead, as it did before it read the
// full ID, so it works wherever it worked then.
func TestInspect_FallsBackToTheFileIndexWhenTheFullIDCannotBeRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	writeFiles(t, file)
	want := indexOf(t, file)

	for name, refusal := range map[string]windows.Errno{
		"ERROR_INVALID_PARAMETER":    windows.ERROR_INVALID_PARAMETER,
		"ERROR_NOT_SUPPORTED":        windows.ERROR_NOT_SUPPORTED,
		"ERROR_INVALID_FUNCTION":     windows.ERROR_INVALID_FUNCTION,
		"ERROR_ACCESS_DENIED":        windows.ERROR_ACCESS_DENIED,
		"ERROR_CALL_NOT_IMPLEMENTED": windows.ERROR_CALL_NOT_IMPLEMENTED,
	} {
		t.Run(name, func(t *testing.T) {
			refuses := func(windows.Handle, uint32, *byte, uint32) error { return refusal }
			replaceReadFileID(t, func(handle windows.Handle) (FileID, error) { return fileIDByHandle(handle, refuses) })

			got, err := Inspect(file)

			if err != nil || got.ID != want || got.Names != 1 || got.Link || got.Folder {
				t.Errorf("Inspect = %+v, %v; want a file of one name whose ID is its index, %+v", got, err, want)
			}
		})
	}
}

// ReFS, which a Dev Drive uses, numbers files with 128 bits. On a ReFS volume
// Inspect reads every ID in full: two files differ, and a file's second name
// has its ID. CI makes such a volume and names a folder on it in
// LOADLINE_TEST_REFS_DIR.
func TestInspect_OnReFS(t *testing.T) {
	dir := reFSDir(t)
	a, b, second := filepath.Join(dir, "token"), filepath.Join(dir, ".token-9"), filepath.Join(dir, "second")
	writeFiles(t, a, b)
	if err := os.Link(a, second); err != nil {
		t.Fatalf("give %s a second name on ReFS: %v", a, err)
	}

	ids := make(map[string]FileID)
	for _, path := range []string{a, b, second} {
		got, err := Inspect(path)
		if err != nil {
			t.Fatalf("Inspect(%s): %v", path, err)
		}
		if got.ID.form != fullID {
			t.Errorf("Inspect(%s).ID = %+v; want it read in full", path, got.ID)
		}
		ids[path] = got.ID
	}

	if ids[a] == ids[b] {
		t.Errorf("Inspect(%s).ID = Inspect(%s).ID = %+v; want two files told apart", a, b, ids[a])
	}
	if ids[second] != ids[a] {
		t.Errorf("Inspect(%s).ID = %+v; want its file's ID, %+v", second, ids[second], ids[a])
	}
}

// reFSDir returns a new folder inside the one LOADLINE_TEST_REFS_DIR names,
// removed when the test ends. It skips the test when the variable is unset or
// empty. Once it is set, whoever set it means the test to run there, so a
// folder that is missing, is not on ReFS, or cannot hold a new folder fails
// the test rather than letting it pass untested.
func reFSDir(t *testing.T) string {
	t.Helper()
	root := os.Getenv("LOADLINE_TEST_REFS_DIR")
	if root == "" {
		t.Skip("LOADLINE_TEST_REFS_DIR is unset; set it to a folder on a ReFS volume, such as a Dev Drive, to run this test")
	}
	info, err := os.Stat(root) //nolint:gosec // G703: root is the folder whoever runs the tests sets aside for them
	switch {
	case err != nil:
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) names no folder: %v", root, err)
	case !info.IsDir():
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) names a file, not a folder", root)
	}
	if fileSystem := fileSystemOf(t, root); fileSystem != "ReFS" {
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) is on %s, not ReFS", root, fileSystem)
	}
	dir, err := os.MkdirTemp(root, "inspect-")
	if err != nil {
		t.Fatalf("make a folder in LOADLINE_TEST_REFS_DIR (%s): %v", root, err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil { //nolint:gosec // G703: dir is the folder made above for this test alone
			t.Errorf("remove %s: %v", dir, err)
		}
	})
	return dir
}

// A reparse point's tag says what kind it is. One that stands for another
// name leads elsewhere, whoever's it is; the cloud's and deduplication's are
// Microsoft's own; every other kind is one Loadline does not know.
func TestReparseKind_FromTag(t *testing.T) {
	for _, tt := range []struct {
		name string
		tag  uint32
		want ReparseKind
	}{
		{"SYMLINK", 0xA000000C, NameSurrogate},
		{"MOUNT_POINT, a junction", 0xA0000003, NameSurrogate},
		{"LX_SYMLINK", 0xA000001D, NameSurrogate},
		{"a third party's that stands for another name", 0x2000ABCD, NameSurrogate},
		{"CLOUD", 0x9000001A, CloudFile},
		{"CLOUD_1", 0x9000101A, CloudFile},
		{"CLOUD_3, a sync root's", 0x9000301A, CloudFile},
		{"CLOUD_4, a placeholder file's", 0x9000401A, CloudFile},
		{"CLOUD_6, a placeholder folder's", 0x9000601A, CloudFile},
		{"CLOUD_F", 0x9000F01A, CloudFile},
		{"ONEDRIVE", 0x80000021, CloudFile},
		{"DEDUP", 0x80000013, Deduplicated},
		{"APPEXECLINK", 0x8000001B, OtherReparse},
		{"WCI", 0x80000018, OtherReparse},
		{"STORAGE_SYNC, Azure File Sync's", 0x8000001E, OtherReparse},
		{"PROJFS, one bit from CLOUD", 0x9000001C, OtherReparse},
		{"a third party's", 0x0000ABCD, OtherReparse},
	} {
		if got := reparseKind(tt.tag); got != tt.want {
			t.Errorf("reparseKind(0x%08X, %s) = %v, want %v", tt.tag, tt.name, got, tt.want)
		}
	}
}

// replaceSyncRootQuestion makes SyncRoot ask proc, for the rest of the test.
func replaceSyncRootQuestion(t *testing.T, proc *windows.LazyProc) {
	t.Helper()
	previous := procCfGetSyncRootInfoByPath
	procCfGetSyncRootInfoByPath = proc
	t.Cleanup(func() { procCfGetSyncRootInfoByPath = previous })
}

// A Windows without the Cloud Files API, or with one that lacks the call,
// keeps no folder in sync through it. SyncRoot answers not under, and says
// why, rather than fail, or call what is not there.
func TestSyncRoot_AnswersNotUnderWithoutTheCloudFilesAPI(t *testing.T) {
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		proc *windows.LazyProc
		want windows.Errno
	}{
		"no cldapi.dll":                    {windows.NewLazySystemDLL("cldapi-missing.dll").NewProc("CfGetSyncRootInfoByPath"), windows.ERROR_MOD_NOT_FOUND},
		"no CfGetSyncRootInfoByPath in it": {windows.NewLazySystemDLL("cldapi.dll").NewProc("CfGetSyncRootInfoByPathMissing"), windows.ERROR_PROC_NOT_FOUND},
	} {
		t.Run(name, func(t *testing.T) {
			replaceSyncRootQuestion(t, tt.proc)

			root, provider, under, err := SyncRoot(dir)

			if under || root != "" || provider != "" || !errors.Is(err, tt.want) {
				t.Errorf("SyncRoot = %q, %q, %t, %v; want not under, for %v", root, provider, under, err, tt.want)
			}
		})
	}
}

// Windows says a path is in a sync root, and names the service, but not the
// root's path, which SyncRoot finds among the folders that really hold the
// path. When it cannot find it, as when the path cannot be resolved, it
// still answers under, and leaves the root unnamed rather than name a folder
// that is not the root.
func TestSyncRoot_LeavesTheRootUnnamedWhenItCannotFindIt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Cloud")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.RegisterSyncRoot(t, root, "Example Drive")
	dir := filepath.Join(root, "loadline")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	previous := finalPath
	finalPath = func(string) (string, error) { return "", errors.New("the file system cannot say") }
	t.Cleanup(func() { finalPath = previous })

	for _, path := range []string{root, dir, filepath.Join(dir, "not", "made", "yet")} {
		got, provider, under, err := SyncRoot(path)

		if err != nil || !under || provider != "Example Drive" || got != "" {
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want under no named root, of Example Drive", path, got, provider, under, err)
		}
	}
}

// fileSystemOf names the file system of the volume that holds path, such as
// NTFS or ReFS.
func fileSystemOf(t *testing.T, path string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var volume, fileSystem [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumePathName(name, &volume[0], uint32(len(volume))); err != nil {
		t.Fatalf("find the volume that holds %s: %v", path, err)
	}
	if err := windows.GetVolumeInformation(&volume[0], nil, 0, nil, nil, nil, &fileSystem[0], uint32(len(fileSystem))); err != nil {
		t.Fatalf("read the file system of %s: %v", windows.UTF16ToString(volume[:]), err)
	}
	return windows.UTF16ToString(fileSystem[:])
}

// lockedHere makes a folder in a private temporary folder whose list gives
// nothing to anyone. The private list is put back when the test ends, so
// that the folder can be removed.
func lockedHere(t *testing.T) string {
	t.Helper()
	top := t.TempDir()
	if err := Private(top); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(top, "loadline")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	fspermtest.SetAccessListAsIs(t, dir, "D:P")
	t.Cleanup(func() { _ = PassDown(dir) })
	return dir
}

// checkAfterAnswers makes the check RegainList makes once it has added its
// entry answer listable and err, for the rest of the test. The check before
// it is the real one.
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

// When the check after the entry fails, RegainList cannot tell whether the
// entry helps, and puts the list back exactly as it was.
func TestRegainList_PutsTheListBackWhenTheCheckAfterFails(t *testing.T) {
	dir := lockedHere(t)
	before := fspermtest.Descriptor(t, dir)
	failed := errors.New("the check failed")
	checkAfterAnswers(t, false, failed)

	changed, err := RegainList(dir)

	if changed || !errors.Is(err, failed) {
		t.Errorf("RegainList = %t, %v; want false and %v", changed, err, failed)
	}
	if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, before) {
		t.Errorf("after RegainList, the list of %s is %s; want it as it was, D:P", dir, fspermtest.AccessList(t, dir))
	}
}

// When the list cannot be put back, RegainList says so in one sentence that
// names the folder and keeps every cause, and reports the list changed: it
// still holds the entry for the user.
func TestRegainList_SaysInOneSentenceWhenItCannotPutTheListBack(t *testing.T) {
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	for name, checkErr := range map[string]error{"still not listable": nil, "the check failed": errors.New("the check failed")} {
		t.Run(name, func(t *testing.T) {
			dir := lockedHere(t)
			checkAfterAnswers(t, false, checkErr)
			refused := errors.New("the volume refused")
			previous := setSecurity
			stored := 0
			setSecurity = func(handle windows.Handle, info windows.SECURITY_INFORMATION, sd *windows.SECURITY_DESCRIPTOR) error {
				stored++
				if stored == 2 {
					return refused
				}
				return previous(handle, info, sd)
			}
			t.Cleanup(func() { setSecurity = previous })

			changed, err := RegainList(dir)

			if !changed || !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), "put back the access list of "+dir) ||
				strings.Contains(err.Error(), "\n") {
				t.Errorf("RegainList = %t, %q; want true and one sentence that starts with putting back the list of %s, for %v",
					changed, err, dir, refused)
			}
			if checkErr != nil && !errors.Is(err, checkErr) {
				t.Errorf("RegainList = %v, want it to keep %v too", err, checkErr)
			}
			if after := fspermtest.AccessList(t, dir); len(after.Entries) != 1 || !after.Names(user) {
				t.Errorf("after RegainList, %s holds %s; want the entry for the user it could not take off", dir, after)
			}
		})
	}
}
