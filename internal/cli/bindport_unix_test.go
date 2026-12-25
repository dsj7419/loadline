//go:build !windows

package cli_test

import (
	"syscall"
	"testing"
)

// bindOnly has a socket on port of the loopback interface that neither
// listens nor connects, until the test ends.
func bindOnly(t *testing.T, port int) {
	t.Helper()
	// Kept from the processes that other tests start, which would hold the
	// port for longer.
	syscall.ForkLock.RLock()
	socket, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(socket)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("open a socket: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Close(socket) })
	if err := syscall.Bind(socket, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatalf("bind port %d: %v", port, err)
	}
}
