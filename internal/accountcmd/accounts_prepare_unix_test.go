//go:build !windows

package accountcmd_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// expose lets every user of the computer write to dir.
func expose(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsAdd_SendsTheUserToInstallForAProgramItCannotCompare(t *testing.T) {
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "no mode keeps root out")
	}
	for name, shut := range map[string]func(program string) (path string, mode fs.FileMode){
		"bin, nobody may use it":                 func(program string) (string, fs.FileMode) { return filepath.Dir(program), 0 },
		"the program, its owner may only run it": func(program string) (string, fs.FileMode) { return program, 0o100 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.keepConfigApart()
			program := f.installThisProgram()
			path, mode := shut(program)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
			_, denied := os.Stat(program)
			if denied == nil {
				_, denied = os.ReadFile(program)
			}
			want := fmt.Sprintf("loadline: read %s: %v; run loadline install, which puts this right or says what keeps you out\n", program, denied)

			got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

			if got.code != 1 || got.stderr != want {
				t.Errorf("accounts add = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
			}
		})
	}
}

// Neither the command nor its dry run can read a config whose own mode keeps the
// user out, so the dry run does not promise it.
func TestAccounts_ADryRunPromisesNothingForAConfigThatStaysClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "no mode keeps root out")
	}
	f := newAccountsFixture(t)
	if err := os.Chmod(f.configFile(), 0); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "ops", "--purpose", "on call", "--no-mcp"}, {"remove", "ops"}} {
		f.wantRefusedAlike("permission denied", args...)
	}
}
