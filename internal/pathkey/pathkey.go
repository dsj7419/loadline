// Package pathkey turns the path of a folder into the key Loadline knows the
// folder by.
package pathkey

import (
	"path/filepath"
	"runtime"
	"strings"
)

// Key returns the key of path: path as filepath.Clean writes it and, on
// Windows, in lower case, so that the spellings of one folder share a key. A
// relative path stays relative, and the trailing dots and blanks that Windows
// ignores stay too: filepath.Abs takes care of both. Key does not look at the
// disk, so a link has a key of its own, apart from its target's.
//
// The history is stored under these keys, so the key of a path must never
// change, by even one byte.
//
// Equal keys do not prove that two paths are one folder: a folder can be set to
// be case sensitive, and Windows ignores case by another table than
// strings.ToLower. A check of who could touch a folder must not go by them.
func Key(path string) string {
	return key(path, runtime.GOOS == "windows")
}

func key(path string, foldCase bool) string {
	path = filepath.Clean(path)
	if foldCase {
		path = strings.ToLower(path)
	}
	return path
}

// IsSeparator reports whether r separates the names of a path as it may be
// written: on Windows, either slash does.
func IsSeparator(r rune) bool { return r == '/' || r == filepath.Separator }
