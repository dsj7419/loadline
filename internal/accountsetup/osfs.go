package accountsetup

import (
	"errors"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// FS is what Plan and Classify look at the accounts' folders through. Every
// path is absolute. The error for a path that does not exist matches
// fs.ErrNotExist.
type FS interface {
	// Inspect tells what path itself is, a link not followed.
	Inspect(path string) (fsperm.Entry, error)
	// Follow tells what path leads to, every link followed.
	Follow(path string) (fsperm.Entry, error)
	// Target returns the absolute path that the link at path leads to. What is
	// no link to another path, as a file that a cloud keeps, gives an error.
	Target(path string) (string, error)
	// Names returns the name of everything in the folder path, hidden and
	// system files included, in any order.
	Names(path string) ([]string, error)
	// ReadFile returns what the file path holds.
	ReadFile(path string) ([]byte, error)
	// SameFile reports whether a and b are names of one file, no link followed.
	SameFile(a, b string) (bool, error)
}

// OSFS is the FS of this computer.
type OSFS struct{}

// Inspect is fsperm.Inspect.
func (OSFS) Inspect(_ string) (fsperm.Entry, error) { return fsperm.Entry{}, errors.ErrUnsupported }

// Follow inspects the path that the system opens for path. It fails where
// fsperm.FinalPath cannot name that path, as on a volume that Windows gives no
// drive letter.
func (OSFS) Follow(_ string) (fsperm.Entry, error) {
	return fsperm.Entry{}, errors.ErrUnsupported
}

// Target is fslink.Target.
func (OSFS) Target(_ string) (string, error) { return "", errors.ErrUnsupported }

// Names lists the folder. The system leaves out only "." and "..".
func (OSFS) Names(_ string) ([]string, error) {
	return nil, errors.ErrUnsupported
}

// ReadFile is os.ReadFile.
func (OSFS) ReadFile(_ string) ([]byte, error) { return nil, errors.ErrUnsupported }

// SameFile is fslink.SameFile.
func (OSFS) SameFile(_, _ string) (bool, error) { return false, errors.ErrUnsupported }
