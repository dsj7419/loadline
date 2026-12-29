// Package launch starts Loadline's server apart from the hook, status line
// or terminal that asks for it, and opens the dashboard in a browser.
package launch

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/dsj7419/loadline/internal/sessionenv"
)

// SpawnDetached starts exe with args and leaves it running on its own: the
// server it starts outlives the hook or tap that starts it, keeps none of
// that process's standard streams, which Claude Code reads to their end,
// and never shows a console window. It runs in the user's home directory,
// so that it holds no project directory open, and with none of the Claude
// variables of the session whose hook started it. SpawnDetached returns once
// the program has started, without waiting for it.
func SpawnDetached(exe string, args ...string) error {
	cmd, err := serverCommand(exe, args...)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", exe, err)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("release %s: %w", exe, err)
	}
	return nil
}

// StartWindowed starts name with args, a program whose window the user is to
// see, such as a browser, and returns once it has started. The program runs in
// the home directory, with none of the caller's standard streams and none of
// the Claude variables of a session whose hook started the caller. Unlike
// Command, StartWindowed does not refuse a batch file whose path or arguments
// hold a character cmd.exe would act on. reaped is closed once the program has
// exited and been reaped, which a caller that must not outlive it can wait for.
func StartWindowed(name string, args ...string) (reaped <-chan struct{}, err error) {
	cmd, err := windowedCommand(name, args...)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	// Most launchers hand the URL to a running browser and exit at once.
	// Waiting for them here, rather than releasing them, reaps them as they
	// exit, so that on Unix none lingers as a zombie for as long as the
	// server runs.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	return done, nil
}

// serverCommand is the command SpawnDetached runs.
func serverCommand(exe string, args ...string) (*exec.Cmd, error) {
	return homeCommand(serverAttr(), exe, args...)
}

// windowedCommand is the command StartWindowed runs.
func windowedCommand(name string, args ...string) (*exec.Cmd, error) {
	return homeCommand(windowedAttr(), name, args...)
}

// homeCommand returns the command that runs name with args in the user's
// home directory, started as attr says. Its standard streams are left nil,
// which gives the program the null device and passes on none of the
// caller's. Its environment is the caller's without the variables of the
// Claude Code session whose hook may have started the caller, which carry
// that session's credentials.
func homeCommand(attr *syscall.SysProcAttr, name string, args ...string) (*exec.Cmd, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory to run %s in: %w", name, err)
	}
	// name is this program's own executable or the browser the config
	// names. No context is given, since ending it would end the program too.
	cmd := exec.Command(name, args...) //nolint:gosec,noctx // G204: see above
	cmd.Dir = home
	cmd.Env = sessionenv.Strip(os.Environ())
	cmd.SysProcAttr = attr
	return cmd, nil
}
