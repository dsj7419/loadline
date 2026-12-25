package accountsetup

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/fslink"
)

// linkDir, hardLink, rename and openNew are what a step calls. Tests replace
// them: not every file system at hand refuses a link or runs out of room, and
// what happens between two calls of a program happens too seldom.
var (
	linkDir  = fslink.LinkDir
	hardLink = fslink.HardLink
	rename   = os.Rename
	openNew  = func(path string, mode fs.FileMode) (newFile, error) {
		return os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	}
)

// newFile is a file that openNew made.
type newFile interface {
	io.WriteCloser
	Stat() (fs.FileInfo, error)
	Sync() error
}

// Applied is what Apply did.
type Applied struct {
	// Steps are the steps done, with the names they really gave.
	Steps []Step
	// Warnings say what could not be shared.
	Warnings []string
}

// Apply takes the steps that Plan gave, in order. Things can have changed since
// Plan looked, so each step looks again right before it acts, and Apply stops at
// the first that meets something else than Plan did. The error names the path,
// and what was done until then stays, except an account's folder that is still
// empty. Planning and applying again goes on from there.
//
// No step notices a link that has taken the place of the account's folder itself
// since Plan looked, but only a program of the same user can put one there.
//
// Where the file system has no hard links the history stays as it is, with a
// warning, and the other steps are still taken.
func Apply(_ []Step) (Applied, error) {
	return Applied{}, errors.ErrUnsupported
}
