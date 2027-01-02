package datadir_test

// Data directories whose own access list keeps the user out where the folder
// above them does not make up for it, or that are links, and files of
// Loadline's whose own list keeps even their owner out.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// passOnly lets its trustee pass through a folder and look at the folder
// itself, but not list what it holds.
const passOnly = "0x1200a0"

// Lists that keep a file's owner from what Loadline does to make the file
// private: read who may use it, and change it. Without an OWNER RIGHTS entry
// (OW) an owner may always do both.
const (
	ownerReadsList   = "D:P(A;;RC;;;OW)"
	ownerChangesList = "D:P(A;;WD;;;OW)"
	ownerGetsNothing = "D:P(A;;CC;;;OW)"
)

// lockedWhereUnlisted is lockedDataDir in a folder that the user may pass
// through but not list. In a folder they may list, that right lets them look
// at the data directory itself, whatever its own list says; here nothing
// does.
func lockedWhereUnlisted(t *testing.T, sddl string) (dir, top string) {
	t.Helper()
	top = pathtest.PrivateTop(t)
	holder := filepath.Join(top, "holder")
	dir = filepath.Join(holder, "loadline")
	if err := secured(dir, top); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "token"))
	removedAtTheEnd(t, dir, "token")
	fspermtest.SetAccessListAsIs(t, dir, sddl)
	cannotList(t, holder)
	return dir, top
}

// removedAtTheEnd removes folder, which holds a file by each name in holds
// and nothing else, when the test ends: its own list may keep the user from
// listing it, and so the test's temporary folder from being removed.
func removedAtTheEnd(t *testing.T, folder string, holds ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, name := range holds {
			_ = os.Remove(filepath.Join(folder, name))
		}
		fspermtest.RemoveItself(t, folder)
	})
}

// cannotList leaves the user the right to pass through folder alone, until
// the test ends.
func cannotList(t *testing.T, folder string) {
	t.Helper()
	fspermtest.SetAccessListAsIs(t, folder, "D:P(A;;"+passOnly+";;;"+fspermtest.UserSID(t)+")")
	t.Cleanup(func() { _ = fsperm.PrivateHere(folder) })
}

// answer is what one of the ways into the data directory said of it.
type answer struct {
	name string
	err  error
}

// askAll asks doctor's check, install's first check, what makes the directory
// private, and that without the check before it, as the creation of the token
// does, about dir, in that order. Check's report and its error are one here,
// as doctor prints either.
func askAll(dir, top string) []answer {
	problem, err := datadir.Check(dir, top)
	if err == nil && problem != "" {
		err = errors.New(problem)
	}
	return []answer{{"Check", err}, {"Verify", datadir.Verify(dir, top)}, {"Secure", secured(dir, top)}, {"Make", datadir.Make(dir)}}
}

// refusedBecause fails the test unless every way into dir refuses it with
// want.
func refusedBecause(t *testing.T, dir, top, want string) {
	t.Helper()
	for _, said := range askAll(dir, top) {
		if said.err == nil || said.err.Error() != want {
			t.Errorf("%s = %v\nwant %s", said.name, said.err, want)
		}
	}
}

// mustBeTakenOver is keptOut for a dir whose permissions the user may not
// change, whoever it belongs to. Here the folder above the data directory is
// not private, so fsperm.TakeOverAdvice gives the words form, not commands.
func mustBeTakenOver(dir, whose string) string {
	return dir + " keeps you out, and Loadline cannot let you back in without widening who else may use it; " + whose +
		": " + takeOverOffer(wordsTakeOver)
}

// ownerOf says who dir belongs to, as a refusal does.
func ownerOf(t *testing.T, dir string) string {
	t.Helper()
	owner, err := fsperm.OwnerName(dir)
	if err != nil {
		t.Fatal(err)
	}
	return "it belongs to " + owner
}

