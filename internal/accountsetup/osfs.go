package accountsetup

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// FS is what Plan, PlanRemoval, Ties and Classify look at the accounts' folders
// through. Every path is absolute. The error for a path that does not exist
// matches fs.ErrNotExist.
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
	// List returns the names of the folders in the folder path, and of the
	// links, as the listing itself tells them apart.
	List(path string) (folders, links []string, err error)
	// ReadFile returns what the file path holds.
	ReadFile(path string) ([]byte, error)
	// SameFile reports whether a and b are names of one file, no link followed.
	SameFile(a, b string) (bool, error)
}

// OSFS is the FS of this computer.
type OSFS struct{}

// Inspect is fsperm.Inspect.
func (OSFS) Inspect(path string) (fsperm.Entry, error) { return fsperm.Inspect(path) }

// Follow inspects the path that the system opens for path. It fails where
// fsperm.FinalPath cannot name that path, as on a volume that Windows gives no
// drive letter.
func (OSFS) Follow(path string) (fsperm.Entry, error) {
	final, err := fsperm.FinalPath(path)
	if err != nil {
		return fsperm.Entry{}, err
	}
	return fsperm.Inspect(final)
}

// Target is fslink.Target.
func (OSFS) Target(path string) (string, error) { return fslink.Target(path) }

// Names lists the folder. The system leaves out only "." and "..".
func (OSFS) Names(path string) ([]string, error) {
	folder, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	return folder.Readdirnames(-1)
}

// List reads the folder alone, and looks at nothing in it. On Windows a junction
// is a link, and a file that a cloud keeps counts as one: it leads to itself.
func (OSFS) List(path string) (folders, links []string, err error) {
	entries, err := os.ReadDir(filepath.Clean(path))
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		switch {
		case entry.IsDir():
			folders = append(folders, entry.Name())
		case entry.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			links = append(links, entry.Name())
		}
	}
	return folders, links, nil
}

// ReadFile is os.ReadFile.
func (OSFS) ReadFile(path string) ([]byte, error) { return os.ReadFile(filepath.Clean(path)) }

// SameFile is fslink.SameFile.
func (OSFS) SameFile(a, b string) (bool, error) { return fslink.SameFile(a, b) }
