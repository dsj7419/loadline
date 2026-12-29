package fsperm

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fspath"
)

// OwnerName names the owner of path, whoever it is: unlike ForeignOwner, it
// names those Loadline trusts too, such as Administrators. Reading the owner
// takes the right to read path's permissions, which its owner always has,
// and which a folder that gives this process nothing withholds from anyone
// else.
func OwnerName(path string) (string, error) {
	owner, err := ownerOf(path)
	if err != nil {
		return "", err
	}
	return accountName(owner), nil
}

// ForeignOwner tells who owns path when that is anyone but the user, SYSTEM,
// Administrators or TrustedInstaller, which owns the system's own folders, or
// returns the zero Owner when it is one of them. The owner may always change
// who can use path, whatever its access list says.
func ForeignOwner(path string) (Owner, error) {
	owner, err := ownerOf(path)
	if err != nil {
		return Owner{}, err
	}
	trusted, err := trustedWithInstaller()
	if err != nil {
		return Owner{}, err
	}
	if slices.ContainsFunc(trusted, owner.Equals) {
		return Owner{}, nil
	}
	return ownerAccount(owner), nil
}

// trustedWithInstaller are the SIDs trustedSIDs gives and TrustedInstaller,
// which owns the system's own folders. These four may hold any right on a
// file or folder of Loadline's: the user owns it, SYSTEM and Administrators
// can take any file on the machine anyway, and TrustedInstaller owns the
// folders above a data directory under a system path.
func trustedWithInstaller() ([]*windows.SID, error) {
	trusted, err := trustedSIDs()
	if err != nil {
		return nil, err
	}
	installer, err := windows.StringToSid(trustedInstallerSID)
	if err != nil {
		return nil, fmt.Errorf("identify TrustedInstaller: %w", err)
	}
	return append(trusted, installer), nil
}

// lookupAccount names the account sid stands for, and the domain that holds
// it, and tells its kind (SidType…), as LookupAccountSid answers on this
// computer. Tests replace it: no computer at hand holds a deleted account,
// nor fails to reach a domain controller, on cue.
var lookupAccount = func(sid *windows.SID) (account, domain string, use uint32, err error) {
	return sid.LookupAccount("")
}

