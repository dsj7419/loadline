//go:build !windows

package accountsetup

import (
	"errors"
	"syscall"
)

// rmdir removes the empty folder path. os.Remove would try to remove a file
// first.
func rmdir(path string) error {
	for {
		err := syscall.Rmdir(path)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
