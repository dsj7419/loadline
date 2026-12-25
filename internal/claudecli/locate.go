package claudecli

import (
	"cmp"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
)

var (
	// ErrRelativeClaudePath is the refusal of a claudePath that leads to
	// another file from each working folder.
	ErrRelativeClaudePath = errors.New("claudePath is not an absolute path")
	// ErrClaudeInWorkDir is the refusal of a claude that only the working
	// folder leads to, in that folder or elsewhere. The folder may be a
	// project's, and where it leads is not the user's choice of claude.
	ErrClaudeInWorkDir = errors.New("refused to run a claude found through the working folder")
)

// Locate returns the absolute path of the claude to run for configured, the
// config's claudePath: an absolute path as it is, whether or not anything is
// there, and a name, or claude when it is empty, as PATH leads to it. The
// error for a name that PATH does not lead to wraps exec.ErrNotFound.
//
// Any other path depends on the working folder and is refused with
// ErrRelativeClaudePath. So is, with ErrClaudeInWorkDir, a claude found in
// the working folder, where Windows looks before PATH, or through an entry of
// PATH that is not absolute. The text of either says what to correct.
func Locate(configured string) (string, error) {
	name := cmp.Or(configured, binaryName)
	if filepath.IsAbs(name) {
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
	return found, nil
}
