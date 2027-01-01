//go:build !windows

package cli_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

const asLoadline = "loadline"

func init() {
	parts[asLoadline] = func() int {
		// The config that the test wrote names the port. A command that loses
		// it is left with port 0, not with the user's server.
		platform := config.Platform{Paths: config.DefaultPaths, TrustFrom: filepath.Dir(os.Getenv("LOADLINE_HOME"))}
		return cli.Run(context.Background(), os.Args[1:], console.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, platform)
	}
}

// Under sudo, each file that a command writes would be root's.
func TestIntegration_ACommandWithSudoLeavesTheUsersFilesAlone(t *testing.T) {
	home := homeWithConfig(t)
	t.Setenv("HOME", home)
	claudeDir := filepath.Join(home, ".claude")
	if got := run(t, "install", "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q; want 0", got.code, got.stderr)
	}
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	// A demo that is not refused ends all the same, as its port is taken.
	taken := porttest.Free(t)
	porttest.Listen(t, taken)
	before := filetest.Tree(t, home)
	for command, tt := range map[string]struct {
		flags    []string
		folder   string
		dataDir  string // "" for the one in home
		noDryRun bool
	}{
		"install":         {flags: []string{"--yes", "--port", "4242"}, folder: claudeDir},
		"uninstall":       {flags: []string{"--yes"}, folder: claudeDir},
		"token rotate":    {folder: claudeDir, noDryRun: true},
		"accounts add":    {flags: []string{"ops", "--purpose", "on call", "--yes"}, folder: home},
		"accounts remove": {flags: []string{"ops", "--yes"}, folder: home},
		"serve --demo": {
			flags: []string{"--no-open", "--port", strconv.Itoa(taken)}, folder: home, dataDir: filepath.Join(home, "new"), noDryRun: true,
		},
	} {
		t.Run(command, func(t *testing.T) {
			if tt.dataDir != "" {
				t.Setenv("LOADLINE_HOME", tt.dataDir)
			}
			runs := [][]string{tt.flags}
			if !tt.noDryRun {
				runs = append(runs, append([]string{"--dry-run"}, tt.flags...))
			}
			for _, flags := range runs {
				got := runWithSudo(t, home, append(strings.Fields(command), flags...)...)

				want := "loadline: " + tt.folder + " belongs to " + account.Username +
					", and with sudo its files would become root's: run loadline " + command + " without sudo\n"
				if got.code != 1 || got.stdout != "" || got.stderr != want {
					t.Errorf("with %q = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", flags, got.code, got.stdout, got.stderr, want)
				}
				filetest.WantTree(t, home, before)
				wantOwnFiles(t, claudeDir)
			}
		})
	}
}

// Root can have sessions of its own, and sudo names the user there too.
func TestIntegration_RootsOwnInstallationWorksWithSudo(t *testing.T) {
	home := homeWithConfig(t)
	sudoChown(t, "0", home)

	for _, step := range []struct{ command, says string }{
		{"install", "Installed "},
		{"install", "Already installed.\n"},
		{"uninstall", "Updated "},
		{"uninstall", "Nothing to remove.\n"},
	} {
		got := runWithSudo(t, home, step.command, "--yes")

		if got.code != 0 || !strings.Contains(got.stdout, step.says) {
			t.Fatalf("%s = %d, stdout %q, stderr %q; want 0 and %q", step.command, got.code, got.stdout, got.stderr, step.says)
		}
	}
}

// homeWithConfig returns a home folder with a config dir for Claude Code, and
// points LOADLINE_HOME at a data directory in it, whose config names a free port
// and a claude that is not there. What is root's in it at the end is taken back,
// so that it can be removed.
func homeWithConfig(t *testing.T) string {
	t.Helper()
	skiptest.OnlyWith(t, "LOADLINE_IT_SUDO", "set it where sudo asks for no password, as CONTRIBUTING.md shows")
	home := t.TempDir()
	t.Cleanup(func() { sudoChown(t, strconv.Itoa(os.Getuid()), home) })
	dataDir := filepath.Join(home, "loadline")
	for _, folder := range []string{filepath.Join(home, ".claude"), dataDir} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOADLINE_HOME", dataDir)
	writeConfigPort(t, dataDir, porttest.Free(t))
	return home
}

// runWithSudo runs loadline with args under sudo, in a process of its own whose
// home folder is home.
func runWithSudo(t *testing.T, home string, args ...string) result {
	t.Helper()
	line := append([]string{"-n", "env", "HOME=" + home, "LOADLINE_HOME=" + os.Getenv("LOADLINE_HOME"), "PATH=" + os.Getenv("PATH")},
		exetest.As(t, asLoadline)...)
	line = append(append(line, exetest.Path(t)), args...)
	cmd := exec.CommandContext(t.Context(), "sudo", line...) //nolint:gosec // G204: the running test binary
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); cmd.ProcessState == nil {
		t.Fatalf("run sudo: %v", err)
	}
	return result{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
}

// wantOwnFiles checks that every file in folder is the user's.
func wantOwnFiles(t *testing.T, folder string) {
	t.Helper()
	for _, name := range filetest.Names(t, folder) {
		info, err := os.Lstat(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int64(stat.Uid) != int64(os.Getuid()) {
			t.Errorf("%s is no longer the user's", filepath.Join(folder, name))
		}
	}
}
