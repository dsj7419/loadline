package fsperm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// notDir never adds to what fs.ErrNotExist already covers here: a file where
// a folder belongs makes Windows answer ERROR_PATH_NOT_FOUND, which os.Stat
// gives as fs.ErrNotExist, so exists reads such a path as not made yet.
func notDir(error) bool { return false }

// IsNameSurrogate reports whether path itself is a link that stands for
// another path, such as a symbolic link or a junction, which can be followed
// to say where it leads. A cloud file, a deduplicated file and a reparse
// point of a kind Loadline does not know are none.
func IsNameSurrogate(path string) (bool, error) {
	entry, err := Inspect(path)
	return entry.Reparse == NameSurrogate, err
}

// The reparse tags, and parts of them, that Loadline tells apart (winnt.h).
const (
	// reparseTagNameSurrogate is set in every tag whose reparse point
	// stands for another name (IsReparseTagNameSurrogate), whoever's tag
	// it is.
	reparseTagNameSurrogate = 0x20000000
	// reparseTagCloud is IO_REPARSE_TAG_CLOUD. IO_REPARSE_TAG_CLOUD_1 to
	// _F are the same tag with a number in the bits of
	// reparseTagCloudNumber.
	reparseTagCloud       = 0x9000001A
	reparseTagCloudNumber = 0xF000
	// reparseTagOneDrive is IO_REPARSE_TAG_ONEDRIVE, which OneDrive gave its
	// files before it kept them through the cloud filter.
	reparseTagOneDrive = 0x80000021
	// reparseTagDedup is IO_REPARSE_TAG_DEDUP.
	reparseTagDedup = 0x80000013
)

// reparseKind tells the kind of a reparse point from its tag.
func reparseKind(tag uint32) ReparseKind {
	switch {
	case tag&reparseTagNameSurrogate != 0:
		return NameSurrogate
	case tag&^reparseTagCloudNumber == reparseTagCloud, tag == reparseTagOneDrive:
		return CloudFile
	case tag == reparseTagDedup:
		return Deduplicated
	}
	return OtherReparse
}

// Inspect tells what path itself is, a link not followed. It reads the
// path's attributes alone, which the folder that holds it lets its lister
// read, so that a file or a link whose own list keeps the user out is read
// too. In a folder that the user may list, only a deletion still pending
// refuses it. In one that they may not, that list alone counts, and
// InspectAsOwner tells what a path is whose list keeps them out.
func Inspect(path string) (Entry, error) {
	handle, err := openItself(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	entry, err := entryOf(handle)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	return entry, nil
}

// follow is Follow.
func follow(path string) (Entry, error) {
	handle, err := openFollowed(path)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	entry, err := entryOf(handle)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	return entry, nil
}

// entryOf tells what handle, which may read its attributes, is open on.
func entryOf(handle windows.Handle) (Entry, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return Entry{}, err
	}
	id, err := readFileID(handle)
	if err != nil {
		return Entry{}, err
	}
	reparse, tag, err := reparseOf(handle, info.FileAttributes)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		Link:    isLink(reparse),
		Reparse: reparse,
		Tag:     tag,
		Folder:  info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		Names:   uint64(info.NumberOfLinks),
		ID:      id,
	}, nil
}

// InspectAsOwner is Inspect for a path in a folder that the user may not
// list, which then does not let them read the path's attributes. It takes the
// right to read the path's permissions instead, which its owner has whatever
// its access list says, unless an OWNER RIGHTS entry says otherwise, and asks
// nothing that takes the right to read its attributes. A path that is being
// deleted it is refused, as Inspect is.
func InspectAsOwner(path string) (Entry, error) {
	handle, err := openItself(path, windows.READ_CONTROL)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info fileStandardInfo
	//nolint:gosec // G103: the call fills exactly the FILE_STANDARD_INFO it is given, of the size it is told
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	id, err := readFileID(handle)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	folder := info.Directory != 0
	reparse, tag, err := storedReparse(handle, folder)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	return Entry{Link: isLink(reparse), Reparse: reparse, Tag: tag, Folder: folder, Names: uint64(info.NumberOfLinks), ID: id}, nil
}

// isLink reports whether a reparse point of kind is a link (Entry.Link).
func isLink(kind ReparseKind) bool { return kind != NotReparse && kind != Deduplicated }

// fileStandardInfo is FILE_STANDARD_INFO, what GetFileInformationByHandleEx
// gives for FileStandardInfo.
type fileStandardInfo struct {
	AllocationSize int64
	EndOfFile      int64
	NumberOfLinks  uint32
	DeletePending  byte
	Directory      byte
}

// fileAttributeTagInfo is FILE_ATTRIBUTE_TAG_INFO, what
// GetFileInformationByHandleEx gives for FileAttributeTagInfo.
type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

