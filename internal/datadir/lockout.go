package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// canChangeList is fsperm.CanChangeList. Tests replace it: an account that is
// not elevated cannot give a folder another owner, which would keep it from
// changing the folder's list.
var canChangeList = fsperm.CanChangeList

// ownerName is fsperm.OwnerName. Tests replace it, for the same reason, and
// because a folder that keeps its owner from this process gives it nothing
// else either.
var ownerName = fsperm.OwnerName

// letBackInAdvice ends doctor's report of a data directory that keeps the user
// out, which install can let them back into.
const letBackInAdvice = " keeps you out, though you can let yourself back in; run loadline install, which does that and makes it private"

// letBackIn lets the user back into dir when its own permissions keep them
// from listing it, as far as that widens nobody else's access
// (fsperm.RegainList), or returns the error that refuses dir: when a file has its
// place (fileInPlace), when they may not change its permissions, or a denial keeps
// them out whatever is added.
func letBackIn(dir string) error {
	if problem := fileInPlace(dir); problem != "" {
		return errors.New(problem)
	}
	locked, changeable, err := shutOut(dir)
	if err != nil || !locked {
		return err
	}
	if changeable {
		if _, err := fsperm.RegainList(dir); !errors.Is(err, fsperm.ErrStillLocked) {
			return err
		}
	}
	return errors.New(lockedOutProblem(dir, changeable))
}

// lockout reports, changing nothing, whether dir keeps the user from listing
// it, and so from judging what it holds: regainable when letBackIn would let
// them back in (fsperm.ListableOnceRegained), and otherwise the sentence
// letBackIn would refuse dir with.
func lockout(dir string) (problem string, regainable bool, err error) {
	locked, changeable, err := shutOut(dir)
	if err != nil || !locked {
		return "", false, err
	}
	if changeable {
		regainable, err = fsperm.ListableOnceRegained(dir)
		if err != nil || regainable {
			return "", regainable, err
		}
	}
	return lockedOutProblem(dir, changeable), false, nil
}

// shutOut reports whether dir keeps the user from listing it, and if so,
// whether they may change its permissions. A dir that does not exist keeps
// nobody out, and neither does a link, which Make refuses for what it is
// before it judges anything else (dirLinkProblem), whether or not what it
// leads to can be listed. One that Windows does not even let the user look at
// (lookAt) keeps them out.
func shutOut(dir string) (locked, changeable bool, err error) {
	entry, err := lookAt(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && entry.Link:
		return false, false, nil
	case err != nil && !filehold.Transient(err):
		return false, false, err
	case err == nil:
		listable, err := fsperm.Listable(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist), err == nil && listable:
			return false, false, nil
		case err != nil:
			return false, false, err
		}
	}
	changeable, err = canChangeList(dir)
	if err != nil {
		return false, false, err
	}
	return true, changeable, nil
}

// lookAt tells what dir, the data directory, itself is, as inspect does, also
// where neither dir's own list nor the folder above, which the user may not
// list then, lets them look at it: its owner can still tell
// (fspath.InspectAsOwner). So a link is refused as the link it is, and never
// changed to let the user back into it.
func lookAt(dir string) (fspath.Entry, error) {
	entry, err := inspect(dir)
	switch {
	case filehold.Transient(err):
		return fspath.InspectAsOwner(dir)
	case errors.Is(err, fs.ErrPermission):
		return entry, shutAbove(dir, err)
	}
	return entry, err
}

// shutAbove adds to err, a refusal to look at dir, which folder above it keeps
// the user out and what to do: the nearest one that can be looked at itself.
// Loadline changes none of those. A change of mode is offered only where the user
// can make it and it helps. Windows keeps nobody from passing through a folder, so
// this is for the other systems.
func shutAbove(dir string, err error) error {
	folder := filepath.Dir(dir)
	for folder != filepath.Dir(folder) {
		if _, lookErr := os.Lstat(folder); lookErr == nil {
			break
		}
		folder = filepath.Dir(folder)
	}
	advice := "set LOADLINE_HOME to a folder of your own"
	if info, statErr := os.Stat(folder); statErr == nil && info.Mode()&0o100 == 0 {
		if changeable, ownerErr := canChangeList(folder); ownerErr == nil && changeable {
			advice = "let yourself pass through it with chmod u+x, or " + advice
		}
	}
	return fmt.Errorf("%w; %s keeps you out, and Loadline changes no folder above its data directory: %s, then run loadline install", err, folder, advice)
}

// unchangeable reports dir, a folder the user may list, as one whose
// permissions they may not change, which making it private takes, or ""
// when they may, it is private already or it does not exist.
func unchangeable(dir string) (string, error) {
	private, err := fsperm.DirPrivate(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && private:
		return "", nil
	case err != nil:
		return "", err
	}
	changeable, err := canChangeList(dir)
	if err != nil || changeable {
		return "", err
	}
	return dir + " cannot be made private, since you may not change who may use it; " + ownerClause(dir) + ": " +
		takeOverTail(dir), nil
}

// lockedOutProblem refuses dir, whose permissions keep the user out and which
// Loadline cannot let them back into without widening who else may use it.
// changeable says whether they may change its permissions. A denial keeps
// them out then, which a reset takes off, and which the user, as much as an
// administrator, may run; otherwise the folder has to be taken over first,
// and the user, who may not change its list, is told the ways open to them
// without an administrator too (takeOverTail).
func lockedOutProblem(dir string, changeable bool) string {
	prefix := dir + " keeps you out, and Loadline cannot let you back in without widening who else may use it; " +
		ownerClause(dir) + ": "
	if changeable {
		advice := prefix + "you or an administrator can " + fsperm.ResetAdvice(dir) + ", then run loadline install"
		// A folder above that cannot be judged may let others in as well.
		if widen, err := fsperm.ResetWouldWiden(dir); err != nil || widen {
			advice += rotateTokenHint
		}
		return advice
	}
	return prefix + takeOverTail(dir)
}

// takeOverTail ends the refusal of dir, the data directory, whose permissions
// the user may not change and which Loadline cannot make private. It names
// every way out: set LOADLINE_HOME to a folder of their own; rename this one,
// which keeps everything in it, and let install make a new one, both of which
// they may do without an administrator; or, if the folder is theirs, have an
// administrator take it over and give them full control of it and all it
// holds (fsperm.TakeOverAdvice).
func takeOverTail(dir string) string {
	return "set LOADLINE_HOME to a folder of your own; or rename this one and run loadline install, which makes a new, " +
		"private one and leaves this one as it is; or, if this one is yours, have an administrator " + fsperm.TakeOverAdvice(dir) +
		", then run loadline install"
}

// ownerClause names the owner of dir, who may always change its permissions, as
// far as that can be read: a folder that gives this process nothing may not
// let it read its owner either.
func ownerClause(dir string) string {
	name, err := ownerName(dir)
	if err != nil {
		return "its owner cannot be read"
	}
	return "it belongs to " + name
}
