//go:build unix

package launch_test

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/launch/launchtest"
)

// wantServerHidden: Unix has no window to hide.
const wantServerHidden = false

// A zombie still answers signal 0, so only a browser that has been reaped is
// gone to it.
func TestStartWindowed_LeavesNoZombie(t *testing.T) {
	c := launchtest.Expect(t, false)
	if err := c.Started(launch.StartWindowed(exetest.Path(t))); err != nil {
		t.Fatalf("StartWindowed: %v", err)
	}
	report := c.Read(t)
	c.WaitExit(t)

	if !c.WaitReaped(t) {
		return
	}

	if err := unix.Kill(report.PID, 0); !errors.Is(err, unix.ESRCH) {
		t.Errorf("signal 0 to process %d once it was reaped gave %v, want ESRCH: it is still there, as a zombie if it has exited", report.PID, err)
	}
}
