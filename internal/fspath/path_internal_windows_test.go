package fspath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// The path of a volume's root ends in a separator, and that of a share is as
// good without one.
func TestTakenForAnother_PassesEachFolderOfAnOrdinaryPath(t *testing.T) {
	for _, dir := range []string{
		`D:\loadline`, `D:\my work\v1.2\ x\.config\loadline`, `D:\ACMEWO~1\loadline`, `D:\nullify\loadline`,
		`\\server\share`, `\\server\share\loadline`, `\\server\share \work\loadline`,
		`\\?\D:\work\loadline`, `\\?\UNC\server\share\work\loadline`, `\\?\Volume{0a1b2c3d-0000-0000-0000-100000000000}\work\loadline`,
	} {
		for folder := dir; ; folder = filepath.Dir(folder) {
			if err := TakenForAnother(folder); err != nil {
				t.Errorf("TakenForAnother(%s) = %v; want none", folder, err)
			}
			if filepath.Dir(folder) == folder {
				break
			}
		}
	}
}

// A path that the system resolves can have a name that ends in a single dot,
// which Windows drops before a separator too.
func TestTakenForAnother_SaysWhyOfADotBeforeASeparator(t *testing.T) {
	err := TakenForAnother(`D:\open.\loadline`)

	want := `Windows drops the blanks and dots at the end of a name and takes "D:\open.\loadline" for "D:\open\loadline"`
	if err == nil || err.Error() != want {
		t.Errorf("TakenForAnother = %v; want %s", err, want)
	}
}

