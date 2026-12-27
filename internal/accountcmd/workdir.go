package accountcmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// physicalWorkDir returns the path without links of the folder this process
// works in, and typedWorkDir the one the user went there by. Tests replace
// them.
var (
	physicalWorkDir = findPhysicalWorkDir
	typedWorkDir    = findTypedWorkDir
)

func findPhysicalWorkDir() (string, error) {
	// os.Getwd would give what a shell says in PWD, links and all.
	dir, err := syscall.Getwd()
	if err != nil {
		return "", err
	}
	return fsperm.FinalPath(dir)
}

// findTypedWorkDir returns what a shell says in PWD on Unix, and on Windows the
// path that the process was started in.
//
// PWD can hold a .. behind a link. It leads to the folder above the link's
// target, but whoever only reads the path takes it for the folder above the
// link. So a path that is not clean counts only if it leads here as it reads.
func findTypedWorkDir() (string, error) {
	typed, err := os.Getwd()
	if err != nil {
		return "", err
	}
	path := filepath.Clean(typed)
	if path != typed {
		if err := leadsHere(path); err != nil {
			return "", fmt.Errorf("%s reads as another folder than the one it leads to: %w", typed, err)
		}
	}
	return path, nil
}

// errUntold is why nobody knows whether a path leads here.
var errUntold = errors.New("the system does not say which folder it is")

// pathOfHere returns path, which was found with err for the folder this process
// works in, unless it is known to lead to no folder or to another one. When a
// folder is deleted or renamed while a process works in it, macOS goes on to
// give the path that it had, and another folder can be there by now.
func pathOfHere(path string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	err = leadsHere(path)
	if err == nil || errors.Is(err, fs.ErrPermission) || errors.Is(err, errUntold) {
		return path, nil
	}
	return "", err
}

// leadsHere returns why path does not lead to the folder this process works in,
// or why nobody can tell.
func leadsHere(path string) error {
	here, err := os.Stat(".")
	if err != nil {
		return err
	}
	there, err := os.Stat(path)
	if err != nil {
		return err
	}
	if os.SameFile(here, there) {
		return nil
	}
	// Windows lets a process work in a folder that the user may not open. Then
	// SameFile takes it for another folder than itself.
	if again, err := os.Stat("."); err != nil || !os.SameFile(here, again) {
		return fmt.Errorf("%s: %w", path, errUntold)
	}
	return fmt.Errorf("%s leads to another folder", path)
}
