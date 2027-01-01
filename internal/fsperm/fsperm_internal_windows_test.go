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

	"github.com/dsj7419/loadline/internal/fspath"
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
	owned, err := fspath.Resolved(path)
	if err != nil {
		t.Fatal(err)
	}
	previous := ownerOf
	ownerOf = func(p string) (*windows.SID, error) {
		if asked, err := fspath.Resolved(p); err == nil && samePath(asked, owned) {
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

// Some entries of an access list name no account but stand for one that Windows
// works out. OWNER RIGHTS and CREATOR OWNER stand for an owner, whom ForeignOwner
// judges, so no check of the list counts them. The others can stand for someone
// nobody has judged. TrustedInstaller stands for itself, and OthersCouldWrite
// alone trusts it.
func TestAccessList_CountsWhateverStandsForAnyoneButAnOwner(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct {
		sid              string
		owner, installer bool
	}{
		"OWNER RIGHTS":         {sid: "S-1-3-4", owner: true},
		"CREATOR OWNER":        {sid: "S-1-3-0", owner: true},
		"CREATOR GROUP":        {sid: "S-1-3-1"},
		"CREATOR OWNER SERVER": {sid: "S-1-3-2"},
		"CREATOR GROUP SERVER": {sid: "S-1-3-3"},
		"SELF":                 {sid: "S-1-5-10"},
		"TrustedInstaller":     {sid: trustedInstallerSID, installer: true},
	} {
		for _, flags := range []string{"OICI", "OICIIO"} {
			t.Run(name+" "+flags, func(t *testing.T) {
				top := t.TempDir()
				if err := Private(top); err != nil {
					t.Fatal(err)
				}
				tools := filepath.Join(top, "tools")
				if err := os.Mkdir(tools, 0o700); err != nil {
					t.Fatal(err)
				}
				fspermtest.SetAccessListAsIs(t, tools, "D:P(A;OICI;FA;;;"+user+")(A;"+flags+";FA;;;"+tt.sid+")")
				var movable, exposure string
				if !tt.owner {
					exposure = "its access list also admits " + accountName(sidOf(t, tt.sid))
					if flags == "OICI" {
						movable = tools + " lets " + accountName(sidOf(t, tt.sid)) + " delete or rename the folders in it"
					}
				}

				if got, err := MovableAncestor(filepath.Join(tools, "loadline"), top); err != nil || got.Problem != movable {
					t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, movable)
				}
				couldWrite := movable != "" && !tt.installer
				if got, err := OthersCouldWrite(tools); err != nil || got != couldWrite {
					t.Errorf("OthersCouldWrite = %t, %v; want %t", got, err, couldWrite)
				}
				if got, err := Exposure(tools); err != nil || got != exposure {
					t.Errorf("Exposure = %q, %v; want %q", got, err, exposure)
				}
			})
		}
	}
}

// An entry for the owner, one that denies too, hides nobody beside it.
func TestAccessList_NamesWhoIsBesideTheOwner(t *testing.T) {
	for name, entry := range map[string]string{
		"OWNER RIGHTS":                          "(A;OICI;FA;;;OW)",
		"OWNER RIGHTS, of what it holds alone":  "(A;OICIIO;FA;;;OW)",
		"OWNER RIGHTS, denied deleting it":      "(D;;SD;;;OW)",
		"CREATOR OWNER":                         "(A;OICI;FA;;;CO)",
		"CREATOR OWNER, of what it holds alone": "(A;OICIIO;FA;;;CO)",
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			if err := Private(top); err != nil {
				t.Fatal(err)
			}
			tools := filepath.Join(top, "tools")
			if err := os.Mkdir(tools, 0o700); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessListAsIs(t, tools, "D:P"+entry+"(A;OICI;FA;;;AU)")
			users := fspermtest.AuthenticatedUsers(t)

			got, err := MovableAncestor(filepath.Join(tools, "loadline"), top)
			if want := tools + " lets " + users + " delete or rename the folders in it"; err != nil || got.Problem != want {
				t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, want)
			}
			if got, err := OthersCouldWrite(tools); err != nil || !got {
				t.Errorf("OthersCouldWrite = %t, %v; want true", got, err)
			}
			if got, err := Exposure(tools); err != nil || got != "its access list also admits "+users {
				t.Errorf("Exposure = %q, %v; want it to name %s alone", got, err, users)
			}
		})
	}
}

// What an entry gives the owner is someone else's when the folder is.
func TestMovableAncestor_RefusesSomeoneElsesFolderMadeForItsOwner(t *testing.T) {
	users := fspermtest.WellKnown(t, windows.WinAuthenticatedUserSid)
	top := t.TempDir()
	if err := Private(top); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(top, "made")
	fspermtest.MkdirForItsOwner(t, made)
	ownedBySID(t, made, users)

	for name, dir := range map[string]string{"the data directory": made, "a folder above it": filepath.Join(made, "loadline")} {
		got, err := MovableAncestor(dir, top)
		want := made + " belongs to " + accountName(users) + ", who can give themselves the right to delete or rename it, or what it holds"
		if err != nil || got.Problem != want {
			t.Errorf("%s: MovableAncestor = %+v, %v; want %q", name, got, err, want)
		}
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
	final, err := fspath.FinalPath(path)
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

// Some RAM disks, container mounts and network redirectors get no drive
// letter. The folders that really hold a data directory there cannot be
// found by a name Loadline judges, so it is refused, in words that say why
// and where to put it instead.
func TestMovableAncestor_SaysWhenTheVolumeHasNoDriveLetter(t *testing.T) {
	previous := resolve
	resolve = func(path string) (string, error) {
		return "", fmt.Errorf("resolve %s: %w", path, fspath.ErrNoDriveLetter)
	}
	t.Cleanup(func() { resolve = previous })
	top := t.TempDir()
	dir := filepath.Join(top, "loadline")

	got, err := MovableAncestor(dir, top)

	want := dir + " is on a volume Windows gives no drive letter to, as some RAM disks, container mounts and network redirectors are, " +
		"so Loadline cannot check the folders that hold it: set LOADLINE_HOME to a folder on a disk with a drive letter, such as one in your user profile"
	if got != (Movable{}) || err == nil || err.Error() != want || !errors.Is(err, fspath.ErrNoDriveLetter) {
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
	if err := errors.Join(os.WriteFile(mine, nil, 0o600), PrivateHere(mine)); err != nil {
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
