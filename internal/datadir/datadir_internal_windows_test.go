package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// whileGoing runs look on one of Loadline's files that is being deleted, as a
// drain deletes a spooled event between the walk that lists it and the look
// at its access list: Windows refuses to open it meanwhile, with "access
// denied". The deletion ends only while look waits, so one that doesn't wait
// ends with the file still there, which fails the test.
func whileGoing(t *testing.T, look func(path string)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "1-0000000a.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := fspermtest.DeletePending(t, path)

	deadlinetest.Waited(t, func() {
		time.AfterFunc(20*time.Millisecond, release)
		look(path)
	})

	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there (%v), want it waited for until it has gone", path, err)
	}
}

// An entry for the owner of a folder or file lets nobody else in. Whose it is
// comes first, so someone else's is refused for its owner all the same.
func TestCheck_JudgesTheOwnerBeforeWhatAnEntryGivesThem(t *testing.T) {
	stranger := fsperm.Owner{Name: "a stranger"}
	for name, tt := range map[string]struct {
		arrange func(t *testing.T, dir, token string) (want string)
	}{
		"the user's": {func(*testing.T, string, string) string { return "" }},
		"someone else's data directory": {func(t *testing.T, dir, _ string) string {
			t.Helper()
			found := ownedFolder(dir, stranger)
			movableAs(t, found)
			return folderReport(found)
		}},
		"someone else's token": {func(t *testing.T, _, token string) string {
			t.Helper()
			ownedBy(t, token, stranger)
			return ownFileReport(token, stranger)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			dir := filepath.Join(top, "loadline")
			fspermtest.MkdirForItsOwner(t, dir)
			token := filepath.Join(dir, "token")
			writeAt(t, token)
			want := tt.arrange(t, dir, token)

			if got, err := Check(dir, top); err != nil || got != want {
				t.Errorf("Check = %q, %v; want %q", got, err, want)
			}
			if err := secured(dir, top); (err == nil) != (want == "") || err != nil && err.Error() != want {
				t.Errorf("Secure = %v; want %q", err, want)
			}
		})
	}
}

func TestClearOwnEntries_WaitsOutADeletionAndLeavesOutWhatHasGone(t *testing.T) {
	whileGoing(t, func(path string) {
		if err := clearOwnEntries(path); err != nil {
			t.Errorf("clearOwnEntries(%s), deleted meanwhile: %v; want nil", path, err)
		}
	})
}

func TestEntryProblem_WaitsOutADeletionAndLeavesOutWhatHasGone(t *testing.T) {
	whileGoing(t, func(path string) {
		if got, err := entryProblem(path); err != nil || got != "" {
			t.Errorf("entryProblem(%s), deleted meanwhile = %q, %v; want \"\", nil", path, got, err)
		}
	})
}

func TestOwnerProblem_WaitsOutADeletionAndLeavesOutWhatHasGone(t *testing.T) {
	whileGoing(t, func(path string) {
		if got, err := ownerProblem(filepath.Dir(path), path); err != nil || got != "" {
			t.Errorf("ownerProblem(%s), deleted meanwhile = %q, %v; want \"\", nil", path, got, err)
		}
	})
}

func TestOwnFileProblem_WaitsOutADeletionAndLeavesOutWhatHasGone(t *testing.T) {
	whileGoing(t, func(path string) {
		if got, err := ownFileProblem(filepath.Dir(path), path, ""); err != nil || got != "" {
			t.Errorf("ownFileProblem(%s), deleted meanwhile = %q, %v; want \"\", nil", path, got, err)
		}
	})
}

func TestOwnRefusal_SpeaksOfPermissionsOnlyWhenTheyRefusedTheStep(t *testing.T) {
	refused := &fs.PathError{Op: "read", Path: "token", Err: windows.ERROR_ACCESS_DENIED}
	other := errors.New("the disk is full")
	there := func(*testing.T, string) {}
	for name, tt := range map[string]struct {
		err     error
		prepare func(t *testing.T, path string)
		want    func(path string) string
	}{
		"no refusal":    {nil, there, func(string) string { return "" }},
		"another error": {other, there, func(string) string { return other.Error() }},
		"a refusal of a file that has gone": {refused, func(t *testing.T, path string) {
			t.Helper()
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}, func(string) string { return "" }},
		"a refusal of a file that is being deleted": {refused, func(t *testing.T, path string) {
			t.Helper()
			fspermtest.DeletePending(t, path)
		}, func(string) string { return refused.Error() }},
		"a refusal of a file that is there": {refused, there, func(path string) string {
			return ownKeptOutProblem(filepath.Dir(path), path)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			writeAt(t, path)
			tt.prepare(t, path)

			got := ""
			if err := ownRefusal(filepath.Dir(path), path, tt.err); err != nil {
				got = err.Error()
			}
			if want := tt.want(path); got != want {
				t.Errorf("ownRefusal = %q\nwant %q", got, want)
			}
		})
	}
}

