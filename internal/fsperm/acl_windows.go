package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fspath"
)

// privateDescriptor is the security descriptor of a private directory: a
// protected access list, so that nothing the folder above passes down
// applies, that gives full control to the current user, SYSTEM and
// Administrators, and to nobody else, and that every file and directory
// created below inherits.
func privateDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	// The SID in its S-1-… form, which the format reads back as the SID it
	// is, whatever alias it may write it by.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return nil, fmt.Errorf("build a private access list: %w", err)
	}
	return sd, nil
}

// Private gives dir the access list of privateDescriptor and passes it down
// (PassDown), unless it has that list already (DirPrivate). Left as it is, a
// dir that is private already passes nothing again to the files that other
// Loadline processes may be writing in it.
func Private(dir string) error {
	private, err := DirPrivate(dir)
	if err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	if private {
		return nil
	}
	return PassDown(dir)
}

// DirPrivate reports whether dir has the access list Private gives it:
// protected, so that nothing the folder above passes down applies, and
// holding the entries of privateDescriptor and nothing else.
func DirPrivate(dir string) (bool, error) {
	sd, err := privateDescriptor()
	if err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	private, err := hasList(dir, dacl)
	runtime.KeepAlive(sd)
	if err != nil {
		return false, fmt.Errorf("read the access list of %s: %w", dir, err)
	}
	return private, nil
}

// PassDown gives dir the access list of privateDescriptor, whatever it has,
// and Windows applies it to everything dir holds, replacing what each of
// those inherited; access a file was given explicitly stays.
func PassDown(dir string) error {
	sd, err := privateDescriptor()
	if err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	dacl, _, err := sd.DACL()
	if err == nil {
		err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	}
	runtime.KeepAlive(sd)
	if err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	return nil
}

// hasList reports whether path has a protected access list that holds the
// entries of want, in the same order, and nothing else.
func hasList(path string, want *windows.ACL) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	defer runtime.KeepAlive(sd)
	return isList(sd, want)
}

// isList reports whether sd has a protected access list that holds the
// entries of want, in the same order, and nothing else.
func isList(sd *windows.SECURITY_DESCRIPTOR, want *windows.ACL) (bool, error) {
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false, err
	}
	have, _, err := sd.DACL()
	switch {
	case errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND), err == nil && have == nil:
		return false, nil
	case err != nil:
		return false, err
	case have.AceCount != want.AceCount:
		return false, nil
	}
	for i := range uint32(want.AceCount) {
		var haveACE, wantACE *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(have, i, &haveACE); err != nil {
			return false, err
		}
		if err := windows.GetAce(want, i, &wantACE); err != nil {
			return false, err
		}
		if !sameEntry(haveACE, wantACE) {
			return false, nil
		}
	}
	return true, nil
}

// fileAllAccess is FILE_ALL_ACCESS, what the private list gives each of the
// user, SYSTEM and Administrators.
const fileAllAccess windows.ACCESS_MASK = 0x1f01ff

// EntryPrivate reports whether path, a file or folder in a private folder,
// has exactly what that folder passes down: the three entries giving full
// control to the user, SYSTEM and Administrators, each inherited, and for a
// folder, each passed on to what it holds. A folder may instead have the
// private list itself, protected, as each folder Loadline makes has. Any
// other list is not private: one with an entry given to path explicitly, a
// denial among them, one protected from what the folder passes down, one
// that brought its entries from somewhere else, or one that lacks an entry,
// which keeps the user out of a file of their own.
func EntryPrivate(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, fmt.Errorf("read the access list of %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd)
	private, err := isPrivate(sd, info.IsDir())
	if err != nil {
		return false, fmt.Errorf("read the access list of %s: %w", path, err)
	}
	return private, nil
}

func isPrivate(sd *windows.SECURITY_DESCRIPTOR, folder bool) (bool, error) {
	control, _, err := sd.Control()
	if err != nil {
		return false, err
	}
	if control&windows.SE_DACL_PROTECTED != 0 {
		if !folder {
			return false, nil
		}
		private, err := privateDescriptor()
		if err != nil {
			return false, err
		}
		defer runtime.KeepAlive(private)
		want, _, err := private.DACL()
		if err != nil {
			return false, err
		}
		return isList(sd, want)
	}
	dacl, _, err := sd.DACL()
	switch {
	case errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND), err == nil && dacl == nil:
		return false, nil
	case err != nil:
		return false, err
	}
	trusted, err := trustedSIDs()
	if err != nil {
		return false, err
	}
	if int(dacl.AceCount) != len(trusted) {
		return false, nil
	}
	flags := uint8(windows.INHERITED_ACE)
	if folder {
		flags |= windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	// Each of the three once: Windows keeps two entries for one trustee when
	// one has unused bytes after its SID, and three entries can then lack
	// one of the three.
	seen := make([]bool, len(trusted))
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, err
		}
		if ace.Header.AceFlags != flags || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != fileAllAccess {
			return false, nil
		}
		k := slices.IndexFunc(trusted, entrySID(ace).Equals)
		if k < 0 || seen[k] {
			return false, nil
		}
		seen[k] = true
	}
	return true, nil
}

