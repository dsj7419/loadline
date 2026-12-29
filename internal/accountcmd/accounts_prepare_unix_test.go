//go:build !windows

package accountcmd_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Making the data directory private changes its mode and none in it, so install
// is no help with a bin or a program whose own mode keeps the user out.
func TestAccountsAdd_SendsNobodyToInstallForAModeItLeaves(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("no mode keeps root out")
	}
	for name, tt := range map[string]struct {
		bin  bool
		mode fs.FileMode
	}{
		"bin, nobody may use it":                 {bin: true, mode: 0},
		"the program, its owner may only run it": {mode: 0o100},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.keepConfigApart()
			program := f.installThisProgram()
			path := program
			if tt.bin {
				path = filepath.Dir(program)
			}
			if err := os.Chmod(path, tt.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
			_, denied := os.Stat(program)
			if denied == nil {
				_, denied = os.ReadFile(program)
			}

			got := f.run("", "add", "ops", "--purpose", "on call", "--no-mcp", "--yes")

			if want := fmt.Sprintf("loadline: read %s: %v\n", program, denied); got.code != 1 || got.stderr != want {
				t.Errorf("accounts add = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
			}
		})
	}
}
