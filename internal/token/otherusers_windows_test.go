package token_test

// Under LOADLINE_HOME on a drive other than the profile's, such as D:\, whose
// default access list lets every signed-in user modify what is created below
// it, the token must still admit only the user: whoever reads it can feed the
// dashboard and read it.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/token"
)

func TestEnsureToken_TheDataDirAdmitsOnlyTheUser(t *testing.T) {
	dir := filepath.Join(fspermtest.PermissiveDir(t), "loadline")
	tokenFile := filepath.Join(dir, "token")

	if _, err := token.Ensure(tokenFile); err != nil {
		t.Fatal(err)
	}
	// What Loadline writes there later, the spool, the log and the history,
	// takes the access list the data directory passes down.
	later := []string{
		filepath.Join(dir, "spool", "event.json"),
		filepath.Join(dir, "loadline.log"),
		filepath.Join(dir, "loadline.db"),
	}
	for _, path := range later {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range append([]string{dir, tokenFile, filepath.Join(dir, "spool")}, later...) {
		if others := fspermtest.Others(t, path, fspermtest.Read); len(others) > 0 {
			t.Errorf("%s can be read by %s, want only the user", path, strings.Join(others, ", "))
		}
	}
}

// A folder that Ensure creates on the way to the data directory would inherit,
// from one that lets everyone in, the right to delete it: anyone could move it
// aside and have a token of their own at the path that Loadline reads.
func TestEnsureToken_NoFolderItCreatesOnTheWayCanBeMovedAside(t *testing.T) {
	tools := filepath.Join(fspermtest.PermissiveDir(t), "tools")

	ensureToken(t, filepath.Join(tools, "loadline", "token"))

	if others := fspermtest.Others(t, tools, windows.DELETE); len(others) > 0 {
		t.Errorf("%s, which Ensure created, can be deleted or moved aside by %s", tools, strings.Join(others, ", "))
	}
}

// openStill reports whether dir still takes the access list its parent
// passes down, that is, nothing has made it private yet.
func openStill(dir string) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	control, _, err := sd.Control()
	return err == nil && control&windows.SE_DACL_PROTECTED == 0
}

// A watcher that finds the new data directory before it is private could plant
// a token it knows there, which Ensure would hand out, or a bin junction to a
// folder of its own, into which install would write the binary every hook runs.
func TestEnsureToken_TheDataDirectoryIsNeverSeenOpen(t *testing.T) {
	parent := fspermtest.PermissiveDir(t)
	const rounds = 200
	seen, open := 0, 0
	for i := range rounds {
		home := filepath.Join(parent, "home"+strconv.Itoa(i))
		result := make(chan int, 1)
		go func() {
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				if _, err := os.Stat(home); err == nil {
					if openStill(home) {
						result <- 2
					} else {
						result <- 1
					}
					return
				}
			}
			result <- 0
		}()
		if _, err := token.Ensure(filepath.Join(home, "token")); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		switch <-result {
		case 2:
			open++
			seen++
		case 1:
			seen++
		}
	}
	t.Logf("%d of %d rounds saw the new data directory; %d of them before it was private", seen, rounds, open)
	if open > 0 {
		t.Errorf("the new data directory was open to everyone its parent admits in %d of %d rounds", open, rounds)
	}
}

// LOADLINE_HOME is the data directory itself, so pointing it at a folder
// that holds other things, such as D:\tools, would have Loadline rewrite the
// access of everything under it, and take other users' access to files
// that are not Loadline's away. Creating the token there refuses instead,
// and leaves the folder as it is.
func TestEnsureToken_LeavesAFolderThatIsNotLoadlinesAlone(t *testing.T) {
	home := filepath.Join(fspermtest.PermissiveDir(t), "tools")
	shared := filepath.Join(home, "shared", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(shared), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, []byte("for everyone"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := fspermtest.Others(t, shared, fspermtest.Read)

	_, err := token.Ensure(filepath.Join(home, "token"))

	if err == nil || !strings.Contains(err.Error(), "shared, which is not Loadline's") || !strings.Contains(err.Error(), "LOADLINE_HOME") {
		t.Errorf("Ensure = %v, want it refused: %s holds shared, which is not Loadline's", err, home)
	}
	if after := fspermtest.Others(t, shared, fspermtest.Read); strings.Join(after, ", ") != strings.Join(before, ", ") {
		t.Errorf("Ensure changed who can read %s, a file that is not Loadline's, from %v to %v", shared, before, after)
	}
	if _, err := os.Stat(filepath.Join(home, "token")); !os.IsNotExist(err) {
		t.Errorf("Ensure created the token in %s although it refused", home)
	}
}