// keepsTheUserOut gives folder, for the rest of the test, an access list that
// keeps the user from listing it.
func keepsTheUserOut(t *testing.T, folder string) {
	t.Helper()
	fspermtest.SetAccessListAsIs(t, folder, "D:AI(A;OICIID;FA;;;SY)")
	t.Cleanup(func() { _ = fsperm.ClearExplicit(folder) })
}

func TestMovable_TakesBackOnlyTheDataDirectoryWhenTakeownCouldLeaveIt(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, dir string){
		"a junction among Loadline's files": func(t *testing.T, dir string) {
			t.Helper()
			fspermtest.Junction(t, filepath.Join(dir, "loadline.log"), t.TempDir())
		},
		"a folder of Loadline's that keeps the user out": func(t *testing.T, dir string) {
			t.Helper()
			keepsTheUserOut(t, filepath.Join(dir, "spool"))
		},
		"a junction in the browser profile": func(t *testing.T, dir string) {
			t.Helper()
			profile := filepath.Join(dir, browserProfile)
			if err := fsperm.MkdirAll(profile); err != nil {
				t.Fatal(err)
			}
			fspermtest.Junction(t, filepath.Join(profile, "Default"), t.TempDir())
		},
		"a folder in the browser profile that keeps the user out": func(t *testing.T, dir string) {
			t.Helper()
			locked := filepath.Join(dir, browserProfile, "Default")
			if err := fsperm.MkdirAll(locked); err != nil {
				t.Fatal(err)
			}
			keepsTheUserOut(t, locked)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := home(t)
			plant(t, dir)
			found := ownedFolder(dir, gone)
			movableAs(t, found)
			profileHolds(t, onDisk(t, dir))
			want := folderReport(found) + offered(onDisk(t, dir), false)

			if err := Verify(dir, filepath.Dir(dir)); err == nil || err.Error() != want {
				t.Errorf("Verify = %v;\nwant %s", err, want)
			}
		})
	}
}

func TestOwnerProblem_OffersTheFolderWhereItReallyIs(t *testing.T) {
	top := t.TempDir()
	target := filepath.Join(top, "a folder with a long name")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(top, "link")
	fspermtest.Junction(t, link, target)
	short := fspermtest.ShortName(t, target)
	for _, tt := range []struct{ name, given string }{
		{"through a junction", link},
		{"by a short name", short},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.given == target {
				skiptest.OutsideCI(t, "the volume of %s makes no 8.3 short names (fsutil 8dot3name query shows it)", top)
			}
			dir := homeAt(t, filepath.Join(tt.given, tt.name))
			token := filepath.Join(dir, "token")
			ownedBy(t, token, gone)
			held := filepath.Join(onDisk(t, target), tt.name)
			profileHolds(t, held)

			err := Make(dir)

			if want := ownFileReport(token, gone) + offered(held, true); err == nil || err.Error() != want {
				t.Errorf("Make = %v;\nwant %s", err, want)
			}
		})
	}
}

// A file another process is writing may start being deleted the moment after
// the walk judged it, when its writer is done with it, and a scanner can then
// hold it for longer than Make waits.
func TestSecure_LeavesATemporaryFileThatStartsBeingDeletedAfterItWasJudged(t *testing.T) {
	// The spool is left out: an exposed one is made anew, and the files a put
	// is writing are dropped with it (remake_windows_test.go).
	for _, name := range []string{
		".token-1234", filepath.Join("bin", ".loadline-1234.tmp"), ".config.json.loadline-1234.tmp",
	} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "loadline")
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			started := false
			previous := afterTemporaryJudged
			afterTemporaryJudged = func(judged string) {
				if judged != path || started {
					return
				}
				started = true
				fspermtest.DeletePending(t, judged)
			}
			t.Cleanup(func() { afterTemporaryJudged = previous })

			if err := secured(dir, filepath.Dir(dir)); err != nil {
				t.Errorf("Secure = %v, want it to pass over %s", err, path)
			}
			if !started {
				t.Fatalf("nothing started deleting %s once it was judged, so the test proves nothing", path)
			}
			if private, err := fsperm.DirPrivate(dir); err != nil || !private {
				t.Errorf("%s is not private after Secure (%v)", dir, err)
			}
		})
	}
}

