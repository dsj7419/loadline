package datadir_test

// What Secure, and doctor's Check, make of the entries someone who could
// once change the access list of one of Loadline's files may have left on
// it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/spool"
)

func hookEvent(t *testing.T) protocol.Envelope {
	t.Helper()
	id, err := protocol.NewEventID()
	if err != nil {
		t.Fatal(err)
	}
	return protocol.Envelope{
		V: protocol.SchemaVersion, ID: id, Kind: protocol.KindHook, At: time.Unix(1_700_000_000, 0),
		ConfigDir: `C:\work\.claude`, Payload: json.RawMessage(`{}`),
	}
}

// An object entry, which lets its trustee into a file as a plain one does,
// is taken off the token and the binary every hook runs.
func TestSecure_TakesOffAnObjectEntryThatAdmitsOthers(t *testing.T) {
	for _, name := range []string{"token", filepath.Join("bin", "loadline.exe")} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, name)
			fspermtest.SetEntry(t, path, fspermtest.Entry{Kind: fspermtest.Object, Mask: fspermtest.FullControl})

			if err := secured(home, top); err != nil {
				t.Fatalf("Secure: %v", err)
			}

			if got := fspermtest.AccessList(t, path); got.Names(fspermtest.WellKnown(t, windows.WinAuthenticatedUserSid)) {
				t.Errorf("after Secure, %s still admits Authenticated Users: %s", path, got)
			}
		})
	}
}

// Doctor reports such an entry, so that the user is sent to remove it.
func TestCheck_ReportsAnObjectEntryThatAdmitsOthers(t *testing.T) {
	home, top := loadlineHome(t)
	token := filepath.Join(home, "token")
	fspermtest.SetEntry(t, token, fspermtest.Entry{Kind: fspermtest.Object, Mask: fspermtest.FullControl})

	got, err := datadir.Check(home, top)

	if err != nil || !strings.HasPrefix(got, token+" is not private: its access list also admits "+fspermtest.AuthenticatedUsers(t)) {
		t.Errorf("Check = %q, %v; want it to report %s, whose access list is %s", got, err, token, fspermtest.AccessList(t, token))
	}
}

// asMemberOfUsers runs f with BUILTIN\Users as the primary group of this
// process, as a local account has None and a domain account Domain Users,
// groups other accounts are in too, where a Microsoft account has itself.
func asMemberOfUsers(t *testing.T, f func()) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = token.Close() }()
	previous, err := token.GetTokenPrimaryGroup()
	if err != nil {
		t.Fatal(err)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	set := func(sid *windows.SID) error {
		group := windows.Tokenprimarygroup{PrimaryGroup: sid}
		//nolint:gosec // G103: TokenPrimaryGroup takes a TOKEN_PRIMARY_GROUP by pointer
		return windows.SetTokenInformation(token, windows.TokenPrimaryGroup, (*byte)(unsafe.Pointer(&group)), uint32(unsafe.Sizeof(group)))
	}
	if err := set(users); err != nil {
		skiptest.OutsideCI(t, "cannot make BUILTIN\\Users the primary group here: %v", err)
	}
	defer func() {
		if err := set(previous.PrimaryGroup); err != nil {
			t.Errorf("restore the primary group: %v", err)
		}
	}()
	f()
}

// An inheritable entry for CREATOR GROUP on the spool admits nobody on the
// spool itself, but every event a hook spools afterwards is created with an
// entry for the primary group of the user's account. Secure takes it off.
func TestSecure_TakesOffACreatorGroupEntryOnTheSpool(t *testing.T) {
	home, top := loadlineHome(t)
	spoolDir := filepath.Join(home, "spool")
	user := fspermtest.UserSID(t)
	fspermtest.SetAccessList(t, spoolDir, "D:P(A;OICIIO;FA;;;CG)(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")

	if err := secured(home, top); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	var event string
	asMemberOfUsers(t, func() {
		if err := (spool.Queue{Dir: spoolDir}).Put(hookEvent(t)); err != nil {
			t.Fatalf("Put: %v", err)
		}
		events, err := filepath.Glob(filepath.Join(spoolDir, "1700000000*.json"))
		if err != nil || len(events) != 1 {
			t.Fatalf("spooled events: %v, %v", events, err)
		}
		event = events[0]
	})
	if others := fspermtest.Others(t, event, fspermtest.Any); len(others) != 0 {
		t.Errorf("the event a hook spooled after Secure admits %v: %s", others, fspermtest.AccessList(t, event))
	}
}

