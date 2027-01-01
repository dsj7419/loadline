package selfinstall

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fspath"
)

// CompareAdvice ends a message with an error from AnotherInstalled or
// ReplacesInstalled. What install does then depends on the error, so it promises
// no more than that.
const CompareAdvice = "; run loadline install, which puts this right or says what keeps you out"

// RunsInstalled reports whether the running program is the installed file
// itself, however either path is written. It reads neither, so it costs next to
// nothing. False says only that this could not be told: AnotherInstalled
// compares what the two hold.
func RunsInstalled(dataDir string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	running, err := fspath.FinalPath(exe)
	if err != nil {
		return false
	}
	installed, err := fspath.FinalPath(installTarget(dataDir))
	return err == nil && running == installed
}

// AnotherInstalled reports whether a program other than the running one is
// installed in dataDir.
func AnotherInstalled(dataDir string) (bool, error) {
	pending, err := compareRunning(dataDir)
	return err == nil && pending == Replace, err
}

// ReplacesInstalled reports whether an install by the running program would put
// it in dataDir: another one is installed there, or none, or one that the user
// may not read, which is true with an error.
func ReplacesInstalled(dataDir string) (bool, error) {
	pending, err := compareRunning(dataDir)
	return pending != Nothing, err
}

// SecureLetsCompare reports whether err, from AnotherInstalled or
// ReplacesInstalled, is a refusal that securing dataDir can undo.
func SecureLetsCompare(dataDir string, err error) bool {
	return datadir.SecureLetsRead(filepath.Dir(installTarget(dataDir)), err)
}

func compareRunning(dataDir string) (Pending, error) {
	src, err := os.Executable()
	if err != nil {
		return Nothing, fmt.Errorf("find the running binary: %w", err)
	}
	return compare(src, dataDir)
}
