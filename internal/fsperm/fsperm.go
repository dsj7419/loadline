// Package fsperm keeps the directories Loadline writes its secrets to
// private to the user who runs it, and tells when one is not. The data
// directory holds the ingest token and the binary every hook runs, and
// LOADLINE_HOME can put it in a folder that lets other users in.
package fsperm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/rootcause"
	"github.com/dsj7419/loadline/internal/termtext"
)

// ErrStillLocked is RegainList's answer for a folder it cannot let the user
// list without widening anyone else's access: one whose permissions deny the
// user that, which nothing RegainList adds overrides, or one whose
// permissions the user may not change. The folder is then as it was.
var ErrStillLocked = errors.New("the folder still keeps you from listing it")

// Listable reports whether this process can open dir, list what it holds and
// pass through it to look at each of those, as Loadline's walk of the data
// directory does. Any other failure is an error that names dir, one that
// matches fs.ErrNotExist for a dir that is not there.
func Listable(dir string) (bool, error) {
	folder, err := os.Open(filepath.Clean(dir))
	if err == nil {
		_, err = folder.Readdirnames(1)
		_ = folder.Close()
		if errors.Is(err, io.EOF) {
			err = nil
		}
	}
	if err == nil {
		err = Passable(dir)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrPermission):
		return false, nil
	}
	return false, err
}

// PasteUnsafe reports whether path holds what a shell an administrator may
// paste a command into reads as something other than itself, even inside
// quotes, or what a terminal shows otherwise than it is: a double quote, the
// typographic ones too, which PowerShell takes for one; cmd's %name% and,
// with delayed expansion, !name!; a shell's $name and its backtick; and a
// character that acts on the line (termtext.ActsOnLine). A command with such
// a path in it could act on another path than the one it shows, so whatever
// offers one names the tool instead. A caller adds what its own shells read
// besides.
func PasteUnsafe(path string) bool {
	return strings.ContainsFunc(path, func(r rune) bool {
		return strings.ContainsRune("\"%$!`\u201c\u201d\u201e", r) || termtext.ActsOnLine(r)
	})
}

// andList joins names as a sentence lists them: "a", "a and b", "a, b and c".
func andList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// Owner is the owner of a path that Loadline does not trust with it, as
// ForeignOwner tells. The zero Owner is one it trusts.
type Owner struct {
	// Name names the owner in the words a report gives.
	Name string
	// Gone reports an account this computer no longer has, as after a
	// profile was moved or restored, which can never sign in again. Only
	// Windows tells: elsewhere it is always false.
	Gone bool
}

// Movable is what MovableAncestor found: the folder someone else could move
// aside, and why.
type Movable struct {
	// Folder is the nearest folder that someone other than the user, SYSTEM,
	// Administrators or TrustedInstaller could delete or rename, or give
	// themselves the right to.
	Folder string
	// Problem says so in a sentence, which names Folder.
	Problem string
	// Owner is Folder's owner when that is why, or zero when its access list
	// is.
	Owner Owner
}

// resolve is fspath.Resolved. Tests replace it: no file system at hand fails to
// say where a path leads, and they cannot count on a folder on a volume without
// a drive letter.
var resolve = fspath.Resolved

// MovableAncestor looks at dir and the folders above it that already exist,
// up to the volume root, or when top is set, up to top, which it trusts with
// every folder above it. It returns the nearest one that is not safe, which
// lets someone other than the user, SYSTEM, Administrators or TrustedInstaller
// delete or rename it, or give themselves the right to, and so put a folder of
// their own in its place, or the zero Movable when none can. Folders on the way
// that are not there yet are left out: Loadline creates them private. One
// that is there but cannot be looked at, for any reason but that, or whose
// owner or permissions cannot be read, is refused, since Loadline cannot tell
// whether someone else could move the data directory aside through it. So is
// one that cannotJudge refuses, whether or not it is there.
//
// A folder is not safe when it belongs to anyone else, who may always
// change its permissions, or when it lets anyone else delete or rename
// itself, or what it holds, or change its permissions or owner. dir itself
// is judged by its owner alone, since making it private replaces the rest.
//
// A link on the way, a junction or a symbolic link, or on Windows a drive
// letter that subst made, puts dir among the folders that hold the link's
// target, which dir's own names do not show. So the folders that really
// hold dir are judged too, as the system resolves them, against top
// resolved the same way. A top that filepath.Abs would change is not trusted.
func MovableAncestor(dir, top string) (Movable, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Movable{}, fmt.Errorf("check the folders above %s: %w", dir, err)
	}
	dir = abs
	// Made absolute, a relative top could name one of the folders that hold
	// dir, and the check would stop there.
	if abs, err := filepath.Abs(top); err != nil || abs != top {
		top = ""
	}
	if found, err := movableChain(dir, top); err != nil || found.Problem != "" {
		return found, err
	}
	// resolve passes over a folder that cannot be looked at, as over one not
	// made yet. That is safe here: movableChain has just refused such a folder
	// above dir.
	held, err := resolve(dir)
	if err != nil {
		return Movable{}, unresolved(dir, err)
	}
	if samePath(held, dir) {
		return Movable{}, nil
	}
	heldTop := top
	if top != "" {
		if heldTop, err = resolve(top); err != nil {
			return Movable{}, unresolved(top, err)
		}
	}
	found, err := movableChain(held, heldTop)
	// dir stays as the user gave it, so that they know it. held is the truth on
	// disk: every link followed and, on Windows, each short 8.3 name in its
	// long form.
	really := dir + " is really " + held
	switch {
	case err != nil:
		err = fmt.Errorf("%s: %w", really, err)
	case found.Problem != "":
		found.Problem = really + ", and " + found.Problem
	}
	return found, err
}

