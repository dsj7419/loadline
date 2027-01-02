package config

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dsj7419/loadline/internal/fspath"
)

// homeDir returns the folder that value, LOADLINE_HOME, names, as AbsDir spells
// it. On Windows it takes off a prefix that cutPrefix knows: Git Bash starts no
// program by a path with \\.\, and SQLite takes what follows a ? for its options.
// A value that leads to another folder then, or to none, is refused.
func homeDir(value string) (string, error) {
	if err := requireAbs(homeEnv, value); err != nil {
		return "", err
	}
	written, prefixed := value, false
	if runtime.GOOS == "windows" {
		written, prefixed = cutPrefix(filepath.ToSlash(value))
	}
	if written == "" {
		return "", fmt.Errorf(`%s must begin with a drive or a share, as D:\work and \\files\shared do, got "%s"`, homeEnv, value)
	}
	dir, err := AbsDir(written)
	if err != nil {
		return "", fmt.Errorf("resolve %s %q: %w", homeEnv, value, err)
	}
	// Names that Windows keeps need no look at the folder: another loadline can make
	// it anew between two looks.
	kept := filepath.Clean(written) == dir
	_, again := cutPrefix(filepath.ToSlash(dir))
	if prefixed && (again || !kept && !sameFolder(filepath.Clean(value), dir)) {
		return "", fmt.Errorf(`%s must lead to the same folder without the %s before it, got "%s": Windows would take it for "%s"`,
			homeEnv, filepath.FromSlash(value[:4]), value, dir)
	}
	return dir, nil
}

// cutPrefix takes \\?\, \??\ or \\.\ off path, which is written with forward
// slashes. Windows puts one before the path of a file that it is to take as it
// is, or before the name of a device. prefixed says that there was one, and rest
// is empty then if neither a drive nor a share follows.
func cutPrefix(path string) (rest string, prefixed bool) {
	for _, prefix := range []string{"//?/", "/??/", "//./"} {
		rest, prefixed = strings.CutPrefix(path, prefix)
		switch {
		case !prefixed:
			continue
		case len(rest) > 4 && strings.EqualFold(rest[:4], "UNC/"):
			return "//" + rest[4:], true
		case len(rest) > 2 && rest[1:3] == ":/":
			return rest, true
		}
		return "", true
	}
	return path, false
}

// follow is fspath.Follow. Tests make or remove a folder between two calls.
var follow = fspath.Follow

// sameFolder reports whether a and b, which are absolute and clean, lead to one
// folder. Of folders that aren't both there, or can't be looked at, it asks
// whether they have one name in one folder.
func sameFolder(a, b string) bool {
	first, errA := follow(a)
	second, errB := follow(b)
	if errA == nil && errB == nil {
		return first.ID == second.ID
	}
	above := filepath.Dir(a)
	return above != a && filepath.Base(a) == filepath.Base(b) && sameFolder(above, filepath.Dir(b))
}
