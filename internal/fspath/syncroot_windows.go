package fspath

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procCfGetSyncRootInfoByPath is the call of the Cloud Files API that tells
// of the sync root that holds a path. Tests replace it: no Windows at hand
// lacks it.
var procCfGetSyncRootInfoByPath = windows.NewLazySystemDLL("cldapi.dll").NewProc("CfGetSyncRootInfoByPath")

// The classes of what CfGetSyncRootInfoByPath tells of a sync root
// (CF_SYNC_ROOT_INFO_CLASS).
const (
	// syncRootInfoBasic is CF_SYNC_ROOT_INFO_BASIC: the root's 64-bit file
	// ID.
	syncRootInfoBasic = 0
	// syncRootInfoProvider is CF_SYNC_ROOT_INFO_PROVIDER: the service that
	// keeps the root in sync (syncRootProviderInfo).
	syncRootInfoProvider = 2
)

// notUnderSyncRoot is the HRESULT of ERROR_CLOUD_FILE_NOT_UNDER_SYNC_ROOT:
// CfGetSyncRootInfoByPath's answer for a path in no sync root, on a volume
// the cloud filter serves.
const notUnderSyncRoot = 0x80070000 | uint32(windows.ERROR_CLOUD_FILE_NOT_UNDER_SYNC_ROOT)

// syncRootProviderInfo is CF_SYNC_ROOT_PROVIDER_INFO (cfapi.h). It holds no
// pointer, so it is laid out the same on every Windows architecture.
type syncRootProviderInfo struct {
	ProviderStatus  uint32
	ProviderName    [256]uint16
	ProviderVersion [256]uint16
}

// SyncRoot asks Windows whether path is in a sync root, a folder that a cloud
// service such as OneDrive keeps in sync. If so, it returns that folder and the
// name of the service, or "" for the folder when it cannot be found among those
// that hold path. For a path that does not exist yet it asks about the nearest
// folder above it that does, in which it would be made, and finds that folder
// without following a link. Windows answers for where that folder really is,
// each link on the way followed, which is where whatever is made there goes.
//
// under is true only when Windows says so. A path in no sync root is not under
// one, with no error. When Windows cannot answer, err says why: so it is on a
// file system that the cloud filter does not serve, such as exFAT or a network
// share, and on a Windows without the Cloud Files API.
func SyncRoot(path string) (root, provider string, under bool, err error) {
	existing, err := nearestExisting(path)
	if err == nil {
		err = procCfGetSyncRootInfoByPath.Find()
	}
	var name *uint16
	if err == nil {
		name, err = windows.UTF16PtrFromString(existing)
	}
	if err != nil {
		return "", "", false, fmt.Errorf("ask whether %s is kept in sync with the cloud: %w", path, err)
	}
	var info syncRootProviderInfo
	switch hr := syncRootInfo(name, syncRootInfoProvider, &info); hr {
	case 0:
		return syncRootFolder(existing, name), windows.UTF16ToString(info.ProviderName[:]), true, nil
	case notUnderSyncRoot:
		return "", "", false, nil
	default:
		return "", "", false, fmt.Errorf("ask whether %s is kept in sync with the cloud: HRESULT 0x%08X", existing, hr)
	}
}

// syncRootInfo asks CfGetSyncRootInfoByPath what class tells of the sync
// root that holds the path name, into info, the structure class calls for,
// and returns the HRESULT it answers with.
func syncRootInfo[T syncRootProviderInfo | uint64](name *uint16, class uintptr, info *T) uint32 {
	var written uint32
	//nolint:gosec // G103: the call reads the path and writes at most the size of *info there, and how much it wrote at written
	hr, _, _ := procCfGetSyncRootInfoByPath.Call(uintptr(unsafe.Pointer(name)), class, uintptr(unsafe.Pointer(info)),
		unsafe.Sizeof(*info), uintptr(unsafe.Pointer(&written)))
	return uint32(hr) //nolint:gosec // G115: an HRESULT is 32 bits
}

// syncRootFolder names the sync root that holds existing, a folder that
// CfGetSyncRootInfoByPath, asked about the path name, says is in one. Windows
// gives the root's file ID but not its path, so this is the one with that ID
// among the folders that really hold existing. NTFS, the only file system the
// cloud filter serves, keeps that 64-bit ID in the low 64 bits of a file's full
// ID. Each folder is looked at itself, a link not followed. It returns "" when
// the root cannot be found.
func syncRootFolder(existing string, name *uint16) string {
	// CF_SYNC_ROOT_BASIC_INFO, which holds the ID alone.
	var rootID uint64
	if syncRootInfo(name, syncRootInfoBasic, &rootID) != 0 {
		return ""
	}
	held, err := finalPath(existing)
	if err != nil {
		return ""
	}
	for folder := held; ; folder = filepath.Dir(folder) {
		if entry, err := Inspect(folder); err == nil && binary.LittleEndian.Uint64(entry.ID.id[:8]) == rootID {
			return folder
		}
		if filepath.Dir(folder) == folder {
			return ""
		}
	}
}

// nearestExisting returns path, made absolute, or when it does not exist
// yet, the nearest folder above it that does. Each is looked at itself, a
// link not followed, so a link that leads nowhere exists.
func nearestExisting(path string) (string, error) {
	existing, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		_, err := os.Lstat(existing)
		parent := filepath.Dir(existing)
		switch {
		case err == nil:
			return existing, nil
		case !errors.Is(err, fs.ErrNotExist) || parent == existing:
			return "", err
		}
		existing = parent
	}
}
