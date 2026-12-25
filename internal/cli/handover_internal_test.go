package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// When no connection to the configured port comes about, install tries the
// port itself before it stops the old server, as it does for one that
// refuses connections.
func TestServerToStop_TriesAPortThatNoConnectionComesAboutTo(t *testing.T) {
	const holderPort = 18291
	for name, tt := range map[string]struct {
		taken bool
		found bool
	}{
		"the port is free": {found: true},
		"a program has it": {taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			port, letGo := heldPort(t)
			if !tt.taken {
				letGo()
			}
			lockPath := filepath.Join(t.TempDir(), "server.lock")
			lock, err := serverlock.Acquire(context.Background(), lockPath, 0, nil)
			if err != nil {
				t.Fatalf("Acquire: %v", err)
			}
			t.Cleanup(func() { _ = lock.Release() })
			if err := lock.Record(serverlock.Holder{Port: holderPort, PID: os.Getpid()}); err != nil {
				t.Fatalf("Record: %v", err)
			}
			client := forward.Client{BaseURL: forward.LoopbackURL(port), HTTP: connectsNever(t), HealthTimeout: time.Millisecond}

			target, found, err := serverToStop(t.Context(), &printer{w: io.Discard}, handoverOptions{port: port, lockPath: lockPath},
				client, forward.PortAnswer{IsUnclear: true})

			if found != tt.found || (err != nil) != tt.taken {
				t.Fatalf("serverToStop() = %+v, %v, %v; want one found: %v, and an error: %v", target, found, err, tt.found, tt.taken)
			}
			if want := (stopTarget{port: holderPort, holderPID: os.Getpid()}); found && target != want {
				t.Errorf("serverToStop() = %+v, want %+v", target, want)
			}
		})
	}
}

// heldPort returns a port that no server can listen on, and what lets go of
// it.
func heldPort(t *testing.T) (port int, letGo func()) {
	t.Helper()
	held, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	address, ok := held.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", held.Addr())
	}
	return address.Port, func() { _ = held.Close() }
}

// The system says why it gives a port to no server, and install passes that
// on: a port Windows reserves needs another answer than a program to stop.
func TestNoServerThereError_SaysWhyThePortTakesNoServer(t *testing.T) {
	const rest = ", so no server can start there, and the Loadline server on port 18291 was left running; " +
		"to move it, set another port in the config, then run loadline install again"
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"reserved":     {err: accessDeniedListenError(18290), want: "the configured port 18290 " + accessDeniedReason + rest},
		"another case": {err: errors.New("no buffer space"), want: "the configured port 18290 cannot be used (no buffer space)" + rest},
	} {
		t.Run(name, func(t *testing.T) {
			if got := noServerThereError(18290, 18291, tt.err).Error(); got != tt.want {
				t.Errorf("noServerThereError() = %q\nwant %q", got, tt.want)
			}
		})
	}
}
