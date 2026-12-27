package fslink

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

var hardLinkRefusals = []hardLinkRefusal{
	{windows.ERROR_NOT_SAME_DEVICE, true},
	{windows.ERROR_INVALID_FUNCTION, true},
	{windows.ERROR_NOT_SUPPORTED, true},
	{windows.ERROR_ACCESS_DENIED, false},
	{windows.ERROR_DISK_FULL, false},
}

func TestLinkDir_MakesAJunction(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)

	mustLinkDir(t, link, target)

	got, err := fsperm.Inspect(link)
	if err != nil || got.Tag != windows.IO_REPARSE_TAG_MOUNT_POINT || !got.Folder {
		t.Errorf("Inspect(%s) = %+v, %v; want a folder with the tag IO_REPARSE_TAG_MOUNT_POINT", link, got, err)
	}
}

func TestLinkDir_TargetWithSpacesAndUnicode(t *testing.T) {
	for _, name := range []string{"shared files of acme", "Überprüfung – 共有 📁", "100% & 'quoted'"} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, name), filepath.Join(top, name+" link")
			folderAt(t, target)

			mustLinkDir(t, link, target)

			if got, err := Target(link); err != nil || got != target {
				t.Errorf("Target = %q, %v; want %q", got, err, target)
			}
			if !sameFolder(t, link, target) {
				t.Errorf("%s does not lead to %s", link, target)
			}
		})
	}
}

// The target is written into the junction as the system takes it, so each
// spelling of a folder that opens it makes a junction that leads there.
func TestLinkDir_TargetSpelledAnotherWay(t *testing.T) {
	top := t.TempDir()
	target := filepath.Join(top, "shared")
	folderAt(t, target)

	for name, spelled := range map[string]string{
		"forward slashes":      filepath.ToSlash(target),
		"a trailing separator": target + `\`,
		"a trailing dot":       target + ".",
		"the long-path prefix": `\\?\` + target,
		"parent folders":       top + `\skills\..\shared`,
	} {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "skills")
			mustLinkDir(t, link, spelled)
			if got, err := Target(link); err != nil || got != target {
				t.Errorf("Target = %q, %v; want %q", got, err, target)
			}
			if !sameFolder(t, link, target) {
				t.Errorf("%s does not lead to %s", link, target)
			}
		})
	}
}

// The link is made at the path the system reads, which every other program
// finds it by.
func TestLinkDir_AtAPathSpelledAnotherWay(t *testing.T) {
	for name, suffix := range map[string]string{"a trailing separator": `\`, "a trailing dot": ".", "a trailing space": " "} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)

			mustLinkDir(t, link+suffix, target)
			if got, err := Target(link); err != nil || got != target {
				t.Errorf("Target = %q, %v; want %q", got, err, target)
			}
			if err := RemoveLink(link + suffix); err != nil {
				t.Errorf("RemoveLink = %v", err)
			}
			if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the link after RemoveLink: %v; want fs.ErrNotExist", err)
			}
		})
	}
}

// longFolder makes a folder in top whose path is over n characters long.
func longFolder(t *testing.T, top string, n int) string {
	t.Helper()
	path := top
	for len(path) <= n {
		path = filepath.Join(path, strings.Repeat("long", 60))
	}
	folderAt(t, path)
	return path
}

func TestLinks_LongerThanMaxPath(t *testing.T) {
	top := t.TempDir()
	target := longFolder(t, filepath.Join(top, "shared"), 2*windows.MAX_PATH)
	link := filepath.Join(longFolder(t, filepath.Join(top, "account"), 2*windows.MAX_PATH), "skills")

	mustLinkDir(t, link, target)

	if got, err := Target(link); err != nil || got != target {
		t.Errorf("Target = %q, %v; want %q", got, err, target)
	}
	if err := RemoveLink(link); err != nil {
		t.Errorf("RemoveLink = %v", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link after RemoveLink: %v; want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(filepath.Join(target, "notes.md")); err != nil {
		t.Errorf("the target's file after RemoveLink: %v", err)
	}
}

// A junction holds its target twice in at most 16 KiB.
func TestLinkDir_RefusesATargetTooLongForAJunction(t *testing.T) {
	top := t.TempDir()
	target, link := longFolder(t, filepath.Join(top, "shared"), 4090), filepath.Join(top, "skills")

	if err := LinkDir(link, target); !errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) {
		t.Errorf("LinkDir = %v; want ERROR_FILENAME_EXCED_RANGE", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link: %v; want fs.ErrNotExist", err)
	}
}

// A junction leads to a folder on a drive of this computer alone. The names
// say that they lead elsewhere, so no server is asked for them.
func TestLinkDir_RefusesATargetNoJunctionLeadsTo(t *testing.T) {
	for _, tt := range []struct {
		target string
		want   error
	}{
		{`\\server.example\share\skills`, ErrNetworkTarget},
		{`//server.example/share/skills`, ErrNetworkTarget},
		{`\\?\UNC\server.example\share\skills`, ErrNetworkTarget},
		{`\\?\unc\server.example\share\skills`, ErrNetworkTarget},
		{`\\?\Volume{0f0f0f0f-0f0f-0f0f-0f0f-0f0f0f0f0f0f}\skills`, fsperm.ErrNoDriveLetter},
		{`\\.\pipe\skills`, fsperm.ErrNoDriveLetter},
	} {
		link := filepath.Join(t.TempDir(), "skills")
		if err := LinkDir(link, tt.target); !errors.Is(err, tt.want) {
			t.Errorf("LinkDir to %s = %v; want %v", tt.target, err, tt.want)
		}
		if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the link to %s: %v; want fs.ErrNotExist", tt.target, err)
		}
	}
}

