package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fspath"
)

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
	changes, err := planRunning(dataDir)
	return slices.ContainsFunc(changes, func(c Change) bool { return c.Action == ActionUpdate }), err
}

// ReplacesInstalled reports whether an install by the running program would put
// it in dataDir: another one is installed there, or none.
func ReplacesInstalled(dataDir string) (bool, error) {
	changes, err := planRunning(dataDir)
	return HasEdits(changes), err
}

// SecureLetsCompare reports whether err, from AnotherInstalled or
// ReplacesInstalled, is a refusal that securing dataDir can undo. Outside
// Windows that lets the user back into dataDir alone, which does not help with
// a bin or a program that keeps them out itself.
func SecureLetsCompare(dataDir string, err error) bool {
	return datadir.SecureLetsRead(filepath.Dir(installTarget(dataDir)), err)
}

func planRunning(dataDir string) ([]Change, error) {
	src, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the running binary: %w", err)
	}
	return PlanSelfInstall(src, dataDir)
}
