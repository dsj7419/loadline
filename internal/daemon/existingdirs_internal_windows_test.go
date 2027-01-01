package daemon

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Windows calls a folder on a drive that is away not found, as it does one that
// was deleted. A share takes a network, so none is asked here. os.Stat of a
// folder on one says:
//   - the share's computer does not answer: ERROR_BAD_NETPATH (53), which Go
//     counts as fs.ErrNotExist, as it then does of the share itself;
//   - the computer has no such share: ERROR_BAD_NET_NAME (67), which it does not;
//   - the folder is not there: fs.ErrNotExist, and the share itself is.
func TestCheckDir_OnADrive(t *testing.T) {
	// The junction holds the volume's name alone, as where Windows mounts a
	// volume in a folder.
	onVolume := func(t *testing.T, top, volume string) string {
		t.Helper()
		link := filepath.Join(top, "mounted")
		fspermtest.JunctionHolding(t, link, `\??\`+volume)
		return filepath.Join(link, "loadline-no-such-folder")
	}
	assertFound(t, map[string]dirCase{
		"no folder on a drive that stands for another folder": {func(t *testing.T, top string) string {
			t.Helper()
			return filepath.Join(fspermtest.Subst(t, top), "b")
		}, gone},
		// The folder that the drive and b would name without a separator between
		// them is there.
		"no folder on a drive that stands for a link": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "linked")
			fspermtest.LinkFolder(t, link, makeDir(t, top, "accounts"))
			makeDir(t, top, "accountsb")
			return filepath.Join(fspermtest.Subst(t, link), "b")
		}, gone},
		"a folder on a drive that stands for links to a drive that is away": {func(t *testing.T, top string) string {
			t.Helper()
			accounts, link := makeDir(t, top, "accounts"), filepath.Join(top, "linked")
			fspermtest.LinkFolder(t, link, accounts)
			drive := fspermtest.Subst(t, link)
			filetest.Remove(t, accounts)
			fspermtest.LinkAway(t, accounts)
			return filepath.Join(drive, "b")
		}, noAnswer},
		"a folder on a drive that is away": {func(t *testing.T, _ string) string {
			t.Helper()
			return filepath.Join(fspermtest.AwayDrive(t), "accounts", "b")
		}, noAnswer},
		"a drive that is away": {func(t *testing.T, _ string) string {
			t.Helper()
			return fspermtest.AwayDrive(t)
		}, noAnswer},
		"a link to a drive that is away": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "b")
			fspermtest.JunctionHolding(t, link, `\??\`+fspermtest.AwayDrive(t))
			return link
		}, noAnswer},
		"a link to a link to a drive that is away": {func(t *testing.T, top string) string {
			t.Helper()
			first, second := filepath.Join(top, "first"), filepath.Join(top, "second")
			fspermtest.LinkAway(t, first)
			fspermtest.JunctionHolding(t, second, `\??\`+first)
			return filepath.Join(second, "b")
		}, noAnswer},
		"links that lead to each other": {func(t *testing.T, top string) string {
			t.Helper()
			first, second := filepath.Join(top, "first"), filepath.Join(top, "second")
			fspermtest.JunctionHolding(t, first, `\??\`+second)
			fspermtest.JunctionHolding(t, second, `\??\`+first)
			return first
		}, noAnswer},
		// Windows follows the name of a device, which no program can open as a
		// path.
		"a folder below a link to a device that is not there": {func(t *testing.T, top string) string {
			t.Helper()
			link := filepath.Join(top, "linked")
			fspermtest.JunctionHolding(t, link, `\Device\LoadlineNoSuchDevice\accounts`)
			return filepath.Join(link, "b")
		}, noAnswer},
		"no folder on a volume mounted in a folder": {func(t *testing.T, top string) string {
			t.Helper()
			return onVolume(t, top, volumeOf(t, top))
		}, gone},
		"a folder on a mounted volume that is away": {func(t *testing.T, top string) string {
			t.Helper()
			return onVolume(t, top, `Volume{0f0f0f0f-0f0f-0f0f-0f0f-0f0f0f0f0f0f}\`)
		}, noAnswer},
	})
}

// volumeOf returns the name of the volume that holds path, as Volume{…}\.
func volumeOf(t *testing.T, path string) string {
	t.Helper()
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		t.Fatal(err)
	}
	name := make([]uint16, windows.MAX_PATH)
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &name[0], windows.MAX_PATH); err != nil {
		t.Fatalf("the name of the volume that holds %s: %v", path, err)
	}
	return windows.UTF16ToString(name)[len(`\\?\`):]
}
