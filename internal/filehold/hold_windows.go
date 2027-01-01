package filehold

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Transient reports whether err may be a refusal that passes in a moment.
// Windows answers "access denied" to a rename over a file that another process
// has open, and to an open of one whose deletion is pending, until the last
// handle on it closes. It answers with a sharing violation to a rename, a
// removal or an open of a file that another process has open and does not share
// for that. A file that the user has no right to gives "access denied" too, so
// a caller tries again for a short while and then takes err as it is.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || IsSharingViolation(err)
}

// IsSharingViolation reports whether err says that another process has the file
// open in a way that forbids renaming it, as a virus scanner or the loader of a
// starting process does for a moment. It leaves out access denied, with which
// Windows refuses to replace a running binary for as long as it runs.
func IsSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