// Whatever was given to one of Loadline's files or folders explicitly, a
// denial included, and any list of its own but Loadline's private one, is
// taken off, so that only what the data directory passes down applies.
func TestSecure_LeavesOnlyWhatTheDataDirectoryPassesDown(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct{ path, list string }{
		"an entry for the user alone":                {"token", "D:(A;;FA;;;" + user + ")"},
		"a denial for everyone":                      {"token", "D:(D;;WD;;;WD)"},
		"a denial in a list of its own":              {"token", "D:P(D;;WD;;;WD)(A;;FA;;;" + user + ")(A;;FA;;;SY)(A;;FA;;;BA)"},
		"a list of its own without Administrators":   {"spool", "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)"},
		"the private list, but passing nothing down": {"bin", "D:P(A;;FA;;;" + user + ")(A;;FA;;;SY)(A;;FA;;;BA)"},
	} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, tt.path)
			// What the data directory passes down to a file or a folder of
			// the same kind, made now.
			fresh := filepath.Join(home, "loadline.log")
			if tt.path == "token" {
				writeFile(t, fresh)
			} else {
				fresh = filepath.Join(home, "spool", "bad")
				if err := os.Mkdir(fresh, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			want := fspermtest.AccessList(t, fresh)
			fspermtest.SetAccessList(t, path, tt.list)

			if err := secured(home, top); err != nil {
				t.Fatalf("Secure: %v", err)
			}

			if got := fspermtest.AccessList(t, path); !got.SameEntries(want) || got.Protected != want.Protected {
				t.Errorf("after Secure, %s, given %s, has %s; want %s, as the data directory passes down", path, tt.list, got, want)
			}
		})
	}
}

// A deny entry admits nobody, yet one on the spool keeps every hook from
// spooling an event, and install and the server take it off.
func TestSecure_TakesOffADenyEntryThatLocksTheUserOut(t *testing.T) {
	home, top := loadlineHome(t)
	spoolDir := filepath.Join(home, "spool")
	user := fspermtest.UserSID(t)
	// The spool's own private list, and before it: nobody may add a file.
	fspermtest.SetAccessList(t, spoolDir, "D:P(D;;DC;;;WD)(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	t.Cleanup(func() {
		fspermtest.SetAccessList(t, spoolDir, "D:P(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	})
	if err := (spool.Queue{Dir: spoolDir}).Put(hookEvent(t)); err == nil {
		t.Fatal("the deny entry did not keep a put out; the test proves nothing")
	}

	if err := secured(home, top); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	if err := (spool.Queue{Dir: spoolDir}).Put(hookEvent(t)); err != nil {
		t.Errorf("after Secure, a hook still cannot spool an event: %v\n%s is %s", err, spoolDir, fspermtest.AccessList(t, spoolDir))
	}
}

// One on the binary keeps every hook from running it.
func TestSecure_TakesOffADenyEntryOnTheBinary(t *testing.T) {
	home, top := loadlineHome(t)
	exe := filepath.Join(home, "bin", "loadline.exe")
	fspermtest.SetAccessList(t, exe, "D:(D;;WP;;;WD)")

	if err := secured(home, top); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	if got := fspermtest.AccessList(t, exe); got.Denies() {
		t.Errorf("after Secure, nobody may run %s: %s", exe, got)
	}
}

// unreadable gives path a list that lets its owner, through an OWNER RIGHTS
// entry, read its data and nothing else: not read or change the list, which
// an owner otherwise always may. Its folder still lets the user see it.
func unreadable(t *testing.T, path string) {
	t.Helper()
	writeFile(t, path)
	fspermtest.SetAccessList(t, path, "D:P(A;;CC;;;OW)")
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s cannot even be seen: %v", path, err)
	}
}

// A file of Loadline's whose list the user may not read gets past the walk,
// and is refused where its list is read: Loadline cannot tell what it lets
// in, or take it off.
func TestSecure_RefusesAFileWhoseAccessListItCannotRead(t *testing.T) {
	home, top := loadlineHome(t)
	log := filepath.Join(home, "loadline.log")
	unreadable(t, log)

	if err := secured(home, top); err == nil || !strings.Contains(err.Error(), log) {
		t.Errorf("Secure = %v, want it to fail, naming %s", err, log)
	}
}

func TestCheck_RefusesAFileWhoseAccessListItCannotRead(t *testing.T) {
	home, top := loadlineHome(t)
	log := filepath.Join(home, "loadline.log")
	unreadable(t, log)

	if got, err := datadir.Check(home, top); err == nil || !strings.Contains(err.Error(), log) {
		t.Errorf("Check = %q, %v; want it to fail, naming %s", got, err, log)
	}
}

// A list of fewer entries than the data directory passes down, each still
// marked inherited, holds nothing explicit and is not protected, yet it is
// not what the data directory passes down: without the user's entry, the
// user is locked out of a file of their own, and a folder whose entries pass
// nothing on gives what is created in it nothing. Secure puts back what the
// data directory passes down.
func TestSecure_RestoresWhatTheDataDirectoryPassesDown(t *testing.T) {
	user := fspermtest.UserSID(t)
	want := map[bool]string{
		false: "(A;ID;FA;;;" + user + ")(A;ID;FA;;;SY)(A;ID;FA;;;BA)",
		true:  "(A;OICIID;FA;;;" + user + ")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)",
	}
	read := func(path string) error { _, err := os.ReadFile(path); return err }
	putEvent := func(path string) error { return spool.Queue{Dir: path}.Put(hookEvent(t)) }
	look := func(path string) error { _, err := os.ReadDir(path); return err }
	for name, tt := range map[string]struct {
		path, list string
		folder     bool
		usable     func(path string) error
	}{
		"the token, without the user's entry": {path: "token", list: "D:AI(A;ID;FA;;;SY)(A;ID;FA;;;BA)", usable: read},
		"the binary, for SYSTEM alone":        {path: filepath.Join("bin", "loadline.exe"), list: "D:AI(A;ID;FA;;;SY)", usable: read},
		"the spool, for SYSTEM alone":         {path: "spool", list: "D:AI(A;OICIID;FA;;;SY)", folder: true, usable: putEvent},
		"a moved spool, for SYSTEM alone":     {path: "spool.remaking-0123456789abcdef", list: "D:AI(A;OICIID;FA;;;SY)", folder: true, usable: look},
		"the spool, passing nothing on": {
			path: "spool", list: "D:AI(A;ID;FA;;;" + user + ")(A;ID;FA;;;SY)(A;ID;FA;;;BA)", folder: true, usable: putEvent,
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, tt.path)
			if tt.folder {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			fspermtest.SetAccessListAsIs(t, path, tt.list)
			// So that the temporary folder can be removed whatever Secure did.
			t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })

			if err := secured(home, top); err != nil {
				t.Fatalf("Secure: %v", err)
			}

			if got := fspermtest.AccessList(t, path); !got.SameEntries(fspermtest.ParseList(t, "D:"+want[tt.folder])) {
				t.Errorf("after Secure, %s, given %s, holds %s; want what the data directory passes down, %s", path, tt.list, got, want[tt.folder])
			}
			if err := tt.usable(path); err != nil {
				t.Errorf("after Secure, the user still cannot use %s: %v", path, err)
			}
		})
	}
}

