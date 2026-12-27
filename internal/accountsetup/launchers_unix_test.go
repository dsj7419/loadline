//go:build !windows

package accountsetup

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
)

// shHomeName names a home directory with what a shell could act on in a path.
const shHomeName = "hé & co $HOME `x` \"q\" it's (x64)"

// systemEnv is what programs need of the environment on this system.
func systemEnv() []string { return nil }

func systemPath() []string { return []string{"/usr/bin", "/bin"} }

// shell runs the script at path in this system's sh.
func shell(t *testing.T, path string) *exec.Cmd {
	t.Helper()
	return exec.CommandContext(t.Context(), "/bin/sh", path) //nolint:gosec // G204: a script of the test's own
}

func TestLaunchers_UnixModeExecutable(t *testing.T) {
	previous := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(previous) })
	l := installedIn(t, filepath.Join(t.TempDir(), "home"), "work")
	path := filepath.Join(l.Bin, "claude-work")
	if got, found := filetest.Tree(t, l.Bin)["claude-work"]; !found {
		t.Fatalf("there is no %s", path)
	} else if want := filetest.FileOf(launcherFile(t, "claude-work-unix.golden")); got != want {
		t.Errorf("%s is %s; want %s", path, got, want)
	}
	if got := modeOf(t, path); got != 0o755 {
		t.Errorf("%s has mode %#o; want 0755", path, got)
	}
}

// Given a script by its name, bash finds it on PATH, but its $0 can be the bare
// name, which does not say where it is.
func TestLaunchers_StartNoClaudeOfTheWorkingFolder(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), "home"), "work")
	for _, tt := range []struct {
		name, line string
		// mayNotFind says that the shell may look for the launcher in the working
		// folder alone, as dash does.
		mayNotFind bool
	}{
		{"by name", `claude-work x`, false},
		{"by name, in bash", `bash claude-work x`, false},
		{"by name, in sh", `sh claude-work x`, true},
		{"by path, in sh", `sh "$HOME/.local/bin/claude-work" x`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session")
			fileAt(t, path, tt.line+"\n")

			got, started := try(t, l, shell(t, path), withPlantedClaude(t), 7)

			switch {
			case started:
				wantInstalled(t, l, got)
			case !tt.mayNotFind || got.code == 0 || !strings.Contains(got.output, "cannot open claude-work"):
				t.Errorf("claude did not run. %s ended with %d and said %q", tt.line, got.code, got.output)
			}
		})
	}
}