// unresolved says why the folders that really hold path cannot be found,
// err, and what to do. They go unjudged then, so such a path is refused; one
// in the user's profile resolves.
func unresolved(path string, err error) error {
	if errors.Is(err, fspath.ErrNoDriveLetter) {
		return &sentenceError{
			sentence: path + " is on a volume Windows gives no drive letter to, as some RAM disks, container mounts and network redirectors are, " +
				"so Loadline cannot check the folders that hold it: set LOADLINE_HOME to a folder on a disk with a drive letter, such as one in your user profile",
			cause: err,
		}
	}
	return fmt.Errorf("find the folders that hold %s: %w; set LOADLINE_HOME to a folder in your user profile", path, err)
}

// cannotTell ends the refusal of a folder that Loadline cannot judge.
const cannotTell = ", so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own"

// above is what a refusal says of a folder above the data directory, after its
// name.
const above = ", above the data directory,"

// unjudged refuses a folder that Loadline could not judge for err. problem
// names the folder and says what failed. The cause follows, since a bad name or
// an unreachable share is no permission problem: only for one that is can the
// folder's owner help, by letting the user read what is missing.
func unjudged(problem, missing string, err error) error {
	sentence := problem + " (" + rootcause.Of(err).Error() + ")" + cannotTell
	if errors.Is(err, fs.ErrPermission) {
		sentence += ", or have that folder's owner let you read its " + missing
	}
	return &sentenceError{sentence: sentence, cause: err}
}

// cannotLookAt refuses folder, above the data directory, that Loadline could
// not look at (err, which is not its simply not being there).
func cannotLookAt(folder string, err error) error {
	return unjudged(folder+above+" cannot be looked at", "attributes", err)
}

// cannotJudge refuses folder, the data directory or one above it, when a check by
// its path can be one of another folder (fspath.TakenForAnother).
func cannotJudge(folder string) error {
	if err := fspath.TakenForAnother(folder); err != nil {
		return errors.New(err.Error() + cannotTell)
	}
	return nil
}

// sentenceError says in a sentence of its own what went wrong and what to do,
// in place of its cause's message. errors.Is and errors.As still find the
// cause.
type sentenceError struct {
	sentence string
	cause    error
}

func (e *sentenceError) Error() string { return e.sentence }

func (e *sentenceError) Unwrap() error { return e.cause }

// movableChain judges dir and the folders above it, as MovableAncestor
// does, by the names in dir alone.
func movableChain(dir, top string) (Movable, error) {
	if err := cannotJudge(dir); err != nil {
		return Movable{}, err
	}
	// The data directory's own inspectability is not judged here: Loadline
	// makes it private, and refuses it elsewhere when the user cannot list
	// it. Only its owner is judged, when it can be read.
	if there, _ := fspath.Exists(dir); there {
		if found, err := foreignOwner(dir, ", the data directory,"); err != nil || found.Problem != "" {
			return found, err
		}
	}
	for x := dir; ; x = filepath.Dir(x) {
		parent := filepath.Dir(x)
		if parent == x {
			return Movable{}, nil
		}
		if x != dir {
			there, err := fspath.Exists(x)
			// The parent site below is the deciding inspect of each folder;
			// this arm only closes the window where its permissions change
			// between that stat and this one.
			if err != nil {
				return Movable{}, cannotLookAt(x, err)
			}
			if there {
				if found, err := byList(x, movable); err != nil || found.Problem != "" {
					return found, err
				}
			}
		}
		if top != "" && samePath(parent, top) {
			return Movable{}, nil
		}
		// Every folder between dir and top is judged here, as the one that
		// holds the folder below it, before it is judged as itself.
		if err := cannotJudge(parent); err != nil {
			return Movable{}, err
		}
		there, err := fspath.Exists(parent)
		if err != nil {
			return Movable{}, cannotLookAt(parent, err)
		}
		if there {
			if found, err := foreignOwner(parent, above); err != nil || found.Problem != "" {
				return found, err
			}
			if found, err := byList(parent, emptiable); err != nil || found.Problem != "" {
				return found, err
			}
		}
	}
}

// foreignOwner reports folder as belonging to someone other than those
// Loadline trusts with it (ForeignOwner), or the zero Movable when it does
// not. place says after its name, in a refusal, which folder it is.
func foreignOwner(folder, place string) (Movable, error) {
	owner, err := ForeignOwner(folder)
	if err != nil {
		return Movable{}, unjudged("the owner of "+folder+place+" cannot be read", "permissions", err)
	}
	if owner == (Owner{}) {
		return Movable{}, nil
	}
	return MovableByOwner(folder, owner), nil
}

// MovableByOwner is what MovableAncestor finds of folder when it belongs to owner,
// whom ForeignOwner told.
func MovableByOwner(folder string, owner Owner) Movable {
	return Movable{
		Folder:  folder,
		Problem: folder + " belongs to " + owner.Name + ", who can give themselves the right to delete or rename it, or what it holds",
		Owner:   owner,
	}
}

// byList reports folder, above the data directory, as one that judge, movable
// or emptiable, finds its access list lets someone else take, or the zero
// Movable when it does not.
func byList(folder string, judge func(string) (string, error)) (Movable, error) {
	problem, err := judge(folder)
	if err != nil {
		return Movable{}, unjudged("the permissions of "+folder+above+" cannot be read", "permissions", err)
	}
	if problem == "" {
		return Movable{}, nil
	}
	return Movable{Folder: folder, Problem: problem}, nil
}

// samePath reports whether a and b are one path, letter for letter. Two
// spellings of one folder, as in another case, are not: which names a volume
// takes for one only its file system can tell, by its own table of upper
// case, or by none in a folder set to be case sensitive. MovableAncestor,
// which then takes two spellings of one folder for two, judges more folders
// than it needs to, never fewer.
func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}
