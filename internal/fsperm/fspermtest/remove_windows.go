package fspermtest

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RemoveItself deletes path, an empty folder or a link that the test
// created, whose own list can give its owner nothing. The folder above it
// gives the right to delete it, but not the one to wait on it, which
// os.Remove asks for too, so that a test's temporary folder that holds it
// could not be removed. A path that has gone already is left.
func RemoveItself(tb testing.TB, path string) {
	tb.Helper()
	name, err := windows.NewNTUnicodeString(`\??\` + path)
	if err != nil {
		tb.Fatal(err)
	}
	attrs := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var io windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.DELETE, &attrs, &io, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_DELETE_ON_CLOSE, 0, 0)
	switch {
	case errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND):
		return
	case err != nil:
		tb.Errorf("delete %s: %v", path, err)
		return
	}
	if err := windows.CloseHandle(handle); err != nil {
		tb.Errorf("delete %s: %v", path, err)
	}
}
