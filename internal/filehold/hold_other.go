//go:build !windows

package filehold

// Transient reports nothing here: a file can be renamed, replaced and removed
// while other processes have it open, and its name is free at once.
func Transient(error) bool { return false }

// IsSharingViolation reports nothing here, for the reason that Transient gives.
func IsSharingViolation(error) bool { return false }