// A drive letter can stand for a share, and so can a link on the way. Only
// the path that the system opens shows it.
func TestLinkDir_RefusesADriveThatIsAShare(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	before := filetest.Tree(t, top)
	previous := finalPath
	finalPath = func(string) (string, error) { return `\\server.example\share\skills`, nil }
	t.Cleanup(func() { finalPath = previous })

	if err := LinkDir(link, target); !errors.Is(err, ErrNetworkTarget) {
		t.Errorf("LinkDir = %v; want ErrNetworkTarget", err)
	}
	filetest.WantTree(t, top, before)
}

// The folder that LinkDir makes, to turn it into a junction, goes again when
// that fails, as on a file system without junctions.
func TestLinkDir_RemovesTheFolderItMadeWhenItFails(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	before := filetest.Tree(t, top)
	made := false
	replaceSetReparsePoint(t, func(windows.Handle, []byte) error {
		_, err := os.Lstat(link)
		made = err == nil
		return windows.ERROR_INVALID_FUNCTION
	})

	if err := LinkDir(link, target); !errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		t.Errorf("LinkDir = %v; want ERROR_INVALID_FUNCTION", err)
	}
	if !made {
		t.Error("no folder was there to turn into a junction, so the test proves nothing")
	}
	filetest.WantTree(t, top, before)
}

// A file that someone puts into the folder before it is a junction keeps the
// folder from becoming one, and from being removed.
func TestLinkDir_KeepsAFilePutIntoTheFolderItMade(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	previous := setReparsePoint
	replaceSetReparsePoint(t, func(folder windows.Handle, data []byte) error {
		fileAt(t, filepath.Join(link, "notes.md"))
		return previous(folder, data)
	})

	if err := LinkDir(link, target); !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		t.Errorf("LinkDir = %v; want ERROR_DIR_NOT_EMPTY", err)
	}
	if got, err := os.ReadFile(filepath.Join(link, "notes.md")); err != nil || string(got) != "notes.md" {
		t.Errorf("the file holds %q, %v; want it kept", got, err)
	}
}

func replaceSetReparsePoint(t *testing.T, set func(windows.Handle, []byte) error) {
	t.Helper()
	previous := setReparsePoint
	setReparsePoint = set
	t.Cleanup(func() { setReparsePoint = previous })
}

