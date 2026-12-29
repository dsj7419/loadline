package cli_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_ConfigDirWithATildeIsNamedInFullWhenItIsMissing(t *testing.T) {
	for _, command := range [][]string{
		{"install", "--dry-run"}, {"uninstall", "--dry-run"}, {"doctor"}, {"token", "rotate"},
	} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			loadlineHome(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)

			got := run(t, append(command, "--config-dir", "~/.claude-work")...)

			want := fmt.Sprintf("loadline: config dir %s does not exist\n", filepath.Join(home, ".claude-work"))
			if got.code != 1 || got.stderr != want {
				t.Errorf("exit %d, stderr %q; want exit 1, stderr %q", got.code, got.stderr, want)
			}
		})
	}
}
