package datadir

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
)

const (
	// spoolDirName holds the hook events the server has not taken yet.
	spoolDirName = "spool"
	// spoolBadDir holds events a drain could not decode or deliver.
	spoolBadDir    = "bad"
	remakingPrefix = spoolDirName + ".remaking-"
)

// remakingAsideName matches a spool remakeSpool detached: its name, a dash and
// sixteen hex digits that keep concurrent remakes apart. The match is one of
// Loadline's own (Owns), so a run that cannot drop it leaves it for the next
// Make instead of refusing the data directory over it.
var remakingAsideName = regexp.MustCompile(`^` + regexp.QuoteMeta(remakingPrefix) + `[0-9a-f]{16}$`)

func remakingAside(name string) bool {
	return remakingAsideName.MatchString(name)
}

// beforeRemadeMkdir runs in makePrivateNew just before the folder is created,
// so a test can place a folder another program made first.
var beforeRemadeMkdir = func(string) {}

// removeFolder is fspath.RemoveFolder. Tests replace it, for what another run can do
// just before.
var removeFolder = fspath.RemoveFolder

// On Windows a handle keeps the rights it was opened with after the folder's
// access list changes, so a folder others could write to is removed and made
// anew rather than made private in place: a handle opened earlier then leads to
// a folder that is gone. On macOS and Linux fsperm.OthersCouldWrite is always
// false, so none of this runs there.

// makeFolderPrivate secures path, one of Loadline's folders in dir, whose ID the
// walk read as judged. It returns the events a remade spool dropped, and whether
// makePrivateHere gave path a list of its own that the walk must clear
// afterwards; a remade or removed folder needs no clearing.
func makeFolderPrivate(dir, path string, judged fspath.FileID) (dropped int, cleared bool, err error) {
	if remakingAside(filepath.Base(path)) {
		gone, err := removeAside(path)
		if err != nil || gone {
			return 0, false, err
		}
		// A leftover that stays (held open, unlistable, or holding a file that
		// is not Loadline's) is secured in place and left for the next Make.
		// Only an old handle could have planted a file in it, so refusing over
		// it would let that handle block startup.
		cleared, err = makePrivateHere(path)
		return 0, cleared, err
	}
	handled, dropped, err := remakeFolderIfExposed(dir, path, judged)
	if err != nil || handled {
		return dropped, false, err
	}
	cleared, err = makePrivateHere(path)
	return 0, cleared, err
}

// remakeFolderIfExposed makes an exposed folder anew: the spool whatever it
// holds (remakeSpool), any other only when empty (remakeEmptyFolder). handled
// reports path was dealt with here and must not go on to makePrivateHere.
func remakeFolderIfExposed(dir, path string, judged fspath.FileID) (handled bool, dropped int, err error) {
	exposed, err := folderExposed(path)
	if err != nil || !exposed {
		return false, 0, err
	}
	if path == filepath.Join(dir, spoolDirName) {
		dropped, err = remakeSpool(dir, path, judged)
		return true, dropped, err
	}
	remade, err := remakeEmptyFolder(dir, path)
	return remade, 0, err
}