// Windows makes a symbolic link only for an administrator or a developer, so
// this runs in CI, and is skipped where neither is signed in.
func TestLinkDir_DirectorySymlinkWhereElevated(t *testing.T) {
	top := t.TempDir()
	shared, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, shared)
	fspermtest.Symlink(t, link, shared)
	if got, err := fsperm.Inspect(link); err != nil || got.Tag != windows.IO_REPARSE_TAG_SYMLINK || !got.Folder {
		t.Fatalf("Inspect(%s) = %+v, %v; want a directory symbolic link, or the test proves nothing", link, got, err)
	}
	before := filetest.Tree(t, top)

	if err := LinkDir(link, shared); !errors.Is(err, fs.ErrExist) {
		t.Errorf("LinkDir where the symbolic link is = %v; want fs.ErrExist", err)
	}
	filetest.WantTree(t, top, before)

	through := filepath.Join(top, "agents")
	if err := LinkDir(through, filepath.Join(link, "harbor-api")); err != nil {
		t.Errorf("LinkDir to a folder reached through the symbolic link = %v", err)
	} else if !sameFolder(t, through, filepath.Join(shared, "harbor-api")) {
		t.Errorf("%s does not lead to the folder that the symbolic link leads to", through)
	}

	if err := RemoveLink(link); err != nil {
		t.Errorf("RemoveLink of the symbolic link = %v", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the symbolic link after RemoveLink: %v; want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(filepath.Join(shared, "harbor-api", "history.jsonl")); err != nil {
		t.Errorf("the target's file after RemoveLink: %v", err)
	}
}

func TestTarget_ReadsAJunctionPowerShellMade(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh.exe")
	if err != nil {
		t.Skipf("PowerShell 7 is not here to make a junction: %v", err)
	}
	// PowerShell writes a short 8.3 name on the way, as the temporary folder's
	// path may hold, in its long form.
	top, err := fsperm.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, link := filepath.Join(top, "shared files"), filepath.Join(top, "skills")
	folderAt(t, target)
	//nolint:gosec // G204: PowerShell is from PATH, and its command is fixed: the paths reach it as variables
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-Command",
		"$null = New-Item -ItemType Junction -Path $env:LINK -Value $env:TARGET -ErrorAction Stop")
	cmd.Env = append(os.Environ(), "LINK="+link, "TARGET="+target, "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("New-Item -ItemType Junction: %v\n%s", err, out)
	}

	if got, err := Target(link); err != nil || got != target {
		t.Errorf("Target = %q, %v; want %q", got, err, target)
	}
	if err := RemoveLink(link); err != nil {
		t.Errorf("RemoveLink = %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "notes.md")); err != nil {
		t.Errorf("the target's file after RemoveLink: %v", err)
	}
}

// The relative target of a symbolic link counts from the link's folder, and
// one that starts with a separator from the root of that folder's volume.
func TestResolveIn(t *testing.T) {
	const folder = `D:\work\account`
	for target, want := range map[string]string{
		`shared`:              `D:\work\account\shared`,
		`..\shared\skills`:    `D:\work\shared\skills`,
		`\acme\skills`:        `D:\acme\skills`,
		`/acme/../harbor-api`: `D:\harbor-api`,
	} {
		if got := resolveIn(folder, target); got != want {
			t.Errorf("resolveIn(%s, %s) = %s; want %s", folder, target, got, want)
		}
	}
}

// A relative target is taken for the path the system follows the link to, from
// what it opens for each path here.
func TestFollowedFrom(t *testing.T) {
	const link, target = `D:\work\account\skills`, `..\shared`
	for _, tt := range []struct {
		name  string
		opens map[string]string
		want  string
	}{
		{"no other link on the way", map[string]string{
			link:                  `D:\work\shared`,
			`D:\work\shared`:      `D:\work\shared`,
			`D:\work\account`:     `D:\work\account`,
			`D:\elsewhere\shared`: `D:\elsewhere\shared`,
		}, `D:\work\shared`},
		{"counted from the folder that holds the link", map[string]string{
			link:                  `D:\elsewhere\shared`,
			`D:\work\shared`:      `D:\work\shared`,
			`D:\work\account`:     `D:\elsewhere\account`,
			`D:\elsewhere\shared`: `D:\elsewhere\shared`,
		}, `D:\elsewhere\shared`},
		{"counted from the folder the path names", map[string]string{
			link:                  `D:\work\shared`,
			`D:\work\shared`:      `D:\work\shared`,
			`D:\work\account`:     `D:\elsewhere\account`,
			`D:\elsewhere\shared`: `D:\elsewhere\shared`,
		}, `D:\work\shared`},
		{"a link that leads nowhere", map[string]string{
			`D:\work\account`: `D:\elsewhere\account`,
		}, `D:\work\shared`},
		{"a link that leads nowhere, though the other reading is there", map[string]string{
			`D:\work\account`:     `D:\elsewhere\account`,
			`D:\elsewhere\shared`: `D:\elsewhere\shared`,
		}, `D:\work\shared`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			previous := finalPath
			finalPath = func(path string) (string, error) {
				if final, ok := tt.opens[path]; ok {
					return final, nil
				}
				return "", fs.ErrNotExist
			}
			t.Cleanup(func() { finalPath = previous })

			if got := followedFrom(link, target); got != tt.want {
				t.Errorf("followedFrom = %s; want %s", got, tt.want)
			}
		})
	}
}

