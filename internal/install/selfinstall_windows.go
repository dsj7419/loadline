package install

import (
	"errors"

	"golang.org/x/sys/windows"
)

// movesRunningBinaryAside is whether replaceFile moves the installed binary
// aside when it cannot be replaced: Windows refuses to replace an executable
// that is running, but will rename it.
const movesRunningBinaryAside = true

// isSharingViolation reports whether err says another process has the file
// open in a way that forbids renaming it, which antivirus scanners and the
// loader of a starting process do for a moment. It leaves out access denied,
// which a running binary refuses to be replaced with for as long as it runs.
func isSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
