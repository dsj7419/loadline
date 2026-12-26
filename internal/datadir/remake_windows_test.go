package datadir_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// folderID is path's identity on disk, which changes when a folder is removed
// and created again but not when its list is put right in place.
func folderID(t *testing.T, path string) fsperm.FileID {
	t.Helper()
	entry, err := fsperm.Inspect(path)
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return entry.ID
}

// holdOpen keeps a handle to path open for the rest of the test, without
// letting it be deleted, so that a folder that is path, or that holds it,
// cannot be removed or renamed.
func holdOpen(t *testing.T, path string) {
	t.Helper()
	wide, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(wide, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("hold %s open: %v", path, err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(handle) })
}

// exposedEmpty returns an empty folder below a private parent whose own list
// lets every signed-in user write to it, as one copied in with another
// account's permissions, or inherited from a permissive LOADLINE_HOME, could
// be. The parent is private, so nobody else can move the folder aside, and the
// folder itself is the test's subject.
func exposedEmpty(t *testing.T, parent, name string) string {
	t.Helper()
	path := filepath.Join(parent, name)
	if err := fsperm.MkdirAll(path); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, path)
	return path
}

func TestMake_RemakesAnEmptyDataDirectoryOthersCouldWriteTo(t *testing.T) {
	dir := exposedEmpty(t, privateTop(t), "loadline")
	was := folderID(t, dir)

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v", dir, err)
	}

	if now := folderID(t, dir); now == was {
		t.Errorf("%s was secured in place, want it made anew so a handle opened before leads nowhere", dir)
	}
	if others := fspermtest.Others(t, dir, fspermtest.Any); len(others) > 0 || !fspermtest.Protected(t, dir) {
		t.Errorf("%s admits %v (protected: %t) after Make, want the private list", dir, others, fspermtest.Protected(t, dir))
	}
}

func TestMake_RemakesAnEmptyBinAndSpoolOthersCouldWriteTo(t *testing.T) {
	dir := filepath.Join(privateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	bin := exposedEmpty(t, dir, "bin")
	spool := exposedEmpty(t, dir, "spool")
	wasBin, wasSpool := folderID(t, bin), folderID(t, spool)

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v", dir, err)
	}

	for name, folder := range map[string]struct {
		path string
		was  fsperm.FileID
	}{"bin": {bin, wasBin}, "spool": {spool, wasSpool}} {
		if now := folderID(t, folder.path); now == folder.was {
			t.Errorf("%s was secured in place, want it made anew", name)
		}
		if others := fspermtest.Others(t, folder.path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %v after Make, want only the user, SYSTEM and Administrators", name, others)
		}
	}
}

func TestMake_RepairsInPlaceADataDirectoryAlreadyLoadlines(t *testing.T) {
	// A data directory that is already Loadline's holds its token, and may have
	// gained other entries since. Others could write to it, but it is not
	// empty, so it is put right where it is and loses nothing: a handle opened
	// before could still reach it, which SECURITY.md says a restart ends.
	dir := filepath.Join(privateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "token")
	writeFile(t, token)
	fspermtest.Permissive(t, dir)
	was := folderID(t, dir)

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v", dir, err)
	}

	if now := folderID(t, dir); now != was {
		t.Errorf("%s was made anew, want a data directory that is already Loadline's put right in place", dir)
	}
	if data, err := os.ReadFile(token); err != nil || len(data) != 64 {
		t.Errorf("read the token back: %q, %v; want it kept", data, err)
	}
	if others := fspermtest.Others(t, dir, fspermtest.Any); len(others) > 0 {
		t.Errorf("%s admits %v after Make, want only the user, SYSTEM and Administrators", dir, others)
	}
}