// sameEntry reports whether have is the entry want, an allow entry, is: of
// its kind, for its trustee, with its rights, passed down as it is.
func sameEntry(have, want *windows.ACCESS_ALLOWED_ACE) bool {
	return have.Header.AceType == want.Header.AceType && have.Header.AceFlags == want.Header.AceFlags &&
		have.Mask == want.Mask && entrySID(have).Equals(entrySID(want))
}

// entrySID returns the trustee of ace, an allow entry, or any other laid out
// as one up to its SID.
func entrySID(ace *windows.ACCESS_ALLOWED_ACE) *windows.SID {
	return (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: an allow entry's SID starts at SidStart
}

// MkdirAll creates dir and every missing folder above it, each with the
// access list of privateDescriptor from the moment it exists, so that nobody
// else can put anything in it first. A folder that already exists is left as
// it is.
func MkdirAll(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	info, err := os.Stat(dir)
	switch {
	case err == nil && info.IsDir():
		return nil
	case err == nil:
		return fmt.Errorf("create %s: %w", dir, syscall.ENOTDIR)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := MkdirAll(parent); err != nil {
			return err
		}
	}

	sd, err := privateDescriptor()
	if err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: sd}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	err = windows.CreateDirectory(name, &attrs)
	runtime.KeepAlive(sd)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// Created a moment ago by another Loadline process, or by someone
		// else: either way it exists now and is judged as any existing
		// folder is.
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	return nil
}

// ClearExplicit removes the access entries path was given explicitly, so
// that only what the folder holding it passes down applies to it, and lets
// that folder's list flow in again if path had a list of its own. In a
// private folder that leaves path to the user, SYSTEM and Administrators.
func ClearExplicit(path string) error {
	// "D:" is an empty access list, not a missing one, which would let
	// everyone in.
	sd, err := windows.SecurityDescriptorFromString("D:")
	if err != nil {
		return fmt.Errorf("clear the access list of %s: %w", path, err)
	}
	empty, _, err := sd.DACL()
	if err != nil || empty == nil {
		return fmt.Errorf("clear the access list of %s: an empty list: %w", path, errors.Join(err, windows.ERROR_INVALID_ACL))
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, empty, nil)
	runtime.KeepAlive(sd)
	if err != nil {
		return fmt.Errorf("clear the access list of %s: %w", path, err)
	}
	return nil
}

// PrivateHere gives dir the access list of privateDescriptor, as Private
// does, but passes it down to nothing dir holds: each of those keeps what it
// has until it is judged on its own. A folder whose list keeps the user out
// can be listed then, and what it holds looked at before anything is done
// to it.
func PrivateHere(dir string) error {
	sd, err := privateDescriptor()
	if err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	// What its owner may always do, whatever its list says.
	handle, err := fspath.OpenItself(dir, windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	if err := windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		return fmt.Errorf("make %s private: %w", dir, err)
	}
	return nil
}

