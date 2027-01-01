//go:build !windows

package fslink

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/dsj7419/loadline/internal/fspath"
)

// readLink returns where the symbolic link at path leads. A relative target
// counts from the folder that holds the link, and is joined to that folder's
// path as it is written: taking out a ".." here would skip a link before it,
// which the system follows first.
func readLink(path string, _ fspath.Entry) (string, error) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(target) {
		return target, nil
	}
	folder, _ := filepath.Split(path)
	return folder + target, nil
}

func linkDir(link, target string) error {
	if err := requireFolder(target); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

// removeLink removes the name path with unlink, which refuses a folder.
// os.Remove would go on to rmdir, and so remove an empty folder that had taken
// the link's place.
func removeLink(path string, _ fspath.Entry) error { return unlink(path) }

// removeName takes the name path from the file that has it. A folder counts
// more than one name, for the folders in it, and has one.
func removeName(path string) error {
	entry, err := inspect(path)
	if err != nil {
		return err
	}
	if entry.Folder || entry.Names < 2 {
		return ErrOnlyName
	}
	return unlink(path)
}

func unlink(path string) error {
	for {
		err := syscall.Unlink(path)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// saysHardLinkUnsupported reports whether err, from os.Link, says that the file
// system cannot make the hard link. On one that has none, Linux gives EPERM and
// macOS ENOTSUP.
func saysHardLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP)
}