func TestMake_RepairsInPlaceAnOldStyleListThatLetsNobodyElseIn(t *testing.T) {
	// A list that only looks different but lets nobody else in, as 0.1.0 wrote
	// (the private entries in another order), is put right in place and loses
	// nothing: it is not remade, since nobody else could ever reach it.
	dir := filepath.Join(privateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "token")
	writeFile(t, token)
	user := fspermtest.UserSID(t)
	fspermtest.SetAccessListAsIs(t, dir, "D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;FA;;;"+user+")")
	was := folderID(t, dir)

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v", dir, err)
	}

	if now := folderID(t, dir); now != was {
		t.Errorf("%s was made anew, want a harmless list put right in place", dir)
	}
	if data, err := os.ReadFile(token); err != nil || len(data) != 64 {
		t.Errorf("read the token back: %q, %v; want it kept", data, err)
	}
	if others := fspermtest.Others(t, dir, fspermtest.Any); len(others) > 0 || !fspermtest.Protected(t, dir) {
		t.Errorf("%s admits %v (protected: %t) after Make, want the private list", dir, others, fspermtest.Protected(t, dir))
	}
}

func TestMake_RefusesAnEmptyFolderOthersCouldWriteToThatCannotBeRemoved(t *testing.T) {
	dir := exposedEmpty(t, privateTop(t), "loadline")
	holdOpen(t, dir)
	was := folderID(t, dir)

	err := datadir.Make(dir)

	if err == nil {
		t.Fatalf("Make(%s) succeeded, want it refused: the folder could not be removed", dir)
	}
	for _, want := range []string{"could not remove it", "LOADLINE_HOME"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Make refusal = %q, want it to mention %q", err, want)
		}
	}
	if now := folderID(t, dir); now != was {
		t.Errorf("%s was replaced, want nothing changed when it could not be removed", dir)
	}
	if others := fspermtest.Others(t, dir, fspermtest.Any); len(others) == 0 {
		t.Errorf("%s admits nobody else after the refusal, want it left as it was", dir)
	}
}

// eventFiles are names that match a spooled event, <digits>-<8hex>.json.
var eventFiles = []string{"1-0000000a.json", "2-0000000b.json", "30-000000cd.json"}

func exposedSpoolOfEvents(t *testing.T) (top, dir, spool string) {
	t.Helper()
	top = privateTop(t)
	dir = filepath.Join(top, "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	spool = filepath.Join(dir, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		t.Fatal(err)
	}
	for _, name := range eventFiles {
		writeFile(t, filepath.Join(spool, name))
	}
	fspermtest.Permissive(t, spool)
	return top, dir, spool
}

func TestSecureAndReport_RemakesASpoolOfOnlyEventsOthersCouldWriteTo(t *testing.T) {
	top, dir, spool := exposedSpoolOfEvents(t)
	was := folderID(t, spool)

	dropped, err := datadir.SecureAndReport(dir, top)
	if err != nil {
		t.Fatalf("SecureAndReport(%s): %v", dir, err)
	}
	if dropped != len(eventFiles) {
		t.Errorf("SecureAndReport dropped %d events, want %d", dropped, len(eventFiles))
	}
	if now := folderID(t, spool); now == was {
		t.Errorf("%s was secured in place, want it made anew so waiting events are dropped", spool)
	}
	left, err := os.ReadDir(spool)
	if err != nil || len(left) > 0 {
		t.Errorf("%s holds %v, %v after the remake, want it empty", spool, left, err)
	}
	if others := fspermtest.Others(t, spool, fspermtest.Any); len(others) > 0 {
		t.Errorf("%s admits %v after the remake, want only the user, SYSTEM and Administrators", spool, others)
	}
}