// A protected list that is the private one entry for entry but for the
// kind of one of them, or their order, or with one entry more, is not the
// private list.
func TestSecure_ReplacesAProtectedListThatIsNotExactlyThePrivateOne(t *testing.T) {
	user := fspermtest.UserSID(t)
	private := "(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	inherited := "(A;OICIID;FA;;;" + user + ")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)"
	for name, list := range map[string]string{
		"in another order":                    "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;BA)",
		"with a read entry for others":        "D:P" + private + "(A;OICI;FR;;;AU)",
		"for others in Administrators' place": "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;AU)",
	} {
		for _, where := range []string{"spool", "the data directory"} {
			t.Run(name+", on "+where, func(t *testing.T) {
				home, top := loadlineHome(t)
				path := home
				if where == "spool" {
					path = filepath.Join(home, "spool")
				}
				fspermtest.SetAccessList(t, path, list)

				if err := secured(home, top); err != nil {
					t.Fatalf("Secure: %v", err)
				}

				got := fspermtest.AccessList(t, path)
				if !got.SameEntries(fspermtest.ParseList(t, "D:"+private)) && (where != "spool" || !got.SameEntries(fspermtest.ParseList(t, "D:"+inherited))) {
					t.Errorf("after Secure, %s, given %s, holds %s; want the private list", path, list, got)
				}
			})
		}
	}
}

// A folder of Loadline's whose list keeps the user out is reported, since
// what it holds cannot be judged, and install puts it right.
func TestCheck_ReportsAFolderOfLoadlinesThatKeepsTheUserOut(t *testing.T) {
	home, top := loadlineHome(t)
	spoolDir := filepath.Join(home, "spool")
	fspermtest.SetAccessListAsIs(t, spoolDir, "D:AI(A;OICIID;FA;;;SY)")
	t.Cleanup(func() { _ = fsperm.ClearExplicit(spoolDir) })

	got, err := datadir.Check(home, top)

	if want := spoolDir + " keeps you from seeing what it holds; run loadline install"; err != nil || got != want {
		t.Errorf("Check = %q, %v; want %q", got, err, want)
	}
}

// The files the system leaves in a folder may be in the data directory, so
// they are made private with it: access given to one explicitly is taken
// off, and doctor reports it until it is.
func TestSecure_TakesOffAccessGivenToASystemFile(t *testing.T) {
	home, top := loadlineHome(t)
	ini := filepath.Join(home, "desktop.ini")
	writeFile(t, ini)
	fspermtest.Grant(t, ini, fspermtest.Read|fspermtest.Write, windows.NO_INHERITANCE)

	if got, err := datadir.Check(home, top); err != nil || !strings.HasPrefix(got, ini+" is not private") {
		t.Errorf("Check = %q, %v; want it to report %s", got, err, ini)
	}
	if err := secured(home, top); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	if others := fspermtest.Others(t, ini, fspermtest.Any); len(others) != 0 {
		t.Errorf("after Secure, %s admits %v: %s", ini, others, fspermtest.AccessList(t, ini))
	}
}

