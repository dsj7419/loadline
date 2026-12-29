//go:build unix

package launchtest

import (
	"os"

	"golang.org/x/sys/unix"
)

// inspect reports whether this process leads a session of its own.
func inspect(r *Report) {
	sid, err := unix.Getsid(0)
	r.Detached = err == nil && sid == os.Getpid()
}
