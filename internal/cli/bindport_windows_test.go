package cli_test

import (
	"testing"

	"golang.org/x/sys/windows"
)

// bindOnly has a socket on port of the loopback interface that neither
// listens nor connects, until the test ends.
func bindOnly(t *testing.T, port int) {
	t.Helper()
	socket, err := windows.WSASocket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP, nil, 0,
		windows.WSA_FLAG_OVERLAPPED|windows.WSA_FLAG_NO_HANDLE_INHERIT)
	if err != nil {
		t.Fatalf("open a socket: %v", err)
	}
	t.Cleanup(func() { _ = windows.Closesocket(socket) })
	if err := windows.Bind(socket, &windows.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatalf("bind port %d: %v", port, err)
	}
}
