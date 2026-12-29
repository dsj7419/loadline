package accountcmd_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Neither the config nor the installed program can be read in a locked data
// directory before the user is let back in, so accounts add and accounts remove
// prepare the directory first, as install does.
func TestAccounts_PrepareALockedDataDirectoryBeforeReadingInIt(t *testing.T) {
	f := newAccountsFixture(t)
	f.installThisProgram()
	for _, tt := range []struct {
		args   []string
		listed bool
	}{
		{[]string{"add", "ops", "--purpose", "on call", "--no-mcp", "--yes"}, true},
		{[]string{"remove", "ops", "--yes"}, false},
	} {
		fspermtest.LockOut(t, f.loadlineHome)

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

// lookForConfigIn has the commands take config.json in folder for the config,
// apart from the data directory, as it is by default on Windows and Linux.
func (f *accountsFixture) lookForConfigIn(folder string) {
	f.t.Helper()
	paths, err := f.platform.Paths()
	if err != nil {
		f.t.Fatal(err)
	}
	paths.ConfigFile = filepath.Join(folder, "config.json")
	f.platform.Paths = func() (config.Paths, error) { return paths, nil }
}

// keepConfigApart moves the config out of the data directory.
func (f *accountsFixture) keepConfigApart() {
	f.t.Helper()
	was, folder := f.configFile(), f.path("settings")
	if err := fsperm.MkdirAll(folder); err != nil {
		f.t.Fatal(err)
	}
	f.lookForConfigIn(folder)
	if err := os.Rename(was, f.configFile()); err != nil {
		f.t.Fatal(err)
	}
}

// accounts add writes nothing into a data directory apart from the config, so it
// leaves a locked one to install.
func TestAccountsAdd_SendsToInstallForALockedDataDirectoryApartFromTheConfig(t *testing.T) {
	f := newAccountsFixture(t)
	f.keepConfigApart()
	program := f.installThisProgram()
	before := f.tree()
	fspermtest.LockOut(t, f.loadlineHome)
	_, denied := os.Stat(program)
	add := []string{"add", "ops", "--purpose", "on call", "--no-mcp"}

	want := fmt.Sprintf("loadline: read %s: %v; run loadline install, which lets you back in or says what keeps you out\n", program, denied)
	for _, flag := range []string{"--dry-run", "--yes"} {
		if got := f.run("", append(add, flag)...); got.code != 1 || got.stderr != want || got.stdout != "" {
			t.Errorf("accounts add %s = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", flag, got.code, got.stdout, got.stderr, want)
		}
	}
	if _, err := os.Stat(program); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("after accounts add, looking at the installed program gives %v; want the data directory as it was, locked", err)
	}

	// Install lets the user back in before it asks, so declining is enough here.
	var stdout, stderr bytes.Buffer
	cli.Run(t.Context(), []string{"install"}, console.IO{In: strings.NewReader("n\n"), Out: &stdout, Err: &stderr}, f.platform)
	if !strings.HasSuffix(stdout.String(), "Nothing was changed.\n") {
		t.Fatalf("loadline install, declined, printed\n%s\n%s", stdout.String(), stderr.String())
	}
	f.wantTree(before)

	if got := f.run("", append(add, "--yes")...); got.code != 0 || got.stderr != "" {
		t.Errorf("accounts add after loadline install = %d, stderr %q; want it to go ahead", got.code, got.stderr)
	}
	if _, err := f.config().AccountByLabel("Ops"); err != nil {
		t.Errorf("the config does not list the account: %v", err)
	}
}

// wantRefused checks that the command args ends with a refusal that holds says,
// that its dry run says the same, and that neither changes anything.
func (f *accountsFixture) wantRefused(says string, args ...string) {
	f.t.Helper()
	before := f.tree()
	f.wantRefusedAlike(says, args...)
	f.wantTree(before)
}

// wantRefusedAlike is wantRefused for a data directory whose files the test
// cannot read either, to compare them.
func (f *accountsFixture) wantRefusedAlike(says string, args ...string) {
	f.t.Helper()
	dry := f.run("", append(args, "--dry-run")...)
	got := f.run("", append(args, "--yes")...)

	if got.code != 1 || !strings.Contains(got.stderr, says) {
		f.t.Errorf("accounts %s = %d, stderr %q; want 1, and it to say %q", args[0], got.code, got.stderr, says)
	}
	if dry != got {
		f.t.Errorf("the dry run of accounts %s gives %+v, and the command %+v; want the same", args[0], dry, got)
	}
}

func TestAccounts_ADryRunIsRefusedTheDataDirectoryAsTheCommandIs(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
	if err := os.WriteFile(filepath.Join(f.loadlineHome, "notes.txt"), []byte("not Loadline's"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.wantRefused("holds notes.txt, which is not Loadline's", "add", "work", "--purpose", "client work", "--no-mcp")
	f.wantRefused("holds notes.txt, which is not Loadline's", "remove", "ops")
}

// missDataDir gives f a data directory that is not there yet.
func (f *accountsFixture) missDataDir() {
	f.t.Helper()
	f.loadlineHome = filepath.Join(f.t.TempDir(), "loadline")
	f.t.Setenv("LOADLINE_HOME", f.loadlineHome)
}

// makeExposedDataDir makes the data directory as somebody else might, open to
// others.
func (f *accountsFixture) makeExposedDataDir() {
	f.t.Helper()
	if err := os.Mkdir(f.loadlineHome, 0o700); err != nil {
		f.t.Fatal(err)
	}
	expose(f.t, f.loadlineHome)
}

func TestAccountsAdd_SecuresADataDirectoryMadeWhileItAsks(t *testing.T) {
	f := newAccountsFixture(t)
	f.missDataDir()

	got := f.runIn(t.Context(), atQuestion(f.makeExposedDataDir), "add", "ops", "--purpose", "on call", "--no-mcp")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("accounts add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	if _, err := f.config().AccountByLabel("Ops"); err != nil {
		t.Errorf("the config does not list the account: %v", err)
	}
	if private, err := fsperm.DirPrivate(f.loadlineHome); err != nil || !private {
		t.Errorf("DirPrivate = %t, %v; want the data directory private", private, err)
	}
	if private, err := fsperm.EntryPrivate(f.configFile()); err != nil || !private {
		t.Errorf("EntryPrivate of the config = %t, %v; want true", private, err)
	}
}

// What keeps the folder of config.json from being made or secured can turn up
// while the question waits. The command ends then before it changes the account,
// and does not call one that is there already not set up.
func TestAccountsAdd_ChangesNothingWhenItCannotMakeTheFolderOfTheConfig(t *testing.T) {
	const isNew, isThere = "the account is not set up yet", "the account is not changed as planned yet"
	addNotes := func(f *accountsFixture) {
		if err := os.WriteFile(filepath.Join(f.loadlineHome, "notes.txt"), []byte("not Loadline's"), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	refusal := func(f *accountsFixture) error { return datadir.Verify(f.loadlineHome, f.platform.TrustFrom) }
	for name, tt := range map[string]struct {
		prepare, meanwhile func(f *accountsFixture)
		why                func(f *accountsFixture) error
		state              string
	}{
		"a data directory that holds something not Loadline's": {
			prepare:   func(f *accountsFixture) { f.missDataDir() },
			meanwhile: func(f *accountsFixture) { f.makeExposedDataDir(); addNotes(f) },
			why:       refusal,
			state:     isNew,
		},
		"the same, for an account whose entry alone changes": {
			prepare:   func(f *accountsFixture) { f.mustRun("add", "ops", "--purpose", "support", "--no-mcp") },
			meanwhile: addNotes,
			why:       refusal,
			state:     isThere,
		},
		"a file in the place of the folder, apart from the data directory": {
			prepare:   func(f *accountsFixture) { f.lookForConfigIn(f.path("settings")) },
			meanwhile: func(f *accountsFixture) { f.write("settings", "not a folder") },
			why: func(f *accountsFixture) error {
				return fmt.Errorf("%s: %w", f.configFile(), fsperm.MkdirAll(f.path("settings")))
			},
			state: isNew,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			tt.prepare(f)
			var before map[string]string

			got := f.runIn(t.Context(), atQuestion(func() { tt.meanwhile(f); before = f.tree() }), "add", "ops", "--purpose", "on call", "--no-mcp")

			f.wantTree(before)
			mustEqual(t, "stderr", got.stderr, fmt.Sprintf("loadline: %v\nloadline: %s, and %s is as it was.%s", tt.why(f), tt.state, f.configFile(), goesOnOnceRight))
			if got.code != 1 {
				t.Errorf("accounts add = %d; want 1", got.code)
			}
		})
	}
}

// Only the command itself lets the user back in, so its dry run cannot read the
// config.
func TestAccounts_ADryRunSaysThatTheCommandOpensALockedDataDirectory(t *testing.T) {
	f := newAccountsFixture(t)
	f.installThisProgram()
	f.mustRun("add", "ops", "--purpose", "on call", "--no-mcp")
	fspermtest.LockOut(t, f.loadlineHome)
	_, denied := os.ReadFile(f.configFile())
	for _, args := range [][]string{{"add", "work", "--purpose", "client work", "--no-mcp", "--dry-run"}, {"remove", "ops", "--dry-run"}} {
		got := f.run("", args...)

		want := fmt.Sprintf("loadline: read config %s: %v; loadline accounts %s puts this right first, or says what keeps you out\n", f.configFile(), denied, args[0])
		if got.code != 1 || got.stderr != want || got.stdout != "" {
			t.Errorf("accounts %s = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", args[0], got.code, got.stdout, got.stderr, want)
		}
		if _, err := os.ReadFile(f.configFile()); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("after the dry run of accounts %s, reading the config gives %v; want the data directory locked as it was", args[0], err)
		}
	}
}
