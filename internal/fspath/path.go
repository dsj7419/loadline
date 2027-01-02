// Package fspath tells what really stands at a path: the kind of file, folder or
// link, where it leads, and whether a cloud service keeps it in sync. It removes
// only a folder that its caller has looked at (RemoveFolder) and, on Windows, what
// its caller has open (DeleteOpened).
package fspath

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoDriveLetter is why the folders that really hold a path cannot be found
// on a volume that Windows gives no drive letter to: it names them on such a
// volume only by the volume's GUID name, which Loadline judges no folder by.
var ErrNoDriveLetter = errors.New("the volume has no drive letter")

// Entry is what Inspect tells of a path itself.
type Entry struct {
	// Link reports a symbolic link, and on Windows a junction and every other
	// reparse point but a deduplicated file. One of a kind that Loadline does
	// not know may lead somewhere else too, so it counts as a link.
	Link bool
	// Reparse is the kind of reparse point the path is. On systems other than
	// Windows, a symbolic link is a NameSurrogate.
	Reparse ReparseKind
	// Tag is the reparse point's tag, which names its kind to Windows, or 0.
	Tag    uint32
	Folder bool
	// Names is how many names the file has. One with more than one is hard
	// linked, and is also wherever its other names are.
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
// 64-bit serial number of its volume and its 128-bit ID there. It is exported
// for tests that stand in for Inspect.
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

// SaysNotThere reports whether err, a failure to look at a path, says that
// nothing is there: fs.ErrNotExist, and on Unix a file where a folder belongs
// (notDir). Windows says so of a path on a drive or a share that is away too.
func SaysNotThere(err error) bool { return errors.Is(err, fs.ErrNotExist) || notDir(err) }

// Exists reports whether path is there. It returns any failure to look at path
// other than that nothing is there (SaysNotThere).
func Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case SaysNotThere(err):
		return false, nil
	default:
		return false, err
	}
}

// FinalPath returns the path the system opens for path, which must exist: every
// link on the way followed, on Windows each junction and subst drive too, and
// each name in its long form. On Windows it comes without the \\?\ prefix, a
// path on a share as \\server\share\…. A volume without a drive letter has no
// such path, and FinalPath fails there with ErrNoDriveLetter.
//
// filepath.EvalSymlinks cannot stand in for it on Windows: it fails at a
// junction on the way, which it takes for neither a folder nor a link.
func FinalPath(path string) (string, error) { return finalPath(path) }

// Follow tells what path leads to, every link followed, as Inspect tells what
// path itself is. It opens path once and asks about what it has opened: the name
// that FinalPath gives for that can be one that Windows takes for another
// (TakenForAnother). Whether two paths lead to one file, their IDs tell, where
// os.SameFile compares only half of the number that ReFS gives a file.
func Follow(path string) (Entry, error) { return follow(path) }

// RemoveFolder removes the empty folder at path if its ID is id, as Inspect told
// it. When another folder has its place, it fails with fs.ErrNotExist: on Windows
// it removes only what it has opened and looked at, elsewhere by name after the
// look.
func RemoveFolder(path string, id FileID) error {
	if err := removeFolder(path, id); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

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
		if there, _ := Exists(existing); there {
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

// Place returns where path leads, as Resolved gives it, or "" where the system
// cannot say. A path whose Place is another than before leads elsewhere now. One
// that had none before and has none now shows no change.
func Place(path string) string {
	place, _ := Resolved(path)
	return place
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
