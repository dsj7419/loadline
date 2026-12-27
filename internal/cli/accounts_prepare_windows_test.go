package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// lockOut gives dir an empty access list, which its files inherit, below a
// parent the user may pass through but not list: os.Stat of dir answers
// "access denied", and so does reading a file in it. Both folders are the
// user's again when the test ends, so that they can be swept.
func lockOut(t *testing.T, dir string) {
	t.Helper()
	// 0x1200a0 lets the user pass through the folder and read its own
	// attributes, but not list what it holds.
	parent := filepath.Dir(dir)
	fspermtest.SetAccessList(t, dir, "D:P")
	fspermtest.SetAccessListAsIs(t, parent, "D:P(A;;0x1200a0;;;"+fspermtest.UserSID(t)+")")
	t.Cleanup(func() { _ = fsperm.PrivateHere(dir) })
	t.Cleanup(func() { _ = fsperm.PrivateHere(parent) })
}

// The config of a locked data directory cannot be read before the user is let
// back in, so accounts add and accounts remove prepare the directory first, as
// install does.
func TestAccounts_PrepareALockedDataDirectoryBeforeReadingItsConfig(t *testing.T) {
	cli.SetElevated(t, false)
	noStarts(t)
	f := newAccountsFixture(t)
	for _, tt := range []struct {
		args   []string
		listed bool
	}{
		{[]string{"add", "ops", "--purpose", "on call", "--no-mcp", "--yes"}, true},
		{[]string{"remove", "ops", "--yes"}, false},
	} {
		lockOut(t, f.loadlineHome)

		got := f.run("", tt.args...)

		if got.code != 0 {
			t.Fatalf("accounts %s = %d\n%s\n%s", tt.args[0], got.code, got.stdout, got.stderr)
		}
		if _, err := f.config().AccountByLabel("Ops"); (err == nil) != tt.listed {
			t.Errorf("after accounts %s the config lists the account: %t, want %t", tt.args[0], err == nil, tt.listed)
		}
		if private, err := fsperm.DirPrivate(f.loadlineHome); err != nil || !private {
			t.Errorf("after accounts %s: DirPrivate = %t, %v; want the data directory private", tt.args[0], private, err)
		}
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
	before := pathtest.FolderID(t, exposed)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

	if got.code != 0 {
		t.Fatalf("accounts add = %d\n%s\n%s", got.code, got.stdout, got.stderr)
	}
	if pathtest.FolderID(t, exposed) == before {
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
	// The folder above the data directory is open to others. Without that, only
	// a computer whose own temporary folder is open to others would notice that
	// the command lost the folder it trusts.
	f.loadlineHome = sharedHome(t)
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
	// As for accounts add, every computer has to notice a lost trusted folder.
	f.loadlineHome = sharedHome(t)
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
