package accountcmd_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// moveBelowASharedFolder gives f a new data directory, with a config alone, in a
// folder that every signed-in user may change, and that folder as the one to
// trust. Without it, only a computer whose own temporary folder is open to
// others would notice that a command lost the folder it trusts.
func (f *accountsFixture) moveBelowASharedFolder() {
	f.t.Helper()
	shared := f.t.TempDir()
	fspermtest.Permissive(f.t, shared)
	f.platform.TrustFrom = shared
	f.loadlineHome = filepath.Join(shared, "loadline")
	if err := os.Mkdir(f.loadlineHome, 0o700); err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("LOADLINE_HOME", f.loadlineHome)
	f.configure(`{}`)
}

// expose lets every signed-in user write to dir.
func expose(t *testing.T, dir string) {
	t.Helper()
	fspermtest.Permissive(t, dir)
}

// spoolEvents has events with these file names wait in the spool, and returns the
// spool's path.
func (f *accountsFixture) spoolEvents(names ...string) string {
	f.t.Helper()
	spool := filepath.Join(f.loadlineHome, "spool")
	if err := fsperm.MkdirAll(spool); err != nil {
		f.t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(spool, name), []byte("{}"), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	return spool
}

// Preparing the data directory makes anew only the spool and what is empty, so
// the installed program stays, and accounts add still finds that it is another
// version.
func TestAccountsAdd_RefusesAnotherInstalledProgramInADataDirectoryItPrepares(t *testing.T) {
	for name, tt := range map[string]struct {
		spoil func(f *accountsFixture)
		says  string
	}{
		"locked": {spoil: func(f *accountsFixture) { fspermtest.LockOut(f.t, f.loadlineHome) }},
		"others could write to it": {
			spoil: func(f *accountsFixture) {
				fspermtest.Permissive(f.t, f.loadlineHome)
				fspermtest.Permissive(f.t, f.spoolEvents("1700000000-0a1b2c3d.json"))
				if others := fspermtest.Others(f.t, filepath.Join(f.loadlineHome, "bin"), fspermtest.Any); len(others) == 0 {
					f.t.Fatal("the program's folder admits nobody else; the test proves nothing")
				}
			},
			says: "Note: other users of the computer could write to the spool, so it was made anew and 1 waiting hook event was dropped.\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.moveBelowASharedFolder()
			f.installProgram("the loadline of an earlier install")
			if err := fsperm.MkdirAll(filepath.Join(f.loadlineHome, "spool")); err != nil {
				t.Fatal(err)
			}
			before := f.tree()
			tt.spoil(f)

			got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

			if got.code != 1 || got.stderr != installedIsAnotherLine || got.stdout != tt.says {
				t.Errorf("accounts add = %d, stdout %q, stderr %q; want 1, %q and the whole refusal", got.code, got.stdout, got.stderr, tt.says)
			}
			if private, err := fsperm.DirPrivate(f.loadlineHome); err != nil || !private {
				t.Errorf("DirPrivate = %t, %v; want the data directory private", private, err)
			}
			f.wantTree(before)
		})
	}
}

