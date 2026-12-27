package loopback

import (
	"errors"

	"golang.org/x/sys/windows"
)

// InUse reports whether err says that the port is taken. Winsock says so with
// WSAEADDRINUSE; syscall.EADDRINUSE is a value of Go's own on Windows, which
// no socket call returns.
func InUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE)
}

// Denied reports whether err says that the system refuses this program the
// port.
func Denied(err error) bool {
	return errors.Is(err, windows.WSAEACCES)
}

// DeniedReason says, after the port's name, why a port that is Denied cannot
// be had: it lies in a range Windows reserves (for Hyper-V or WinNAT), or
// another program holds it with an exclusive bind.
const DeniedReason = "is reserved by Windows or held exclusively by another program"
