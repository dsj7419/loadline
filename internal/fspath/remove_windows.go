package fspath

import (
	"fmt"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setFileInformation is SetFileInformationByHandle. Tests replace it: every volume
// at hand knows the newer way to delete.
var setFileInformation = windows.SetFileInformationByHandle

func removeFolder(path string, id FileID) error {
	handle, err := OpenItself(path, windows.DELETE)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	now, err := readFileID(handle)
	switch {
	case err != nil:
		return err
	case now != id:
		return fmt.Errorf("another has its place: %w", fs.ErrNotExist)
	}
	return DeleteOpened(handle)
}

// DeleteOpened deletes the file, link or empty folder that handle is open on.
// Windows refuses a folder that holds anything.
func DeleteOpened(handle windows.Handle) error {
	// The name is free at once, even while another program, such as a virus
	// scanner, has it open too, and the read-only attribute keeps nothing and
	// stays set. It is a link's own, not its target's, and a file has it under
	// every name. Not every file system can do that, nor every Windows.
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	//nolint:gosec // G103: the call reads exactly the FILE_DISPOSITION_INFO_EX it is given, of the size it is told
	if err := setFileInformation(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags))); err == nil {
		return nil
	}
	// FILE_DISPOSITION_INFO is one BOOLEAN. The name goes when the last handle
	// closes, and what is read-only is refused and stays.
	remove := byte(1)
	return setFileInformation(handle, windows.FileDispositionInfo, &remove, 1)
}
