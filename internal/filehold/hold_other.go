//go:build !windows

package filehold

// Transient reports nothing here as a refusal that passes in a moment: a
// file that is deleted or renamed goes from its name at once.
func Transient(error) bool { return false }

// Held reports nothing here as a refusal from another process's hold, as
// Transient does: a rename over a file another process has open succeeds on
// these systems.
func Held(error) bool { return false }

// IsSharingViolation reports nothing here, as Held does: a rename does not fail
// because another process has the file open.
func IsSharingViolation(error) bool { return false }
