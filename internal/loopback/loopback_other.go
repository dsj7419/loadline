//go:build !windows

package loopback

import (
	"errors"
	"syscall"
)

// InUse reports whether err says that the port is taken.
func InUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}

// Denied reports whether err says that the system refuses this program the
// port.
func Denied(err error) bool {
	return errors.Is(err, syscall.EACCES)
}

// DeniedReason says, after the port's name, why a port that is Denied cannot
// be had.
const DeniedReason = "is not open to this program"
