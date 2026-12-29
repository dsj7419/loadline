// Package onpath finds the program that a name starts in a terminal, in
// whichever folder that is open.
package onpath

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Find returns the path of the first program called name in the folders that
// PATH names. An entry that is not absolute leads elsewhere from each folder,
// and doesn't count.
//
// exec.LookPath, given the name alone, looks in the working folder first on
// Windows, where a program can hide the one on PATH.
func Find(name string) (path string, found bool) {
	for _, folder := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(folder) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(folder, name)); err == nil {
			return path, true
		}
	}
	return "", false
}