func TestSecure_LetsTheUserBackIntoALockedDataDirectoryInAFolderTheyCannotList(t *testing.T) {
	for name, secure := range map[string]func(dir, top string) error{
		"install and the server":    secured,
		"the creation of the token": func(dir, _ string) error { return datadir.Make(dir) },
	} {
		for kind, list := range map[string]string{
			"nothing":           "D:P",
			"open but not list": "D:P(A;;" + openOnly + ";;;" + fspermtest.UserSID(t) + ")",
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				dir, top := lockedWhereUnlisted(t, list)
				locked, holder := fspermtest.Descriptor(t, dir), fspermtest.Descriptor(t, filepath.Dir(dir))

				if err := datadir.Verify(dir, top); err != nil {
					t.Errorf("Verify = %v, want nil, as Secure lets the user back in", err)
				}
				if after := fspermtest.Descriptor(t, dir); !bytes.Equal(after, locked) {
					t.Errorf("Verify changed the list of %s to %s", dir, fspermtest.AccessList(t, dir))
				}
				if err := secure(dir, top); err != nil {
					t.Fatalf("Secure = %v, want nil", err)
				}

				if private, err := fsperm.DirPrivate(dir); err != nil || !private {
					t.Errorf("DirPrivate = %t, %v; want true: %s holds %s", private, err, dir, fspermtest.AccessList(t, dir))
				}
				if _, err := os.ReadFile(filepath.Join(dir, "token")); err != nil {
					t.Errorf("the token cannot be read: %v", err)
				}
				if after := fspermtest.Descriptor(t, filepath.Dir(dir)); !bytes.Equal(after, holder) {
					t.Errorf("Secure changed the list of the folder that holds %s to %s", dir, fspermtest.AccessList(t, filepath.Dir(dir)))
				}
			})
		}
	}
}

func TestSecureIfPresent_SecuresALockedDataDirectoryItCannotStat(t *testing.T) {
	dir, top := lockedWhereUnlisted(t, "D:P")
	if _, statErr := os.Stat(dir); errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("os.Stat read the locked directory as missing (%v); the test proves nothing", statErr)
	}

	note, err := datadir.SecureIfPresent(dir, top)
	if err != nil {
		t.Fatalf("SecureIfPresent = %v, want nil", err)
	}
	if note != "" {
		t.Errorf("SecureIfPresent note = %q, want none", note)
	}
	if private, err := fsperm.DirPrivate(dir); err != nil || !private {
		t.Errorf("DirPrivate = %t, %v; want true: %s holds %s", private, err, dir, fspermtest.AccessList(t, dir))
	}
	if _, err := os.ReadFile(filepath.Join(dir, "token")); err != nil {
		t.Errorf("the token cannot be read after securing: %v", err)
	}
}

func TestCheck_SaysWhatToDoForALockedDataDirectoryInAFolderTheyCannotList(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct {
		list string
		says func(t *testing.T, dir string) string
	}{
		"install lets them back in":        {"D:P", func(_ *testing.T, dir string) string { return takenBack(dir) }},
		"a denial keeps them out":          {fspermtest.DenyListing(t), keptOut},
		"reading its attributes is denied": {"D:P(D;;LO;;;WD)(A;OICI;FA;;;" + user + ")", keptOut},
		"its owner may not change the list": {ownerReadsList, func(t *testing.T, dir string) string {
			t.Helper()
			return mustBeTakenOver(dir, ownerOf(t, dir))
		}},
		"its owner may not even read the list": {ownerGetsNothing, func(_ *testing.T, dir string) string {
			return mustBeTakenOver(dir, "its owner cannot be read")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, top := lockedWhereUnlisted(t, tt.list)

			if got, err := datadir.Check(dir, top); err != nil || got != tt.says(t, dir) {
				t.Errorf("Check = %q, %v\nwant %q", got, err, tt.says(t, dir))
			}
		})
	}
}

// lockedJunction returns a data directory that is a junction to a private
// one, target, once the junction itself has linkList, and the folder it leads
// to targetList, where either is not "".
func lockedJunction(t *testing.T, linkList, targetList string) (link, target, top string) {
	t.Helper()
	top = pathtest.PrivateTop(t)
	target = filepath.Join(top, "real")
	if err := secured(target, top); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "token"))
	holder := filepath.Join(top, "holder")
	if err := fsperm.MkdirAll(holder); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(holder, "loadline")
	fspermtest.Junction(t, link, target)
	if targetList != "" {
		fspermtest.SetAccessListAsIs(t, target, targetList)
		t.Cleanup(func() { _ = fsperm.PassDown(target) })
	}
	if linkList != "" {
		fspermtest.SetAccessListOfItself(t, link, linkList)
		t.Cleanup(func() { _ = fsperm.PrivateHere(link) })
	}
	return link, target, top
}

