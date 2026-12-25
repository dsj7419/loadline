package startplan

import (
	"slices"
	"strings"
)

// An environment on Windows can hold one variable in two spellings, as Git
// Bash passes them on. A program that asks for the variable, in any spelling,
// gets the first from Windows, and in Node too. But os/exec, given both,
// starts a program with the last. So here the first entry of a name counts
// and the later ones are left out: a program that os/exec starts with the rest
// reads what it would have read without Loadline.

// override returns the value of OverrideVar in environ, or "" when it is
// unset.
func override(environ []string, fold bool) string {
	for _, entry := range environ {
		if name, value, hasValue := strings.Cut(entry, "="); hasValue && isVariable(name, OverrideVar, fold) {
			return value
		}
	}
	return ""
}

// without returns the first entry of each variable in environ, but none of the
// variables names, and none whose name os/exec would mistake for ConfigDirVar
// or OverrideVar. Names that differ in letter case are the same when fold is
// set. The result is a new slice, and never nil.
//
// An entry without an equals sign sets no variable, and stays. So does one that
// begins with an equals sign, as =C:=C:\work does, in which cmd.exe keeps the
// working folder of a drive.
func without(environ []string, fold bool, names ...string) []string {
	leaveOut := make(map[string]bool, len(names)+len(environ))
	for _, name := range names {
		leaveOut[nameKey(name, fold)] = true
	}
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		if name, _, hasValue := strings.Cut(entry, "="); hasValue && name != "" {
			key := nameKey(name, fold)
			if leaveOut[key] || isMistakable(name, fold) {
				continue
			}
			leaveOut[key] = true
		}
		kept = append(kept, entry)
	}
	return kept
}

// isVariable reports whether name names variable, which is ConfigDirVar or
// OverrideVar. With fold, letter case is ignored in ASCII letters alone: no
// other character folds to a letter that is in one of the two.
func isVariable(name, variable string, fold bool) bool {
	return name == variable || fold && strings.EqualFold(name, variable)
}

// isMistakable reports whether os/exec would take name for ConfigDirVar or
// OverrideVar though Windows does not, as it does with an İ (U+0130), whose
// lower case is an i. Given both, os/exec could start a program without the
// real one.
func isMistakable(name string, fold bool) bool {
	return slices.ContainsFunc([]string{ConfigDirVar, OverrideVar}, func(variable string) bool {
		return nameKey(name, fold) == nameKey(variable, fold) && !isVariable(name, variable, fold)
	})
}

// nameKey returns what the names of one variable have in common. With fold it
// is the name in lower case, by which os/exec tells names apart on Windows, so
// that os/exec finds no two entries to choose from.
func nameKey(name string, fold bool) string {
	if fold {
		return strings.ToLower(name)
	}
	return name
}