// ownerAccount names sid, the owner of a path, and tells whether it is an
// account this computer no longer has, which Windows answers for in two ways
// alone. It says the account was deleted; or it names no account for a SID
// of this computer's own account domain, plus one RID. The computer answers
// for its own accounts without asking anyone, and never gives a new one an
// old one's RID. Any other SID that it cannot name may be an account whose
// domain controller does not answer right now, which may still sign in.
func ownerAccount(sid *windows.SID) Owner {
	account, domain, use, err := lookupAccount(sid)
	switch {
	case err == nil && account == "":
		// An answer that names no account, as one for a deleted account
		// may be, leaves the SID to name it.
		return Owner{Name: sid.String(), Gone: use == windows.SidTypeDeletedAccount}
	case err == nil:
		return Owner{Name: domain + `\` + account, Gone: use == windows.SidTypeDeletedAccount}
	case errors.Is(err, windows.ERROR_NONE_MAPPED) && accountOfThisComputer(sid):
		return Owner{Name: sid.String(), Gone: true}
	}
	return Owner{Name: sid.String() + " (an account this computer cannot name right now)"}
}

// accountOfThisComputer reports whether sid is that of an account of this
// computer's own: the SID of its account domain, plus one RID. When that
// domain cannot be told, it reports none, so that no account is taken for
// gone that may not be.
//
// The two are compared in the S-1-… form ConvertSidToStringSid writes, which
// names each part of a SID the same way every time. x/sys reads the parts
// themselves through pointers that the race detector's pointer checks
// reject for a SID held in Go's memory, as every SID here is.
func accountOfThisComputer(sid *windows.SID) bool {
	domain, err := machineDomain()
	if err != nil {
		return false
	}
	rid, ok := strings.CutPrefix(sid.String(), domain.String()+"-")
	_, err = strconv.ParseUint(rid, 10, 32)
	return ok && err == nil
}

// machineDomain returns the SID of this computer's own account domain, which
// holds its local accounts and has the computer's name. Tests replace it:
// every computer at hand can tell its own.
var machineDomain = func() (*windows.SID, error) {
	name, err := windows.ComputerName()
	if err != nil {
		return nil, fmt.Errorf("name this computer: %w", err)
	}
	sid, _, use, err := windows.LookupSID("", name)
	switch {
	case err != nil:
		return nil, fmt.Errorf("identify the account domain of %s: %w", name, err)
	case use != windows.SidTypeDomain:
		return nil, fmt.Errorf("identify the account domain of %s: its name stands for an account of kind %d, not a domain", name, use)
	}
	return sid, nil
}

// userProfile returns the folder of the profile of the user Loadline runs
// as. Tests replace it: they build a profile of their own, with junctions
// into and out of it, where the user's holds what it holds.
var userProfile = func() (string, error) {
	profile, err := windows.GetCurrentProcessToken().GetUserProfileDirectory()
	if err != nil {
		return "", fmt.Errorf("find your user profile: %w", err)
	}
	return profile, nil
}

// inspect is fspath.Inspect. Tests replace it: no two volumes at hand give their
// folders the same IDs.
var inspect = fspath.Inspect

// InProfile reports whether path is the folder of the user's profile, or is
// in it. It finds where both really are (fspath.Resolved): each link on the way
// followed and each short 8.3 name in its long form, and the part of path
// that does not exist yet as written. So a short name cannot hide that a
// path is in the profile, nor a junction in the profile that leads out of it
// make one read as in it, nor one outside it that leads in make one read as
// outside. The profile's folder is told by its resolved path and its file
// ID together (within).
func InProfile(path string) (bool, error) {
	profile, err := userProfile()
	if err != nil {
		return false, err
	}
	heldProfile, err := resolve(profile)
	var profileFolder fspath.Entry
	if err == nil {
		profileFolder, err = inspect(heldProfile)
	}
	if err != nil {
		return false, fmt.Errorf("find your user profile: %w", err)
	}
	held, err := resolve(path)
	if err != nil {
		return false, fmt.Errorf("find whether %s is in your user profile: %w", path, err)
	}
	return within(held, heldProfile, profileFolder.ID), nil
}

// within reports whether path is the profile's folder or in it: whether path,
// or one of the folders above it, is profile, letter for letter, and is
// still the folder whose file ID is id. Both are resolved, each name as the
// system gives it (fspath.Resolved), which spells one folder one way, so names
// that differ in letters NTFS keeps apart, or in case in a folder set to be
// case sensitive, never match, as a fold of the names would take them to.
// The file ID alone is not enough either: a copy of the profile's volume
// made sector for sector, as a cloned disk left attached is, has the same
// serial number and file numbers, so its copy of the profile has the
// profile's ID, at another path.
func within(path, profile string, id fspath.FileID) bool {
	profile = filepath.Clean(profile)
	for x := filepath.Clean(path); ; x = filepath.Dir(x) {
		if x == profile {
			entry, err := inspect(x)
			return err == nil && entry.ID == id
		}
		if filepath.Dir(x) == x {
			return false
		}
	}
}

// trustedInstallerSID is NT SERVICE\TrustedInstaller, which owns the system's
// own folders, the volume root among them.
const trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

// ownerOf returns the owner of path. Tests replace it: an account that is
// not elevated cannot give a folder another owner.
var ownerOf = func(path string) (*windows.SID, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("read the owner of %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return nil, fmt.Errorf("read the owner of %s: %w", path, errors.Join(err, windows.ERROR_INVALID_OWNER))
	}
	return owner.Copy()
}

// currentUser returns the SID of the user Loadline runs as. Tests replace
// it, to judge lists for a user whose SID has an alias in the security
// descriptor string format, as the built-in Administrator's does.
var currentUser = func() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("identify the current user: %w", err)
	}
	return user.User.Sid.Copy()
}

// trustedSIDs are the principals a private directory admits: the user, and
// the two that can take any file on the machine anyway.
func trustedSIDs() ([]*windows.SID, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("identify SYSTEM: %w", err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, fmt.Errorf("identify Administrators: %w", err)
	}
	return []*windows.SID{user, system, admins}, nil
}

// accountName is DOMAIN\name for sid, or the SID itself when no account
// answers to it, as for one deleted since or one of another machine. A nil
// sid is one sidsAt could not read.
func accountName(sid *windows.SID) string {
	if sid == nil {
		return "the trustee of an entry it cannot read"
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sid.String()
	}
	return domain + `\` + account
}
