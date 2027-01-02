package accountsetup

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
)

// FS is what Plan, PlanRemoval, Ties and Classify look at the accounts' folders
// through. Every path is absolute. The error for a path that does not exist
// matches fs.ErrNotExist. A path that the system takes for another one gives an
// error too, since the answer would be about that one.
type FS interface {
	// Inspect tells what path itself is, a link not followed.
	Inspect(path string) (fspath.Entry, error)
	// Follow tells what path leads to, every link followed.
	Follow(path string) (fspath.Entry, error)
	// Target returns the absolute path that the link at path leads to. What is
	// no link to another path, as a file that a cloud keeps, gives an error.
	Target(path string) (string, error)
	// Place returns where path leads, as fspath.Place does.
	Place(path string) string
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

// finalPath is fspath.FinalPath. Tests replace it: they cannot count on a folder
// on a volume without a drive letter.
var finalPath = fspath.FinalPath

// OSFS is the FS of this computer.
type OSFS struct{}

// readsAsWritten fails where the system takes path for another one. A separator
// at the end of path does not matter.
func readsAsWritten(path string) error { return fspath.TakenForAnother(filepath.Clean(path)) }

// Inspect is fspath.Inspect.
func (OSFS) Inspect(path string) (fspath.Entry, error) {
	if err := readsAsWritten(path); err != nil {
		return fspath.Entry{}, err
	}
	return fspath.Inspect(path)
}

// Follow is fspath.Follow. It fails where fspath.FinalPath cannot name what
// path leads to, as on a volume that Windows gives no drive letter:
// fslink.LinkDir makes no link to that.
func (OSFS) Follow(path string) (fspath.Entry, error) {
	if err := readsAsWritten(path); err != nil {
		return fspath.Entry{}, err
	}
	if _, err := finalPath(path); err != nil {
		return fspath.Entry{}, err
	}
	return fspath.Follow(path)
}

// Target is fslink.Target.
func (OSFS) Target(path string) (string, error) {
	if err := readsAsWritten(path); err != nil {
		return "", err
	}
	return fslink.Target(path)
}

// Place is fspath.Place.
func (OSFS) Place(path string) string { return fspath.Place(path) }

// Names lists the folder. The system leaves out only "." and "..".
func (OSFS) Names(path string) ([]string, error) {
	if err := readsAsWritten(path); err != nil {
		return nil, err
	}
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
	if err := readsAsWritten(path); err != nil {
		return nil, nil, err
	}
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
func (OSFS) ReadFile(path string) ([]byte, error) {
	if err := readsAsWritten(path); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Clean(path))
}

// SameFile is fslink.SameFile.
func (OSFS) SameFile(a, b string) (bool, error) {
	for _, path := range []string{a, b} {
		if err := readsAsWritten(path); err != nil {
			return false, err
		}
	}
	return fslink.SameFile(a, b)
}