func TestCheck_RefusesALockedJunctionAsALink(t *testing.T) {
	for _, tt := range []struct {
		name, linkList, targetList string
		// unlisted says the user may not list the folder that holds it.
		unlisted bool
	}{
		{name: "the folder it leads to keeps the user out", targetList: "D:P"},
		{name: "the junction itself keeps the user out", linkList: "D:P"},
		{name: "both keep the user out", linkList: "D:P", targetList: "D:P"},
		{name: "the junction itself, in a folder they cannot list", linkList: "D:P", unlisted: true},
		{name: "both, in a folder they cannot list", linkList: "D:P", targetList: "D:P", unlisted: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			link, target, top := lockedJunction(t, tt.linkList, tt.targetList)
			if tt.unlisted {
				cannotList(t, filepath.Dir(link))
			}
			linkBefore, targetBefore := fspermtest.Descriptor(t, link), fspermtest.Descriptor(t, target)

			for _, said := range askAll(link, top) {
				if said.err == nil || !strings.HasPrefix(said.err.Error(), link+" is a link") || !strings.Contains(said.err.Error(), "set LOADLINE_HOME to") {
					t.Errorf("%s = %v, want %s refused as a link, saying what to do", said.name, said.err, link)
				}
			}

			if after := fspermtest.Descriptor(t, link); !bytes.Equal(after, linkBefore) {
				t.Errorf("the list of the junction itself is now %s, want it as it was", fspermtest.AccessList(t, link))
			}
			if after := fspermtest.Descriptor(t, target); !bytes.Equal(after, targetBefore) {
				t.Errorf("the list of the folder it leads to is now %s, want it as it was", fspermtest.AccessList(t, target))
			}
		})
	}
}

// Whatever list keeps the user out of the data directory, and wherever it is,
// no answer is the system's bare "access is denied": each refusal names the
// directory and says what to do, and leaves its list as it was, to the byte.
// All ways in agree on which they refuse.
func TestLockedShapes_NoRefusalIsABareAccessDenied(t *testing.T) {
	user := fspermtest.UserSID(t)
	trio := "(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	inherited := "(A;OICIID;FA;;;" + user + ")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)"
	const taken, takenWhereListed, refused = 0, 1, 2
	for _, tt := range []struct {
		name, list string
		want       int
	}{
		{"listing denied to the user", "D:P(D;;CC;;;" + user + ")" + trio, refused},
		{"listing denied to everyone", "D:P(D;;CC;;;WD)" + trio, refused},
		{"listing denied to a group the user is in, passed down", "D:P(D;OICI;CC;;;AU)" + trio, refused},
		{"a denial after an allow, out of order", "D:P(A;;FA;;;SY)(D;;CC;;;" + user + ")(A;;0x120080;;;" + user + ")", refused},
		{"reading extended attributes denied to the user", "D:P(D;;SW;;;" + user + ")" + trio, refused},
		{"reading attributes denied to everyone, and nothing else", "D:P(D;;LO;;;WD)", takenWhereListed},
		{"reading attributes denied to everyone, beside the private list", "D:P(D;;LO;;;WD)" + trio, takenWhereListed},
		{"a denial of listing for what it holds alone", "D:P(D;OICIIO;CC;;;WD)(A;;0x120080;;;" + user + ")", taken},
		{"owner rights to read and change the list alone", "D:P(A;;WDRC;;;OW)", taken},
		{"owner rights without the change, beside the private list", "D:P(D;;WD;;;OW)" + trio, refused},
		{"the right to list alone", "D:P(A;;CC;;;" + user + ")", taken},
		{"nothing for its owner, not even the list", ownerGetsNothing, refused},
		{"not protected, with a denial beside what it inherited", "D:AI(D;;CC;;;WD)" + inherited, refused},
		{"not protected, and not marked as worked out", "D:(D;;CC;;;WD)" + trio, refused},
		{"protected, and marked as worked out", "D:PAI(D;;CC;;;WD)" + trio, refused},
	} {
		for place, locked := range map[string]func(t *testing.T) (dir, top string){
			"in a folder they may list": func(t *testing.T) (dir, top string) {
				t.Helper()
				dir, top = lockedDataDir(t, tt.list)
				removedAtTheEnd(t, dir, "token")
				return dir, top
			},
			"in a folder they cannot list": func(t *testing.T) (dir, top string) {
				t.Helper()
				return lockedWhereUnlisted(t, tt.list)
			},
		} {
			t.Run(tt.name+", "+place, func(t *testing.T) {
				dir, top := locked(t)
				list := func() []byte {
					if tt.list == ownerGetsNothing {
						return nil // which nobody can read to compare
					}
					return fspermtest.Descriptor(t, dir)
				}
				before := list()

				var got []answer
				waited := deadlinetest.Waited(t, func() { got = askAll(dir, top) })

				// Windows answers alike for a directory that gives its owner nothing and
				// for one that is being removed, which each way into it waits for.
				if mayGo := tt.list == ownerGetsNothing && strings.Contains(place, "cannot"); waited > 0 != mayGo {
					t.Errorf("the answers took a wait of %v; want one: %t", waited, mayGo)
				}
				wantRefused := tt.want == refused || tt.want == takenWhereListed && strings.Contains(place, "cannot")
				if !wantRefused {
					// Nothing, where the user may list the directory as it is.
					if got[0].err != nil && got[0].err.Error() != takenBack(dir) {
						t.Errorf("Check = %v, want nothing or %q", got[0].err, takenBack(dir))
					}
					for _, said := range got[1:] {
						if said.err != nil {
							t.Errorf("%s = %v, want it to take %s", said.name, said.err, dir)
						}
					}
					if private, err := fsperm.DirPrivate(dir); err != nil || !private {
						t.Errorf("DirPrivate = %t, %v; want true: %s holds %s", private, err, dir, fspermtest.AccessList(t, dir))
					}
					return
				}
				for _, said := range got {
					wantASentence(t, said, dir)
				}
				if after := list(); !bytes.Equal(after, before) {
					t.Errorf("the refused %s has the list %s now, want it as it was, %s", dir, fspermtest.AccessList(t, dir), tt.list)
				}
			})
		}
	}
	for name, linkList := range map[string]string{
		"a junction": "D:P",
		"a junction that gives its owner nothing": ownerGetsNothing,
	} {
		t.Run(name, func(t *testing.T) {
			link, _, top := lockedJunction(t, linkList, "")
			removedAtTheEnd(t, link)

			for _, said := range askAll(link, top) {
				wantASentence(t, said, link)
			}
		})
	}
}

