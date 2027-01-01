//go:build !windows

package filehold

// Transient reports nothing here as a refusal that passes in a moment: a
// file that is deleted or renamed goes from its name at once.
func Transient(error) bool { return false }

// Held reports nothing here: a rename over a file that another process has open
// succeeds on these systems.
func Held(error) bool { return false }

// IsSharingViolation reports nothing here, for the reason that Held gives.
func IsSharingViolation(error) bool { return false }