// Transient reports whether err may be a refusal that passes in a moment.
// Windows refuses to open a file whose deletion is pending, until the last
// handle on it closes, with the same "access denied" as a file the user may
// not open, and one that another process holds without sharing it with a
// sharing violation. err does not tell which it is, so a caller tries again
// for a short while and then takes err as it is.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// Held reports whether err is how Windows refuses a rename over, or an open of,
// a file another process holds for a moment: everything Transient takes, plus a
// lock violation. The lock violation is the difference: Transient waits out a
// pending deletion, which fails with access denied or a sharing violation but
// never a lock violation, while a rename over a file a reader or antivirus
// scanner holds does fail that way.
func Held(err error) bool {
	return Transient(err) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// EntryExposure is Exposure for a file or folder inside a private folder:
// on Windows an entry can carry access of its own besides what the folder
// passes down.
func EntryExposure(path string) (string, error) {
	return Exposure(path)
}

// Exposure says who, besides the current user, SYSTEM and Administrators,
// the access list of path lets in, naming each trustee an allow entry grants
// anything to, on path or on what it holds. It returns "" when the list
// admits nobody else.
func Exposure(path string) (string, error) {
	trusted, err := trustedSIDs()
	if err != nil {
		return "", err
	}
	others, noList, err := othersAllowed(path, trusted, func(windows.ACCESS_MASK, uint8) bool { return true })
	switch {
	case err != nil:
		return "", err
	case noList:
		return "it has no access list, which admits everyone", nil
	case len(others) == 0:
		return "", nil
	}
	return "its access list also admits " + andList(others), nil
}

// readAndList is every right a trustee may hold on a file or folder of
// Loadline's without being able to write to it: the rights in
// FILE_GENERIC_READ and FILE_GENERIC_EXECUTE, which read its data or list it,
// read its attributes and extended attributes, traverse it, read its
// permissions and synchronize on it. Any right beyond these is write access.
const readAndList = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE

// OthersCouldWrite reports whether the access list of path lets anyone besides
// the user, SYSTEM, Administrators or TrustedInstaller hold any right beyond
// reading and listing it (readAndList): writing or appending to it, writing
// its attributes or extended attributes, deleting it or what it holds,
// changing its permissions or taking its ownership. It is defined by
// exclusion, so no write right can be left off a list it checks against. A
// path with no access list lets everyone do anything, which counts as write
// access. An entry that only what path holds inherits gives path nothing, and
// generic rights count as what they stand for on a file.
//
// Loadline makes a folder that others could write to anew rather than private
// in place, so that a handle opened before keeps its rights to a folder that
// is gone. A folder whose list only looks different but lets nobody else in,
// as an old 0.1.0-style list does, grants others nothing here and is repaired
// in place.
func OthersCouldWrite(path string) (bool, error) {
	trusted, err := trustedWithInstaller()
	if err != nil {
		return false, err
	}
	// OWNER RIGHTS grants its rights to whoever owns the file, which for one of
	// Loadline's is the user or Administrators, so a right it holds is not
	// someone else writing. A file another account owns is refused for its owner
	// (ForeignOwner), not here.
	ownerRights, err := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	if err != nil {
		return false, fmt.Errorf("identify OWNER RIGHTS: %w", err)
	}
	others, noList, err := othersAllowed(path, append(trusted, ownerRights), func(rights windows.ACCESS_MASK, flags uint8) bool {
		return flags&windows.INHERIT_ONLY_ACE == 0 && fileRights(rights)&^readAndList != 0
	})
	if err != nil {
		return false, err
	}
	return noList || len(others) > 0, nil
}

// fileDeleteChild is FILE_DELETE_CHILD: the right to delete, and so to
// rename, what a folder holds, whatever their own access lists say.
const fileDeleteChild = 0x40

// movable says who besides the user, SYSTEM and Administrators may delete
// or rename folder itself, or "" when nobody may.
func movable(folder string) (string, error) {
	others, err := othersGranted(folder, windows.DELETE)
	if err != nil || len(others) == 0 {
		return "", err
	}
	return folder + " lets " + andList(others) + " delete or rename it", nil
}

// emptiable says who besides the user, SYSTEM and Administrators may delete
// or rename the folders that folder holds, or change its permissions or
// owner, with which they may give themselves the right to delete or rename
// it, or what it holds, or "" when nobody may.
func emptiable(folder string) (string, error) {
	others, err := othersGranted(folder, fileDeleteChild)
	if err != nil {
		return "", err
	}
	if len(others) > 0 {
		return folder + " lets " + andList(others) + " delete or rename the folders in it", nil
	}
	others, err = othersGranted(folder, windows.WRITE_DAC|windows.WRITE_OWNER)
	if err != nil || len(others) == 0 {
		return "", err
	}
	return folder + " lets " + andList(others) + " change its permissions or owner, and with that delete or rename it, or what it holds", nil
}

// othersGranted names the trustees besides the user, SYSTEM and
// Administrators that the access list of path gives any of mask on path
// itself. An entry that only what path holds inherits gives path nothing,
// and generic rights count as what they stand for on a file.
func othersGranted(path string, mask windows.ACCESS_MASK) ([]string, error) {
	trusted, err := trustedSIDs()
	if err != nil {
		return nil, err
	}
	others, noList, err := othersAllowed(path, trusted, func(rights windows.ACCESS_MASK, flags uint8) bool {
		return flags&windows.INHERIT_ONLY_ACE == 0 && fileRights(rights)&mask != 0
	})
	if noList {
		return []string{"Everyone"}, err
	}
	return others, err
}

// othersAllowed names, once each, the trustees not in trusted that an allow
// entry of the access list of path admits, when counts says the entry's
// rights and flags count. noList reports that path has no access list at all,
// which lets everyone do anything.
func othersAllowed(path string, trusted []*windows.SID, counts func(rights windows.ACCESS_MASK, flags uint8) bool) (others []string, noList bool, err error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, false, fmt.Errorf("read the access list of %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	switch {
	case errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND), err == nil && dacl == nil:
		return nil, true, nil
	case err != nil:
		return nil, false, fmt.Errorf("read the access list of %s: %w", path, err)
	}

	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, false, fmt.Errorf("read the access list of %s: %w", path, err)
		}
		if ace.Mask == 0 || !counts(ace.Mask, ace.Header.AceFlags) {
			continue
		}
		for _, sid := range allowed(ace) {
			// CREATOR OWNER on a folder only the user may write to lets in
			// the user, who alone creates anything below it.
			if sid != nil && (slices.ContainsFunc(trusted, sid.Equals) || sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
				continue
			}
			if name := accountName(sid); !slices.Contains(others, name) {
				others = append(others, name)
			}
		}
	}
	runtime.KeepAlive(sd)
	return others, false, nil
}

