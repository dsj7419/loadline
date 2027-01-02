package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

// Install edits ~/.claude alone unless it is told of other folders.
func TestDoctor_SaysHowToInstallIntoTheFolderOfEachLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	usual, blank, dollar := filepath.Join(home, ".claude"), filepath.Join(home, ".claude at work"), filepath.Join(home, ".claude-$work")
	const inWords = "loadline install with --config-dir for the folder of this file"
	type lines map[string]string // the command that the line of each folder gives
	type test struct {
		named []string
		want  lines
	}
	tests := map[string]test{
		"no folder named":              {want: lines{usual: "loadline install"}},
		"the usual one named":          {named: []string{usual}, want: lines{usual: "loadline install"}},
		"one with a blank beside it":   {named: []string{blank, usual}, want: lines{usual: "loadline install", blank: installInto(blank)}},
		"one a shell reads as another": {named: []string{dollar}, want: lines{dollar: inWords}},
	}
	if runtime.GOOS != "windows" {
		// fish reads a backslash as an escape inside quotes.
		backslash := filepath.Join(home, `.claude\work`)
		tests["one with a backslash"] = test{named: []string{backslash}, want: lines{backslash: inWords}}
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sandbox(t, "")
			args := []string{"doctor"}
			for _, dir := range tt.named {
				args = append(args, "--config-dir", dir)
			}
			for dir := range tt.want {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			got := run(t, args...)

			for dir, command := range tt.want {
				// Windows gives the usual folder in lower case, as
				// config.ResolveConfigDir does.
				want := "✖ settings " + filepath.Join(dir, "settings.json") + ": not wired: the file does not exist; run " + command + "\n"
				if !strings.Contains(strings.ToLower(got.stdout), strings.ToLower(want)) {
					t.Errorf("doctor printed:\n%s\nwant the line:\n%s", got.stdout, want)
				}
			}
		})
	}
}

func TestDoctor_FindsAFolderWiredOnceItsAdviceWasFollowed(t *testing.T) {
	sandbox(t, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	usual, other := filepath.Join(home, ".claude"), filepath.Join(home, ".claude at work")
	for _, dir := range []string{usual, other} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := run(t, "install", "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	line := "settings " + filepath.Join(other, "settings.json") + ": "
	before := run(t, "doctor", "--config-dir", usual, "--config-dir", other).stdout
	_, advice, _ := strings.Cut(before, line+"not wired: the file does not exist; run loadline ")
	advice, _, _ = strings.Cut(advice, "\n")
	// As a shell splits it: the quoted folder is one argument.
	command, folder, _ := strings.Cut(advice, ` "`)
	args := strings.Fields(command)
	if folder != "" {
		args = append(args, strings.TrimSuffix(folder, `"`))
	}

	if got := run(t, append(args, "--yes")...); got.code != 0 {
		t.Fatalf("loadline %q = %d, stderr %q", args, got.code, got.stderr)
	}

	if after := run(t, "doctor", "--config-dir", usual, "--config-dir", other).stdout; !strings.Contains(after, "✔ "+line+"wired\n") {
		t.Errorf("after loadline %q, doctor printed:\n%s\nwant %s wired", args, after, other)
	}
}