// lockedSpool returns a data directory (home) whose spool holds path, a
// file another process is writing, and keeps the user out
// (keepsTheUserOut), as one copied in with another account's permissions
// does: the check Make runs first cannot list the spool, and only Make's
// walk, once it has made the spool listable, comes to path. prepare runs on
// path before the spool is locked.
func lockedSpool(t *testing.T, prepare func(path string)) (dir, path string) {
	t.Helper()
	dir = home(t)
	spool := filepath.Join(dir, "spool")
	path = filepath.Join(spool, ".put-1234.tmp")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare(path)
	keepsTheUserOut(t, spool)
	if err := Verify(dir, filepath.Dir(dir)); err != nil {
		t.Fatalf("Verify = %v, which saw into %s, so the test proves nothing", err, spool)
	}
	return dir, path
}

func TestMake_RefusesATemporaryFileOfSomeoneElsesInAFolderThatKeptTheUserOut(t *testing.T) {
	dir, path := lockedSpool(t, func(path string) { ownedByStranger(t, path) })

	if err := Make(dir); err == nil || !strings.HasPrefix(err.Error(), path+" belongs to a stranger") {
		t.Errorf("Make = %v, want it refused, starting %q", err, path+" belongs to a stranger")
	}
}

// What the walk finds under a temporary name may be a link put in the file's
// place meanwhile, or a file with a name elsewhere. Here the look finds a link
// where a file stands that lets others read it, and the file keeps its list.
func TestMake_ChangesNothingUnderATemporaryNameItRefusesInAFolderThatKeptTheUserOut(t *testing.T) {
	var before fspermtest.List
	dir, path := lockedSpool(t, func(path string) {
		fspermtest.Grant(t, path, fspermtest.Read, windows.NO_INHERITANCE)
		before = fspermtest.AccessList(t, path)
	})
	lookAs(t, path, func() (fspath.Entry, error) {
		return fspath.Entry{Link: true, Reparse: fspath.NameSurrogate, Names: 1}, nil
	})

	if err := Make(dir); err == nil || !strings.HasPrefix(err.Error(), path+" is a link") {
		t.Errorf("Make = %v, want it refused, starting %q", err, path+" is a link")
	}
	if after := fspermtest.AccessList(t, path); !after.Equal(before) {
		t.Errorf("Make changed the access list of %s, which it refused, from %s to %s", path, before, after)
	}
}

func TestMake_RefusesATemporaryFileThatKeepsTheUserOutInAFolderThatKeptTheUserOut(t *testing.T) {
	user := fspermtest.UserSID(t)
	for name, list := range map[string]string{
		"from reading its permissions":  "D:P(D;;RC;;;OW)(A;;FA;;;WD)",
		"from changing its permissions": "D:P(D;;WD;;;OW)(A;;FA;;;" + user + ")(A;;FR;;;AU)",
	} {
		t.Run(name, func(t *testing.T) {
			dir, path := lockedSpool(t, func(path string) { fspermtest.SetAccessListAsIs(t, path, list) })
			want := path + " does not let you both read and change who may use it, so Loadline cannot make sure it is private; "

			if err := Make(dir); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Make = %v, want it refused, starting %q", err, want)
			}
		})
	}
}

// ownerKeptFrom makes reading the owner of path, for the rest of the test,
// fail as Windows fails it for a file that belongs to someone else and keeps
// the user out, with "access denied" however long Loadline waits: an account
// that is not elevated cannot give a file another owner.
func ownerKeptFrom(t *testing.T, path string) {
	t.Helper()
	refused := fmt.Errorf("read the owner of %s: %w", path, windows.ERROR_ACCESS_DENIED)
	previousOwner, previousName := foreignOwner, ownerName
	foreignOwner = func(p string) (fsperm.Owner, error) {
		if p == path {
			return fsperm.Owner{}, refused
		}
		return previousOwner(p)
	}
	ownerName = func(p string) (string, error) {
		if p == path {
			return "", refused
		}
		return previousName(p)
	}
	t.Cleanup(func() { foreignOwner, ownerName = previousOwner, previousName })
}

