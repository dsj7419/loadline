package selfinstall_test

// Under LOADLINE_HOME on a drive other than the profile's, such as D:\, whose
// default access list lets every signed-in user modify what is created below
// it, only the user may still change the installed binary, which every hook
// runs, or put another in its place.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/selfinstall"
)

func TestSelfInstall_TheBinaryIsWritableOnlyByTheUser(t *testing.T) {
	dir := filepath.Join(fspermtest.PermissiveDir(t), "loadline")

	exe, err := selfinstall.Install(exetest.Path(t), dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{filepath.FromSlash(exe), filepath.Dir(filepath.FromSlash(exe))} {
		if others := fspermtest.Others(t, path, fspermtest.Write); len(others) > 0 {
			t.Errorf("%s, which every hook runs, can be modified by %s, want only the user", path, strings.Join(others, ", "))
		}
	}
}

func TestSelfInstall_AnUpgradeMakesAnOlderBinDirPrivate(t *testing.T) {
	dir := filepath.Join(fspermtest.PermissiveDir(t), "loadline")
	old := filepath.Join(dir, "bin", "loadline.exe")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	// As an earlier Loadline left it, with what the parent passes down.
	if err := os.WriteFile(old, []byte("an older loadline"), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := selfinstall.Install(exetest.Path(t), dir); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Dir(old)
	entries, err := os.ReadDir(bin)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{bin}
	for _, entry := range entries {
		paths = append(paths, filepath.Join(bin, entry.Name()))
	}
	for _, path := range paths {
		if others := fspermtest.Others(t, path, fspermtest.Write); len(others) > 0 {
			t.Errorf("%s can be modified by %s, want only the user", path, strings.Join(others, ", "))
		}
	}
}

// Two installs at once each copy the binary to a file of their own in bin
// before moving it in. An upgrade finds bin private already and leaves the
// other's file as it is: its access list, which it brought from a shared
// folder as a mark, is not rewritten.
func TestSelfInstall_AnUpgradeLeavesTheFileAnotherInstallIsWritingAlone(t *testing.T) {
	dir := filepath.Join(fspermtest.PermissiveDir(t), "loadline")
	selfInstall(t, writeBinary(t, "loadline v1"), dir)
	inFlight := filepath.Join(dir, "bin", ".loadline-1234.tmp")
	outside := filepath.Join(filepath.Dir(dir), "outside")
	filetest.Write(t, outside, []byte("loadline v2, half copied"))
	if err := os.Rename(outside, inFlight); err != nil {
		t.Fatal(err)
	}
	before := fspermtest.AccessList(t, inFlight)

	selfInstall(t, writeBinary(t, "loadline v3"), dir)

	if after := fspermtest.AccessList(t, inFlight); !after.Equal(before) {
		t.Errorf("the upgrade changed the access list of %s, another install's, from %s to %s", inFlight, before, after)
	}
}

// With LOADLINE_HOME two levels below a folder that lets everyone in, the
// folders that Install creates on the way would inherit "Authenticated Users:
// Modify", which includes DELETE: anyone could move one aside and put a
// bin\loadline.exe of their own at the path every hook runs.
func TestSelfInstall_NoFolderLoadlineCreatesOnTheWayCanBeMovedAside(t *testing.T) {
	parent := fspermtest.PermissiveDir(t)
	home := filepath.Join(parent, "tools", "loadline")

	exe, err := selfinstall.Install(exetest.Path(t), home)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}

	for _, folder := range []string{filepath.Join(parent, "tools"), home} {
		if others := fspermtest.Others(t, folder, windows.DELETE); len(others) > 0 {
			t.Errorf("%s, which Install created above %s, can be deleted or moved aside by %s", folder, exe, strings.Join(others, ", "))
		}
	}
}

// A bin that is a junction, as one left in a data directory that was open
// before: Install must not write the binary every hook runs through it,
// into a folder outside the data directory with an access list of its own.
func TestSelfInstall_RefusesABinJunction(t *testing.T) {
	home := filepath.Join(fspermtest.PermissiveDir(t), "loadline")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	theirs := filepath.Join(fspermtest.PermissiveDir(t), "theirs")
	if err := os.MkdirAll(theirs, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Junction(t, filepath.Join(home, "bin"), theirs)

	_, err := selfinstall.Install(exetest.Path(t), home)

	if err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("Install = %v, want it refused: bin is a link", err)
	}
	if entries, _ := os.ReadDir(theirs); len(entries) > 0 {
		t.Errorf("Install wrote %d entries into %s, where the bin junction points", len(entries), theirs)
	}
}
