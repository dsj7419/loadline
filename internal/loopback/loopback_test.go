package loopback_test

import (
	"net"
	"testing"

	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/porttest"
)

// hold takes port, or any free one when it is 0, until the test ends or what
// it returns is closed.
func hold(t *testing.T, port int) (net.Listener, int) {
	t.Helper()
	listener, err := loopback.Listen(t.Context(), port)
	if err != nil {
		t.Fatalf("Listen(%d): %v", port, err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", listener.Addr())
	}
	return listener, address.Port
}

// assertRefused checks that neither Listen nor Try gets port, and that both
// give the reason that inUse and denied name.
func assertRefused(t *testing.T, port int, inUse, denied bool) {
	t.Helper()
	listener, listenErr := loopback.Listen(t.Context(), port)
	if listenErr == nil {
		_ = listener.Close()
	}
	for name, err := range map[string]error{"Listen": listenErr, "Try": loopback.Try(t.Context(), port)} {
		if err == nil {
			t.Errorf("%s(%d) = nil, want the port refused", name, port)
			continue
		}
		if got := loopback.InUse(err); got != inUse {
			t.Errorf("InUse(%v) of %s = %v, want %v", err, name, got, inUse)
		}
		if got := loopback.Denied(err); got != denied {
			t.Errorf("Denied(%v) of %s = %v, want %v", err, name, got, denied)
		}
	}
}

func TestListen_TakesThePortOfTheLoopbackAddressAlone(t *testing.T) {
	listener, port := hold(t, 0)

	if want := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String(); listener.Addr().String() != want {
		t.Errorf("listening on %v, want %v", listener.Addr(), want)
	}
}

func TestListen_APortThatAnotherHasIsInUse(t *testing.T) {
	_, port := hold(t, 0)

	assertRefused(t, port, true, false)
}

func TestTry_LeavesAFreePortFree(t *testing.T) {
	port := porttest.Free(t)

	if err := loopback.Try(t.Context(), port); err != nil {
		t.Fatalf("Try(%d) = %v, want a free port", port, err)
	}

	hold(t, port)
}