// Windows keeps two entries for one trustee when one carries unused bytes
// after its SID, so three entries can hold the same trustee twice, and one
// of the three not at all. Such a list is not what the data directory passes
// down, and Secure puts that back.
func TestSecure_PutsBackAListThatHoldsOneTrusteeTwice(t *testing.T) {
	user, system, admins := fspermtest.UserSID(t), "S-1-5-18", "S-1-5-32-544"
	const fileFlags, folderFlags = 0x10, 0x13
	entry := func(sid string, flags byte, padding int) []byte {
		return fspermtest.AllowEntry(t, sid, flags, fspermtest.FullControl, padding)
	}
	read := func(path string) error { _, err := os.ReadFile(path); return err }
	putEvent := func(path string) error { return spool.Queue{Dir: path}.Put(hookEvent(t)) }
	for name, tt := range map[string]struct {
		path    string
		flags   byte
		entries func(flags byte) [][]byte
		usable  func(path string) error
	}{
		"the token, SYSTEM twice": {"token", fileFlags, func(f byte) [][]byte {
			return [][]byte{entry(system, f, 0), entry(system, f, 4), entry(admins, f, 0)}
		}, read},
		"the binary, SYSTEM three times": {filepath.Join("bin", "loadline.exe"), fileFlags, func(f byte) [][]byte {
			return [][]byte{entry(system, f, 0), entry(system, f, 4), entry(system, f, 8)}
		}, read},
		"the spool, SYSTEM twice": {"spool", folderFlags, func(f byte) [][]byte {
			return [][]byte{entry(system, f, 0), entry(system, f, 4), entry(admins, f, 0)}
		}, putEvent},
		"the token, the user twice": {"token", fileFlags, func(f byte) [][]byte {
			return [][]byte{entry(user, f, 0), entry(user, f, 4), entry(system, f, 0)}
		}, read},
	} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, tt.path)
			fspermtest.SetEntriesAsIs(t, path, false, tt.entries(tt.flags)...)
			// So that the temporary folder can be removed whatever Secure did.
			t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })

			if err := secured(home, top); err != nil {
				t.Fatalf("Secure: %v", err)
			}

			want := "(A;ID;FA;;;" + user + ")(A;ID;FA;;;SY)(A;ID;FA;;;BA)"
			if tt.flags == folderFlags {
				want = "(A;OICIID;FA;;;" + user + ")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)"
			}
			if got := fspermtest.AccessList(t, path); !got.SameEntries(fspermtest.ParseList(t, "D:"+want)) {
				t.Errorf("after Secure, %s holds %s; want what the data directory passes down, %s", path, got, want)
			}
			if err := tt.usable(path); err != nil {
				t.Errorf("after Secure, the user still cannot use %s: %v", path, err)
			}
		})
	}
}

// A folder's protected list that is the private one, put there by someone
// else's hand, is what MkdirAll makes, entry for entry: it admits nobody
// else, on the folder or on what is made in it.
func TestSecure_TakesACopyOfThePrivateListOnAFolderForLoadlinesOwn(t *testing.T) {
	home, top := loadlineHome(t)
	spoolDir := filepath.Join(home, "spool")
	const folderPrivate = 0x03
	fspermtest.SetEntriesAsIs(t, spoolDir, true,
		fspermtest.AllowEntry(t, fspermtest.UserSID(t), folderPrivate, fspermtest.FullControl, 0),
		fspermtest.AllowEntry(t, "S-1-5-18", folderPrivate, fspermtest.FullControl, 0),
		fspermtest.AllowEntry(t, "S-1-5-32-544", folderPrivate, fspermtest.FullControl, 0))

	if err := secured(home, top); err != nil {
		t.Fatalf("Secure: %v", err)
	}
	if err := (spool.Queue{Dir: spoolDir}).Put(hookEvent(t)); err != nil {
		t.Fatal(err)
	}

	events, err := filepath.Glob(filepath.Join(spoolDir, "1700000000*.json"))
	if err != nil || len(events) != 1 {
		t.Fatalf("spooled events: %v, %v", events, err)
	}
	for _, path := range []string{spoolDir, events[0]} {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) != 0 {
			t.Errorf("%s admits %v: %s", path, others, fspermtest.AccessList(t, path))
		}
	}
	if got, err := datadir.Check(home, top); err != nil || got != "" {
		t.Errorf("Check = %q, %v; want \"\"", got, err)
	}
}
