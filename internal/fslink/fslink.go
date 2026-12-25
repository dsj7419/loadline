// Package fslink makes, reads and removes the links through which one folder
// shares what another holds: a symbolic link, or on Windows a junction, for a
// folder, and a hard link for a file.
//
// Taking a link out never touches what it leads to, and nothing here takes out
// anything but a link, or one of several names of a file. What a path is comes
// from fsperm.Inspect, which follows no link. Every path must be absolute: a
// relative one, or an empty one, would name whatever the working folder makes
// of it.
package fslink

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// ErrNotALink is the answer for a path that stands for no other path: an
// ordinary file or folder, each name of a hard-linked file, and on Windows a
// reparse point that is no name surrogate, such as a file that a cloud service
// keeps in sync, or one of a kind Loadline does not know. RemoveLink gives it
// for a folder that a volume is mounted in too.
var ErrNotALink = errors.New("not a link to another path")

// ErrNetworkTarget is LinkDir's answer on Windows for a folder on a network
// share, which a junction cannot lead to.
var ErrNetworkTarget = errors.New("a junction cannot lead to a network path")

// ErrHardLinkUnsupported is HardLink's answer where the file system cannot
// give the file a second name: it has no hard links, or the two names would be
// on two volumes.
var ErrHardLinkUnsupported = errors.New("the file system cannot hard-link the file")

// ErrOnlyName is RemoveName's answer for a file that has no other name.
var ErrOnlyName = errors.New("it is the only name of what it stands for")

var (
	errRelative        = errors.New("the path is not absolute")
	errNotAFolder      = errors.New("the target is not a folder")
	errTargetIsAFolder = errors.New("the target is a folder, which has one name only")
	errTargetIsALink   = errors.New("the target is itself a link, not the file")
)

// inspect is fsperm.Inspect. Tests replace it to change a path between the
// look at it and what is done about it.
var inspect = fsperm.Inspect

// createHardLink is os.Link. Tests replace it: not every file system at hand
// refuses a hard link.
var createHardLink = os.Link

// Target returns the absolute path that the link at path leads to, which need
// not exist. It reads that one link alone: the path may lead on through
// others. A path that is no link gives ErrNotALink, and a junction whose target
// cannot be written as a path gives an error too. For a folder that a volume is
// mounted in, Target returns the volume's GUID name.
func Target(path string) (string, error) {
	entry, err := inspectLink(path)
	if err != nil {
		return "", fmt.Errorf("read the link %s: %w", path, err)
	}
	target, err := readLink(path, entry)
	if err != nil {
		return "", fmt.Errorf("read the link %s: %w", path, err)
	}
	return target, nil
}

// LinkDir makes link lead to target, a folder that must exist: a symbolic
// link, or on Windows a junction, which takes no privilege to make. It fails
// with fs.ErrExist, and changes nothing, where anything has the name link
// already, even a link that leads nowhere.
//
// A junction leads only to a folder on a drive of this computer. On Windows a
// target on a network share gives ErrNetworkTarget, whether its path or a
// mapped drive says so, and one on a volume without a drive letter gives
// fsperm.ErrNoDriveLetter.
func LinkDir(link, target string) error {
	err := requireAbsolute(link, target)
	if err == nil {
		err = linkDir(link, target)
	}
	if err != nil {
		return fmt.Errorf("link %s to %s: %w", link, target, err)
	}
	return nil
}

// HardLink gives the file target a second name, link. It fails with
// fs.ErrExist where anything has that name already, and with
// ErrHardLinkUnsupported where the file system can give it none. A symbolic
// link never stands in for the second name: SameFile, which follows none,
// would take it for another file.
func HardLink(link, target string) error {
	err := requireAbsolute(link, target)
	if err == nil {
		err = hardLink(link, target)
	}
	if err != nil {
		return fmt.Errorf("give %s the second name %s: %w", target, link, err)
	}
	return nil
}

