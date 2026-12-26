// Package pathkey turns the path of a folder into the key Loadline knows the
// folder by.
package pathkey

import (
	"path/filepath"
	"runtime"
	"strings"
)

// Key returns the key of path: path as filepath.Clean writes it and, on
// Windows, where paths ignore case, in lower case, so that the spellings of
// one folder share a key. It does not look at the disk. A relative path stays
// relative, so callers make it absolute first, and a link has a key of its
// own, apart from its target's. Callers pass an absolute path through
// filepath.Abs too, which on Windows drops the trailing dots and blanks that
// the system ignores, and which Key keeps.
//
// The history is stored under these keys, so the key of a path must never
// change, by even one byte.
//
// Equal keys do not prove that two paths are one folder. A volume can keep
// apart names that are the same in lower case, as it does in a folder set to
// be case sensitive, and other ways to ignore case disagree on some letters:
// strings.EqualFold takes ſ (U+017F) for an s, and strings.ToLower does not.
// That is why package fsperm, which checks who could touch the data directory,
// does not use keys. Its samePath compares letter for letter, because a folder
// it wrongly took for another would go unchecked.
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
