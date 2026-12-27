package deadlinetest

import (
	"testing"
	"testing/synctest"
	"time"
)

// Waited runs f in a synctest bubble and returns how far the bubble's
// clock moved meanwhile. That clock moves only while f waits on time, as a
// pause between renames does, so the result is exactly the time f waited,
// however slow the machine. Only waits on Go's own clock count: one that
// blocks in a system call, such as a sleep the system does for it, reads as
// no time at all.
func Waited(t *testing.T, f func()) time.Duration {
	t.Helper()
	var waited time.Duration
	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		f()
		waited = time.Since(start)
	})
	return waited
}
