package fspermtest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// The kinds of allow entry an access list can hold besides the plain one,
// which the security descriptor string format cannot always write.
const (
	Compound       = 4  // ACCESS_ALLOWED_COMPOUND_ACE_TYPE
	Object         = 5  // ACCESS_ALLOWED_OBJECT_ACE_TYPE
	Callback       = 9  // ACCESS_ALLOWED_CALLBACK_ACE_TYPE
	CallbackObject = 11 // ACCESS_ALLOWED_CALLBACK_OBJECT_ACE_TYPE
)

// aclRevisionDS is ACL_REVISION_DS, the revision of a list that may hold
// entries of every kind.
const aclRevisionDS = 4

// UserSID returns the SID of the user the test runs as, in string form.
func UserSID(tb testing.TB) string {
	tb.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		tb.Fatal(err)
	}
	return user.User.Sid.String()
}

// SetAccessList gives path, a file or directory the test created, the
// access list sddl describes, protected from what its folder passes down
// when sddl says so ("D:P…") and taking it otherwise.
func SetAccessList(tb testing.TB, path, sddl string) {
	tb.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		tb.Fatalf("parse %s: %v", sddl, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		tb.Fatalf("the access list of %s: %v", sddl, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		tb.Fatal(err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		info = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, nil, nil, dacl, nil); err != nil {
		tb.Fatalf("give %s the access list %s: %v", path, sddl, err)
	}
}

// SetAccessListAsIs stores the access list sddl describes on path, a file or
// directory the test created, exactly as written, each entry's inherited
// flag included, as SetFileSecurity and backup tools do: Windows works out
// nothing from the folder above.
func SetAccessListAsIs(tb testing.TB, path, sddl string) {
	tb.Helper()
	storeAsIs(tb, path, sddl, windows.WRITE_DAC|windows.READ_CONTROL, windows.FILE_FLAG_BACKUP_SEMANTICS)
}

// SetAccessListOfItself is SetAccessListAsIs for path itself: a link, such as
// a junction, has an access list of its own, and gets sddl, not what it leads
// to.
func SetAccessListOfItself(tb testing.TB, path, sddl string) {
	tb.Helper()
	storeAsIs(tb, path, sddl, windows.WRITE_DAC|windows.READ_CONTROL, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
}

// storeAsIs stores the access list sddl describes on what path, opened with
// access and flags, is, exactly as written.
func storeAsIs(tb testing.TB, path, sddl string, access, flags uint32) {
	tb.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		tb.Fatalf("parse %s: %v", sddl, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		tb.Fatal(err)
	}
	// Windows keeps the mark that it worked out what a list inherits ("AI")
	// only when asked to work it out, which leaves a list given whole as it is.
	if control&windows.SE_DACL_AUTO_INHERITED != 0 {
		if err := sd.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
			tb.Fatal(err)
		}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		tb.Fatal(err)
	}
	handle, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		tb.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	if err := windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		tb.Fatalf("store %s on %s: %v", sddl, path, err)
	}
}

// LockOut keeps the user out of dir, a folder the test created, until the test
// ends, for code that has to let the user back in before it reads anything
// there. Windows then answers "access denied" for dir and for each file in it. A
// list that only denies listing dir would let a file be opened by its path.
func LockOut(tb testing.TB, dir string) {
	tb.Helper()
	// 0x1200a0 lets the user pass through the folder and read its own
	// attributes, but not list what it holds, which would tell dir's too.
	folder, user := filepath.Dir(dir), UserSID(tb)
	usual := "D:P(A;OICI;FA;;;" + user + ")"
	SetAccessList(tb, dir, "D:P")
	tb.Cleanup(func() { SetAccessList(tb, dir, usual) })
	SetAccessListAsIs(tb, folder, "D:P(A;;0x1200a0;;;"+user+")")
	tb.Cleanup(func() { SetAccessList(tb, folder, usual) })
}

// Hide keeps everyone, administrators too, from looking at folder, which the
// test created in a folder of its own, until the test ends, and returns how
// os.Stat fails there. A path still leads through folder, and every signed-in
// user may delete or rename what it holds.
func Hide(tb testing.TB, folder string) error {
	tb.Helper()
	// folder denies reading its attributes, and the one above it lists nothing.
	// Either alone lets os.Stat learn them from the other.
	holder, usual := filepath.Dir(folder), "D:P(A;OICI;FA;;;"+UserSID(tb)+")"
	SetAccessListAsIs(tb, folder, "D:P(D;;LO;;;WD)(A;OICI;FA;;;AU)")
	tb.Cleanup(func() { SetAccessList(tb, folder, usual) })
	SetAccessListAsIs(tb, holder, "D:P(A;;0x1200a6;;;WD)")
	tb.Cleanup(func() { SetAccessList(tb, holder, usual) })
	_, err := os.Stat(folder)
	if err == nil {
		skiptest.OutsideCI(tb, "this account can look at the folder all the same, so the test proves nothing")
	}
	return err
}

// ForItsOwner is the access list Python's tempfile.mkdtemp gives the folder it
// makes: full control for SYSTEM, Administrators and, by OWNER RIGHTS, whoever
// owns it.
const ForItsOwner = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)"