// A program that another process holds is nothing that install puts right.
func TestAccountsAdd_SaysNoMoreThanWhyItCannotReadAHeldProgram(t *testing.T) {
	f := newAccountsFixture(t)
	program := f.installThisProgram()
	fspermtest.HoldAsRenaming(t, program)
	_, held := os.ReadFile(program)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

	if want := fmt.Sprintf("loadline: read %s: %v\n", program, held); got.code != 1 || got.stderr != want {
		t.Errorf("accounts add = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
	}
}

// A dry run tells, and the data directory stays open to others as it was.
func TestAccounts_ADryRunPreparesNothing(t *testing.T) {
	f := newAccountsFixture(t)
	f.moveBelowASharedFolder()
	f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
	fspermtest.Permissive(t, f.spoolEvents("1700000000-0a1b2c3d.json"))
	fspermtest.Permissive(t, f.loadlineHome)
	before, others := f.tree(), fspermtest.Others(t, f.loadlineHome, fspermtest.Any)
	for _, args := range [][]string{{"add", "work", "--purpose", "client work", "--no-mcp", "--dry-run"}, {"remove", "ops", "--dry-run"}} {
		f.mustRun(args...)

		f.wantTree(before)
		if now := fspermtest.Others(t, f.loadlineHome, fspermtest.Any); len(others) == 0 || !slices.Equal(now, others) {
			t.Errorf("after accounts %s the data directory admits %q, want it as it was: %q", args[0], now, others)
		}
	}
}

// Windows says of a config that is not in a locked data directory that it is not
// there, so the installed program is the first thing a dry run cannot read.
func TestAccountsAdd_ADryRunSaysThatTheCommandOpensALockedDataDirectoryWithNoConfig(t *testing.T) {
	f := newAccountsFixture(t)
	program := f.installThisProgram()
	if err := os.Remove(f.configFile()); err != nil {
		t.Fatal(err)
	}
	fspermtest.LockOut(t, f.loadlineHome)
	_, denied := os.Stat(program)

	got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--dry-run")

	want := fmt.Sprintf("loadline: read %s: %v; loadline accounts add puts this right first, or says what keeps you out\n", program, denied)
	if got.code != 1 || got.stderr != want || got.stdout != "" {
		t.Errorf("accounts add = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", got.code, got.stdout, got.stderr, want)
	}
}

// A dry run promises only what securing the data directory does, so where that is
// no help it says what the command says.
func TestAccountsRemove_ADryRunPromisesNothingThatSecuringLeaves(t *testing.T) {
	for name, tt := range map[string]struct {
		spoil func(f *accountsFixture)
		says  string
	}{
		"a denial on the data directory": {
			spoil: func(f *accountsFixture) {
				allowed := "(A;OICI;FA;;;" + fspermtest.UserSID(f.t) + ")"
				f.t.Cleanup(func() { fspermtest.SetAccessList(f.t, f.loadlineHome, "D:P"+allowed) })
				fspermtest.SetAccessList(f.t, f.loadlineHome, "D:P(D;OICI;0x1;;;"+fspermtest.UserSID(f.t)+")"+allowed)
			},
			says: "keeps you out, and Loadline cannot let you back in",
		},
		"a config that another program holds": {
			spoil: func(f *accountsFixture) { fspermtest.HoldAsRenaming(f.t, f.configFile()) },
			says:  "another program may have it open",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
			tt.spoil(f)
			f.wantRefusedAlike(tt.says, "remove", "ops")
		})
	}
}

// Whoever can move the folder above can put a data directory of their own in
// place of Loadline's, so none is made there either.
func TestAccountsAdd_MakesNoDataDirectoryInAFolderOthersCanMove(t *testing.T) {
	f := newAccountsFixture(t)
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, shared)
	missing := filepath.Join(shared, "loadline")
	t.Setenv("LOADLINE_HOME", missing)

	f.wantRefused(shared+" lets ", "add", "ops", "--purpose", "on call", "--no-mcp")

	if _, err := os.Lstat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("looking at %s gives %v; want no data directory made", missing, err)
	}
}

// A first accounts add under a LOADLINE_HOME that every signed-in user could
// write to makes the data directory anew before it writes config.json there,
// as install does, so that a handle opened on the exposed folder leads to one
// that is gone, not to the folder that now holds the config.
func TestAccountsAdd_PreparesAnExposedDataDirectoryBeforeWritingConfig(t *testing.T) {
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
	f := newAccountsFixture(t)
	f.moveBelowASharedFolder()
	spool := f.spoolEvents("1700000000-0a1b2c3d.json", "1700000001-1b2c3d4e.json")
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

// accounts add and accounts remove refuse a data directory for the reasons
// install refuses it: here a spool others could write to that holds a file that
// is not Loadline's, which making the spool anew would take away.
func TestAccounts_RefuseAnExposedSpoolHoldingSomethingNotLoadlines(t *testing.T) {
	f := newAccountsFixture(t)
	f.moveBelowASharedFolder()
	f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
	spool := f.spoolEvents()
	foreign := filepath.Join(spool, "someone-elses.txt")
	if err := os.WriteFile(foreign, []byte("not Loadline's"), 0o600); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, spool)
	before := f.tree()
	for _, args := range [][]string{{"add", "work", "--purpose", "client work", "--no-mcp", "--yes"}, {"remove", "ops", "--yes"}} {
		got := f.run("", args...)

		if got.code != 1 || !strings.Contains(got.stderr, "which is not Loadline's") {
			t.Errorf("accounts %s = %d, stderr %q; want it to refuse, naming the file that is not Loadline's", args[0], got.code, got.stderr)
		}
		f.wantTree(before)
	}
}
