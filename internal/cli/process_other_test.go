//go:build linux || darwin

package cli_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"unsafe"

	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/exetest"
)

// exited reports whether the process pid, a child that this test binary
// started, has exited by now, whether or not it has been waited for. It asks
// the system what a parent may wait for, which a child is once its last
// thread has ended, its memory freed and its files closed. Signal 0 would
// find it until it was waited for, and its state is what the code under test
// goes by. The question returns at once (WNOHANG), and leaves the child to be
// waited for by whoever started it (WNOWAIT).
func exited(t *testing.T, pid int) bool {
	t.Helper()
	const byProcessID = 1 // P_PID, on Linux and macOS alike
	// The start of siginfo_t, and room for all of either system's.
	var info struct {
		signal int32
		_      [31]int32
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, byProcessID, uintptr(pid),
		uintptr(unsafe.Pointer(&info)), //nolint:gosec // G103: waitid fills it in, and package syscall wraps no waitid
		syscall.WEXITED|syscall.WNOHANG|syscall.WNOWAIT, 0, 0)
	switch {
	case errors.Is(errno, syscall.ECHILD):
		// Waited for already, so no longer a child.
		return true
	case errno != 0:
		t.Fatalf("ask whether process %d can be waited for: %v", pid, errno)
	}
	// For a child that runs, info is left without a signal.
	return info.signal == int32(syscall.SIGCHLD)
}

func TestExited_AChildThatRunsHasNot(t *testing.T) {
	if exited(t, exetest.Start(t).PID()) {
		t.Error("a child that waits to be ended reads as exited")
	}
}

// Nothing waits for the child before exited has said that it has exited, as
// nothing may have for a server that a test sees stop.
func TestExited_AChildThatNothingHasWaitedForHas(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	// TestMain has this one exit at once.
	child := exec.CommandContext(context.Background(), exe, "serve") //nolint:gosec // G204: the test binary itself
	if err := child.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})

	daemontest.WaitFor(t, "the child to read as exited", func() bool { return exited(t, child.Process.Pid) })

	// The kill does nothing to a child that has exited, and Wait fails for one
	// that something else has waited for.
	_ = child.Process.Kill()
	if err := child.Wait(); err != nil {
		t.Errorf("wait for the child = %v, want it to have exited by itself, with nothing having waited for it", err)
	}
	if !exited(t, child.Process.Pid) {
		t.Error("the child reads as running once it has been waited for")
	}
}