// MkdirForItsOwner makes the folder path with the list ForItsOwner from the
// start, as mkdtemp does.
func MkdirForItsOwner(tb testing.TB, path string) {
	tb.Helper()
	sd, err := windows.SecurityDescriptorFromString(ForItsOwner)
	if err != nil {
		tb.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		tb.Fatal(err)
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: sd}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	if err := windows.CreateDirectory(name, &attributes); err != nil {
		tb.Fatalf("make %s: %v", path, err)
	}
}

// WithholdOwner keeps the user from reading who owns folder, which the test
// created, and its permissions, until the test ends. An OWNER RIGHTS entry takes
// that right from an owner, who has it otherwise whatever the list says.
func WithholdOwner(tb testing.TB, folder string) {
	tb.Helper()
	SetAccessListAsIs(tb, folder, "D:P(D;;RC;;;OW)(A;;FA;;;WD)")
	tb.Cleanup(func() {
		storeAsIs(tb, folder, "D:P(A;OICI;FA;;;"+UserSID(tb)+")", windows.WRITE_DAC, windows.FILE_FLAG_BACKUP_SEMANTICS)
	})
}

// PrivateInAnotherOrder stores on path, a file the test created in a
// private folder, the three entries that folder passes down, but in another
// order than the folder passes them, and returns that list. It is private,
// as fsperm.EntryPrivate judges a list, while anything that works out again
// what path inherits puts the entries back in the folder's order: the list
// shows whether anything did.
func PrivateInAnotherOrder(tb testing.TB, path string) List {
	tb.Helper()
	sddl := "D:AI(A;ID;FA;;;BA)(A;ID;FA;;;SY)(A;ID;FA;;;" + UserSID(tb) + ")"
	SetAccessListAsIs(tb, path, sddl)
	list := AccessList(tb, path)
	if !list.SameEntries(ParseList(tb, sddl)) {
		tb.Fatalf("%s holds %s, not %s as stored, so the test proves nothing", path, list, sddl)
	}
	if passed := passedDown(tb, filepath.Dir(path)); list.SameEntries(passed) {
		tb.Fatalf("%s holds %s, which is what its folder passes down, %s, so the test proves nothing", path, list, passed)
	}
	return list
}

// passedDown returns the access list that folder passes down to a file
// created in it, read from a file created there for that alone, and
// removed at once.
func passedDown(tb testing.TB, folder string) List {
	tb.Helper()
	file, err := os.CreateTemp(folder, "fspermtest-")
	if err != nil {
		tb.Fatalf("create a file in %s: %v", folder, err)
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		tb.Fatalf("close %s: %v", name, err)
	}
	defer func() {
		if err := os.Remove(name); err != nil {
			tb.Errorf("remove %s: %v", name, err)
		}
	}()
	return AccessList(tb, name)
}

// AllowEntry is a plain allow entry, as an access list holds it, that gives
// mask to sid, a SID in string form, with the inheritance flags given, and
// padding unused bytes after the SID, which the entry's size takes in.
// Windows keeps two entries for one trustee that differ in that alone.
func AllowEntry(tb testing.TB, sid string, flags byte, mask windows.ACCESS_MASK, padding int) []byte {
	tb.Helper()
	trustee, err := windows.StringToSid(sid)
	if err != nil {
		tb.Fatal(err)
	}
	entry := []byte{0, flags, 0, 0}
	entry = binary.LittleEndian.AppendUint32(entry, uint32(mask))
	entry = append(entry, sidBytes(trustee)...)
	entry = append(entry, make([]byte, padding)...)
	binary.LittleEndian.PutUint16(entry[2:], uint16(len(entry))) //nolint:gosec // G115: one SID and a little padding
	return entry
}

