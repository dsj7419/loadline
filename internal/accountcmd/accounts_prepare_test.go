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
	add := []string{"add", "ops", "--purpose", "on call", "--no-mcp", "--yes"}

	refused := f.run("", add...)

	want := fmt.Sprintf("loadline: read %s: %v; run loadline install, which lets you back in or says what keeps you out\n", program, denied)
	if refused.code != 1 || refused.stderr != want || refused.stdout != "" {
		t.Errorf("accounts add = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", refused.code, refused.stdout, refused.stderr, want)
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

	if got := f.run("", add...); got.code != 0 || got.stderr != "" {
		t.Errorf("accounts add after loadline install = %d, stderr %q; want it to go ahead", got.code, got.stderr)
	}
	if _, err := f.config().AccountByLabel("Ops"); err != nil {
		t.Errorf("the config does not list the account: %v", err)
	}
}
