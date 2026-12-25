//go:build !windows

package fspermtest

// IsSharingViolation is false everywhere but Windows, where an open file can
// refuse other opens.
func IsSharingViolation(error) bool { return false }
