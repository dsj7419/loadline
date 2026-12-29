package fspermtest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// Junction makes link a directory junction to target, a folder that is there
// already, on a drive letter, and takes it away when the test ends. Any user
// may make one in a folder they can create directories in, so a junction that
// cannot be made fails the test. Only a volume that can hold no junction at
// all, as one with FAT or exFAT, skips it, except in CI (which sets CI=true),
// where the test must run.
//
// The paths go to the file system as they are, and through no command line,
// where a comma or an ampersand means something else. fslink.LinkDir would do
// the same, but it imports fsperm, whose own tests use this package.
func Junction(tb testing.TB, link, target string) {
	tb.Helper()
	junction(tb, link, target, setReparsePoint)
}

// junction is Junction, with set to make the empty folder at path the reparse
// point that buf describes.
func junction(tb testing.TB, link, target string, set func(path string, buf []byte) error) {
	tb.Helper()
	data, err := mountPointData(target)
	if err == nil {
		err = os.Mkdir(link, 0o700)
	}
	if err != nil {
		tb.Fatalf("make %s a junction to %s: %v", link, target, err)
	}
	tb.Cleanup(func() { _ = os.Remove(link) })
	err = set(link, reparseBuffer(windows.IO_REPARSE_TAG_MOUNT_POINT, data))
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		skiptest.OutsideCI(tb, "the volume that holds %s can hold no junction: %v", link, err)
	}
	if err != nil {
		tb.Fatalf("make %s a junction to %s: %v", link, target, err)
	}
}

// mountPointData is what a junction to the folder target holds after its tag
// (REPARSE_DATA_BUFFER in ntifs.h): where each of two names starts and how long
// it is, and the names, the one the system follows and the one it shows.
func mountPointData(target string) (string, error) {
	// The system follows the name letter for letter, so it has to be the whole
	// path, with the separators Windows uses and without the prefix that only a
	// program's own calls take. Abs would take a dot or a blank off the end of a
	// target that has the prefix, which is whole already.
	held, whole := strings.CutPrefix(target, `\\?\`)
	abs := target
	if !whole {
		var err error
		if abs, err = filepath.Abs(target); err != nil {
			return "", err
		}
		held = abs
	}
	if len(filepath.VolumeName(held)) != len("C:") {
		return "", fmt.Errorf("%s is not on a drive letter", abs)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", abs)
	}
	followed, err := windows.UTF16FromString(`\??\` + held)
	if err != nil {
		return "", err
	}
	shown, err := windows.UTF16FromString(held)
	if err != nil {
		return "", err
	}
	var data []byte
	// Each name ends with a null, which its length leaves out.
	for _, field := range []int{0, 2 * (len(followed) - 1), 2 * len(followed), 2 * (len(shown) - 1)} {
		data = binary.LittleEndian.AppendUint16(data, uint16(field)) //nolint:gosec // G115: Windows refuses a buffer over 16 KiB, which is shorter than any field that overflows
	}
	for _, unit := range slices.Concat(followed, shown) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	return string(data), nil
}
