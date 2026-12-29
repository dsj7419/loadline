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

// keepConfigApart moves the config out of the data directory, as it is by default
// on Windows and Linux.
func (f *accountsFixture) keepConfigApart() {
	f.t.Helper()
	paths, err := f.platform.Paths()
	if err != nil {
		f.t.Fatal(err)
	}
	apart := f.path("settings/config.json")
	if err := fsperm.MkdirAll(filepath.Dir(apart)); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(paths.ConfigFile, apart); err != nil {
		f.t.Fatal(err)
	}
	paths.ConfigFile = apart
	f.platform.Paths = func() (config.Paths, error) { return paths, nil }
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