// The kinds of allow entry besides ACCESS_ALLOWED_ACE_TYPE, each of which
// lets its trustee in as a plain one does.
const (
	accessAllowedCompoundACEType       = 4
	accessAllowedObjectACEType         = 5
	accessAllowedCallbackACEType       = 9
	accessAllowedCallbackObjectACEType = 11
)

// objectGUIDSize is the size of each GUID an object entry may hold before
// its SID.
const objectGUIDSize = 16

// allowed returns the trustees an allow entry of any kind lets in, read
// from where its kind keeps them, or none for an entry that only takes
// access away. A compound entry lets its client in through its server, and
// both are returned.
//
// CREATOR OWNER and CREATOR GROUP are among what it returns: each matches
// nobody on the folder that holds the entry, but stands for the creator's
// account, or its primary group, on every file created below.
func allowed(ace *windows.ACCESS_ALLOWED_ACE) []*windows.SID {
	switch ace.Header.AceType {
	case windows.ACCESS_ALLOWED_ACE_TYPE, accessAllowedCallbackACEType:
		return sidsAt(ace, unsafe.Offsetof(ace.SidStart), 1)
	case accessAllowedCompoundACEType:
		// The mask, then a word for the compound kind and a reserved one.
		return sidsAt(ace, unsafe.Offsetof(ace.SidStart)+4, 2)
	case accessAllowedObjectACEType, accessAllowedCallbackObjectACEType:
		// The mask, then flags that say which of the two GUIDs follow.
		flagsAt := unsafe.Offsetof(ace.SidStart)
		if uintptr(ace.Header.AceSize) < flagsAt+4 {
			return []*windows.SID{nil}
		}
		flags := *(*uint32)(unsafe.Add(unsafe.Pointer(ace), flagsAt)) //nolint:gosec // G103: bounded by AceSize above
		offset := flagsAt + 4
		if flags&windows.ACE_OBJECT_TYPE_PRESENT != 0 {
			offset += objectGUIDSize
		}
		if flags&windows.ACE_INHERITED_OBJECT_TYPE_PRESENT != 0 {
			offset += objectGUIDSize
		}
		return sidsAt(ace, offset, 1)
	default:
		return nil
	}
}

// sidsAt returns the n SIDs that follow each other in ace from offset. The
// first that does not fit within the entry ends them as nil, which
// accountName names as an entry it cannot read: Windows stores no such
// entry, and none is passed over.
func sidsAt(ace *windows.ACCESS_ALLOWED_ACE, offset uintptr, n int) []*windows.SID {
	size := uintptr(ace.Header.AceSize)
	sids := make([]*windows.SID, 0, n)
	for range n {
		// A SID is 8 bytes, the last 6 its authority, then 4 for each of
		// its sub-authorities, whose count is its second byte.
		if offset+8 > size {
			return append(sids, nil)
		}
		start := unsafe.Add(unsafe.Pointer(ace), offset) //nolint:gosec // G103: bounded by AceSize above
		length := 8 + 4*uintptr(*(*byte)(unsafe.Add(start, 1)))
		if offset+length > size {
			return append(sids, nil)
		}
		sids = append(sids, (*windows.SID)(start))
		offset += length
	}
	return sids
}

// fileRights turns the generic rights in mask into the file rights they
// stand for.
func fileRights(mask windows.ACCESS_MASK) windows.ACCESS_MASK {
	specific := mask &^ (windows.GENERIC_ALL | windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_EXECUTE)
	if mask&windows.GENERIC_ALL != 0 {
		specific |= windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	}
	if mask&windows.GENERIC_READ != 0 {
		specific |= windows.FILE_GENERIC_READ
	}
	if mask&windows.GENERIC_WRITE != 0 {
		specific |= windows.FILE_GENERIC_WRITE
	}
	if mask&windows.GENERIC_EXECUTE != 0 {
		specific |= windows.FILE_GENERIC_EXECUTE
	}
	return specific
}
