package daemon

import (
	"time"

	"golang.org/x/sys/windows"
)

// bootTime returns when the machine started: now less the time since then,
// which counts the time spent asleep too. Being derived, it can move by a
// few milliseconds from one call to the next.
func bootTime() (time.Time, error) {
	return time.Now().Add(-windows.DurationSinceBoot()), nil
}
