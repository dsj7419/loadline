// Package fsperm keeps the directories Loadline writes its secrets to
// private to the user who runs it, and tells when one is not. The data
// directory holds the ingest token and the binary every hook runs, and
// LOADLINE_HOME can put it in a folder that lets other users in.
package fsperm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsj7419/loadline/internal/rootcause"
	"github.com/dsj7419/loadline/internal/termtext"
)

// ErrNoDriveLetter is why the folders that really hold a path cannot be found
// on a volume that Windows gives no drive letter to: it names them on such a
// volume only by the volume's GUID name, which Loadline judges no folder by.
var ErrNoDriveLetter = errors.New("the volume has no drive letter")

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
		err = passable(dir)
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

// Entry is what Inspect tells of a path itself.
type Entry struct {
	// Link reports a symbolic link, or on Windows a junction or any other
	// reparse point but a deduplicated file, which opening the path would
	// follow somewhere else, or may: Loadline cannot tell where a reparse
	// point of a kind it does not know leads.
	Link bool
	// Reparse is the kind of reparse point the path is, which says what
	// kind of link it is: on systems other than Windows, a symbolic link is
	// a NameSurrogate.
	Reparse ReparseKind
	// Tag is the reparse point's tag, which names its kind to Windows, or 0.
	Tag uint32
	// Folder reports a folder.
	Folder bool
	// Names is how many names the file has: more than one when it was hard
	// linked, and it is then also wherever its other names are.
	Names uint64
	// ID tells the file from every other on the machine: two names with
	// the same ID are names of one file.
	ID FileID
}

// ReparseKind is the kind of reparse point a path is, as its tag says.
type ReparseKind uint8

const (
	// NotReparse is a path that is no reparse point.
	NotReparse ReparseKind = iota
	// NameSurrogate is a link that stands for another path, such as a
	// symbolic link or a junction.
	NameSurrogate
	// CloudFile is a file or folder a cloud service keeps in sync, such as
	// a OneDrive placeholder.
	CloudFile
	// Deduplicated is a file whose data deduplication keeps in a store it
	// shares with other files on the volume. It leads nowhere else: the
	// system reads it as the file it was.
	Deduplicated
	// OtherReparse is a reparse point of a kind Loadline does not know.
	OtherReparse
)

// FileID is a file's identity: the volume it is on and its number there. On
// Windows that number is the file's 128-bit ID, or on a volume that cannot
// give it, the 64-bit file index, which ReFS does not keep unique. form says
// which: a volume serial number has 64 bits beside the full ID and 32 beside
// the index, so numbers of the two forms can match for two different files.
// The zero FileID is of neither form, and no file's.
type FileID struct {
	form   idForm
	volume uint64
	id     [16]byte
}

// idForm is the form of a FileID's numbers.
type idForm uint8

const (
	// fullID is Windows's 128-bit file ID beside its volume's 64-bit
	// serial number.
	fullID idForm = iota + 1
	// indexID is a 64-bit number in the low 8 bytes beside its volume's:
	// Windows's file index and 32-bit volume serial number, or the inode
	// and device numbers of Unix.
	indexID
)

// FullFileID is the ID of a file as Windows gives it in FILE_ID_INFO: the
// 64-bit serial number of its volume and its 128-bit ID there. Inspect makes
// each full ID with it, and a test that stands in for Inspect can too.
func FullFileID(volume uint64, id [16]byte) FileID {
	return FileID{form: fullID, volume: volume, id: id}
}

// indexFileID is the ID of the file numbered index on volume, with index in
// the low 8 bytes, where NTFS's full ID holds it.
func indexFileID(volume, index uint64) FileID {
	id := FileID{form: indexID, volume: volume}
	binary.LittleEndian.PutUint64(id.id[:8], index)
	return id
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
	// Folder is the nearest folder that someone other than the user, SYSTEM
	// or Administrators could delete or rename, or give themselves the right
	// to.
	Folder string
	// Problem says so in a sentence, which names Folder.
	Problem string
	// Owner is Folder's owner when that is why, or zero when its access list
	// is.
	Owner Owner
}

// resolve is Resolved. Tests replace it: no file system at hand fails to say
// where a path leads, and they cannot count on a folder on a volume without a
// drive letter.
var resolve = Resolved