func TestSecure_RefusesATemporaryFileOfSomeoneElsesThatKeepsTheUserOut(t *testing.T) {
	dir := home(t)
	path := filepath.Join(dir, ".token-1234")
	ownerKeptFrom(t, path)
	want := path + " does not let you both read and change who may use it, so Loadline cannot make sure it is private; " +
		"its owner cannot be read: remove it, or have an administrator remove it if you cannot, then run loadline install"

	for step, err := range map[string]error{
		"Verify": Verify(dir, filepath.Dir(dir)), "Make": Make(dir), "Secure": secured(dir, filepath.Dir(dir)),
	} {
		if err == nil || err.Error() != want {
			t.Errorf("%s = %v;\nwant %s", step, err, want)
		}
	}
	if got, err := Check(dir, filepath.Dir(dir)); err != nil || got != want {
		t.Errorf("Check = %q, %v;\nwant %q", got, err, want)
	}
}

// The question whether the user may change the file's list is refused too once
// the file is being deleted, as Windows refuses every question at one.
func TestVerify_PassesOverATemporaryFileThatStartsBeingDeletedOnceItsListWasRead(t *testing.T) {
	dir := home(t)
	path := filepath.Join(dir, ".token-1234")
	fspermtest.Grant(t, path, fspermtest.Read, windows.NO_INHERITANCE)
	started := false
	previous := canChangeList
	canChangeList = func(p string) (bool, error) {
		if p == path && !started {
			started = true
			fspermtest.DeletePending(t, p)
		}
		return previous(p)
	}
	t.Cleanup(func() { canChangeList = previous })

	if err := Verify(dir, filepath.Dir(dir)); err != nil {
		t.Errorf("Verify = %v, want it to pass over %s", err, path)
	}
	if !started {
		t.Fatalf("nothing started deleting %s once its list was read, so the test proves nothing", path)
	}
}

// The walk's look finds the file as it was before its deletion started, with
// one name, and the look again after a refused step finds it as it is. Where
// the read of the list is under test, the owner is answered for without a read.
func TestEveryStep_PassesOverATemporaryFileThatStartsBeingDeletedAfterItWasJudged(t *testing.T) {
	check := func(dir string) error {
		problem, err := Check(dir, filepath.Dir(dir))
		if problem != "" {
			return errors.New(problem)
		}
		return err
	}
	for _, tt := range []struct {
		name string
		// ownerAnswered answers for the file's owner without a read, so that
		// the read of its list meets the refusal.
		ownerAnswered bool
		step          func(dir string) error
	}{
		{name: "Verify reads its owner", step: func(dir string) error { return Verify(dir, filepath.Dir(dir)) }},
		{name: "Verify reads its list", ownerAnswered: true, step: func(dir string) error { return Verify(dir, filepath.Dir(dir)) }},
		{name: "Check reads its owner", step: check},
		{name: "Check reads its list", ownerAnswered: true, step: check},
		{name: "Make reads its list", ownerAnswered: true, step: Make},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := home(t)
			path := filepath.Join(dir, ".token-1234")
			lookAs(t, path, func() (fspath.Entry, error) { return fspath.Entry{Names: 1}, nil })
			if tt.ownerAnswered {
				ownedBy(t, path, fsperm.Owner{})
			}
			fspermtest.DeletePending(t, path)

			if err := tt.step(dir); err != nil {
				t.Errorf("%s = %v, want it to pass over %s", tt.name, err, path)
			}
		})
	}
}