// Links of other makers stand for a path that only they can read, such as a
// symbolic link of the Windows Subsystem for Linux. Such a link is there, and
// a link, whatever Target cannot say of it, and RemoveLink takes it out.
func TestTarget_OfALinkWindowsCannotRead(t *testing.T) {
	for _, tag := range []uint32{fspermtest.TagLXSymlink, fspermtest.TagThirdPartySurrogate} {
		path := filepath.Join(t.TempDir(), "skills")
		fileAt(t, path)
		fspermtest.PlantReparsePoint(t, path, tag)

		got, err := Target(path)
		if err == nil || got != "" || errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotALink) {
			t.Errorf("Target of a link with tag 0x%08X = %q, %v; want an error that neither calls it missing nor no link", tag, got, err)
		}
		if err := RemoveLink(path); err != nil {
			t.Errorf("RemoveLink of a link with tag 0x%08X = %v", tag, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the link with tag 0x%08X after RemoveLink: %v; want fs.ErrNotExist", tag, err)
		}
	}
}

// junctionData is the reparse data of a junction that holds name for the system
// to follow, and shows none.
func junctionData(t *testing.T, name string) []byte {
	t.Helper()
	units, err := windows.UTF16FromString(name)
	if err != nil {
		t.Fatal(err)
	}
	units = append(units, 0)
	size := 2 * len(units)
	data := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, field := range []int{8 + size, 0, 0, size - 4, size - 2, 0} {
		data = binary.LittleEndian.AppendUint16(data, uint16(field)) //nolint:gosec // G115: the names here are a few hundred bytes long
	}
	for _, unit := range units {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	return data
}

// junctionHolding makes link a junction that holds name.
func junctionHolding(t *testing.T, link, name string) {
	t.Helper()
	emptyFolderAt(t, link)
	path, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	data := junctionData(t, name)
	var returned uint32
	//nolint:gosec // G115: the data is a few hundred bytes long
	if err := windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		t.Fatalf("make %s a junction that holds %s: %v", link, name, err)
	}
}

// Windows follows a junction that names its target by the volume's device as it
// follows any other. No path says where it leads, and a whole volume can be
// named the same way, so Target gives no path for it and RemoveLink leaves it.
func TestJunctionThatHoldsADeviceName(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	final, err := fsperm.FinalPath(target)
	if err != nil {
		t.Fatal(err)
	}
	drive, err := windows.UTF16PtrFromString(final[:2])
	if err != nil {
		t.Fatal(err)
	}
	device := make([]uint16, windows.MAX_PATH)
	if _, err := windows.QueryDosDevice(drive, &device[0], windows.MAX_PATH); err != nil {
		t.Fatal(err)
	}
	junctionHolding(t, link, windows.UTF16ToString(device)+final[2:])
	if !sameFolder(t, link, target) {
		t.Fatal("the junction does not lead to its target, so the test proves nothing")
	}
	before := filetest.Tree(t, top)

	if got, err := Target(link); err == nil || got != "" || errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotALink) {
		t.Errorf("Target = %q, %v; want an error that neither calls it missing nor no link", got, err)
	}
	if err := RemoveLink(link); !errors.Is(err, ErrNotALink) {
		t.Errorf("RemoveLink = %v; want ErrNotALink", err)
	}
	filetest.WantTree(t, top, before)
}