// GetFinalPathNameByHandle names a folder in the \\?\ form, which
// fsperm.MovableAncestor and what it reports use without the prefix.
func TestDOSPath_TakesOffTheExtendedLengthPrefix(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\C:\Users\me\AppData\Local`: `C:\Users\me\AppData\Local`,
		`\\?\D:\`:                       `D:\`,
		`\\?\UNC\server\share\loadline`: `\\server\share\loadline`,
		`C:\plain`:                      `C:\plain`,
	} {
		if got := dosPath(in); got != want {
			t.Errorf("dosPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every volume has a GUID name, but only one with a drive letter, or a folder
// it is mounted in, has a DOS name for GetFinalPathNameByHandle to give. So a
// volume has no drive letter only when the path on its DOS name could not be
// had and the path on its GUID name could. When neither could, the file
// system cannot say where the path leads at all.
func TestNoDriveLetter(t *testing.T) {
	refused := errors.New("the file system cannot say")
	for _, tt := range []struct {
		name            string
		dosErr, guidErr error
		want            bool
	}{
		{"both names", nil, nil, false},
		{"the DOS name alone", nil, refused, false},
		{"the GUID name alone", windows.ERROR_PATH_NOT_FOUND, nil, true},
		{"neither name", windows.ERROR_PATH_NOT_FOUND, refused, false},
	} {
		if got := noDriveLetter(tt.dosErr, tt.guidErr); got != tt.want {
			t.Errorf("noDriveLetter(%v, %v), %s = %t, want %t", tt.dosErr, tt.guidErr, tt.name, got, tt.want)
		}
	}
}

// writeFiles creates each of paths, holding a byte.
func writeFiles(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// replaceReadFileID makes Inspect read each file's ID with read, for the rest
// of the test.
func replaceReadFileID(t *testing.T, read func(windows.Handle) (FileID, error)) {
	t.Helper()
	previous := readFileID
	readFileID = read
	t.Cleanup(func() { readFileID = previous })
}

// ReFS gives each file a 128-bit ID, and two files' IDs can differ only above
// their low 64 bits. Inspect keeps the whole ID, and tells such files apart.
// No volume at hand numbers files so, so the IDs read are rewritten: the low
// 64 bits the same for every file, and above them, the low 64 bits the real
// IDs differ in.
func TestInspect_TellsApartIDsThatDifferOnlyAboveTheLow64Bits(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "token"), filepath.Join(dir, ".token-9")
	writeFiles(t, a, b)
	readTheVolumes := readFileID
	replaceReadFileID(t, func(handle windows.Handle) (FileID, error) {
		id, err := readTheVolumes(handle)
		if err != nil {
			return FileID{}, err
		}
		var rewritten [16]byte
		copy(rewritten[:8], "sharedlo")
		copy(rewritten[8:], id.id[:8])
		return FullFileID(id.volume, rewritten), nil
	})

	gotA, errA := Inspect(a)
	gotB, errB := Inspect(b)

	if errA != nil || errB != nil {
		t.Fatalf("Inspect = %v, %v", errA, errB)
	}
	if [8]byte(gotA.ID.id[:8]) != [8]byte(gotB.ID.id[:8]) {
		t.Fatalf("the IDs read differ in their low 64 bits, %+v and %+v, so the test proves nothing", gotA.ID, gotB.ID)
	}
	if gotA.ID == gotB.ID {
		t.Errorf("Inspect(%s).ID = Inspect(%s).ID = %+v; want two files told apart by the bits above the low 64", a, b, gotA.ID)
	}
	if again, err := Inspect(a); err != nil || again.ID != gotA.ID {
		t.Errorf("Inspect(%s) again = %+v, %v; want the same ID, %+v", a, again, err, gotA.ID)
	}
}

// indexOf returns the ID of path as its file index and the volume's 32-bit
// serial number give it.
func indexOf(t *testing.T, path string) FileID {
	t.Helper()
	handle, err := OpenItself(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		t.Fatal(err)
	}
	return indexFileID(uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32|uint64(info.FileIndexLow))
}

// NTFS gives every file its full ID: its file index widened to 128 bits,
// beside the volume's 64-bit serial number, whose low 32 bits are the serial
// number that comes with the index. Inspect reads that full ID there, each
// number where FILE_ID_INFO keeps it, rather than falling back.
func TestInspect_ReadsTheFullIDOnNTFS(t *testing.T) {
	dir := t.TempDir()
	if fileSystem := fileSystemOf(t, dir); fileSystem != "NTFS" {
		t.Skipf("%s is on %s, not NTFS", dir, fileSystem)
	}
	file := filepath.Join(dir, "token")
	writeFiles(t, file)
	index := indexOf(t, file)

	got, err := Inspect(file)

	if err != nil || got.ID.form != fullID || got.ID.id != index.id || got.ID.volume&0xffffffff != index.volume {
		t.Errorf("Inspect = %+v, %v; want the full ID, of the same numbers as the index %+v", got, err, index)
	}
}

// The full ID comes from a call that a volume refuses when it cannot give
// it, with an error that depends on its file system and driver. Whatever the
// refusal, Inspect reads the file index instead, as it did before it read the
// full ID, so it works wherever it worked then.
func TestInspect_FallsBackToTheFileIndexWhenTheFullIDCannotBeRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	writeFiles(t, file)
	want := indexOf(t, file)

	for name, refusal := range map[string]windows.Errno{
		"ERROR_INVALID_PARAMETER":    windows.ERROR_INVALID_PARAMETER,
		"ERROR_NOT_SUPPORTED":        windows.ERROR_NOT_SUPPORTED,
		"ERROR_INVALID_FUNCTION":     windows.ERROR_INVALID_FUNCTION,
		"ERROR_ACCESS_DENIED":        windows.ERROR_ACCESS_DENIED,
		"ERROR_CALL_NOT_IMPLEMENTED": windows.ERROR_CALL_NOT_IMPLEMENTED,
	} {
		t.Run(name, func(t *testing.T) {
			refuses := func(windows.Handle, uint32, *byte, uint32) error { return refusal }
			replaceReadFileID(t, func(handle windows.Handle) (FileID, error) { return fileIDByHandle(handle, refuses) })

			got, err := Inspect(file)

			if err != nil || got.ID != want || got.Names != 1 || got.Link || got.Folder {
				t.Errorf("Inspect = %+v, %v; want a file of one name whose ID is its index, %+v", got, err, want)
			}
		})
	}
}

// ReFS, which a Dev Drive uses, numbers files with 128 bits. On a ReFS volume
// Inspect reads every ID in full: two files differ, and a file's second name
// has its ID. CI makes such a volume and names a folder on it in
// LOADLINE_TEST_REFS_DIR.
func TestInspect_OnReFS(t *testing.T) {
	dir := reFSDir(t)
	a, b, second := filepath.Join(dir, "token"), filepath.Join(dir, ".token-9"), filepath.Join(dir, "second")
	writeFiles(t, a, b)
	if err := os.Link(a, second); err != nil {
		t.Fatalf("give %s a second name on ReFS: %v", a, err)
	}

	ids := make(map[string]FileID)
	for _, path := range []string{a, b, second} {
		got, err := Inspect(path)
		if err != nil {
			t.Fatalf("Inspect(%s): %v", path, err)
		}
		if got.ID.form != fullID {
			t.Errorf("Inspect(%s).ID = %+v; want it read in full", path, got.ID)
		}
		ids[path] = got.ID
	}

	if ids[a] == ids[b] {
		t.Errorf("Inspect(%s).ID = Inspect(%s).ID = %+v; want two files told apart", a, b, ids[a])
	}
	if ids[second] != ids[a] {
		t.Errorf("Inspect(%s).ID = %+v; want its file's ID, %+v", second, ids[second], ids[a])
	}
}

// reFSDir returns a new folder inside the one LOADLINE_TEST_REFS_DIR names,
// removed when the test ends. It skips the test when the variable is unset or
// empty. Once it is set, whoever set it means the test to run there, so a
// folder that is missing, is not on ReFS, or cannot hold a new folder fails
// the test rather than letting it pass untested.
func reFSDir(t *testing.T) string {
	t.Helper()
	root := os.Getenv("LOADLINE_TEST_REFS_DIR")
	if root == "" {
		t.Skip("LOADLINE_TEST_REFS_DIR is unset; set it to a folder on a ReFS volume, such as a Dev Drive, to run this test")
	}
	info, err := os.Stat(root) //nolint:gosec // G703: root is the folder whoever runs the tests sets aside for them
	switch {
	case err != nil:
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) names no folder: %v", root, err)
	case !info.IsDir():
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) names a file, not a folder", root)
	}
	if fileSystem := fileSystemOf(t, root); fileSystem != "ReFS" {
		t.Fatalf("LOADLINE_TEST_REFS_DIR (%s) is on %s, not ReFS", root, fileSystem)
	}
	dir, err := os.MkdirTemp(root, "inspect-")
	if err != nil {
		t.Fatalf("make a folder in LOADLINE_TEST_REFS_DIR (%s): %v", root, err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil { //nolint:gosec // G703: dir is the folder made above for this test alone
			t.Errorf("remove %s: %v", dir, err)
		}
	})
	return dir
}

// A reparse point's tag says what kind it is. One that stands for another
// name leads elsewhere, whoever's it is; the cloud's and deduplication's are
// Microsoft's own; every other kind is one Loadline does not know.
func TestReparseKind_FromTag(t *testing.T) {
	for _, tt := range []struct {
		name string
		tag  uint32
		want ReparseKind
	}{
		{"SYMLINK", 0xA000000C, NameSurrogate},
		{"MOUNT_POINT, a junction", 0xA0000003, NameSurrogate},
		{"LX_SYMLINK", 0xA000001D, NameSurrogate},
		{"a third party's that stands for another name", 0x2000ABCD, NameSurrogate},
		{"CLOUD", 0x9000001A, CloudFile},
		{"CLOUD_1", 0x9000101A, CloudFile},
		{"CLOUD_3, a sync root's", 0x9000301A, CloudFile},
		{"CLOUD_4, a placeholder file's", 0x9000401A, CloudFile},
		{"CLOUD_6, a placeholder folder's", 0x9000601A, CloudFile},
		{"CLOUD_F", 0x9000F01A, CloudFile},
		{"ONEDRIVE", 0x80000021, CloudFile},
		{"DEDUP", 0x80000013, Deduplicated},
		{"APPEXECLINK", 0x8000001B, OtherReparse},
		{"WCI", 0x80000018, OtherReparse},
		{"STORAGE_SYNC, Azure File Sync's", 0x8000001E, OtherReparse},
		{"PROJFS, one bit from CLOUD", 0x9000001C, OtherReparse},
		{"a third party's", 0x0000ABCD, OtherReparse},
	} {
		if got := reparseKind(tt.tag); got != tt.want {
			t.Errorf("reparseKind(0x%08X, %s) = %v, want %v", tt.tag, tt.name, got, tt.want)
		}
	}
}

// replaceSyncRootQuestion makes SyncRoot ask proc, for the rest of the test.
func replaceSyncRootQuestion(t *testing.T, proc *windows.LazyProc) {
	t.Helper()
	previous := procCfGetSyncRootInfoByPath
	procCfGetSyncRootInfoByPath = proc
	t.Cleanup(func() { procCfGetSyncRootInfoByPath = previous })
}

// A Windows without the Cloud Files API, or with one that lacks the call,
// keeps no folder in sync through it. SyncRoot answers not under, and says
// why, rather than fail, or call what is not there.
func TestSyncRoot_AnswersNotUnderWithoutTheCloudFilesAPI(t *testing.T) {
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		proc *windows.LazyProc
		want windows.Errno
	}{
		"no cldapi.dll":                    {windows.NewLazySystemDLL("cldapi-missing.dll").NewProc("CfGetSyncRootInfoByPath"), windows.ERROR_MOD_NOT_FOUND},
		"no CfGetSyncRootInfoByPath in it": {windows.NewLazySystemDLL("cldapi.dll").NewProc("CfGetSyncRootInfoByPathMissing"), windows.ERROR_PROC_NOT_FOUND},
	} {
		t.Run(name, func(t *testing.T) {
			replaceSyncRootQuestion(t, tt.proc)

			root, provider, under, err := SyncRoot(dir)

			if under || root != "" || provider != "" || !errors.Is(err, tt.want) {
				t.Errorf("SyncRoot = %q, %q, %t, %v; want not under, for %v", root, provider, under, err, tt.want)
			}
		})
	}
}

// Windows says a path is in a sync root, and names the service, but not the
// root's path, which SyncRoot finds among the folders that really hold the
// path. When it cannot find it, as when the path cannot be resolved, it
// still answers under, and leaves the root unnamed rather than name a folder
// that is not the root.
func TestSyncRoot_LeavesTheRootUnnamedWhenItCannotFindIt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Cloud")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.RegisterSyncRoot(t, root, "Example Drive")
	dir := filepath.Join(root, "loadline")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	previous := finalPath
	finalPath = func(string) (string, error) { return "", errors.New("the file system cannot say") }
	t.Cleanup(func() { finalPath = previous })

	for _, path := range []string{root, dir, filepath.Join(dir, "not", "made", "yet")} {
		got, provider, under, err := SyncRoot(path)

		if err != nil || !under || provider != "Example Drive" || got != "" {
			t.Errorf("SyncRoot(%s) = %q, %q, %t, %v; want under no named root, of Example Drive", path, got, provider, under, err)
		}
	}
}

// fileSystemOf names the file system of the volume that holds path, such as
// NTFS or ReFS.
func fileSystemOf(t *testing.T, path string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var volume, fileSystem [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumePathName(name, &volume[0], uint32(len(volume))); err != nil {
		t.Fatalf("find the volume that holds %s: %v", path, err)
	}
	if err := windows.GetVolumeInformation(&volume[0], nil, 0, nil, nil, nil, &fileSystem[0], uint32(len(fileSystem))); err != nil {
		t.Fatalf("read the file system of %s: %v", windows.UTF16ToString(volume[:]), err)
	}
	return windows.UTF16ToString(fileSystem[:])
}

// Resolved gives a path as fsperm.InProfile judges it: each link followed, each
// short name in full, and the part that does not exist yet as written.
func TestResolved(t *testing.T) {
	root := t.TempDir()
	long := filepath.Join(root, "a folder with a long name")
	target := filepath.Join(root, "target")
	for _, dir := range []string{long, target} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	short := fspermtest.ShortName(t, long)
	fspermtest.Junction(t, filepath.Join(root, "link"), target)
	heldRoot, err := FinalPath(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, path, want string
		short            bool
	}{
		{name: "a folder by its own names", path: long, want: filepath.Join(heldRoot, "a folder with a long name")},
		{
			name: "a path not made yet, by a short name", path: filepath.Join(short, "loadline"), short: true,
			want: filepath.Join(heldRoot, "a folder with a long name", "loadline"),
		},
		{name: "a path not made yet, through a junction", path: filepath.Join(root, "link", "loadline"), want: filepath.Join(heldRoot, "target", "loadline")},
		{name: "a path not made yet, with a separator at its end", path: filepath.Join(root, "loadline") + `\`, want: filepath.Join(heldRoot, "loadline")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.short && short == long {
				t.Skipf("the volume of %s makes no 8.3 short names (fsutil 8dot3name query shows it)", root)
			}

			got, err := Resolved(tt.path)

			if err != nil || got != tt.want {
				t.Errorf("Resolved(%s) = %q, %v; want %q", tt.path, got, err, tt.want)
			}
		})
	}
}