// The walk makes the exposed spool anew, dropping its three waiting events,
// then finds that another program created the new spool first. The dropped
// count comes back with the refusal, so install can report how many events were
// lost before it fails.
func TestSecure_ReturnsTheDroppedCountWhenTheNewSpoolIsNotPrivate(t *testing.T) {
	dir := home(t)
	spool := filepath.Join(dir, "spool")
	for _, name := range []string{"2-0000000b.json", "30-000000cd.json"} {
		writeAt(t, filepath.Join(spool, name))
	}
	fspermtest.Permissive(t, spool)

	planted := false
	previous := beforeRemadeMkdir
	beforeRemadeMkdir = func(path string) {
		if path != spool || planted {
			return
		}
		planted = true
		if err := fsperm.MkdirAll(path); err != nil {
			t.Fatal(err)
		}
		fspermtest.Permissive(t, path)
	}
	t.Cleanup(func() { beforeRemadeMkdir = previous })

	dropped, err := Secure(dir, filepath.Dir(dir))

	if err == nil || !strings.Contains(err.Error(), "not private after Loadline made it anew") {
		t.Fatalf("Secure = %v, want it refused: the new spool is not private", err)
	}
	if !planted {
		t.Fatal("nothing planted a folder before the spool was made anew, so the test proves nothing")
	}
	if dropped != 3 {
		t.Errorf("dropped %d with the refusal, want 3 (the spool was made anew first)", dropped)
	}
}

// exposedSpoolIn lets every signed-in user write to the spool of the data
// directory dir, and returns the spool.
func exposedSpoolIn(t *testing.T, dir string) string {
	t.Helper()
	spool := filepath.Join(dir, "spool")
	fspermtest.Permissive(t, spool)
	return spool
}

// os.ReadDir lists no folder that another process renames, as a run that makes the
// spool anew does.
func TestVerifyAndSecure_WaitForASpoolThatAnotherRunMoves(t *testing.T) {
	verify := func(dir string) error { return Verify(dir, filepath.Dir(dir)) }
	secure := func(dir string) error { return secured(dir, filepath.Dir(dir)) }
	for name, tt := range map[string]struct {
		run     func(dir string) error
		bin     bool          // is held in place of the spool
		stallAt int           // the look at the folder at which the computer stalls
		held    time.Duration // without the stall
		waited  time.Duration // for the folder, or longer when it is let go of
		refused bool
	}{
		"Verify":         {run: verify, held: settleBudget / 2, waited: settleBudget / 2},
		"Secure":         {run: secure, held: settleBudget / 2, waited: settleBudget / 2},
		"Verify, of bin": {run: verify, bin: true, held: settleBudget / 2, waited: settleBudget / 2},
		"Verify, on a computer that stalls first": {run: verify, stallAt: 1, held: settleBudget / 2, waited: settleBudget / 2},
		"Verify, on one that stalls as it waits":  {run: verify, stallAt: 2, held: settleBudget / 2, waited: settleBudget / 2},
		"Verify, of one that stays held":          {run: verify, held: time.Hour, waited: 463 * time.Millisecond, refused: true},
		"Secure, of one that stays held":          {run: secure, held: time.Hour, waited: 463 * time.Millisecond, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := home(t)
			folder := exposedSpoolIn(t, dir)
			if tt.bin {
				folder = filepath.Join(dir, "bin")
			}
			release := fspermtest.HoldAsRenaming(t, folder)
			looks, stalled := 0, time.Duration(0)
			lookAs(t, folder, func() (fspath.Entry, error) {
				if looks++; looks == tt.stallAt {
					stalled = beyondSettle
					time.Sleep(stalled)
				}
				return fspath.Inspect(folder)
			})
			held := tt.held
			if tt.stallAt > 0 {
				held += beyondSettle
			}
			var err error

			waited := deadlinetest.Waited(t, func() {
				time.AfterFunc(held, release)
				err = tt.run(dir)
			}) - stalled

			if tt.refused != fspermtest.IsSharingViolation(err) || !tt.refused && err != nil {
				t.Errorf("%s = %v; want it refused: %t", name, err, tt.refused)
			}
			if waited < tt.waited || waited > settleBudget {
				t.Errorf("%s waited %v, want %v at least and %v at most", name, waited, tt.waited, settleBudget)
			}
		})
	}
}

