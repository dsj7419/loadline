// Package launch starts a program that outlives the one that starts it.
package launch

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/dsj7419/loadline/internal/sessionenv"
)

// SpawnDetached starts exe with args as a server that outlives the hook or tap
// that starts it, and returns once it has started. The program keeps none of
// its caller's standard streams, since Claude Code waits for up to ten seconds
// for a hook whose output something still holds open. It shows no console
// window, and runs in the user's home directory, so that it holds no project
// directory open. Its environment is the caller's as sessionenv.Strip narrows
// it.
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

// StartWindowed starts name with args as SpawnDetached does, but for a program
// whose window the user is to see, such as a browser. It starts a batch file
// whatever its path and args hold: browser.Command is what refuses one that
// cmd.exe would act on. reaped is closed once the program has exited and been
// reaped.
func StartWindowed(name string, args ...string) (reaped <-chan struct{}, err error) {
	cmd, err := windowedCommand(name, args...)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	// Waiting for the program, rather than releasing it, reaps it as it exits,
	// so that on Unix it does not linger as a zombie for as long as the server
	// runs.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	return done, nil
}

func serverCommand(exe string, args ...string) (*exec.Cmd, error) {
	return homeCommand(serverAttr(), exe, args...)
}

func windowedCommand(name string, args ...string) (*exec.Cmd, error) {
	return homeCommand(windowedAttr(), name, args...)
}

// homeCommand returns the command that runs name with args in the user's home
// directory, started as attr says. Its standard streams are left nil, which
// gives the program the null device and passes on none of the caller's.
func homeCommand(attr *syscall.SysProcAttr, name string, args ...string) (*exec.Cmd, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find the home directory to run %s in: %w", name, err)
	}
	// name is Loadline's own executable, or what package browser opens the
	// dashboard with. No context is given, since ending it would end the
	// program too.
	cmd := exec.Command(name, args...) //nolint:gosec,noctx // G204: see above
	cmd.Dir = home
	cmd.Env = sessionenv.Strip(os.Environ())
	cmd.SysProcAttr = attr
	return cmd, nil
}
