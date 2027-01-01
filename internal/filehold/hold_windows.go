package filehold

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Transient reports whether err may be a refusal that passes in a moment.
// Windows refuses to open a file whose deletion is pending, until the last
// handle on it closes, with the same "access denied" as a file that the user
// may not open. A sharing violation says that another process has the file open
// and does not share it. err does not tell whether the refusal will pass, so a
// caller tries again for a short while and then takes err as it is.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// Held reports whether err may come from another process's brief hold on a file
// that is to be renamed, replaced or removed. It takes what Transient takes,
// and a lock violation too, with which Windows refuses to read or write a range
// that another process has locked.
func Held(err error) bool {
	return Transient(err) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// IsSharingViolation reports whether err says that another process has the file
// open in a way that forbids renaming it, as a virus scanner or the loader of a
// starting process does for a moment. Like Held, it takes a lock violation too.
// It leaves out access denied, with which Windows refuses to replace a running
// binary for as long as it runs.
func IsSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
