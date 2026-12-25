package fslink

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// finalPath is fsperm.FinalPath. Tests replace it: no drive at hand stands for
// a network share, and not every user may make a symbolic link.
var finalPath = fsperm.FinalPath

// setReparsePoint makes the empty folder that handle is open on the reparse
// point data describes, a REPARSE_DATA_BUFFER. Tests replace it: every volume
// at hand can hold a junction.
var setReparsePoint = func(handle windows.Handle, data []byte) error {
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}

// setFileInformation is SetFileInformationByHandle. Tests replace it: every
// volume at hand knows the newer way to delete.
var setFileInformation = windows.SetFileInformationByHandle

// readLink returns where the link at path leads, read as entry. Only a
// symbolic link and a junction say so in a form that Windows defines.
func readLink(path string, entry fsperm.Entry) (string, error) {
	if entry.Tag != windows.IO_REPARSE_TAG_SYMLINK && entry.Tag != windows.IO_REPARSE_TAG_MOUNT_POINT {
		// os.Readlink would say that the path does not exist.
		return "", fmt.Errorf("only what made a link with the tag 0x%08X can tell where it leads", entry.Tag)
	}
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	switch {
	case filepath.IsAbs(target):
		return filepath.Clean(target), nil
	case entry.Tag == windows.IO_REPARSE_TAG_MOUNT_POINT:
		// Only a symbolic link has a relative target. A junction that seems to
		// have one holds a name such as \Device\HarddiskVolume3\acme, which
		// Windows follows, but which no program can open as a path.
		return "", fmt.Errorf("the name it holds, %s, cannot be read as a path", target)
	}
	return followedFrom(path, target), nil
}

// followedFrom returns the absolute path that target, the relative target of
// the symbolic link at path, stands for. A ".." in it counts from the folder
// that path names, or from the one that really holds the link when path goes
// through another link: which one depends on the kind of that link. So the
// answer is the one that the system follows the link to. A link that leads
// nowhere tells neither, and gives the first.
func followedFrom(path, target string) string {
	folder := filepath.Dir(path)
	named := resolveIn(folder, target)
	if openTheSame(named, path) {
		return named
	}
	if holder, err := finalPath(folder); err == nil {
		if held := resolveIn(holder, target); openTheSame(held, path) {
			return held
		}
	}
	return named
}

// openTheSame reports whether the system opens one file or folder for a and b.
func openTheSame(a, b string) bool {
	first, err := finalPath(a)
	if err != nil {
		return false
	}
	second, err := finalPath(b)
	return err == nil && first == second
}

// resolveIn returns the path that target, the relative target of a symbolic
// link in folder, stands for. One that starts with a separator counts from the
// root of folder's volume.
func resolveIn(folder, target string) string {
	if target != "" && os.IsPathSeparator(target[0]) {
		return filepath.Clean(filepath.VolumeName(folder) + target)
	}
	return filepath.Join(folder, target)
}

// linkDir makes link a junction to target. The folder that becomes the
// junction is made and opened in one call, and everything after that goes
// through the handle, so nothing that takes its name meanwhile is changed or
// removed in its place.
func linkDir(link, target string) error {
	held, err := junctionTarget(target)
	if err != nil {
		return err
	}
	data, err := mountPoint(held)
	if err != nil {
		return err
	}
	folder, err := makeFolder(link)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(folder) }()
	if err := setReparsePoint(folder, data); err != nil {
		err = fmt.Errorf("make it a junction: %w", err)
		if left := deleteOpened(folder); left != nil {
			return errors.Join(err, fmt.Errorf("remove the folder made for it: %w", left))
		}
		return err
	}
	return nil
}