// Make gives a folder a private list of its own, to look into it, and takes it off
// again once it has.
func TestMake_TakesItsOwnListOffAFolderThatItWaitedFor(t *testing.T) {
	dir := home(t)
	spool := filepath.Join(dir, "spool")
	fspermtest.Grant(t, spool, windows.FILE_GENERIC_READ, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	looks := 0
	lookAs(t, spool, func() (fspath.Entry, error) {
		// The first look is for what Make refuses, before it changes anything.
		if looks++; looks == 2 {
			time.AfterFunc(settleBudget/2, fspermtest.HoldAsRenaming(t, spool))
		}
		return fspath.Inspect(spool)
	})
	var err error

	waited := deadlinetest.Waited(t, func() { err = Make(dir) })

	if err != nil || waited == 0 {
		t.Fatalf("Make = %v after %v; want it to wait for the spool", err, waited)
	}
	if fspermtest.Protected(t, spool) {
		t.Error("the spool kept a list of its own; want what the data directory passes down")
	}
}

// The run that moved a spool away drops and counts the events in it, and makes the
// next one. Only what is in that one is for the run that comes after it.
func TestSecure_JudgesTheSpoolThatTakesThePlaceOfAMovedOne(t *testing.T) {
	for name, tt := range map[string]struct {
		exposed bool
		early   bool // before the first try to move the old one
		later   bool // than the try to move it
		dropped int
	}{
		"private, as the other run makes it": {},
		"private, and there early":           {early: true},
		"open to others":                     {exposed: true, dropped: 2},
		"open to others, and there later":    {exposed: true, later: true, dropped: 2},
	} {
		t.Run(name, func(t *testing.T) {
			dir := home(t)
			spool := exposedSpoolIn(t, dir)
			// Windows lists a folder that is open like this, but doesn't move it.
			open, err := os.Open(spool)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = open.Close() })
			putNext := func() {
				if err := fsperm.MkdirAll(spool); err != nil {
					t.Error(err)
				}
				writeAt(t, filepath.Join(spool, "2-0000000b.json"))
				writeAt(t, filepath.Join(spool, "3-0000000c.json"))
				if tt.exposed {
					exposedSpoolIn(t, dir)
				}
			}
			var toCome atomic.Bool
			move := func() {
				_ = open.Close()
				if err := os.Rename(spool, filepath.Join(filepath.Dir(dir), "moved")); err != nil {
					t.Error(err)
				}
				if toCome.Store(tt.later); !tt.later {
					putNext()
				}
			}
			looks := 0
			lookAs(t, spool, func() (fspath.Entry, error) {
				// Secure checks twice and then repairs, each with one look. The next
				// one comes once it has found that others can write to the spool.
				if looks++; tt.early && looks == 4 {
					move()
				}
				if toCome.Swap(false) {
					putNext()
				}
				return fspath.Inspect(spool)
			})
			var dropped int

			deadlinetest.Waited(t, func() {
				if !tt.early {
					time.AfterFunc(settleBudget/2, move)
				}
				dropped, err = Secure(dir, filepath.Dir(dir))
			})

			if err != nil || dropped != tt.dropped {
				t.Errorf("Secure dropped %d events, %v; want %d of the 2 that it found next", dropped, err, tt.dropped)
			}
			if private, err := fsperm.DirPrivate(spool); err != nil || !private {
				t.Errorf("the spool is private: %t, %v; want it so", private, err)
			}
			if left := filetest.Names(t, spool); len(left) != 2-tt.dropped {
				t.Errorf("the spool holds %q; want what was not dropped", left)
			}
			if held := filetest.Names(t, dir); slices.ContainsFunc(held, remakingAside) {
				t.Errorf("the data directory holds %q; want no spool left aside", held)
			}
		})
	}
}

// The new spool can be held as the walk comes to list it, which then judges it again.
func TestSecure_CountsTheDroppedEventsThoughItWaitsForTheNewSpool(t *testing.T) {
	dir := home(t)
	exposedSpoolIn(t, dir)
	previous := beforeRemadeMkdir
	beforeRemadeMkdir = func(path string) {
		if err := fsperm.MkdirAll(path); err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(settleBudget/2, fspermtest.HoldAsRenaming(t, path))
	}
	t.Cleanup(func() { beforeRemadeMkdir = previous })
	var dropped int
	var err error

	waited := deadlinetest.Waited(t, func() { dropped, err = Secure(dir, filepath.Dir(dir)) })

	if err != nil || waited == 0 || dropped != 1 {
		t.Errorf("Secure = %d, %v after %v; want it to wait for the new spool and report the 1 event of the old one", dropped, err, waited)
	}
}