// wantASentence fails the test unless said refused dir in a sentence of
// Loadline's that names it and says what to do.
func wantASentence(t *testing.T, said answer, dir string) {
	t.Helper()
	switch {
	case said.err == nil:
		t.Errorf("%s = nil, want %s refused", said.name, dir)
	case errors.Is(said.err, windows.ERROR_ACCESS_DENIED), !strings.HasPrefix(said.err.Error(), dir+" "),
		!strings.Contains(said.err.Error(), "loadline install") && !strings.Contains(said.err.Error(), "LOADLINE_HOME"):
		t.Errorf("%s = %v, want a sentence that names %s and says what to do", said.name, said.err, dir)
	}
}

// ownFiles are files of Loadline's in a data directory that loadlineHome
// makes, or that ownFile adds to it: each of another kind.
var ownFiles = map[string]string{
	"a spooled event":       filepath.Join("spool", "1-0000000a.json"),
	"the installed binary":  filepath.Join("bin", "loadline.exe"),
	"a copy of config.json": configBackup,
}

// ownFile returns a data directory Secure made, the folder above it, and the
// file name in it, once the file has the list sddl.
func ownFile(t *testing.T, name, sddl string) (home, top, path string) {
	t.Helper()
	home, top = loadlineHome(t)
	path = filepath.Join(home, name)
	writeFile(t, path)
	fspermtest.SetAccessListAsIs(t, path, sddl)
	return home, top, path
}

func TestSecure_MakesPrivateAFileOfLoadlinesThatKeepsItsOwnerOut(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, file := range ownFiles {
		for kind, list := range map[string]string{
			"it gives nothing":                  "D:P",
			"it denies the user everything":     "D:P(D;;FA;;;" + user + ")(A;;FA;;;SY)(A;;FA;;;BA)",
			"it lets SYSTEM alone in":           "D:P(A;;FA;;;SY)",
			"it gives its owner the list alone": "D:P(A;;WDRC;;;OW)",
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				home, top, path := ownFile(t, file, list)
				if _, err := os.ReadFile(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Fatalf("read %s: %v, want it refused, or the test proves nothing", path, err)
				}

				if err := datadir.Verify(home, top); err != nil {
					t.Errorf("Verify = %v, want nil, as Secure makes the file private", err)
				}
				if err := secured(home, top); err != nil {
					t.Fatalf("Secure = %v, want nil", err)
				}

				if private, err := fsperm.EntryPrivate(path); err != nil || !private {
					t.Errorf("EntryPrivate = %t, %v; want true: %s holds %s", private, err, path, fspermtest.AccessList(t, path))
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != strings.Repeat("ab", 32) {
					t.Errorf("%s holds %q, %v; want what it held before", path, got, err)
				}
			})
		}
	}
}

// What the refusal of a file whose owner can be read says it does not let the
// user do, how it can be put right without losing what it holds, and where it
// may be removed, at what cost.
const (
	keepsOwnerOut = " does not let you both read and change who may use it, so Loadline cannot make sure it is private; "
	loseTheEvent  = "remove it, which loses one hook event that the history does not have yet"
	loseTheBinary = "remove it once nothing runs it, if you have another copy of Loadline to run loadline install from"
)

