package cli

import (
	"fmt"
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
	if path == typed {
		return path, nil
	}
	here, err := os.Stat(".")
	if err != nil {
		return "", err
	}
	there, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(here, there) {
		return "", fmt.Errorf("%s reads as another folder than the one it leads to", typed)
	}
	return path, nil
}