// SetEntriesAsIs stores the access list made of entries on path, a file or
// directory the test created, exactly as they are, protected or not, as
// SetFileSecurity and backup tools do.
func SetEntriesAsIs(tb testing.TB, path string, protected bool, entries ...[]byte) {
	tb.Helper()
	acl := []byte{aclRevisionDS, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(acl[4:], uint16(len(entries))) //nolint:gosec // G115: a few entries
	for _, entry := range entries {
		acl = append(acl, entry...)
	}
	binary.LittleEndian.PutUint16(acl[2:], uint16(len(acl))) //nolint:gosec // G115: a few entries
	sd, err := windows.NewSecurityDescriptor()
	if err != nil {
		tb.Fatal(err)
	}
	//nolint:gosec // G103: acl is laid out as an ACL, which SetDACL takes by pointer
	if err := sd.SetDACL((*windows.ACL)(unsafe.Pointer(&acl[0])), true, false); err != nil {
		tb.Fatal(err)
	}
	if protected {
		if err := sd.SetControl(windows.SE_DACL_PROTECTED, windows.SE_DACL_PROTECTED); err != nil {
			tb.Fatal(err)
		}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		tb.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.WRITE_DAC|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		tb.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	if err := windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		tb.Fatalf("store %d entries on %s: %v", len(entries), path, err)
	}
	runtime.KeepAlive(acl)
}

// Entry is one allow entry for every signed-in user, of any kind.
type Entry struct {
	// Kind is the entry's type: 0 for a plain one, or one of the kinds
	// above. A compound entry lets them in through SYSTEM, or through
	// OWNER RIGHTS when ThroughOwner says so.
	Kind         byte
	ThroughOwner bool
	// Flags are the entry's inheritance flags.
	Flags byte
	Mask  windows.ACCESS_MASK
	// ObjectType and InheritedObjectType put a GUID of each in an object
	// entry.
	ObjectType, InheritedObjectType bool
	// Protected keeps what path's folder passes down from applying beside
	// the entry.
	Protected bool
}

// SetEntry gives path, a file or directory the test created, an access list
// that holds entry alone, beside what its folder passes down unless entry
// is Protected.
func SetEntry(tb testing.TB, path string, entry Entry) {
	tb.Helper()
	users, err := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
	if err != nil {
		tb.Fatal(err)
	}
	through := windows.WELL_KNOWN_SID_TYPE(windows.WinLocalSystemSid)
	if entry.ThroughOwner {
		through = windows.WinCreatorOwnerRightsSid
	}
	server, err := windows.CreateWellKnownSid(through)
	if err != nil {
		tb.Fatal(err)
	}

	var body []byte
	switch entry.Kind {
	case Compound:
		// CompoundAceType COMPOUND_ACE_IMPERSONATION, a reserved word, and
		// the server's SID; the client's follows.
		body = append([]byte{1, 0, 0, 0}, sidBytes(server)...)
	case Object, CallbackObject:
		var flags uint32
		var guids []byte
		guid := make([]byte, 16)
		guid[0] = 0x42
		if entry.ObjectType {
			flags |= windows.ACE_OBJECT_TYPE_PRESENT
			guids = append(guids, guid...)
		}
		if entry.InheritedObjectType {
			flags |= windows.ACE_INHERITED_OBJECT_TYPE_PRESENT
			guids = append(guids, guid...)
		}
		body = binary.LittleEndian.AppendUint32(nil, flags)
		body = append(body, guids...)
	}
	ace := []byte{entry.Kind, entry.Flags, 0, 0}
	ace = binary.LittleEndian.AppendUint32(ace, uint32(entry.Mask))
	ace = append(ace, body...)
	ace = append(ace, sidBytes(users)...)
	// Two SIDs and two GUIDs at most: far below the 64 KiB a size holds.
	binary.LittleEndian.PutUint16(ace[2:], uint16(len(ace))) //nolint:gosec // G115: see above

	acl := []byte{aclRevisionDS, 0, 0, 0, 1, 0, 0, 0}
	acl = append(acl, ace...)
	binary.LittleEndian.PutUint16(acl[2:], uint16(len(acl))) //nolint:gosec // G115: one entry, as above

	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if entry.Protected {
		info = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	//nolint:gosec // G103: acl is laid out as an ACL, which the call takes by pointer
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, nil, nil, (*windows.ACL)(unsafe.Pointer(&acl[0])), nil); err != nil {
		tb.Fatalf("give %s an entry of kind %d: %v", path, entry.Kind, err)
	}
}

// sidBytes returns sid as the bytes an entry holds it in.
func sidBytes(sid *windows.SID) []byte {
	//nolint:gosec // G103: a SID is GetLengthSid bytes long
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(sid)), windows.GetLengthSid(sid))...)
}

// DenyListing is an access list that gives the user full control of a
// folder, as Private does, but denies everyone the right to list it, which
// no allow entry overrides.
func DenyListing(t *testing.T) string {
	t.Helper()
	user := UserSID(t)
	return "D:P(D;;CC;;;WD)(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
}

// WellKnown returns the SID of one of the accounts and groups that every
// Windows has.
func WellKnown(t *testing.T, kind windows.WELL_KNOWN_SID_TYPE) *windows.SID {
	t.Helper()
	sid, err := windows.CreateWellKnownSid(kind)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}