// folderExposed reports whether path is not private and lets someone else write
// to it. A folder mid-deletion is waited out (settle) and, once gone, lets
// nobody in.
func folderExposed(path string) (bool, error) {
	var exposed bool
	err := settle(func() error {
		private, err := fsperm.EntryPrivate(path)
		if err != nil || private {
			return err
		}
		exposed, err = fsperm.OthersCouldWrite(path)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return exposed, err
}

// judgedAnew runs op, which judges dir, the data directory, or makes it private, and
// runs it again from the start when dir is no longer the folder that it was. Two runs
// can come to an empty one that others could write to, and while one of them makes it
// anew (remakeEmptyFolder), each look of the other one can fail, in words of its own.
// A dir that the other run has just opened for that can't be listed, and is waited for.
// One that is missing, or stays as it is, is not, and one that another program made
// first stays refused (madeFirstError). A passingError has dir looked at again too.
func judgedAnew(dir string, op func() error) error {
	var was sight
	mayPass := func(err error) bool {
		var refused madeFirstError
		if err == nil || errors.As(err, &refused) {
			return false
		}
		var passing passingError
		now := sightOf(dir)
		return now != was || now.going || heldOpen(dir, err) || errors.As(err, &passing)
	}
	return settleWhile(mayPass, settleBudget, func() error {
		was = sightOf(dir)
		return op()
	})
}

// passingError is a failure that judgedAnew looks again for, as what it is about can
// be over by then.
type passingError struct{ error }

// sight is what a look at a path finds there: a folder, nothing, or one that can't be
// looked at, as while it is being removed (going).
type sight struct {
	id    fspath.FileID
	going bool
}

func sightOf(path string) sight {
	entry, err := lookAt(path)
	return sight{id: entry.ID, going: filehold.Transient(err)}
}

// heldOpen reports whether err says that path can't be opened while another process
// has it open.
func heldOpen(path string, err error) bool {
	var failed *fs.PathError
	return errors.As(err, &failed) && failed.Path == path && filehold.IsSharingViolation(failed.Err)
}

// filled reports whether err says that a folder can't be removed as it holds something.
func filled(err error) bool { return errors.Is(err, fs.ErrExist) }

// remakeEmptyFolder makes path anew, private (makePrivateNew), when others could
// write to it and it is empty, and reports whether it did. Any other is left for its
// caller. One that it may not list, or cannot remove, is refused (cannotRemake), but
// one that gets something after the look is judged anew (passingError).
//
// Two runs can be at it at once. So each try looks anew, which leaves alone what the
// other one has made, and path counts as removed when the other one has removed it.
// No folder is removed but the one that was looked at (fspath.RemoveFolder), so the
// other run keeps the one that it made since.
func remakeEmptyFolder(dir, path string) (remade bool, err error) {
	remove := false
	// One that cannot be listed since a program has it open is not refused here: for
	// one in dir the walk waits, or passes it over (walkAnew), and for dir itself
	// judgedAnew does.
	refused := func(err error) bool {
		return err != nil && (remove || errors.Is(err, fs.ErrPermission))
	}
	mayPass := func(err error) bool { return refused(err) && filehold.Transient(err) }
	err = settleWhile(mayPass, settleBudget, func() error {
		judged, err := fspath.Inspect(path)
		if err != nil {
			return err
		}
		if remove, err = exposedAndEmpty(path); err != nil || !remove {
			return err
		}
		return removeFolder(path, judged.ID)
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case filled(err):
		return false, passingError{errors.New(cannotRemake(dir, path))}
	case refused(err):
		return false, errors.New(cannotRemake(dir, path))
	case err != nil || !remove:
		return false, err
	}
	if err := makePrivateNew(dir, path); err != nil {
		return false, err
	}
	return true, nil
}

// exposedAndEmpty reports whether others could write to path, a folder that holds
// nothing.
func exposedAndEmpty(path string) (bool, error) {
	exposed, err := fsperm.OthersCouldWrite(path)
	if err != nil || !exposed {
		return false, err
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0, err
}

// remakeSpool makes an exposed spool anew and reports the events it dropped,
// since a file name does not show who wrote one. It renames the spool aside,
// makes a new one in its place and drops the detached folder, so the spool
// either changes wholly or, when it cannot be renamed, not at all. A spool that
// holds anything but its events, a put's files and bad is refused unchanged.
//
// It moves no folder but the one that the walk judged. When another run has that
// one, or has put a new one in its place, remakeSpool fails with fs.ErrNotExist and
// leaves what is there next to the walk (walkAnew).
func remakeSpool(dir, spool string, judged fspath.FileID) (dropped int, err error) {
	events, foreign, err := spoolContents(spool)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return 0, errors.New(cannotRemake(dir, spool))
	case err != nil:
		return 0, err
	case foreign != "":
		return 0, errors.New(notOursInSpool(foreign))
	}
	aside, err := asidePath(spool)
	if err != nil {
		return 0, err
	}
	err = settle(func() error {
		now, err := inspect(spool)
		if err != nil {
			return err
		}
		if now.ID != judged {
			return fmt.Errorf("%s was made anew meanwhile: %w", spool, fs.ErrNotExist)
		}
		return os.Rename(spool, aside)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	if err != nil {
		return 0, errors.New(cannotRemake(dir, spool))
	}
	// Two runs that open the spool at once can both move it, the second one out of
	// the first one's aside. os.ReadDir can't list a folder that is open to be moved,
	// since it doesn't share the right to delete: the run that can list aside has it.
	err = settle(func() error { _, err := os.ReadDir(aside); return err })
	if errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	// Privatize the detached folder so nothing opens a file in it mid-drop. If
	// that or the drop fails it stays as one of Loadline's own for the next Make
	// to remove; the old folder is never renamed back, as its list let others in.
	_ = fsperm.PrivateHere(aside)
	if err := makePrivateNew(dir, spool); err != nil {
		// The events are already gone; report how many with the refusal.
		return events, err
	}
	_ = settle(func() error { return os.RemoveAll(aside) })
	return events, nil
}

// spoolContents counts the events in spool and names the first entry it may not
// be made anew around: anything but an event, a put's file (Temporary) or the
// bad folder (badForeign), since that may be the user's. Only the spool's own
// events are counted, not bad's.
func spoolContents(spool string) (events int, foreign string, err error) {
	entries, err := os.ReadDir(spool)
	if err != nil {
		return 0, "", fmt.Errorf("read the spool: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case entry.Type().IsRegular() && isEventName(name):
			events++
		case entry.Type().IsRegular() && Temporary(name):
			// A put's file, dropped with the remake.
		case entry.IsDir() && name == spoolBadDir:
			bad, err := badForeign(filepath.Join(spool, name))
			if err != nil {
				return 0, "", err
			}
			if bad != "" {
				return 0, bad, nil
			}
		default:
			return 0, filepath.Join(spool, name), nil
		}
	}
	return events, "", nil
}

// badForeign names the first entry of the bad folder that is not an event, or
// "" when it holds only events. A drain writes only events there.
func badForeign(bad string) (string, error) {
	entries, err := os.ReadDir(bad)
	if err != nil {
		return "", fmt.Errorf("read the spool's bad folder: %w", err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !isEventName(entry.Name()) {
			return filepath.Join(bad, entry.Name()), nil
		}
	}
	return "", nil
}

// removeAside drops a detached spool a remake left behind and reports whether
// it is gone. It leaves one that it cannot list or remove yet, or that holds a
// file that is not Loadline's.
func removeAside(path string) (gone bool, err error) {
	_, foreign, err := spoolContents(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	case filehold.Transient(err), foreign != "":
		return false, nil
	case err != nil:
		return false, err
	}
	return settle(func() error { return os.RemoveAll(path) }) == nil, nil
}

// asidePath names a folder beside spool to detach it to.
func asidePath(spool string) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("name a temporary folder: %w", err)
	}
	return filepath.Join(filepath.Dir(spool), remakingPrefix+hex.EncodeToString(suffix[:])), nil
}

// makePrivateNew creates path private (fsperm.MkdirAll) and refuses it
// (madeFirstError) if it is not private then, or not the user's: MkdirAll returns a
// folder that is there already as it found it.
func makePrivateNew(dir, path string) error {
	beforeRemadeMkdir(path)
	if err := fsperm.MkdirAll(path); err != nil {
		return err
	}
	private, err := fsperm.EntryPrivate(path)
	if err != nil {
		return err
	}
	if !private {
		return notPrivateNew(dir, path)
	}
	owner, err := foreignOwner(path)
	if err != nil {
		return err
	}
	if owner != (fsperm.Owner{}) {
		return madeFirstError(ownedProblem(dir, path, owner))
	}
	return nil
}

// cannotRemake refuses a folder others could write to that Loadline could not
// remove to make anew.
func cannotRemake(dir, path string) string {
	return path + " lets other users of the computer write to it, so Loadline makes it anew, but it could not remove " +
		"it: " + takeOver(dir, path)
}

// madeFirstError is the refusal of a folder that another program made first.
type madeFirstError string

func (m madeFirstError) Error() string { return string(m) }

// notPrivateNew refuses path, made anew but not private, which means another
// program created it first.
func notPrivateNew(dir, path string) error {
	return madeFirstError(path + " is not private after Loadline made it anew, which means another program created it first: " + takeOver(dir, path))
}

// takeOver advises on a data directory or spool others could write to that
// Loadline could not make anew. Renaming a folder inside the data directory
// (takeOverTail) would only make the next run blame the renamed folder, so the
// advice for one is to take it out of the data directory instead.
func takeOver(dir, path string) string {
	if path == dir {
		return takeOverTail(path)
	}
	return "close whatever has it open, or move it out of " + dir + ", then run loadline install"
}

// notOursInSpool refuses an exposed spool because it holds path, which may be
// the user's own, so nothing is changed.
func notOursInSpool(path string) string {
	return "the spool lets other users of the computer write to it and holds " + path + ", which is not Loadline's: " +
		"move it out of the spool and run loadline install"
}
