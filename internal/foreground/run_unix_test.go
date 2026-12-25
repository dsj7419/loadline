//go:build unix

package foreground

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// runLauncher runs the launcher cmd and returns its process ID and exit code.
func runLauncher(t *testing.T, cmd *exec.Cmd) (pid, code int) {
	t.Helper()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited {
		t.Fatalf("run the launcher: %v", err)
	}
	if code = cmd.ProcessState.ExitCode(); code == launcherFailed {
		t.Fatalf("Run failed: %s", stderr.String())
	}
	return cmd.ProcessState.Pid(), code
}

// The program takes the launcher's process over, so the shell waits for the
// program itself, and its job control and signals reach it.
func TestRun_ReplacesTheProcess(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")

	pid, _ := runLauncher(t, launcher(t, handOff{Path: fakeclaude.Install(t, t.TempDir()), Env: claudeEnv(report)}))

	if got := fakeclaude.ReadReport(t, report).PID; got != pid {
		t.Errorf("the program ran as process %d, want the launcher's own, %d", got, pid)
	}
}

func TestRun_ArgumentsAndEnvironmentArriveExactly(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	args := []string{
		"-p", "fix the bug", "", " ", `a"&b`, "'a'", "$HOME", "%PATH%", "*", `C:\x\`, "a\nb", "é", "not \xff UTF-8", "--", "-",
	}
	cmd := launcher(t, handOff{
		Path: fakeclaude.Install(t, t.TempDir()),
		Args: args,
		// The whole environment, with nothing of the launcher's own.
		Env: []string{fakeclaude.ReportVar + "=" + report, "CLAUDE_CONFIG_DIR=/srv/acme/a b/.claude-\xff"},
	})
	cmd.Env = append(cmd.Env, "LOADLINE_ACCOUNT=B", "CLAUDE_CONFIG_DIR=/srv/acme/.claude")

	_, code := runLauncher(t, cmd)

	if code != 0 {
		t.Errorf("the launcher's exit code is %d, want 0", code)
	}
	got := fakeclaude.ReadReport(t, report)
	if !slices.Equal(got.Args, args) {
		t.Errorf("the program got the arguments\n%q, want\n%q", got.Args, args)
	}
	if want := "/srv/acme/a b/.claude-\xff"; got.ConfigDir != want {
		t.Errorf("the program got CLAUDE_CONFIG_DIR=%q, want %q", got.ConfigDir, want)
	}
	if got.OverrideSet {
		t.Error("the program got the launcher's LOADLINE_ACCOUNT, which was not in the environment it was given")
	}
}

func TestRun_PassesTheExitCode(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	for _, want := range []int{0, 1, 7, 255} {
		t.Run(strconv.Itoa(want), func(t *testing.T) {
			env := claudeEnv(filepath.Join(t.TempDir(), "report"), fmt.Sprintf("%s=%d", fakeclaude.ExitVar, want))

			if _, got := runLauncher(t, launcher(t, handOff{Path: claude, Env: env})); got != want {
				t.Errorf("the launcher's exit code is %d, want %d", got, want)
			}
		})
	}
}

func TestRun_MissingProgramIsNotExist(t *testing.T) {
	_, err := Run(filepath.Join(t.TempDir(), "claude"), nil, os.Environ())

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Run gave %v, want an error that wraps fs.ErrNotExist", err)
	}
}

// The link is there, but nothing is where it points.
func TestRun_ALinkToNothingIsNotExist(t *testing.T) {
	link := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("gone", link); err != nil {
		t.Fatal(err)
	}

	_, err := Run(link, nil, os.Environ())

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Run gave %v, want an error that wraps fs.ErrNotExist", err)
	}
}

// The system says "no such file" too when only the interpreter or the loader
// is missing, as for a claude that was built for another C library. That claude
// is missing would send the user looking for a file that is there.
func TestRun_AMissingInterpreterIsNotAMissingProgram(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/srv/acme/gone/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	_, err := Run(path, nil, os.Environ())

	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Run gave %v, want an error that wraps neither fs.ErrNotExist nor fs.ErrPermission", err)
	}
	if want := "start " + path + ": it is there, but the interpreter or loader it needs is missing"; err.Error() != want {
		t.Errorf("Run gave %q, want %q", err, want)
	}
}

func TestRun_AFileThatMayNotRunIsPermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Run(path, nil, os.Environ())

	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Run gave %v, want an error that wraps fs.ErrPermission", err)
	}
}

// The program's own path is its name, as a shell gives it. Any other failure
// is told apart from a program that is missing or may not run.
func TestRun_GivesTheProgramItsPathAndSaysWhyItCouldNotStart(t *testing.T) {
	var gotPath string
	var gotArgv, gotEnv []string
	t.Cleanup(func() { execve = syscall.Exec })
	execve = func(path string, argv, env []string) error {
		gotPath, gotArgv, gotEnv = path, argv, env
		return syscall.E2BIG
	}

	_, err := Run("/srv/acme/bin/claude", []string{"-p", "x"}, []string{"A=1"})

	if want := []string{"/srv/acme/bin/claude", "-p", "x"}; gotPath != want[0] || !slices.Equal(gotArgv, want) || !slices.Equal(gotEnv, []string{"A=1"}) {
		t.Errorf("Run started %q as %q with %q, want %q with A=1", gotPath, gotArgv, gotEnv, want)
	}
	if !errors.Is(err, syscall.E2BIG) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		t.Errorf("Run gave %v, want an error that wraps only %v", err, syscall.E2BIG)
	}
}