func TestSecureAndReport_RefusesASpoolThatHoldsAFileWithAnotherName(t *testing.T) {
	// A file in the spool that also has a name elsewhere — a hard link — can be
	// the user's own, so the spool is refused and nothing is deleted, rather
	// than made anew.
	top, dir, spool := exposedSpoolOfEvents(t)
	elsewhere := filepath.Join(privateTop(t), "notes.json")
	writeFile(t, elsewhere)
	linked := filepath.Join(spool, "notes.json")
	if err := os.Link(elsewhere, linked); err != nil {
		t.Fatalf("hard link into the spool: %v", err)
	}
	was := folderID(t, spool)

	_, err := datadir.SecureAndReport(dir, top)

	if err == nil {
		t.Fatalf("SecureAndReport(%s) succeeded, want it refused: the spool holds a hard link", dir)
	}
	if !strings.Contains(err.Error(), "another name") {
		t.Errorf("refusal = %q, want it to name the hard link", err)
	}
	if now := folderID(t, spool); now != was {
		t.Errorf("%s was made anew, want it left where it is when it holds a file with another name", spool)
	}
	if _, err := os.Lstat(linked); err != nil {
		t.Errorf("stat %s: %v; want the hard link left in place, nothing deleted", linked, err)
	}
}

// The spool's bad folder holds events a drain set aside, and is one of
// Loadline's own, so a spool that holds nothing but its event files and its
// bad folder is still made anew, dropping the waiting events, and the bad
// folder goes with it.
func TestSecureAndReport_RemakesASpoolThatAlsoHoldsItsBadFolder(t *testing.T) {
	top, dir, spool := exposedSpoolOfEvents(t)
	bad := filepath.Join(spool, "bad")
	if err := fsperm.MkdirAll(bad); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bad, "9-000000ff.json"))
	was := folderID(t, spool)

	dropped, err := datadir.SecureAndReport(dir, top)
	if err != nil {
		t.Fatalf("SecureAndReport(%s): %v", dir, err)
	}
	if dropped != len(eventFiles) {
		t.Errorf("SecureAndReport dropped %d events, want %d waiting events (the bad folder's are not counted)", dropped, len(eventFiles))
	}
	if now := folderID(t, spool); now == was {
		t.Errorf("%s was secured in place, want it made anew with its bad folder", spool)
	}
	left, err := os.ReadDir(spool)
	if err != nil || len(left) > 0 {
		t.Errorf("%s holds %v, %v after the remake, want it empty with the bad folder gone", spool, left, err)
	}
}

func TestSecureAndReport_KeepsEveryEventInASpoolNobodyElseCanWriteTo(t *testing.T) {
	top := privateTop(t)
	dir := filepath.Join(top, "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	spool := filepath.Join(dir, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		t.Fatal(err)
	}
	for _, name := range eventFiles {
		writeFile(t, filepath.Join(spool, name))
	}
	was := folderID(t, spool)

	dropped, err := datadir.SecureAndReport(dir, top)
	if err != nil {
		t.Fatalf("SecureAndReport(%s): %v", dir, err)
	}
	if dropped != 0 {
		t.Errorf("SecureAndReport dropped %d events from a private spool, want 0", dropped)
	}
	if now := folderID(t, spool); now != was {
		t.Errorf("%s was made anew, want a spool nobody else can write to left in place", spool)
	}
	for _, name := range eventFiles {
		if _, err := os.Stat(filepath.Join(spool, name)); err != nil {
			t.Errorf("stat %s: %v; want every waiting event kept", name, err)
		}
	}
}

