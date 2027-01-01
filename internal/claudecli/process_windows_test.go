package claudecli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// processAlive reports whether the process with the given ID is running.
func processAlive(pid int) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)) //nolint:gosec // G115: a process ID is far below 2^32
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	event, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// An npm install puts a claude.cmd on PATH. cmd.exe runs it, and the real
// program is cmd.exe's child.
func TestExec_RunKillsWhatACmdShimStarted(t *testing.T) {
	dir := t.TempDir()
	shim := writeHelperShim(t, dir, "sleeper")
	pidFile := filepath.Join(dir, "descendant.pid")
	t.Setenv(helperPIDEnv, pidFile)

	err := runUntilDescendantStarts(t, Exec{Path: shim, DefaultDir: defaultDir}, pidFile)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	awaitGone(t, descendantPID(t, pidFile))
}

var procGetProcessHandleCount = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")

// openHandles counts the handles that this process has open.
func openHandles(t *testing.T) int {
	t.Helper()
	var count uint32
	//nolint:gosec // G103: the call's documented argument
	if ok, _, err := procGetProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&count))); ok == 0 {
		t.Fatalf("GetProcessHandleCount: %v", err)
	}
	return int(count)
}

// A server runs claude for each account over and over, for weeks. A call whose
// context has ended has a job too, and starts no process, so many take no time.
// The test's own runtime opens a few handles meanwhile.
func TestExec_RunLeavesNoJobOpen(t *testing.T) {
	const calls = 200
	e := helperExec(t, "echo")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	before := openHandles(t)
	for range calls {
		if _, err := e.Run(ctx, account, "agents"); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	}

	if more := openHandles(t) - before; more > calls/2 {
		t.Errorf("%d more handles are open after %d calls", more, calls)
	}
}

func TestReadPublished_WaitsOutTheRenameThatPublishedTheFile(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "descendant.pid")
	if err := writePIDFile(pidFile); err != nil {
		t.Fatalf("write the pid file: %v", err)
	}
	release := fspermtest.HoldAsRenaming(t, pidFile)
	if _, err := os.ReadFile(pidFile); !fspermtest.IsSharingViolation(err) {
		t.Fatalf("reading a held pid file gave %v, want the sharing violation this test is about", err)
	}

	// The timer runs out only while the read waits.
	var data []byte
	deadlinetest.Waited(t, func() {
		time.AfterFunc(20*time.Millisecond, release)
		data = readPublished(t, pidFile, "the pid file")
	})

	if want := strconv.Itoa(os.Getpid()); string(data) != want {
		t.Errorf("read %q, want the pid written, %q", data, want)
	}
}