// takenOverBy is how the refusal of path says to put its permissions right and
// keep what it holds.
func takenOverBy(path string) string {
	return "have an administrator " + pasteTakeOver(path) + ", which keeps what it holds"
}

// ownedAndKept is the refusal of path, whose owner can be read. removal is
// what it offers besides the reset, or "".
func ownedAndKept(t *testing.T, path, removal string) string {
	t.Helper()
	if removal != "" {
		removal = ", or " + removal
	}
	return path + keepsOwnerOut + ownerOf(t, path) + ": " + takenOverBy(path) + removal + "; then run loadline install"
}

// removeAndRemake is the unreadable-owner tail for the token, which holds
// nothing to judge: it is removed and install makes a new one.
const removeAndRemake = "remove it, then run loadline install, which makes a new one"

// removedUnread is the refusal of path, a file whose owner cannot be read that
// holds nothing of the user's own: it is removed, and tail says what follows.
func removedUnread(path, tail string) string {
	return path + keepsOwnerOut + "its owner cannot be read, so someone else may have put it there: " + tail
}

// setAside is the refusal of path, a file or folder whose owner cannot be read
// that may hold the user's own data: the whole data directory dir is to be
// renamed aside.
func setAside(path, dir string) string {
	return path + keepsOwnerOut + "its owner cannot be read, so someone else may have put it there: " +
		"run loadline stop and close the dashboard, rename the data directory " + dir +
		", which keeps all it holds, then run loadline install, which makes a new one with an empty history, " +
		"and with default settings if your config file was in it"
}

func TestSecure_RefusesAFileOfLoadlinesWhoseRepairWouldWidenAccess(t *testing.T) {
	for name, tt := range map[string]struct {
		file, removal string
		unread        func(home, path string) string
	}{
		"a spooled event": {ownFiles["a spooled event"], loseTheEvent, func(_, path string) string {
			return removedUnread(path, loseTheEvent+", then run loadline install")
		}},
		"the installed binary": {ownFiles["the installed binary"], loseTheBinary, func(_, path string) string {
			return removedUnread(path, loseTheBinary+", which puts it back")
		}},
		"a copy of config.json": {ownFiles["a copy of config.json"], "", func(home, path string) string {
			return setAside(path, home)
		}},
		"the token": {"token", "", func(_, path string) string {
			return removedUnread(path, removeAndRemake)
		}},
		// A file directly in the spool whose name is not an event's may be the
		// user's own, so it is set aside with the rest, not removed.
		"a note in the spool": {filepath.Join("spool", "notes.json"), "", func(home, path string) string {
			return setAside(path, home)
		}},
		"a name in the spool with a time past any event's": {filepath.Join("spool", lateName), "", func(home, path string) string {
			return setAside(path, home)
		}},
	} {
		t.Run(name+", whose list its owner may read but not change", func(t *testing.T) {
			home, top, path := ownFile(t, tt.file, ownerReadsList)
			before := fspermtest.Descriptor(t, path)

			refusedBecause(t, home, top, ownedAndKept(t, path, tt.removal))

			if after := fspermtest.Descriptor(t, path); !bytes.Equal(after, before) {
				t.Errorf("the refused %s has the list %s now, want it as it was", path, fspermtest.AccessList(t, path))
			}
		})
		for kind, list := range map[string]string{
			"whose list its owner may change but not read": ownerChangesList,
			"that gives its owner nothing":                 ownerGetsNothing,
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				home, top, path := ownFile(t, tt.file, list)

				refusedBecause(t, home, top, tt.unread(home, path))

				if _, err := fsperm.EntryPrivate(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Errorf("reading the list of the refused %s: %v, want it refused as before", path, err)
				}
			})
		}
	}
}

// The token's owner cannot be read here, so the refusal says to remove it. The
// data directory being theirs lets the user do that, whatever the token's own
// list says.
func TestSecure_GoesOnOnceTheUserRemovesALockedTokenAsTheRefusalSays(t *testing.T) {
	for kind, list := range map[string]string{
		"whose list its owner may change but not read": ownerChangesList,
		"that gives its owner nothing":                 ownerGetsNothing,
	} {
		t.Run(kind, func(t *testing.T) {
			home, top, path := ownFile(t, "token", list)

			if err := secured(home, top); err == nil || err.Error() != removedUnread(path, removeAndRemake) {
				t.Fatalf("Secure = %v\nwant %s", err, removedUnread(path, removeAndRemake))
			}

			if err := os.Remove(path); err != nil {
				t.Fatalf("remove %s as the refusal says: %v", path, err)
			}
			if err := secured(home, top); err != nil {
				t.Errorf("Secure = %v once the token is gone, want nil", err)
			}
			if private, err := fsperm.EntryPrivate(home); err != nil || !private {
				t.Errorf("EntryPrivate(%s) = %t, %v; want the data directory private", home, private, err)
			}
		})
	}
}

