package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

// openHeld opens path the way the server holds the history: without the right
// to delete it, so that its folder cannot be renamed while it is open. It
// returns a function that lets go of it, once, and lets go at the test's end.
func openHeld(t *testing.T, path string) func() {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold %s open as the server holds the history: %v", path, err)
	}
	letGo := sync.OnceFunc(func() { _ = windows.CloseHandle(h) })
	t.Cleanup(letGo)
	return letGo
}

// Following the refusal of a file of Loadline's whose owner cannot be read,
// and that may hold the user's own data, to the letter: the user runs loadline
// stop, which works though the file is there, renames the data directory
// aside, which keeps all it holds, and runs loadline install, which makes a
// new, private directory. Nothing of the old one is lost.
func TestInstall_ReplacesALockedDataDirectoryTheUserStopsAndRenamesAside(t *testing.T) {
	home, dir, fake := handOverHome(t, servertest.Late)
	user := map[string]string{
		filepath.Join(home, "loadline.db"):  "the user's history",
		filepath.Join(home, "loadline.log"): "a log of the user's",
	}
	writeAll(t, user)
	// A file of Loadline's whose owner cannot be read: a case the refusal
	// sends to stop and rename, since it may hold the user's own data.
	locked := filepath.Join(home, "loadline.log")
	fspermtest.SetAccessListAsIs(t, locked, "D:P(A;;CC;;;OW)")
	t.Cleanup(func() { _ = fsperm.ClearExplicit(locked) })

	// The running server holds the history, so the directory cannot be renamed
	// until it stops. The fake lets go of it as it stops.
	fake.LetGo = openHeld(t, filepath.Join(home, "loadline.db"))

	aside := home + "-aside"
	if err := os.Rename(home, aside); err == nil {
		t.Fatal("renamed the data directory while the server held the history, want it refused until the server stops")
	}

	if got := run(t, "stop"); got.code != 0 || !strings.Contains(got.stdout, "Stopped the Loadline server") {
		t.Fatalf("loadline stop = %d, stdout %q, stderr %q; want it to stop the server though the locked file is there",
			got.code, got.stdout, got.stderr)
	}

	if err := os.Rename(home, aside); err != nil {
		t.Fatalf("rename the data directory aside once the server has stopped: %v", err)
	}
	t.Cleanup(func() {
		_ = fsperm.ClearExplicit(filepath.Join(aside, "loadline.log"))
		_ = os.RemoveAll(aside)
	})

	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install once the data directory is renamed aside = %d, stderr %q", got.code, got.stderr)
	}
	assertOnlyTheUser(t, home)

	// Nothing lost: the renamed-aside folder still holds all it did.
	for path, want := range user {
		at := filepath.Join(aside, filepath.Base(path))
		if _, err := os.Lstat(at); err != nil {
			t.Errorf("the renamed-aside folder lost %s: %v", at, err)
			continue
		}
		if filepath.Base(path) == "loadline.log" {
			continue // its owner cannot be read; that it is still there is enough
		}
		if got, err := os.ReadFile(at); err != nil || string(got) != want {
			t.Errorf("the renamed-aside folder holds %s = %q, %v; want %q", at, got, err, want)
		}
	}
}
