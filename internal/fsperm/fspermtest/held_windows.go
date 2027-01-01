package fspermtest

import (
	"errors"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// IsSharingViolation reports whether err is Windows refusing to open a file
// that another handle holds in a way that excludes the open.
func IsSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// HoldAsRenaming opens path, a file or a folder, with delete access, sharing
// everything, as a rename that has just moved it into place still holds it. Go
// opens files to read, and folders to list, without sharing delete access, so
// until the handle closes, that fails with a sharing violation. The test's end
// closes it.
func HoldAsRenaming(tb testing.TB, path string) (release func()) {
	tb.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		tb.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		tb.Fatalf("hold %s: %v", path, err)
	}
	var once sync.Once
	release = func() { once.Do(func() { _ = windows.CloseHandle(handle) }) }
	tb.Cleanup(release)
	return release
}

// Unreadable keeps the test itself from reading the file at path, which its
// folder still lists, until the test ends.
func Unreadable(tb testing.TB, path string) {
	tb.Helper()
	HoldAsRenaming(tb, path)
}