func TestCheck_OffersToRemoveOnlyWhatLoadlineCanDoWithout(t *testing.T) {
	for file, removal := range map[string]string{
		filepath.Join("spool", "1764000000000000000-0a1b2c3d.json"): loseTheEvent,
		filepath.Join("bin", "loadline.exe"):                        loseTheBinary,

		"token": "", "loadline.log": "", "loadline.log.1": "",
		"loadline.db": "", "loadline.db-wal": "", "loadline.db-shm": "", "loadline.db-journal": "",
		"ensure.stamp": "", "opened.stamp": "", "server.lock": "", "config.json": "", configBackup: "", "desktop.ini": "",
		filepath.Join("bin", "loadline.exe.old"):                           "",
		filepath.Join("spool", "notes.json"):                               "",
		filepath.Join("spool", "notes-20240101.json"):                      "",
		filepath.Join("spool", "2024-1.json"):                              "",
		filepath.Join("spool", "x1-0000000a.json"):                         "",
		filepath.Join("spool", "1-0000000a.json.bak"):                      "",
		filepath.Join("spool", lateName):                                   "",
		filepath.Join("spool", "bad", "1764000000000000000-0a1b2c3d.json"): "",
		filepath.Join("bin", "1764000000000000000-0a1b2c3d.json"):          "",
		filepath.Join("spool", "loadline.exe"):                             "",
	} {
		t.Run(filepath.ToSlash(file), func(t *testing.T) {
			home, top, path := ownFile(t, file, ownerReadsList)

			if got, err := datadir.Check(home, top); err == nil || err.Error() != ownedAndKept(t, path, removal) {
				t.Errorf("Check = %q, %v\nwant %s", got, err, ownedAndKept(t, path, removal))
			}
		})
	}
}

// The dashboard's browser profile is refused so only when its owner cannot be
// read, by what opens the dashboard too. One whose list can be read is refused
// as any that is not private.
func TestSecure_RefusesAFolderOfLoadlinesWhoseRepairWouldWidenAccess(t *testing.T) {
	for name, tt := range map[string]struct {
		folder, list string
		want         func(t *testing.T, path string) string
	}{
		"the spool, whose list its owner may read but not change": {"spool", ownerReadsList, func(t *testing.T, path string) string {
			t.Helper()
			return ownedAndKept(t, path, "")
		}},
		"the spool, that gives its owner nothing": {"spool", ownerGetsNothing, func(_ *testing.T, path string) string {
			return setAside(path, filepath.Dir(path))
		}},
		"the browser profile, that gives its owner nothing": {
			"browser", ownerGetsNothing, func(_ *testing.T, path string) string {
				return path + " does not let you both read and change who may use it, so Loadline cannot make sure the " +
					"dashboard's browser profile there can be trusted: remove it, or have an administrator remove it if " +
					"you cannot, and Loadline makes it again; then run loadline install"
			},
		},
		"the browser profile, whose list its owner may read but not change": {
			"browser", ownerReadsList, func(_ *testing.T, path string) string {
				return path + " is not private, so the dashboard's browser profile there cannot be trusted: remove it, and Loadline makes it again"
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, tt.folder)
			if err := fsperm.MkdirAll(path); err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessListAsIs(t, path, tt.list)
			removedAtTheEnd(t, path, "1-0000000a.json")

			refusedBecause(t, home, top, tt.want(t, path))

			if tt.folder == "browser" {
				if err := datadir.PrepareBrowserProfile(path); err == nil || err.Error() != tt.want(t, path) {
					t.Errorf("PrepareBrowserProfile = %v\nwant %s", err, tt.want(t, path))
				}
			}
		})
	}
}

