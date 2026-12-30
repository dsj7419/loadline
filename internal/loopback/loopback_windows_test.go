package loopback_test

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// soExclusiveAddrUse is Winsock's SO_EXCLUSIVEADDRUSE, the complement of
// SO_REUSEADDR.
const soExclusiveAddrUse = ^windows.SO_REUSEADDR

// Windows refuses a loopback bind this way when another program has the port
// of every address to itself, and for a port in a range it reserves. A program
// that has the loopback address alone to itself makes it say "in use" instead.
//
// A socket on every address can make Windows Defender Firewall ask whether to
// let the test binary accept connections, so this runs only in CI (which sets
// CI=true).
func TestListen_APortHeldExclusivelyIsDenied(t *testing.T) {
	if os.Getenv("CI") != "true" {
		skiptest.OutsideCI(t, "binds a wildcard address, which can raise an interactive Windows Defender Firewall prompt on a developer machine")
	}
	socket, err := windows.WSASocket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP, nil, 0,
		windows.WSA_FLAG_OVERLAPPED|windows.WSA_FLAG_NO_HANDLE_INHERIT)
	if err != nil {
		t.Fatalf("open a socket: %v", err)
	}
	t.Cleanup(func() { _ = windows.Closesocket(socket) })
	if err := windows.SetsockoptInt(socket, windows.SOL_SOCKET, soExclusiveAddrUse, 1); err != nil {
		t.Fatalf("make the socket exclusive: %v", err)
	}
	if err := windows.Bind(socket, &windows.SockaddrInet4{}); err != nil {
		t.Fatalf("bind any port: %v", err)
	}
	address, err := windows.Getsockname(socket)
	if err != nil {
		t.Fatalf("ask for the socket's port: %v", err)
	}
	bound, ok := address.(*windows.SockaddrInet4)
	if !ok {
		t.Fatalf("bound to %T, want an IPv4 address", address)
	}

	assertRefused(t, bound.Port, false, true)
}
