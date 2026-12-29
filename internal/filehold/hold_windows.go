package filehold

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Transient reports whether err may be a refusal that passes in a moment.
// Windows refuses to open a file whose deletion is pending, until the last
// handle on it closes, with the same "access denied" as a file the user may
// not open, and one that another process holds without sharing it with a
// sharing violation. err does not tell which it is, so a caller tries again
// for a short while and then takes err as it is.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// Held reports whether err is how Windows refuses a rename over, or an open of,
// a file another process holds for a moment: everything Transient takes, plus a
// lock violation. The lock violation is the difference: Transient waits out a
// pending deletion, which fails with access denied or a sharing violation but
// never a lock violation, while a rename over a file a reader or antivirus
// scanner holds does fail that way.
func Held(err error) bool {
	return Transient(err) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// IsSharingViolation reports whether err says another process has the file
// open in a way that forbids renaming it, which antivirus scanners and the
// loader of a starting process do for a moment. It leaves out access denied,
// which a running binary refuses to be replaced with for as long as it runs.
func IsSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
