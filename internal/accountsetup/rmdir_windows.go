package accountsetup

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// rmdir removes the empty folder path. os.Remove would try to remove a file
// first.
//
// Windows refuses a folder with the read-only attribute. On a folder that
// protects nothing: it tells Explorer to look for a view of its own. It is
// cleared then, and set again when the folder stays after all. What takes the
// folder's name between those calls can get the attribute instead, and nothing
// else happens to it.
func rmdir(path string) error {
	err := syscall.Rmdir(path)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	const writable = 0o200
	info, lookErr := os.Lstat(path)
	if lookErr != nil || !info.IsDir() || info.Mode()&writable != 0 {
		return err
	}
	if err := os.Chmod(path, info.Mode()|writable); err != nil {
		return err
	}
	if err := syscall.Rmdir(path); err != nil {
		return errors.Join(err, os.Chmod(path, info.Mode()))
	}
	return nil
}
