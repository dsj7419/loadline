package claudecli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/dsj7419/loadline/internal/batchfile"
)

var (
	// ErrRelativeClaudePath is the refusal of a claudePath that leads to
	// another file from each working folder.
	ErrRelativeClaudePath = errors.New("claudePath is not an absolute path")
	// ErrClaudeInWorkDir is the refusal of a claude that only the working
	// folder leads to, in that folder or elsewhere. The folder may be a
	// project's, and where it leads is not the user's choice of claude.
	ErrClaudeInWorkDir = errors.New("refused to run a claude found through the working folder")
	// ErrFolderClaudePath is the refusal of a claudePath that is a folder, such
	// as the one that claude is in.
	ErrFolderClaudePath = errors.New("claudePath is a folder")
)

// Locate returns the absolute path of the claude to run for configured, the
// config's claudePath. An absolute path stays as it is, whether or not anything
// is there. A name, or claude when it is empty, is looked up on PATH, and the
// error wraps exec.ErrNotFound when it is not there.
//
// A folder is refused with ErrFolderClaudePath, unless there is a program that
// os/exec runs for its path, such as claude.exe beside the folder claude. A
// path that depends on the working folder is refused with
// ErrRelativeClaudePath. A claude in the working folder, where Windows looks
// before PATH, or one that an entry of PATH that is not absolute leads to, is
// refused with ErrClaudeInWorkDir. A batch file, such as npm's claude.cmd, is
// refused with batchfile.ErrUnsafe when cmd.exe, which runs it, would act on a
// character in its path. The text of each says what to correct.
func Locate(configured string) (string, error) {
	name := cmp.Or(configured, binaryName)
	if filepath.IsAbs(name) {
		// This comes first: a look at the path can wait for a server.
		if err := checkBatchPath(name); err != nil {
			return "", err
		}
		if _, err := exec.LookPath(name); err != nil && isFolder(name) {
			return "", fmt.Errorf("%w: %s; set it in the Loadline config to the absolute path of claude itself", ErrFolderClaudePath, name)
		}
		return name, nil
	}
	if filepath.Base(name) != name {
		return "", fmt.Errorf("%w: %q; set it in the Loadline config to the absolute path of claude, "+
			"or leave it empty to use the claude on PATH", ErrRelativeClaudePath, configured)
	}

	found, err := exec.LookPath(name)
	// With GODEBUG=execerrdot=0, LookPath returns what it found by a relative
	// path without exec.ErrDot.
	if errors.Is(err, exec.ErrDot) || err == nil && !filepath.IsAbs(found) {
		if abs, absErr := filepath.Abs(found); absErr == nil {
			found = abs
		}
		return "", fmt.Errorf("%w: %s; set claudePath in the Loadline config to the absolute path of the claude to run",
			ErrClaudeInWorkDir, found)
	}
	if err != nil {
		return "", fmt.Errorf("locate %s: %w", binaryName, err)
	}
	if err := checkBatchPath(found); err != nil {
		return "", err
	}
	return found, nil
}

// checkBatchPath refuses the claude at path when it is a batch file whose path
// cmd.exe would act on.
func checkBatchPath(path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	file := batchfile.FileRun(path)
	if refused, ok := errors.AsType[*batchfile.UnsafeError](batchfile.Check(file, nil)); ok && batchfile.Is(file) {
		return adviseOn(refused)
	}
	return nil
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