// exposedButUnlistable gives path a list that lets every signed-in user write
// to it (so others could write to it) but keeps even its owner from listing it.
// Loadline cannot make such a folder anew without listing it, so it refuses it.
// The list denies the list right to Everyone, so it holds under the elevated CI
// runner, which owns what it makes, as much as it does here.
func exposedButUnlistable(t *testing.T, path string) {
	t.Helper()
	user := fspermtest.UserSID(t)
	fspermtest.SetAccessListAsIs(t, path,
		"D:P(D;;CC;;;WD)(A;;FW;;;AU)(A;OICI;FA;;;"+user+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	t.Cleanup(func() { _ = fsperm.PrivateHere(path) })
}

// loadlineDir makes a private data directory that is already Loadline's, with a
// token so it has a file in it and is repaired in place rather than made anew.
func loadlineDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(privateTop(t), "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "token"))
	return dir
}

func TestSecureAndReport_RefusesASpoolThatHoldsANonLoadlineFile(t *testing.T) {
	// A file in an exposed spool whose name is not an event's, a put's
	// temporary, or the bad folder can be the user's own, so the spool is
	// refused, naming the file, and nothing is deleted — not made anew around it.
	top, dir, spool := exposedSpoolOfEvents(t)
	note := filepath.Join(spool, "notes.txt")
	writeFile(t, note)
	was := folderID(t, spool)

	_, err := datadir.SecureAndReport(dir, top)
	if err == nil {
		t.Fatalf("SecureAndReport(%s) succeeded, want it refused: the spool holds notes.txt", dir)
	}
	if !strings.Contains(err.Error(), "notes.txt") || !strings.Contains(err.Error(), "not Loadline's") {
		t.Errorf("refusal = %q, want it to name notes.txt as not Loadline's", err)
	}
	if now := folderID(t, spool); now != was {
		t.Errorf("%s was made anew, want it left where it is", spool)
	}
	if _, err := os.Stat(note); err != nil {
		t.Errorf("stat %s: %v; want nothing deleted", note, err)
	}
	for _, name := range eventFiles {
		if _, err := os.Stat(filepath.Join(spool, name)); err != nil {
			t.Errorf("event %s gone (%v), want nothing deleted", name, err)
		}
	}
}

func TestSecureAndReport_RefusesASpoolWhoseBadFolderHoldsANonEvent(t *testing.T) {
	// The bad folder holds only events a drain set aside, so a file in it with
	// another name can be the user's own; the spool is refused, naming it, and
	// nothing is deleted.
	top, dir, spool := exposedSpoolOfEvents(t)
	bad := filepath.Join(spool, "bad")
	if err := fsperm.MkdirAll(bad); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(bad, "notes.txt")
	writeFile(t, note)
	was := folderID(t, spool)

	_, err := datadir.SecureAndReport(dir, top)
	if err == nil {
		t.Fatalf("SecureAndReport(%s) succeeded, want it refused: the bad folder holds notes.txt", dir)
	}
	if !strings.Contains(err.Error(), "notes.txt") || !strings.Contains(err.Error(), "not Loadline's") {
		t.Errorf("refusal = %q, want it to name the bad folder's notes.txt as not Loadline's", err)
	}
	if now := folderID(t, spool); now != was {
		t.Errorf("%s was made anew, want it left where it is", spool)
	}
	if _, err := os.Stat(note); err != nil {
		t.Errorf("stat %s: %v; want nothing deleted", note, err)
	}
}

func TestSecureAndReport_RemakesASpoolThatHoldsAPutTemporaryFile(t *testing.T) {
	// A file a put is still writing (.put-*.tmp) is its writer's, dropped with
	// the remake like the waiting events but not counted among them, so a spool
	// that holds one beside its events is still made anew.
	top, dir, spool := exposedSpoolOfEvents(t)
	writeFile(t, filepath.Join(spool, ".put-0a1b2c3d.tmp"))
	was := folderID(t, spool)

	dropped, err := datadir.SecureAndReport(dir, top)
	if err != nil {
		t.Fatalf("SecureAndReport(%s): %v", dir, err)
	}
	if dropped != len(eventFiles) {
		t.Errorf("SecureAndReport dropped %d, want %d (the put temporary is not counted)", dropped, len(eventFiles))
	}
	if now := folderID(t, spool); now == was {
		t.Errorf("%s was secured in place, want it made anew", spool)
	}
	left, err := os.ReadDir(spool)
	if err != nil || len(left) > 0 {
		t.Errorf("%s holds %v, %v after the remake, want it empty", spool, left, err)
	}
}

func TestMake_RemovesALeftoverRemakingFolder(t *testing.T) {
	// A remake that could not finish may leave a spool.remaking-<hex> folder.
	// It is one of Loadline's own, so Make does not refuse the data directory
	// for it; the next Make removes it under the spool's own rule.
	dir := loadlineDir(t)
	aside := filepath.Join(dir, "spool.remaking-0123456789abcdef")
	if err := fsperm.MkdirAll(aside); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(aside, "1-0000000a.json"))

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v; want the leftover removed, not the data directory refused", dir, err)
	}
	if _, err := os.Stat(aside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat %s: %v; want the leftover removed", aside, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "token")); err != nil {
		t.Errorf("stat token: %v; want the data directory kept", err)
	}
}

