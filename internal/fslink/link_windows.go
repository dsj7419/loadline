package fslink

import (
	"errors"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// Tests replace these.
var (
	finalPath          = fsperm.FinalPath
	setReparsePoint    = func(windows.Handle, []byte) error { return errors.ErrUnsupported }
	setFileInformation = windows.SetFileInformationByHandle
)

// openPath opens path, asking for access and sharing it with everyone.
func openPath(string, uint32, uint32) (windows.Handle, error) { return 0, errors.ErrUnsupported }

// resolveIn returns the path that target, the relative target of a symbolic
// link in folder, stands for.
func resolveIn(string, string) string { return "" }

// followedFrom returns the absolute path that target, the relative target of
// the symbolic link at path, stands for.
func followedFrom(string, string) string { return "" }

// followedName returns the name that the system follows out of the reparse data
// of a junction.
func followedName([]byte) (string, error) { return "", errors.ErrUnsupported }

// namesAPath reports whether name, the one a junction holds for the system to
// follow, is a path.
func namesAPath(string) bool { return false }