// MovableAncestor looks at dir and the folders above it that already exist,
// up to the volume root, or when top is set, up to top, which it trusts with
// every folder above it. It returns the nearest one that is not safe, which
// lets someone other than the user, SYSTEM or Administrators delete or
// rename it, or give themselves the right to, and so put a folder of their
// own in its place, or the zero Movable when none can. Folders on the way
// that are not there yet are left out: Loadline creates them private. One
// that is there but cannot be looked at, for any reason but that, is refused,
// since Loadline cannot tell whether someone else could move the data
// directory aside through it. So is one that cannotJudge refuses, whether
// or not it is there.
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
	// dir stays as the user gave it, so that they know it, as does any
	// folder above it found by dir's own names. held, and the folder found
	// among those that really hold dir, are as the system resolved them,
	// which is the truth on disk: every link followed and, on Windows, each
	// name in its long form, whatever short 8.3 name dir gave.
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
	if errors.Is(err, ErrNoDriveLetter) {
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

// cannotLookAt builds the refusal for folder, above the data directory, that
// Loadline could not look at (err, which is not its simply not being there).
// It names the cause, since a bad name or an unreachable share is not a
// permission problem and the advice for one would mislead, and adds how to
// grant access only when the cause is one. errors.Is still finds err.
func cannotLookAt(folder string, err error) error {
	sentence := folder + ", above the data directory, cannot be looked at (" + rootcause.Of(err).Error() +
		")" + cannotTell
	if errors.Is(err, fs.ErrPermission) {
		sentence += ", or have that folder's owner let you read its attributes"
	}
	return &sentenceError{sentence: sentence, cause: err}
}

// cannotJudge refuses folder, the data directory or one above it, when a check by
// its path can be one of another folder (TakenForAnother).
func cannotJudge(folder string) error {
	if err := TakenForAnother(folder); err != nil {
		return errors.New(err.Error() + cannotTell)
	}
	return nil
}

// TakenForAnother returns an error, which says why, when filepath.Abs would
// change path, which is absolute and clean: a call with that path can then be
// about another file or folder. Windows drops a blank at the end of a path, but
// not one before the name of what the folder holds.
func TakenForAnother(path string) error {
	taken, err := filepath.Abs(path)
	if err != nil || taken == path {
		return err
	}
	sentence := `takes "` + path + `" for "` + taken + `"`
	// NUL, in whatever folder, is taken for \\.\NUL.
	if device := strings.HasPrefix(taken, `\\.\`); !device {
		sentence = "drops the blanks and dots at the end of a name and " + sentence
	}
	return errors.New("Windows " + sentence)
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
	if there, _ := exists(dir); there {
		if found, err := foreignOwner(dir); err != nil || found.Problem != "" {
			return found, err
		}
	}
	for x := dir; ; x = filepath.Dir(x) {
		parent := filepath.Dir(x)
		if parent == x {
			return Movable{}, nil
		}
		if x != dir {
			there, err := exists(x)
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
		there, err := exists(parent)
		if err != nil {
			return Movable{}, cannotLookAt(parent, err)
		}
		if there {
			if found, err := foreignOwner(parent); err != nil || found.Problem != "" {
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
// not.
func foreignOwner(folder string) (Movable, error) {
	owner, err := ForeignOwner(folder)
	if err != nil || owner == (Owner{}) {
		return Movable{}, err
	}
	return Movable{
		Folder:  folder,
		Problem: folder + " belongs to " + owner.Name + ", who can give themselves the right to delete or rename it, or what it holds",
		Owner:   owner,
	}, nil
}

// byList reports folder as one that judge, movable or emptiable, finds its
// access list lets someone else take, or the zero Movable when it does not.
func byList(folder string, judge func(string) (string, error)) (Movable, error) {
	problem, err := judge(folder)
	if err != nil || problem == "" {
		return Movable{}, err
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

// exists reports whether path is there to be judged, and returns any failure
// to look at it other than its simply not being there. fs.ErrNotExist, and on
// Unix a file where a folder belongs (notDir), mean it is not made yet, which
// is safe to pass over since Loadline creates its own folders private.
func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist) || notDir(err):
		return false, nil
	default:
		return false, err
	}
}

// FinalPath returns the path the system opens for path, which must exist:
// every link on the way followed, on Windows each junction and subst drive
// too, and each name in its long form. On Windows it comes without the \\?\
// prefix, a path on a share as \\server\share\…, and on a volume that has no
// drive letter, and so no such path, FinalPath fails with ErrNoDriveLetter.
// filepath.EvalSymlinks cannot stand in for it on Windows: it fails at a
// junction on the way, which it takes for neither a folder nor a link.
func FinalPath(path string) (string, error) { return finalPath(path) }

// Follow tells what path leads to, every link followed, as Inspect tells what
// path itself is. It opens path once and asks about what it has opened: the name
// that FinalPath gives for that can be one that Windows takes for another
// (TakenForAnother). Whether two paths lead to one file, their IDs tell, where
// os.SameFile compares only half of the number that ReFS gives a file.
func Follow(path string) (Entry, error) { return follow(path) }

// Resolved returns path, made absolute, as the system resolves it: every
// link in it followed and, on Windows, each short 8.3 name in its long form
// (FinalPath), as far as path exists, and the rest of it as written. What
// cannot be looked at counts as not existing. The error does not name path
// when it cannot be made absolute.
func Resolved(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var rest []string
	for existing := abs; ; existing = filepath.Dir(existing) {
		if there, _ := exists(existing); there {
			final, err := finalPath(existing)
			if err != nil {
				return "", err
			}
			return filepath.Join(append([]string{final}, rest...)...), nil
		}
		if filepath.Dir(existing) == existing {
			return abs, nil
		}
		rest = append([]string{filepath.Base(existing)}, rest...)
	}
}