func TestMake_LeavesALeftoverRemakingFolderThatHoldsSomethingElse(t *testing.T) {
	// Only an old handle could have planted a file in a leftover, so one holding
	// a file that is not Loadline's is secured in place and left for the next
	// Make; refusing over it would let that handle block startup.
	dir := loadlineDir(t)
	aside := filepath.Join(dir, "spool.remaking-0123456789abcdef")
	if err := fsperm.MkdirAll(aside); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(aside, "notes.txt")
	writeFile(t, note)

	if err := datadir.Make(dir); err != nil {
		t.Fatalf("Make(%s): %v; want it to leave the leftover and go on", dir, err)
	}
	if _, err := os.Stat(note); err != nil {
		t.Errorf("stat %s: %v; want the leftover left as it was", note, err)
	}
	if private, err := fsperm.DirPrivate(aside); err != nil || !private {
		t.Errorf("%s is not private after Make (%v); want it secured in place", aside, err)
	}
}

func TestMake_RefusesAnExposedSpoolTheUserCannotList(t *testing.T) {
	// An exposed spool Loadline cannot list is refused, with the advice to take
	// it out of the data directory, rather than secured in place.
	dir := loadlineDir(t)
	spool := filepath.Join(dir, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(spool, "1-0000000a.json"))
	exposedButUnlistable(t, spool)

	err := datadir.Make(dir)
	if err == nil {
		t.Fatalf("Make(%s) succeeded, want the spool refused: it cannot be listed", dir)
	}
	if !strings.Contains(err.Error(), "could not remove it") || !strings.Contains(err.Error(), "move it out of "+dir) {
		t.Errorf("refusal = %q, want the sentence for a spool Loadline cannot make anew", err)
	}
}

func TestMake_RefusesAnExposedBinTheUserCannotList(t *testing.T) {
	// The same holds for any folder Loadline would make anew: an exposed bin it
	// cannot list is refused rather than secured in place.
	dir := loadlineDir(t)
	bin := filepath.Join(dir, "bin")
	if err := fsperm.MkdirAll(bin); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bin, "loadline.exe"))
	exposedButUnlistable(t, bin)

	err := datadir.Make(dir)
	if err == nil {
		t.Fatalf("Make(%s) succeeded, want the bin refused: it cannot be listed", dir)
	}
	if !strings.Contains(err.Error(), "could not remove it") || !strings.Contains(err.Error(), "move it out of "+dir) {
		t.Errorf("refusal = %q, want the sentence for a folder Loadline cannot make anew", err)
	}
}

func TestMake_RemakesASpoolOnceWhatHeldItOpenIsClosed(t *testing.T) {
	// The refusal for a folder inside the data directory says to close whatever
	// holds it open, then run install again; doing so makes the spool anew.
	top, dir, spool := exposedSpoolOfEvents(t)
	wide, err := windows.UTF16PtrFromString(spool)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(wide, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("hold the spool open: %v", err)
	}
	open := true
	t.Cleanup(func() {
		if open {
			_ = windows.CloseHandle(handle)
		}
	})

	err = datadir.Secure(dir, top)
	if err == nil {
		t.Fatalf("Secure(%s) succeeded, want the spool refused while it is held open", dir)
	}
	for _, want := range []string{"could not remove it", "move it out of " + dir} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal = %q, want it to mention %q", err, want)
		}
	}

	if err := windows.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	open = false
	if err := datadir.Secure(dir, top); err != nil {
		t.Fatalf("Secure after the handle closed: %v; want the spool made anew", err)
	}
	if left, err := os.ReadDir(spool); err != nil || len(left) != 0 {
		t.Errorf("%s holds %v (%v) after the remake, want it empty", spool, left, err)
	}
}
