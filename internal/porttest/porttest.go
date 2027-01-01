// Package porttest gives tests ports of the loopback address that nothing
// listens on, and has one taken by a listener that says nothing.
//
// A port that the system chose, closed again for the test to name, is free for
// everybody: the system can give it to the next caller, in this process or in
// the tests of another package that run beside it.
package porttest

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// firstPort and endPort bound the ports given. A system that is left the
	// choice takes one from 32768 up on Linux, and from 49152 up on Windows and
	// macOS. Loadline's own default port is below them.
	firstPort, endPort = 10000, 32768

	// blockSize is how many ports a process claims at a time.
	blockSize = 128
	blocks    = (endPort - firstPort) / blockSize
)

// errNoneLeft is the refusal to give a port for the second time.
var errNoneLeft = errors.New("every port for tests is given out or in use")

// given are the ports of this process.
var given = pool{start: os.Getpid() % blocks}

// Free returns a port that nothing listens on. It gives none twice in one test
// binary, none that a test binary running beside it gets, and none that the
// system chooses for a listener or a connection.
func Free(tb testing.TB) int {
	tb.Helper()
	port, err := New()
	if err != nil {
		tb.Fatal(err)
	}
	return port
}

// New is Free for a TestMain, which has no test to fail.
func New() (int, error) { return given.take() }

// Listen has port taken until the test ends. Whoever connects hears nothing
// unless the test serves what it returns.
func Listen(tb testing.TB, port int) net.Listener {
	tb.Helper()
	listener, err := loopback.Listen(tb.Context(), port)
	if err != nil {
		tb.Fatalf("listen on port %d: %v", port, err)
	}
	tb.Cleanup(func() { _ = listener.Close() })
	return listener
}

// pool gives the ports of the blocks that it has claimed, each once. It claims
// a block by listening on its first port, which the system ends with the
// process.
type pool struct {
	mu sync.Mutex
	// start is the block to try first, and tried how many have been tried.
	start, tried int
	claims       []net.Listener
	// next is the port to look at next, and end the end of its block.
	next, end int
}

func (p *pool) take() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		for p.next < p.end {
			port := p.next
			p.next++
			if isFree(port) {
				return port, nil
			}
		}
		if err := p.claim(); err != nil {
			return 0, err
		}
	}
}

func (p *pool) claim() error {
	for p.tried < blocks {
		first := firstPort + (p.start+p.tried)%blocks*blockSize
		p.tried++
		if claim, err := loopback.Listen(context.Background(), first); err == nil {
			p.claims = append(p.claims, claim)
			p.next, p.end = first, first+blockSize
			return nil
		}
	}
	return errNoneLeft
}

// isFree reports whether nothing answers on port and a server can have it.
// Windows and macOS give a port of the loopback address also while a program
// listens on it for every address, and that one answers then.
func isFree(port int) bool {
	dialer := net.Dialer{Timeout: time.Second}
	if conn, err := dialer.DialContext(context.Background(), "tcp", wire.ListenAddress(port)); err == nil {
		_ = conn.Close()
		return false
	}
	return loopback.Try(context.Background(), port) == nil
}