// An empty folder that is open can't be removed, and the other run can have it by the
// time that it can.
func TestMake_LeavesAnEmptyFolderToTheRunThatMakesItAnewFirst(t *testing.T) {
	for name, tt := range map[string]struct {
		in         string // the data directory, or the directory itself
		made, used bool
	}{
		"the data directory, removed":    {},
		"the data directory, made anew":  {made: true},
		"the data directory, and in use": {made: true, used: true},
		"bin, removed":                   {in: "bin"},
		"bin, made anew":                 {in: "bin", made: true},
		"bin, and in use":                {in: "bin", made: true, used: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "loadline")
			folder := filepath.Join(dir, tt.in)
			if err := fsperm.MkdirAll(folder); err != nil {
				t.Fatal(err)
			}
			fspermtest.Permissive(t, folder)
			open, err := os.Open(folder)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = open.Close() })
			var next fspath.Entry
			otherRun := func() {
				_ = open.Close()
				err := os.Remove(folder)
				if err == nil && tt.made {
					err = fsperm.MkdirAll(folder)
				}
				if err == nil && tt.made {
					next, err = fspath.Inspect(folder)
				}
				if err != nil {
					t.Error(err)
				}
				if tt.used {
					writeAt(t, filepath.Join(folder, "token"))
				}
			}

			deadlinetest.Waited(t, func() {
				time.AfterFunc(settleBudget/2, otherRun)
				err = Make(dir)
			})

			if err != nil {
				t.Fatalf("Make(%s) = %v; want it to go on with what the other run left", dir, err)
			}
			if now, err := fspath.Inspect(folder); err != nil || tt.made && now.ID != next.ID {
				t.Errorf("%s is %v, %v; want the folder that the other run made, %v", folder, now.ID, err, next.ID)
			}
			if private, err := fsperm.EntryPrivate(folder); err != nil || !private {
				t.Errorf("%s is private: %t, %v; want it so", folder, private, err)
			}
			if held := filetest.Names(t, folder); slices.Contains(held, "token") != tt.used {
				t.Errorf("%s holds %q; want the other run's token in it: %t", folder, held, tt.used)
			}
		})
	}
}

// Windows refuses to list a folder that another run has just opened to remove it, as
// one in use, and a folder that is being removed, with "access denied".
func TestRemakeEmptyFolder_WaitsForARunThatIsRemovingIt(t *testing.T) {
	for name, hold := range map[string]func(tb testing.TB, path string) (release func()){
		"opened to be removed": fspermtest.HoldAsRenaming,
		"being removed":        fspermtest.DeletePending,
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "loadline")
			if err := fsperm.MkdirAll(dir); err != nil {
				t.Fatal(err)
			}
			fspermtest.Permissive(t, dir)
			release := hold(t, dir)
			var remade bool
			var err error

			deadlinetest.Waited(t, func() {
				time.AfterFunc(settleBudget/2, release)
				remade, err = remakeEmptyFolder(dir, dir)
			})

			if err != nil || !remade {
				t.Errorf("remakeEmptyFolder = %t, %v; want it to make the folder once it can", remade, err)
			}
		})
	}
}

// Two runs that open the spool at once can both move it, the second one out of the
// folder that the first one moved it to. The events are for the second one then.
func TestRemakeSpool_LeavesTheEventsToTheRunThatMovedItLast(t *testing.T) {
	for name, tt := range map[string]struct {
		moves   bool
		keeps   bool
		dropped int
		want    error
	}{
		"the other run moves it too":     {moves: true, want: fs.ErrNotExist},
		"the other run lets go of it":    {dropped: 1},
		"the other run keeps hold of it": {keeps: true, dropped: 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := home(t)
			spool := exposedSpoolIn(t, dir)
			judged, err := fspath.Inspect(spool)
			if err != nil {
				t.Fatal(err)
			}
			release := func() {}
			// It looks at the spool once more, and then moves it.
			onFirstLook(t, spool, func() { release = fspermtest.HoldAsRenaming(t, spool) })
			var dropped int

			deadlinetest.Waited(t, func() {
				time.AfterFunc(settleBudget/2, func() {
					for _, name := range filetest.Names(t, dir) {
						if !tt.moves || !remakingAside(name) {
							continue
						}
						if err := os.Rename(filepath.Join(dir, name), filepath.Join(filepath.Dir(dir), "moved")); err != nil {
							t.Error(err)
						}
					}
					if !tt.keeps {
						release()
					}
				})
				dropped, err = remakeSpool(dir, spool, judged.ID)
			})

			if dropped != tt.dropped || !errors.Is(err, tt.want) {
				t.Errorf("remakeSpool = %d, %v; want %d, %v", dropped, err, tt.dropped, tt.want)
			}
		})
	}
}

