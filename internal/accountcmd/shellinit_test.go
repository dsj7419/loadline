package accountcmd_test

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/shellinit"
)

func TestShellInit_PrintsTheScriptForTheRunningBinary(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []shellinit.Shell{shellinit.Bash, shellinit.Zsh} {
		want, err := shellinit.Script(shell, exe)
		if err != nil {
			t.Fatal(err)
		}
		if got := run(t, "shell-init", string(shell)); got != (result{stdout: want}) {
			t.Errorf("shell-init %s ended with %d, said %q and printed\n%s\nwant\n%s", shell, got.code, got.stderr, got.stdout, want)
		}
	}
}

func TestShellInit_UnknownShellIsAUsageError(t *testing.T) {
	const usage = "Usage: loadline shell-init bash|zsh\n"
	for _, tc := range []struct {
		args   []string
		reason string
	}{
		{[]string{"fish"}, `"fish"`},
		{[]string{"pwsh"}, "loadline shell-init: there is no function for PowerShell, only for bash or zsh; type loadline start there instead of claude\n"},
		{[]string{"powershell"}, "loadline shell-init: there is no function for PowerShell, only for bash or zsh; type loadline start there instead of claude\n"},
		{nil, "name one shell"},
		{[]string{"bash", "zsh"}, "name one shell"},
		{[]string{"--bash"}, "flag provided but not defined: --bash\n"},
	} {
		got := run(t, append([]string{"shell-init"}, tc.args...)...)
		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, tc.reason) || !strings.HasSuffix(got.stderr, usage) {
			t.Errorf("shell-init %q ended with %d, printed %q and said\n%s\nwant 2, nothing, %q and the usage",
				tc.args, got.code, got.stdout, got.stderr, tc.reason)
		}
	}
	if got := run(t, "shell-init", "-h"); got != (result{stdout: usage}) {
		t.Errorf("shell-init -h = %+v, want 0 and the usage on stdout", got)
	}
}

// The user adds the line to the profile. Loadline touches neither that nor
// anything else, and needs none of its own files.
func TestShellInit_WritesNothing(t *testing.T) {
	f := newStartFixture(t)
	f.sealShells()
	for _, profile := range []string{".bashrc", ".bash_profile", ".zshrc", ".profile"} {
		f.write(filepath.Join(f.home, profile), "# mine\n")
	}
	f.remove(f.configFile())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	before := f.files()

	for _, shell := range []string{"bash", "zsh"} {
		got := f.run(exec.CommandContext(t.Context(), exe, "shell-init", shell), asLoadline, f.none) //nolint:gosec // G204: the running test binary
		if got.code != 0 || !strings.Contains(got.stdout, "function claude {") || got.stderr != "" {
			t.Errorf("shell-init %s ended with %d, printed %q and said %q", shell, got.code, got.stdout, got.stderr)
		}
	}

	if after := f.files(); !maps.Equal(after, before) {
		t.Errorf("the files are now\n%v, want\n%v", after, before)
	}
}

// files returns the contents of each file of the fixture by its path, and of
// each folder nothing.
func (f *startFixture) files() map[string]string {
	f.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(f.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		files[path] = ""
		if !entry.IsDir() {
			files[path] = f.read(path)
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return files
}