func TestSecure_RefusesWhatItFindsOnlyOnceItsFolderIsPrivate(t *testing.T) {
	event := ownFiles["a spooled event"]
	for name, tt := range map[string]struct {
		holds, list string
		want        func(t *testing.T, path string) string
	}{
		"a file whose owner may read the list": {event, ownerReadsList, func(t *testing.T, path string) string {
			t.Helper()
			return ownedAndKept(t, path, loseTheEvent)
		}},
		"a file whose owner may change the list": {event, ownerChangesList, func(_ *testing.T, path string) string {
			return removedUnread(path, loseTheEvent+", then run loadline install")
		}},
		"a folder whose owner may read the list": {filepath.Join("spool", "bad"), ownerReadsList, func(t *testing.T, path string) string {
			t.Helper()
			return ownedAndKept(t, path, "")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home, top := loadlineHome(t)
			path := filepath.Join(home, tt.holds)
			if tt.holds != event {
				if err := fsperm.MkdirAll(path); err != nil {
					t.Fatal(err)
				}
				removedAtTheEnd(t, path)
			}
			fspermtest.SetAccessListAsIs(t, path, tt.list)
			spool := filepath.Dir(path)
			fspermtest.SetAccessListAsIs(t, spool, "D:P")
			t.Cleanup(func() { _ = fsperm.PrivateHere(spool) })

			if err := secured(home, top); err == nil || err.Error() != tt.want(t, path) {
				t.Errorf("Secure = %v\nwant %s", err, tt.want(t, path))
			}
		})
	}
}

// In a folder that is not private yet the two commands would leave the user
// what that folder passes down, and Administrators the file (takeOverAdvice). A
// file that the user was given full control of is then made private, and the
// data directory with it.
func TestSecure_GivesNoCommandsThatWouldNotPutAFileRight(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, tt := range map[string]struct{ home, list string }{
		"a path that a shell would change": {home: "50% off"},
		"a folder that is not private yet": {
			home: "loadline", list: "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;AU)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			top := pathtest.PrivateTop(t)
			home := filepath.Join(top, tt.home)
			if err := secured(home, top); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(home, "token")
			writeFile(t, path)
			if tt.list != "" {
				fspermtest.SetAccessListAsIs(t, home, tt.list)
			}
			fspermtest.SetAccessListAsIs(t, path, "D:P(A;;RCWO;;;"+user+")(A;;RC;;;OW)")

			refusedBecause(t, home, top, path+keepsOwnerOut+ownerOf(t, path)+": have an administrator take it over for Administrators with takeown /a, "+
				"take off whatever denies you access, and give you full control of it with icacls, which keeps what it holds; then run loadline install")

			// The user may take this file over themselves, though not for
			// Administrators, and as its owner then give themselves the rest.
			atPrompt(t, `takeown /f "`+path+`"`)
			atPrompt(t, `icacls "`+path+`" /grant *`+user+`:F`)
			if err := secured(home, top); err != nil {
				t.Errorf("Secure = %v once the user has full control of %s, want nil", err, path)
			}
			for _, made := range []string{home, path} {
				if private, err := fsperm.EntryPrivate(made); err != nil || !private {
					t.Errorf("EntryPrivate = %t, %v; want true: %s holds %s", private, err, made, fspermtest.AccessList(t, made))
				}
			}
		})
	}
}

func TestSecure_GoesOnOnceTheUserRemovedWhatTheRefusalSaysTheyCan(t *testing.T) {
	for _, name := range []string{"a spooled event", "the installed binary"} {
		for kind, list := range map[string]string{"read": ownerReadsList, "change": ownerChangesList, "neither": ownerGetsNothing} {
			t.Run(name+", "+kind, func(t *testing.T) {
				home, top, path := ownFile(t, ownFiles[name], list)
				if err := secured(home, top); err == nil || !strings.Contains(err.Error(), "remove it") {
					t.Fatalf("Secure = %v, want it to say that %s can be removed", err, path)
				}

				if info, err := os.Lstat(path); err != nil || info.Size() != 64 || info.ModTime().IsZero() {
					t.Errorf("Lstat = %v, %v; want the size and date the refusal sends the user to", info, err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatalf("remove %s: %v", path, err)
				}

				if err := secured(home, top); err != nil {
					t.Errorf("Secure = %v once the file is gone, want nil", err)
				}
			})
		}
	}
}

// offered are the commands a refusal gives, in the order it gives them.
var offered = regexp.MustCompile(`takeown /f "[^"]+" /a|icacls "[^"]+" /reset`)

// runAsWritten runs each command that refusal gives, as it gives it.
func runAsWritten(t *testing.T, refusal error) {
	t.Helper()
	commands := offered.FindAllString(refusal.Error(), -1)
	if len(commands) == 0 {
		t.Fatalf("%q gives no command", refusal)
	}
	for _, command := range commands {
		atPrompt(t, command)
	}
}

// atPrompt runs line as cmd.exe does when somebody types it.
func atPrompt(t *testing.T, line string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "cmd.exe")) //nolint:gosec // G204: the system's own cmd.exe
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `cmd.exe /d /v:off /s /c "` + line + `"`,
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", line, err, out)
	}
}

