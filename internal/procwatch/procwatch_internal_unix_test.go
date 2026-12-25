//go:build linux || darwin

package procwatch

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

const (
	// childEnv, when set, has this test binary run as a child of the tests
	// here: it says childReading, reads its stdin to the end, and exits.
	childEnv     = "LOADLINE_PROCWATCH_READ_STDIN"
	childReading = "reading\n"

	// childHangBound is how long a child may take to start, or to start and
	// exit, before it is taken to have hung. It decides nothing else: each
	// wait ends as soon as what it waits for holds. A race-enabled child on a
	// loaded machine takes seconds.
	childHangBound = 30 * time.Second
)

// init plays the child before TestMain can run any test. The child's stdin
// ends with the test binary that started it, however that ends, so no child
// outlives it.
func init() {
	if os.Getenv(childEnv) == "" {
		return
	}
	fmt.Print(childReading)
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// newChild is the child, for the test to start. With no stdin given, it
// finds the end of its stdin at once.
func newChild(t *testing.T) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	child := exec.CommandContext(context.Background(), exe, "-test.run=^$") //nolint:gosec // G204: the test binary itself
	child.Env = append(os.Environ(), childEnv+"=1")
	return child
}

// startUnreaped starts child and returns a watch on it. Nothing waits for the
// child, so once it exits it stays a zombie until the test waits for it. The
// test's end kills it, if it still runs, and waits for it, if nothing has.
func startUnreaped(t *testing.T, child *exec.Cmd) *Process {
	t.Helper()
	if err := child.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	watch, err := Watch(child.Process.Pid)
	if err != nil {
		t.Fatalf("Watch = %v", err)
	}
	t.Cleanup(watch.Close)
	return watch
}

// A process that has exited stays a zombie until its parent waits for it,
// and a zombie still answers signal 0. A server whose parent never waits for
// it has stopped all the same.
func TestExitWatch_AZombieHasExited(t *testing.T) {
	child := newChild(t)
	watch := startUnreaped(t, child)

	awaitExited(t, watch)
	assertUnreaped(t, child)
}

// awaitExited fails the test unless watch says, before childHangBound has
// passed, that its child has exited. The child must be about to exit by
// itself.
func awaitExited(t *testing.T, watch *Process) {
	t.Helper()
	for deadline := time.Now().Add(childHangBound); ; time.Sleep(10 * time.Millisecond) {
		exited, err := watch.Exited()
		if err != nil {
			t.Fatalf("exited = %v", err)
		}
		if exited {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("a child that exits by itself, and that nothing has waited for, still reads as running after %v", childHangBound)
			return
		}
	}
}

// assertUnreaped waits for child, which reads as exited, and fails the test
// unless it was a zombie until now. Wait succeeds only for one that was: one
// that still ran would have been ended by the kill, which does nothing to a
// zombie, and one that something else had waited for would be gone.
func assertUnreaped(t *testing.T, child *exec.Cmd) {
	t.Helper()
	_ = child.Process.Kill()
	if err := child.Wait(); err != nil {
		t.Errorf("wait for the child = %v, want it to have exited by itself, with nothing having waited for it", err)
	}
}

func TestExitWatch_ALiveProcessRuns(t *testing.T) {
	child := newChild(t)
	// Held open by child until the test's end waits for it.
	if _, err := child.StdinPipe(); err != nil {
		t.Fatalf("make the child's stdin: %v", err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatalf("make the child's stdout: %v", err)
	}
	watch := startUnreaped(t, child)

	// Killing a child that hangs ends its stdout, and with it the read.
	hung := time.AfterFunc(childHangBound, func() { _ = child.Process.Kill() })
	defer hung.Stop()
	if _, err := io.ReadFull(stdout, make([]byte, len(childReading))); err != nil {
		t.Fatalf("read that the child reads its stdin: %v", err)
	}

	if exited, err := watch.Exited(); exited || err != nil {
		t.Errorf("exited = %v, %v for a child that reads its stdin; want false", exited, err)
	}
}