// Windows denies access to a folder that is being removed, and to one that the user
// has no right to, which a hook is not to wait for.
func TestOwnPaths_PassesOverAMovedSpoolThatIsBeingRemoved(t *testing.T) {
	for name, passes := range map[string]bool{
		"spool.remaking-0123456789abcdef": true,
		"bin":                             false,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			removed := &repair{before: func(string, fspath.Entry) error {
				fspermtest.DeletePending(t, path)
				return nil
			}}
			var found tree
			var err error

			waited := deadlinetest.Waited(t, func() { found, err = ownPaths(dir, removed) })

			if waited != 0 || passes != (err == nil) || passes != found.unjudged {
				t.Errorf("ownPaths = %v after %v, something left unjudged: %t; want it passed over at once and unjudged: %t", err, waited, found.unjudged, passes)
			}
		})
	}
}

// Nothing reads from a moved spool, so a program that has it open, or the bad folder
// in it, can't keep Loadline from starting. Others can still open bad then. Check
// says so where bad alone is held, and can't see it where the moved spool is.
func TestVerifySecureAndCheck_PassOverAMovedSpoolThatIsHeld(t *testing.T) {
	for held, wantCheck := range map[string]string{"": "", spoolBadDir: spoolBadDir + " is not private"} {
		t.Run("held: spool.remaking/"+held, func(t *testing.T) {
			dir := home(t)
			aside := filepath.Join(dir, "spool.remaking-0123456789abcdef")
			writeAt(t, filepath.Join(aside, spoolBadDir, "1-0000000a.json"))
			fspermtest.Permissive(t, aside)
			release := fspermtest.HoldAsRenaming(t, filepath.Join(aside, held))
			var verified, err, checkErr error
			var problem string

			waited := deadlinetest.Waited(t, func() {
				verified = Verify(dir, filepath.Dir(dir))
				err = secured(dir, filepath.Dir(dir))
				problem, checkErr = Check(dir, filepath.Dir(dir))
			})

			if waited != 0 || verified != nil || err != nil {
				t.Errorf("after %v: Verify = %v, Secure = %v; want both to go ahead at once", waited, verified, err)
			}
			if checkErr != nil || (problem == "") != (wantCheck == "") || !strings.Contains(problem, wantCheck) {
				t.Errorf("Check = %q, %v; want %q", problem, checkErr, wantCheck)
			}
			if private, err := fsperm.DirPrivate(aside); err != nil || !private {
				t.Errorf("the moved spool is private: %t, %v; want it so while it stays", private, err)
			}
			release()
			if err := Make(dir); err != nil {
				t.Fatal(err)
			}
			if names := filetest.Names(t, dir); slices.ContainsFunc(names, remakingAside) {
				t.Errorf("the data directory holds %q; want the moved spool removed by the next Make", names)
			}
		})
	}
}

// Every hook makes the token's directory where the token is missing, and Claude
// Code waits for its hooks.
func TestMakeVerifyAndSecure_DoNotWaitForWhatIsMissing(t *testing.T) {
	away := filepath.Join(fspermtest.AwayDrive(t), "loadline")
	for name, tt := range map[string]struct {
		run     func(dir string) error
		creates bool
	}{
		"Make":   {Make, true},
		"Secure": {func(dir string) error { return secured(dir, filepath.Dir(dir)) }, true},
		"Verify": {func(dir string) error { return Verify(dir, filepath.Dir(dir)) }, false},
	} {
		for _, dir := range []string{filepath.Join(t.TempDir(), "loadline"), away} {
			var err error

			waited := deadlinetest.Waited(t, func() { err = tt.run(dir) })

			if waited != 0 {
				t.Errorf("%s(%s) waited %v, want it not to wait", name, dir, waited)
			}
			if refused := tt.creates && dir == away; refused != errors.Is(err, fs.ErrNotExist) || !refused && err != nil {
				t.Errorf("%s(%s) = %v; want it refused as not there: %t", name, dir, err, refused)
			}
		}
	}
}