func TestSecure_GoesOnOnceAnAdministratorRanTheCommandsOfItsRefusal(t *testing.T) {
	type fixture struct {
		dir, top string
		// kept is a file whose content the commands must leave alone.
		kept string
		// admin says that only an administrator may reset the permissions.
		admin bool
	}
	fixtures := map[string]func(t *testing.T) fixture{
		"a data directory that a denial locks": func(t *testing.T) fixture {
			t.Helper()
			dir, top := lockedDataDir(t, fspermtest.DenyListing(t))
			return fixture{dir, top, filepath.Join(dir, "token"), false}
		},
		"the same, in a folder they cannot list": func(t *testing.T) fixture {
			t.Helper()
			dir, top := lockedWhereUnlisted(t, fspermtest.DenyListing(t))
			return fixture{dir, top, filepath.Join(dir, "token"), false}
		},
	}
	// Only for a file whose owner can be read does the refusal give commands.
	// For the others it has the user remove the file, or rename the whole data
	// directory aside.
	for name, file := range map[string]string{
		"the token": "token", "the history": "loadline.db", "config.json": "config.json",
		"a spooled event": ownFiles["a spooled event"], "the installed binary": ownFiles["the installed binary"],
		"a copy of config.json": ownFiles["a copy of config.json"],
	} {
		fixtures[name+", whose list its owner may read but not change"] = func(t *testing.T) fixture {
			t.Helper()
			home, top, path := ownFile(t, file, ownerReadsList)
			return fixture{home, top, path, true}
		}
	}
	elevated := windows.GetCurrentProcessToken().IsElevated()
	for name, build := range fixtures {
		t.Run(name, func(t *testing.T) {
			f := build(t)
			if f.admin && !elevated {
				skiptest.OutsideCI(t, "this shell is not elevated, and only an administrator may reset these permissions")
			}
			refusal := secured(f.dir, f.top)
			if refusal == nil {
				t.Fatal("Secure = nil, want it refused, or the test proves nothing")
			}

			runAsWritten(t, refusal)

			if err := secured(f.dir, f.top); err != nil {
				t.Errorf("Secure = %v after the commands, want nil", err)
			}
			if got, err := os.ReadFile(f.kept); err != nil || string(got) != strings.Repeat("ab", 32) {
				t.Errorf("%s holds %q, %v; want what it held before", f.kept, got, err)
			}
			if private, err := fsperm.EntryPrivate(f.kept); err != nil || !private {
				t.Errorf("EntryPrivate = %t, %v; want true: %s holds %s", private, err, f.kept, fspermtest.AccessList(t, f.kept))
			}
		})
	}
}

// An administrator who takes the data directory over owns it from then on, and
// the user may do there what its list gives them. Full control lets Secure
// make it private wherever it is; without the right to change the list, it is
// refused, and the refusal says how to get full control.
//
// Only an administrator can give a folder to someone else. An OWNER RIGHTS
// entry stands in for that here: it leaves the user, who owns the folder, no
// more than anyone gets who may read its list. The lists leave out what
// Administrators get on another drive, full control, as the test may run as
// one of them.
func TestSecure_TakesADataDirectoryThatTheUserHasFullControlOf(t *testing.T) {
	user := fspermtest.UserSID(t)
	const (
		notTheirs = "(A;;RC;;;OW)"
		elsewhere = "(A;OICIID;FA;;;SY)(A;OICIID;0x1301bf;;;AU)(A;OICIID;0x1200a9;;;BU)"
	)
	given := "(A;;FA;;;" + user + ")"
	for name, tt := range map[string]struct {
		list    string
		refused bool
	}{
		"reset, in the user's profile":    {list: "D:AI" + notTheirs + "(A;OICIID;FA;;;" + user + ")(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)"},
		"reset, on another drive":         {list: "D:AI" + notTheirs + elsewhere, refused: true},
		"given to them, on another drive": {list: "D:AI" + notTheirs + given + elsewhere},
		"given to them, and nothing else": {list: "D:P" + notTheirs + given},
	} {
		t.Run(name, func(t *testing.T) {
			dir, top := lockedDataDir(t, tt.list)
			removedAtTheEnd(t, dir, "token")

			if tt.refused {
				refusedBecause(t, dir, top, cannotMakePrivate(t, dir))
				return
			}
			if err := datadir.Verify(dir, top); err != nil {
				t.Errorf("Verify = %v, want nil", err)
			}
			if err := secured(dir, top); err != nil {
				t.Fatalf("Secure = %v, want nil", err)
			}
			if private, err := fsperm.DirPrivate(dir); err != nil || !private {
				t.Errorf("DirPrivate = %t, %v; want true: %s holds %s", private, err, dir, fspermtest.AccessList(t, dir))
			}
		})
	}
}
