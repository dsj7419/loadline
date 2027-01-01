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

// A home that Claude Code has never run in has no ~/.claude: it is missing, not
// misspelled, so the command says what makes one, as accounts add does.
func TestRun_TheDefaultConfigDirSaysToRunClaudeOnceWhenItIsMissing(t *testing.T) {
	for _, command := range [][]string{{"install", "--dry-run"}, {"doctor"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			loadlineHome(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)

			got := run(t, command...)

			// The path of the folder Claude Code keeps is lower case on
			// Windows, as config.ResolveConfigDir gives it.
			want := fmt.Sprintf("loadline: config dir %s does not exist; run claude once, and it makes one\n", filepath.Join(home, ".claude"))
			if got.code != 1 || !strings.EqualFold(got.stderr, want) {
				t.Errorf("exit %d, stderr %q; want exit 1, stderr %q", got.code, got.stderr, want)
			}
		})
	}
}

// Uninstall and token rotate read the same folders, and neither gets that
// advice: one takes Loadline out, the other changes its token, so a home
// without the folder needs no word about running claude.
func TestRun_TheMissingDefaultConfigDirAdviceIsForInstallAndDoctorOnly(t *testing.T) {
	for _, command := range [][]string{{"uninstall", "--dry-run"}, {"token", "rotate"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			loadlineHome(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)

			got := run(t, command...)

			want := fmt.Sprintf("loadline: config dir %s does not exist\n", filepath.Join(home, ".claude"))
			if got.code != 1 || !strings.EqualFold(got.stderr, want) {
				t.Errorf("exit %d, stderr %q; want exit 1, stderr %q", got.code, got.stderr, want)
			}
		})
	}
}
