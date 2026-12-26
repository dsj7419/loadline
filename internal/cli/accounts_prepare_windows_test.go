package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// folderID is how a folder is told apart from the one that stood there before:
// a remake gives it a new identity.
func folderID(t *testing.T, path string) fsperm.FileID {
	t.Helper()
	entry, err := fsperm.Inspect(path)
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return entry.ID
}

// lockOut gives dir an empty access list below a parent the user may pass
// through but not list, the shape os.Stat answers for with "access denied".
// Both are restored to the user when the test ends so the folder can be swept.
func lockOut(t *testing.T, dir string) {
	t.Helper()
	// 0x1200a0 lets the user pass through the folder and read its own
	// attributes, but not list what it holds.
	parent := filepath.Dir(dir)
	fspermtest.SetAccessListAsIs(t, dir, "D:P")
	fspermtest.SetAccessListAsIs(t, parent, "D:P(A;;0x1200a0;;;"+fspermtest.UserSID(t)+")")
	t.Cleanup(func() { _ = fsperm.PrivateHere(dir) })
	t.Cleanup(func() { _ = fsperm.PrivateHere(parent) })
}

// accounts add secures a data directory it cannot even stat — an empty access
// list below a folder the user cannot list, which os.Stat answers for with
// "access denied" — and goes on to write the account into config.json, the way
// install prepares such a directory before it uses it.
func TestAccountsAdd_SecuresADataDirectoryItCannotStat(t *testing.T) {
	cli.SetElevated(t, false)
	noStarts(t)
	f := newAccountsFixture(t)
	lockOut(t, f.loadlineHome)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

	if got.code != 0 {
		t.Fatalf("accounts add = %d\n%s\n%s", got.code, got.stdout, got.stderr)
	}
	if _, err := f.config().AccountByLabel("Ops"); err != nil {
		t.Errorf("after accounts add the account is not in config.json: %v", err)
	}
	if private, err := fsperm.DirPrivate(f.loadlineHome); err != nil || !private {
		t.Errorf("DirPrivate = %t, %v; want accounts add to have secured the data directory", private, err)
	}
}

// A first accounts add under a LOADLINE_HOME that every signed-in user could
// write to makes the data directory anew before it writes config.json there,
// as install does, so that a handle opened on the exposed folder leads to one
// that is gone, not to the folder that now holds the config.
func TestAccountsAdd_PreparesAnExposedDataDirectoryBeforeWritingConfig(t *testing.T) {
	cli.SetElevated(t, false)
	noStarts(t)
	f := newAccountsFixture(t)
	exposed := filepath.Join(filepath.Dir(f.loadlineHome), "exposed")
	if err := fsperm.MkdirAll(exposed); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, exposed)
	t.Setenv("LOADLINE_HOME", exposed)
	if others := fspermtest.Others(t, exposed, fspermtest.Any); len(others) == 0 {
		t.Fatal("the data directory admits nobody else; the test proves nothing")
	}
	before := folderID(t, exposed)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

	if got.code != 0 {
		t.Fatalf("accounts add = %d\n%s\n%s", got.code, got.stdout, got.stderr)
	}
	if folderID(t, exposed) == before {
		t.Error("accounts add secured the exposed data directory in place; want it made anew, as install does")
	}
	if others := fspermtest.Others(t, exposed, fspermtest.Any); len(others) != 0 {
		t.Errorf("after accounts add the data directory still admits %v", others)
	}
	if _, err := os.Stat(filepath.Join(exposed, "config.json")); err != nil {
		t.Errorf("accounts add did not write config.json into the prepared data directory: %v", err)
	}
}

// When the spool others could write to holds waiting events, accounts add
// makes it anew and says how many events that dropped, as install does, since
// a file name there does not show who wrote one.
func TestAccountsAdd_ReportsDroppedSpoolEventsWhenConfigIsInTheDataDir(t *testing.T) {
	cli.SetElevated(t, false)
	noStarts(t)
	f := newAccountsFixture(t)
	spool := filepath.Join(f.loadlineHome, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1700000000-0a1b2c3d.json", "1700000001-1b2c3d4e.json"} {
		if err := os.WriteFile(filepath.Join(spool, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fspermtest.Permissive(t, spool)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

	if got.code != 0 {
		t.Fatalf("accounts add = %d\n%s\n%s", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, "2 waiting hook events were dropped") {
		t.Errorf("accounts add did not report the dropped events:\n%s", got.stdout)
	}
	if others := fspermtest.Others(t, spool, fspermtest.Any); len(others) != 0 {
		t.Errorf("after accounts add the spool still admits %v", others)
	}
}

// accounts remove refuses a data directory for the reasons install refuses it:
// here a spool others could write to that holds a file that is not Loadline's,
// which making the spool anew would take away.
func TestAccountsRemove_RefusesAnExposedSpoolHoldingSomethingNotLoadlines(t *testing.T) {
	cli.SetElevated(t, false)
	noStarts(t)
	f := newAccountsFixture(t)
	f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
	spool := filepath.Join(f.loadlineHome, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(spool, "someone-elses.txt")
	if err := os.WriteFile(foreign, []byte("not Loadline's"), 0o600); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, spool)

	got := f.run("", "remove", "ops", "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, "which is not Loadline's") {
		t.Errorf("accounts remove = %d, stderr %q; want it to refuse, naming the file that is not Loadline's", got.code, got.stderr)
	}
}
