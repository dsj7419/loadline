package procwatch

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

// mainThreadEndsEnv, when set, has this test binary run as a child whose main
// thread ends at once, while its other threads run until its stdin ends.
const mainThreadEndsEnv = "LOADLINE_PROCWATCH_MAIN_THREAD_ENDS"

// init plays that child. Go runs every init on the main thread.
func init() {
	if os.Getenv(mainThreadEndsEnv) == "" {
		return
	}
	go func() {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}()
	// The system call ends the thread that makes it, and only that one.
	_, _, _ = syscall.Syscall(syscall.SYS_EXIT, 0, 0, 0)
}

// The state in /proc is the main thread's. A process that ends may lose that
// thread first, and reads as a zombie while its other threads still free its
// memory and close its files. This child stays that way until it is let go.
func TestExitWatch_AProcessRunsUntilItsLastThreadHasEnded(t *testing.T) {
	child := newChild(t)
	child.Env = append(os.Environ(), mainThreadEndsEnv+"=1")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatalf("make the child's stdin: %v", err)
	}
	watch := startUnreaped(t, child)
	awaitMainThreadsEnd(t, child.Process.Pid)

	if exited, err := watch.Exited(); exited || err != nil {
		t.Errorf("exited = %v, %v while only the child's main thread has ended; want false", exited, err)
	}

	if err := stdin.Close(); err != nil {
		t.Fatalf("end the child's stdin: %v", err)
	}
	awaitExited(t, watch)
	assertUnreaped(t, child)
}

// awaitMainThreadsEnd waits until the main thread of the process pid has
// ended, as its state in /proc says.
func awaitMainThreadsEnd(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(childHangBound); ; time.Sleep(10 * time.Millisecond) {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			t.Fatalf("read the child's state: %v", err)
		}
		state, err := parseStatState(stat)
		if err != nil {
			t.Fatalf("parse %q: %v", stat, err)
		}
		if state == 'Z' {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child's main thread still has the state %q after %v", state, childHangBound)
		}
	}
}
