package launch_test

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/launch/launchtest"
)

// wantServerHidden: the server is told to start hidden, so that not even a
// console window flashes.
const wantServerHidden = true

// A process object lives as long as any handle to it is open, and its ID
// stays taken until then. So once the program has exited, its ID names no
// process unless something still holds it.
func TestSpawnDetached_KeepsNoHandleToTheProgram(t *testing.T) {
	c := launchtest.Expect(t, false)
	if err := launch.SpawnDetached(exetest.Path(t)); err != nil {
		t.Fatalf("SpawnDetached: %v", err)
	}
	report := c.Read(t)
	c.WaitExit(t)

	// Other programs, such as a virus scanner, may hold the process a while.
	deadline := time.Now().Add(10 * time.Second)
	for processHeld(t, report) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is held open 10 s after it exited, want no handle to it kept", report.PID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processHeld reports whether the process the report came from still
// exists, as a process that has not finished exiting or one that a handle
// keeps. A process created at another time has been given its ID since.
func processHeld(t *testing.T, report launchtest.Report) bool {
	t.Helper()
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(report.PID)) //nolint:gosec // G115: a process ID is far below 2^32
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		t.Fatalf("read the times of process %d: %v", report.PID, err)
	}
	return created.Nanoseconds() == report.Created
}