// What a junction holds says whether it leads to a folder, or is one that a
// volume is mounted in.
func TestNamesAPath(t *testing.T) {
	const volume = `Volume{0f0f0f0f-0f0f-0f0f-0f0f-0f0f0f0f0f0f}`
	for name, want := range map[string]bool{
		`\??\D:\work\shared`:                         true,
		`\??\D:\`:                                    true,
		`\??\UNC\server.example\share\skills`:        true,
		`\??\unc\server.example\share\skills`:        true,
		`\??\` + strings.ToUpper(volume) + `\work`:   true,
		`\??\` + volume + `\work\shared`:             true,
		`\??\` + volume + `\`:                        false,
		`\??\` + volume:                              false,
		`\??\` + volume + `\\`:                       false,
		`\??\` + strings.ToLower(volume) + `\`:       false,
		`\??\` + strings.ToUpper(volume) + `\`:       false,
		`\\?\` + volume + `\`:                        false,
		`\Device\HarddiskVolume3`:                    false,
		`\Device\HarddiskVolume3\`:                   false,
		`\Device\HarddiskVolume3\work\shared`:        false,
		`\??\GLOBALROOT\Device\HarddiskVolume3\`:     false,
		`\??\GLOBALROOT\Device\HarddiskVolume3\work`: false,
		`\??\HarddiskVolume3\`:                       false,
		`\??\D:`:                                     false,
		`\??\\work`:                                  false,
		`D:\work\shared`:                             false,
		``:                                           false,
	} {
		if got := namesAPath(name); got != want {
			t.Errorf("namesAPath(%s) = %v; want %v", name, got, want)
		}
	}
}

// A name said to lie outside a junction's data is not read, and RemoveLink,
// which then cannot tell what the junction is, leaves it.
func TestFollowedName(t *testing.T) {
	const name = `\??\D:\work\shared`
	data := junctionData(t, name)
	if got, err := followedName(data); err != nil || got != name {
		t.Errorf("followedName = %q, %v; want %q", got, err, name)
	}

	changed := func(at int, value uint16) []byte {
		other := slices.Clone(data)
		binary.LittleEndian.PutUint16(other[at:], value)
		return other
	}
	for problem, malformed := range map[string][]byte{
		"no data":                                   nil,
		"no more than a header":                     data[:8],
		"a name cut off":                            data[:20],
		"a name that starts too late":               changed(8, 0xfffe),
		"a name that is too long":                   changed(10, 0xfffe),
		"the data of a symbolic link":               changed(0, windows.IO_REPARSE_TAG_SYMLINK&0xffff),
		"a name one character longer than the data": changed(10, 2*uint16(len(name))+6),
	} {
		if got, err := followedName(malformed); !errors.Is(err, windows.ERROR_INVALID_REPARSE_DATA) || got != "" {
			t.Errorf("followedName of %s = %q, %v; want ERROR_INVALID_REPARSE_DATA", problem, got, err)
		}
	}
}

// The folder can be the only way to the volume, so RemoveLink leaves it. The
// test mounts the volume without a drive letter that CI makes. While it does,
// that volume has a name that other tests say it has not, and so it runs only
// in the CI step that sets LOADLINE_TEST_MOUNT and runs nothing beside it.
func TestRemoveLink_RefusesAFolderAVolumeIsMountedIn(t *testing.T) {
	if os.Getenv("CI") != "true" || os.Getenv("LOADLINE_TEST_MOUNT") == "" {
		t.Skip("mounts a volume in a folder, so it runs only in the CI step that sets LOADLINE_TEST_MOUNT")
	}
	onVolume := os.Getenv("LOADLINE_TEST_NOLETTER_DIR")
	volume := filepath.VolumeName(onVolume) + `\`
	if !strings.HasPrefix(volume, `\\?\Volume{`) {
		t.Fatalf(`LOADLINE_TEST_NOLETTER_DIR (%s) is not reached by a volume's GUID name, as \\?\Volume{…}\`, onVolume)
	}
	mounted := filepath.Join(t.TempDir(), "projects")
	emptyFolderAt(t, mounted)
	folder, err := windows.UTF16PtrFromString(mounted + `\`)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(volume)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetVolumeMountPoint(folder, name); err != nil {
		t.Fatalf("mount %s in %s: %v", volume, mounted, err)
	}
	t.Cleanup(func() {
		if err := windows.DeleteVolumeMountPoint(folder); err != nil {
			t.Errorf("unmount %s from %s: %v", volume, mounted, err)
		}
	})
	before, err := fsperm.Inspect(mounted)
	if err != nil || before.Reparse != fsperm.NameSurrogate {
		t.Fatalf("Inspect(%s) = %+v, %v; want a link, or the test proves nothing", mounted, before, err)
	}

	if err := RemoveLink(mounted); !errors.Is(err, ErrNotALink) {
		t.Errorf("RemoveLink = %v; want ErrNotALink", err)
	}
	if after, err := fsperm.Inspect(mounted); err != nil || after != before {
		t.Errorf("afterwards the folder is %+v, %v; want it as it was, %+v", after, err, before)
	}
	held, err := os.ReadDir(mounted)
	if err != nil || !slices.ContainsFunc(held, func(entry fs.DirEntry) bool { return entry.Name() == filepath.Base(onVolume) }) {
		t.Errorf("afterwards the folder holds %v, %v; want what the volume holds, %s among it", held, err, filepath.Base(onVolume))
	}
	if got, err := Target(mounted); err != nil || !strings.EqualFold(got, volume) {
		t.Errorf("Target = %q, %v; want the volume, %q", got, err, volume)
	}
}

// Such a point is the user's own file or folder, whose data a cloud service
// or another program may hold elsewhere, and no link to another path.
func TestRemoveLink_RefusesACloudOrOtherReparsePoint(t *testing.T) {
	for name, tag := range map[string]uint32{
		"a cloud file":               fspermtest.TagOneDrive,
		"a deduplicated file":        fspermtest.TagDedup,
		"an app execution alias":     fspermtest.TagAppExecLink,
		"a tag Loadline cannot name": fspermtest.TagThirdParty,
	} {
		for kind, make := range map[string]func(*testing.T, string){"file": fileAt, "folder": emptyFolderAt} {
			t.Run(name+", "+kind, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "skills")
				make(t, path)
				fspermtest.PlantReparsePoint(t, path, tag)
				before, err := fsperm.Inspect(path)
				if err != nil || before.Tag != tag {
					t.Fatalf("Inspect = %+v, %v; want tag 0x%08X, or the test proves nothing", before, err, tag)
				}

				if err := RemoveLink(path); !errors.Is(err, ErrNotALink) {
					t.Errorf("RemoveLink = %v; want ErrNotALink", err)
				}
				if got, err := Target(path); !errors.Is(err, ErrNotALink) {
					t.Errorf("Target = %q, %v; want ErrNotALink", got, err)
				}
				if after, err := fsperm.Inspect(path); err != nil || after != before {
					t.Errorf("afterwards the path is %+v, %v; want it as it was, %+v", after, err, before)
				}
			})
		}
	}
}

// What takes a link's name after RemoveLink looked at it is judged again,
// opened, before it could be removed.
func TestRemoveLink_RefusesWhatTookTheLinksPlace(t *testing.T) {
	for name, make := range map[string]func(*testing.T, string){
		"a file":              fileAt,
		"an empty folder":     emptyFolderAt,
		"a folder with files": folderAt,
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)
			mustLinkDir(t, link, target)
			afterTheLook(t, link, func() {
				filetest.Remove(t, link)
				make(t, link)
			})

			if err := RemoveLink(link); !errors.Is(err, ErrNotALink) {
				t.Errorf("RemoveLink = %v; want ErrNotALink", err)
			}
			if got, err := fsperm.Inspect(link); err != nil || got.Link {
				t.Errorf("afterwards the path is %+v, %v; want what took the link's place", got, err)
			}
		})
	}
}

// A virus scanner or an indexer may have the link open. Its name is free all
// the same once RemoveLink returns, so that another link can take it.
func TestRemoveLink_FreesTheNameOfALinkAnotherProgramHasOpen(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	mustLinkDir(t, link, target)
	open, err := openPath(link, windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(open) }()

	if err := RemoveLink(link); err != nil {
		t.Errorf("RemoveLink = %v", err)
	}
	if err := LinkDir(link, target); err != nil {
		t.Errorf("LinkDir where the link was = %v", err)
	}
}

// refuseTheNewerDeletion makes the system refuse the newer way to delete an
// opened file for the rest of the test, as some file systems do, and returns
// how often it did.
func refuseTheNewerDeletion(t *testing.T) (refused *int) {
	t.Helper()
	previous, refused := setFileInformation, new(int)
	setFileInformation = func(handle windows.Handle, class uint32, buf *byte, size uint32) error {
		if class == windows.FileDispositionInfoEx {
			*refused++
			return windows.ERROR_INVALID_PARAMETER
		}
		return previous(handle, class, buf, size)
	}
	t.Cleanup(func() { setFileInformation = previous })
	return refused
}

// Some file systems know only the older way to delete an opened file. The link
// is gone then once no other program has it open.
func TestRemoveLink_WhereTheNewerDeletionIsUnknown(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)
	mustLinkDir(t, link, target)
	want := filetest.Tree(t, top)
	delete(want, filepath.Base(link))
	refused := refuseTheNewerDeletion(t)
	open, err := openPath(link, windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		t.Fatal(err)
	}

	err = RemoveLink(link)
	_ = windows.CloseHandle(open)

	if err != nil {
		t.Errorf("RemoveLink = %v", err)
	}
	if *refused == 0 {
		t.Error("the newer deletion was never tried, so the test proves nothing")
	}
	filetest.WantTree(t, top, want)
}

// The read-only attribute of a link is the link's own, and does not keep it.
// Only the older deletion refuses such a link, which then stays as it was.
func TestRemoveLink_OfAReadOnlyLink(t *testing.T) {
	for name, older := range map[string]bool{"the newer deletion": false, "the older deletion": true} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
			folderAt(t, target)
			mustLinkDir(t, link, target)
			readOnly(t, link)
			want := filetest.Tree(t, top)

			if older {
				refuseTheNewerDeletion(t)
				if err := RemoveLink(link); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Errorf("RemoveLink = %v; want ERROR_ACCESS_DENIED", err)
				}
			} else {
				delete(want, filepath.Base(link))
				if err := RemoveLink(link); err != nil {
					t.Errorf("RemoveLink = %v", err)
				}
			}
			filetest.WantTree(t, top, want)
		})
	}
}

// readOnly gives path the read-only attribute until the test ends, and checks
// that it has it.
func readOnly(t *testing.T, path string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_NORMAL) })
	wantReadOnly(t, path)
}

func wantReadOnly(t *testing.T, path string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if attributes, err := windows.GetFileAttributes(name); err != nil || attributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		t.Errorf("the attributes of %s are 0x%x, %v; want it read-only", path, attributes, err)
	}
}

// Whoever made a file read-only wants it to stay as it is. The attribute is the
// file's, so clearing it to take one name would clear it for all. Where only
// the older deletion is known, the name stays.
func TestRemoveName_LeavesAReadOnlyFileReadOnly(t *testing.T) {
	for name, older := range map[string]bool{"the newer deletion": false, "the older deletion": true} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			file, second := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl")
			fileAt(t, file)
			if err := HardLink(second, file); err != nil {
				t.Fatal(err)
			}
			readOnly(t, file)
			want := filetest.Tree(t, top)

			if older {
				refuseTheNewerDeletion(t)
				if err := RemoveName(second); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Errorf("RemoveName = %v; want ERROR_ACCESS_DENIED", err)
				}
			} else {
				delete(want, filepath.Base(second))
				if err := RemoveName(second); err != nil {
					t.Errorf("RemoveName = %v", err)
				}
			}
			filetest.WantTree(t, top, want)
			wantReadOnly(t, file)
		})
	}
}

// Another file can take the name once the first has been looked at. The first
// loses the name it was opened by, whatever that is by then.
func TestRemoveName_LeavesAFileThatTookTheName(t *testing.T) {
	top := t.TempDir()
	file, second := filepath.Join(top, "history.jsonl"), filepath.Join(top, "second.jsonl")
	fileAt(t, file)
	fileAt(t, second)
	want := filetest.Tree(t, top)
	filetest.Remove(t, second)
	if err := HardLink(second, file); err != nil {
		t.Fatal(err)
	}
	taken := false
	previous := setFileInformation
	t.Cleanup(func() { setFileInformation = previous })
	setFileInformation = func(handle windows.Handle, class uint32, buf *byte, size uint32) error {
		if !taken {
			taken = true
			if err := os.Rename(second, filepath.Join(top, "moved.jsonl")); err != nil {
				t.Fatal(err)
			}
			fileAt(t, second)
		}
		return previous(handle, class, buf, size)
	}

	if err := RemoveName(second); err != nil || !taken {
		t.Errorf("RemoveName = %v, and the name was taken: %v; want nil, and true", err, taken)
	}
	filetest.WantTree(t, top, want)
}
