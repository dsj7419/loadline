package porttest

import (
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// More than a block's, from several goroutines, as parallel tests ask.
func TestFree_GivesNoPortTwice(t *testing.T) {
	const askers, each = 4, blockSize
	ports := make([][]int, askers)
	var asking sync.WaitGroup
	for i := range ports {
		asking.Go(func() {
			for range each {
				ports[i] = append(ports[i], Free(t))
			}
		})
	}
	asking.Wait()

	seen := map[int]bool{}
	for _, some := range ports {
		for _, port := range some {
			if seen[port] {
				t.Errorf("port %d was given twice", port)
			}
			seen[port] = true
			if port < firstPort || port >= endPort {
				t.Errorf("port %d is not in %d to %d", port, firstPort, endPort-1)
			}
			if err := loopback.Try(t.Context(), port); err != nil {
				t.Errorf("port %d is not free: %v", port, err)
			}
		}
	}
	if len(seen) != askers*each {
		t.Errorf("%d ports were given, want %d", len(seen), askers*each)
	}
}

// The claims are the system's to keep apart, so two pools in one process stand
// for two processes. They start at the same block, as two processes can.
func TestPool_GivesNoneThatAnotherGives(t *testing.T) {
	one, other := newPool(t), newPool(t)
	seen := map[int]bool{}
	for range blockSize + 1 {
		for _, p := range []*pool{one, other} {
			port := takeFrom(t, p)
			if seen[port] {
				t.Fatalf("port %d was given to both", port)
			}
			seen[port] = true
		}
	}
}

func TestPool_PassesOverAPortInUse(t *testing.T) {
	p := newPool(t)
	taken := takeFrom(t, p)
	listenOn(t, net.IPv4(127, 0, 0, 1), taken)
	p.next = taken

	if got := takeFrom(t, p); got == taken {
		t.Errorf("port %d was given", got)
	}
}

// macOS lets a server listen on a port that a program connects from, so the
// pool may give that one there.
func TestPool_GivesAPortToListenOnWhereAProgramConnectsFromOne(t *testing.T) {
	p := newPool(t)
	taken := takeFrom(t, p)
	connectFrom(t, taken)
	p.next = taken

	got := takeFrom(t, p)

	if err := loopback.Try(t.Context(), got); err != nil {
		t.Errorf("port %d was given, but no server can listen on it: %v", got, err)
	}
}

func TestPool_RefusesWhenNoneIsLeft(t *testing.T) {
	p := newPool(t)
	p.tried = blocks

	if port, err := p.take(); port != 0 || !errors.Is(err, errNoneLeft) {
		t.Errorf("take = %d, %v; want %v", port, err, errNoneLeft)
	}
}

// Were they among the ports given here, any listener or connection beside a
// test could have the test's port.
func TestSystem_ChoosesNoneOfThePortsGivenHere(t *testing.T) {
	for range 50 {
		listener, err := loopback.Listen(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = listener.Close()
		if port := portOf(t, listener); port >= firstPort && port < endPort {
			skiptest.OutsideCI(t, "this system is set to choose ports such as %d itself, below %d", port, endPort)
		}
	}
}

// newPool returns a pool that claims blocks far from those of this process,
// and lets go of them as the test ends.
func newPool(t *testing.T) *pool {
	t.Helper()
	p := &pool{start: (given.start + blocks/2) % blocks}
	t.Cleanup(func() {
		for _, claim := range p.claims {
			_ = claim.Close()
		}
	})
	return p
}

func takeFrom(t *testing.T, p *pool) int {
	t.Helper()
	port, err := p.take()
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func listenOn(t *testing.T, ip net.IP, port int) {
	t.Helper()
	address := net.TCPAddr{IP: ip, Port: port}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
}

// connectFrom has port taken by a connection to elsewhere until the test ends.
func connectFrom(t *testing.T, port int) {
	t.Helper()
	elsewhere, err := loopback.Listen(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = elsewhere.Close() })
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}
	conn, err := dialer.DialContext(t.Context(), "tcp", elsewhere.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
}

func portOf(t *testing.T, listener net.Listener) int {
	t.Helper()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", listener.Addr())
	}
	return address.Port
}
