//go:build !windows

package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// geteuid is os.Geteuid. Tests replace it.
var geteuid = os.Geteuid

// RefuseSudo returns why command, which is about to write to folders, must not
// run as root for the user who called sudo: its files in a folder of theirs would
// be root's, with a mode that keeps them out. It refuses no folder of root's or
// of a third account's. Without sudo, as in a container, nothing tells who the
// user is, so it refuses none at all. For a folder that is not there yet, the
// nearest one above it counts. One whose owner cannot be read is left for the
// command to report.
func RefuseSudo(command string, folders ...string) error {
	if geteuid() != 0 {
		return nil
	}
	caller := os.Getenv("SUDO_UID")
	for _, folder := range folders {
		owner, err := ownerOf(folder)
		for errors.Is(err, fs.ErrNotExist) && folder != filepath.Dir(folder) {
			folder = filepath.Dir(folder)
			owner, err = ownerOf(folder)
		}
		if err == nil && owner != 0 && strconv.FormatUint(uint64(owner), 10) == caller {
			return fmt.Errorf("%s belongs to %s, and with sudo its files would become root's: run loadline %s without sudo",
				folder, accountName(owner), command)
		}
	}
	return nil
}
