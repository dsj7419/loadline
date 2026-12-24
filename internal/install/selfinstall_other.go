//go:build !windows

package install

// movesRunningBinaryAside is whether replaceFile moves the installed binary
// aside when it cannot be replaced. A running executable can be replaced
// here: what runs it keeps the file it started from.
const movesRunningBinaryAside = false

// Renames do not fail because another process has a file open here, so
// nothing is worth waiting out.

func isSharingViolation(error) bool { return false }

func isHeld(error) bool { return false }