// reparseOf tells what kind of reparse point the file handle is open on is,
// and its tag, from attributes, the file's attributes read on that handle.
// The tag is read only from a reparse point: a file system that has none
// need not answer for it.
func reparseOf(handle windows.Handle, attributes uint32) (ReparseKind, uint32, error) {
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return NotReparse, 0, nil
	}
	var info fileAttributeTagInfo
	//nolint:gosec // G103: the call fills exactly the FILE_ATTRIBUTE_TAG_INFO it is given, of the size it is told
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return NotReparse, 0, err
	}
	return reparseKindOf(info.ReparseTag, attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0), info.ReparseTag, nil
}

// reparseKindOf tells the kind of a reparse point that is a file, or when
// folder is set, a folder, from its tag. Deduplication makes files alone
// reparse points, so a folder with its tag is of a kind Loadline does not
// know.
func reparseKindOf(tag uint32, folder bool) ReparseKind {
	kind := reparseKind(tag)
	if kind == Deduplicated && folder {
		return OtherReparse
	}
	return kind
}

// storedReparse is reparseOf for a handle without the right to read the
// attributes of the file, or when folder is set, the folder it is open on. It
// reads the tag from the reparse point itself, which takes no right. The
// handle, opened without the right to wait on it (openItself), is one Windows
// may answer on later, so the call gets an event to wait on instead.
func storedReparse(handle windows.Handle, folder bool) (ReparseKind, uint32, error) {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return NotReparse, 0, err
	}
	defer func() { _ = windows.CloseHandle(event) }()
	// Windows writes to both until the call is done, which can be after
	// DeviceIoControl returns, so neither may move.
	var pinned runtime.Pinner
	defer pinned.Unpin()
	stored := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	pending := &windows.Overlapped{HEvent: event}
	pinned.Pin(&stored[0])
	pinned.Pin(pending)
	var size uint32
	err = windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &stored[0], windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE, nil, pending)
	if err == nil || errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(handle, pending, &size, true)
	}
	switch {
	case errors.Is(err, windows.ERROR_NOT_A_REPARSE_POINT):
		return NotReparse, 0, nil
	case err != nil:
		return NotReparse, 0, err
	case size < 4:
		return NotReparse, 0, windows.ERROR_INVALID_REPARSE_DATA
	}
	// A reparse point's data starts with its tag.
	tag := binary.LittleEndian.Uint32(stored)
	return reparseKindOf(tag, folder), tag, nil
}

// fileIDInfo is FILE_ID_INFO, what GetFileInformationByHandleEx gives for
// FileIdInfo.
type fileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

// readFileID reads the ID of the file handle is open on (fileIDByHandle).
// Tests replace it: no volume at hand gives two files IDs that differ only
// above their low 64 bits, as ReFS can.
var readFileID = func(handle windows.Handle) (FileID, error) {
	return fileIDByHandle(handle, windows.GetFileInformationByHandleEx)
}

// fileIDByHandle reads the ID of the file handle is open on in full, as
// FILE_ID_INFO, which infoEx, GetFileInformationByHandleEx, gives. A volume
// that cannot give it refuses with an error that depends on its file system
// and driver, ERROR_INVALID_PARAMETER, ERROR_NOT_SUPPORTED and
// ERROR_INVALID_FUNCTION among them. So any refusal falls back to the file
// index, from GetFileInformationByHandle, the call Inspect has already made
// on the same handle for the rest of what it tells.
func fileIDByHandle(handle windows.Handle, infoEx func(windows.Handle, uint32, *byte, uint32) error) (FileID, error) {
	var full fileIDInfo
	//nolint:gosec // G103: infoEx fills exactly the FILE_ID_INFO it is given, of the size it is told
	if err := infoEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&full)), uint32(unsafe.Sizeof(full))); err == nil {
		return FullFileID(full.VolumeSerialNumber, full.FileID), nil
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return FileID{}, err
	}
	return indexFileID(uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32|uint64(info.FileIndexLow)), nil
}

// openItself opens path itself, a link not followed, asking for access and
// nothing else. CreateFile asks for SYNCHRONIZE besides, which only a
// file's own list can grant.
func openItself(path string, access uint32) (windows.Handle, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	name, err := windows.NewNTUnicodeString(ntPath(abs))
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var io windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access, &attrs, &io, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	var status windows.NTStatus
	if errors.As(err, &status) {
		// As the Win32 error it stands for, which says "access denied"
		// for a file being deleted and "not found" for one gone.
		return 0, status.Errno()
	}
	return handle, err
}

// ntPath is the name the native API takes for abs, an absolute path.
func ntPath(abs string) string {
	switch {
	case strings.HasPrefix(abs, `\\?\`):
		return `\??\` + abs[len(`\\?\`):]
	case strings.HasPrefix(abs, `\\`):
		return `\??\UNC\` + abs[len(`\\`):]
	}
	return `\??\` + abs
}