// junctionTarget returns the path of the folder target as a junction holds it,
// on its drive letter, or why no junction can lead there. Its own path can say
// that it is on a share, and then no server is asked for it. So can the path
// that the system opens for it, through a mapped drive or a link on the way.
func junctionTarget(target string) (string, error) {
	// As the system reads it: a junction's target is taken letter for letter,
	// slashes and trailing dots included.
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if onShare(abs) {
		return "", ErrNetworkTarget
	}
	held := strings.TrimPrefix(abs, `\\?\`)
	if volume := filepath.VolumeName(held); len(volume) != len("C:") {
		return "", fsperm.ErrNoDriveLetter
	}
	if err := requireFolder(abs); err != nil {
		return "", err
	}
	final, err := finalPath(abs)
	if err != nil {
		return "", err
	}
	if onShare(final) {
		return "", ErrNetworkTarget
	}
	return held, nil
}

// onShare reports whether abs, an absolute path, names a network share.
func onShare(abs string) bool {
	return hasPrefixFold(abs, `\\?\UNC\`) ||
		strings.HasPrefix(abs, `\\`) && !strings.HasPrefix(abs, `\\?\`) && !strings.HasPrefix(abs, `\\.\`)
}

// hasPrefixFold is strings.HasPrefix without regard to case, as Windows reads
// a name.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// mountPoint is the REPARSE_DATA_BUFFER (ntifs.h) of a junction to target, an
// absolute path on a drive letter: the tag, the length of what follows the
// first 8 bytes, the place and length of two names, and the names, the one the
// system follows and the one it shows.
func mountPoint(target string) ([]byte, error) {
	followed, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		return nil, err
	}
	shown, err := windows.UTF16FromString(target)
	if err != nil {
		return nil, err
	}
	const header, places = 8, 8
	names := slices.Concat(followed, shown)
	size := header + places + 2*len(names)
	if size > windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE {
		return nil, fmt.Errorf("the target's path is too long for a junction: %w", windows.ERROR_FILENAME_EXCED_RANGE)
	}
	data := binary.LittleEndian.AppendUint32(make([]byte, 0, size), windows.IO_REPARSE_TAG_MOUNT_POINT)
	// Each name ends with a null, which its length leaves out.
	for _, field := range []int{size - header, 0, 0, 2 * (len(followed) - 1), 2 * len(followed), 2 * (len(shown) - 1)} {
		data = binary.LittleEndian.AppendUint16(data, uint16(field)) //nolint:gosec // G115: no field is over size, which is at most 16 KiB
	}
	for _, unit := range names {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	return data, nil
}

// makeFolder makes the folder path and opens it, in one call. It fails with
// fs.ErrExist where anything has that name already, a link that leads nowhere
// included.
func makeFolder(path string) (windows.Handle, error) {
	// NtCreateFile takes a name as it is, so the system reads the path first.
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	parent, err := openPath(filepath.Dir(abs), 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return 0, err
	}
	defer func() { _ = windows.CloseHandle(parent) }()
	name, err := windows.NewNTUnicodeString(filepath.Base(abs))
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var folder windows.Handle
	var io windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&folder, windows.DELETE|windows.FILE_WRITE_ATTRIBUTES|windows.SYNCHRONIZE, &attrs, &io, nil, 0,
		0, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	var status windows.NTStatus
	if errors.As(err, &status) {
		return 0, status.Errno()
	}
	return folder, err
}

// removeLink removes the link at path, judged as entry. It opens the link
// itself, sees that what it opened is a link of the same kind and no mounted
// volume, and has that deleted, whatever has the name by then. RemoveDirectory
// and DeleteFile do the same, but look at nothing in between.
func removeLink(path string, entry fsperm.Entry) error {
	link, err := openPath(path, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(link) }()
	tag, err := reparseTag(link)
	if err != nil {
		return err
	}
	if tag != entry.Tag {
		return ErrNotALink
	}
	if tag == windows.IO_REPARSE_TAG_MOUNT_POINT {
		name, err := junctionName(link)
		if err != nil {
			return err
		}
		if !namesAPath(name) {
			return fmt.Errorf("a volume is mounted there, or may be, by the name %s: %w", name, ErrNotALink)
		}
	}
	return deleteOpened(link)
}

// removeName takes the name path from the file that has it. How many names the
// file has is read on the handle that the name is deleted through.
func removeName(path string) error {
	name, err := openPath(path, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(name) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(name, &info); err != nil {
		return err
	}
	if info.NumberOfLinks < 2 {
		return ErrOnlyName
	}
	return deleteOpened(name)
}

// junctionName returns the name that the junction handle is open on holds, the
// one the system follows.
func junctionName(handle windows.Handle) (string, error) {
	data := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var size uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &data[0], windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE, &size, nil); err != nil {
		return "", err
	}
	return followedName(data[:size])
}

// followedName returns the name that the system follows out of the reparse data
// of a junction, laid out as mountPoint says. A name said to lie outside the
// data gives an error.
func followedName(data []byte) (string, error) {
	const header, places = 8, 8
	if len(data) < header+places || binary.LittleEndian.Uint32(data) != windows.IO_REPARSE_TAG_MOUNT_POINT {
		return "", windows.ERROR_INVALID_REPARSE_DATA
	}
	start := header + places + int(binary.LittleEndian.Uint16(data[header:]))
	end := start + int(binary.LittleEndian.Uint16(data[header+2:]))
	if end > len(data) {
		return "", windows.ERROR_INVALID_REPARSE_DATA
	}
	units := make([]uint16, (end-start)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(data[start+2*i:])
	}
	return windows.UTF16ToString(units), nil
}

// namesAPath reports whether name, the one a junction holds for the system to
// follow, is a path: one on a drive letter or a share, or to a folder on a
// volume given by its GUID name. A volume's GUID name alone is what Windows
// writes where it mounts a volume in a folder. A device name can stand for a
// volume too, and does not tell, so it is no path either.
func namesAPath(name string) bool {
	path, ok := strings.CutPrefix(name, `\??\`)
	switch {
	case !ok:
		return false
	case hasPrefixFold(path, `Volume{`):
		_, folder, _ := strings.Cut(path, `\`)
		return strings.Trim(folder, `\`) != ""
	}
	return hasPrefixFold(path, `UNC\`) || len(path) > 2 && path[1:3] == `:\`
}

// openPath opens path, asking for access and sharing it with everyone.
func openPath(path string, access, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
}

// attributeTagInfo is FILE_ATTRIBUTE_TAG_INFO, what
// GetFileInformationByHandleEx gives for FileAttributeTagInfo.
type attributeTagInfo struct {
	attributes uint32
	reparseTag uint32
}

// reparseTag returns the tag of the reparse point that handle is open on, or 0
// for any other file or folder.
func reparseTag(handle windows.Handle) (uint32, error) {
	var info attributeTagInfo
	//nolint:gosec // G103: the call fills exactly the FILE_ATTRIBUTE_TAG_INFO it is given, of the size it is told
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return 0, err
	}
	if info.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return 0, nil
	}
	return info.reparseTag, nil
}

// deleteOpened deletes the file, link or empty folder that handle is open on.
// Windows refuses a folder that holds anything.
func deleteOpened(handle windows.Handle) error {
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

// saysHardLinkUnsupported reports whether err, from os.Link, says that the
// file system cannot make the hard link.
func saysHardLinkUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}