func hardLink(link, target string) error {
	entry, err := inspect(target)
	switch {
	case err != nil:
		return err
	case entry.Link:
		// Linux and Windows would give the link itself a second name, and
		// macOS the file it leads to.
		return errTargetIsALink
	case entry.Folder:
		return errTargetIsAFolder
	}
	err = createHardLink(target, link)
	if err != nil && saysHardLinkUnsupported(err) {
		return fmt.Errorf("%w: %w", ErrHardLinkUnsupported, err)
	}
	return err
}

// SameFile reports whether a and b are names of one file or folder. It follows
// no link, so a link is never the same as what it leads to.
func SameFile(a, b string) (bool, error) {
	if err := requireAbsolute(a, b); err != nil {
		return false, fmt.Errorf("compare %s and %s: %w", a, b, err)
	}
	first, err := inspect(a)
	if err != nil {
		return false, err
	}
	second, err := inspect(b)
	if err != nil {
		return false, err
	}
	return first.ID == second.ID, nil
}

// RemoveLink removes the link at path, and never anything it leads to. A path
// that is no link gives ErrNotALink and stays.
//
// So does a folder that a volume is mounted in. To Windows it is a junction,
// but it may be the only way to that volume. A junction whose target is not
// written as a path may be such a folder, and stays as well. LinkDir makes
// neither.
//
// The link's name can stay taken for a while after RemoveLink returned, when
// another program has the link open: it goes once that program closes it. On
// NTFS a current Windows frees it at once.
//
// Something else can take the link's name between the look at it and its
// removal. On Windows no file or folder is lost to that: RemoveLink opens what
// has the name by then, looks at that again, and removes only what it has
// open, so at most another link goes. Elsewhere the system removes by name
// alone. It refuses a folder, even an empty one, so nothing in a folder is
// lost either, but a file that took the name in that moment loses it.
func RemoveLink(path string) error {
	entry, err := inspectLink(path)
	if err == nil {
		err = removeLink(path, entry)
	}
	if err != nil {
		return fmt.Errorf("remove the link %s: %w", path, err)
	}
	return nil
}

// RemoveName takes the name path from a file that has another, and changes
// nothing else about the file. The only name of a file, or of a folder, gives
// ErrOnlyName and stays.
//
// On Windows os.Remove would clear the read-only attribute, which all names of
// the file have in common, before it takes one of them. RemoveName leaves it
// set, or fails.
//
// Something else can take the name between the look at it and its removal. On
// Windows both go through one handle, so what took the name stays. Elsewhere
// the system removes by name alone, and a file that took the name in that
// moment loses it. Everywhere a program that takes the file's other names in
// that moment leaves it with none. So this is for a name that no other program
// has a use for.
//
// On Windows a path such as file:stream names a stream of the file. RemoveName
// would remove that from the file, under all its names, so path must not be one.
func RemoveName(path string) error {
	err := requireAbsolute(path)
	if err == nil {
		err = removeName(path)
	}
	if err != nil {
		return fmt.Errorf("remove the name %s: %w", path, err)
	}
	return nil
}

// inspectLink inspects path, and fails with ErrNotALink unless it is a link
// that stands for another path. fsperm.Entry.Link says more than that: it also
// holds for a cloud file and a reparse point of an unknown kind, whose own data
// the path may be.
func inspectLink(path string) (fsperm.Entry, error) {
	if err := requireAbsolute(path); err != nil {
		return fsperm.Entry{}, err
	}
	entry, err := inspect(path)
	if err != nil {
		return fsperm.Entry{}, err
	}
	if entry.Reparse != fsperm.NameSurrogate {
		return fsperm.Entry{}, ErrNotALink
	}
	return entry, nil
}

func requireAbsolute(paths ...string) error {
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return errRelative
		}
	}
	return nil
}

// requireFolder fails unless path, every link followed, is a folder.
func requireFolder(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errNotAFolder
	}
	return nil
}
