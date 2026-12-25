package install

import (
	"testing"
	"time"
)

// DetectShellOn exposes the shell detection for any operating system to the
// external tests, which run on just one.
var DetectShellOn = detectShell

// IsEditedTapCommand reports whether parseTapCommand takes a status-line
// command, given as its JSON string literal, for Loadline's own but changed
// by hand.
func IsEditedTapCommand(literal, exe string) bool {
	_, match := parseTapCommand(literal, exe)
	return match == edited
}

// SetRename replaces the rename SelfInstall uses for the rest of the test,
// so a test can make files look held by another process.
func SetRename(t *testing.T, f func(from, to string) error) {
	t.Helper()

	previous := rename
	rename = f
	t.Cleanup(func() { rename = previous })
}

// SetRemove replaces the removal RemoveAside uses for the rest of the test,
// so a test can make one fail.
func SetRemove(t *testing.T, f func(path string) error) {
	t.Helper()

	previous := remove
	remove = f
	t.Cleanup(func() { remove = previous })
}

// SetRenameBudget changes how long SelfInstall waits out a held file for
// the rest of the test.
func SetRenameBudget(t *testing.T, budget time.Duration) {
	t.Helper()

	previous := renameBudget
	renameBudget = budget
	t.Cleanup(func() { renameBudget = previous })
}
