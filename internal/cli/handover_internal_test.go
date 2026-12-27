package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/wire"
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
			client := forward.Client{BaseURL: wire.BaseURL(port), HTTP: connectsNever(t), HealthTimeout: time.Millisecond}

			target, found, err := serverToStop(t.Context(), console.NewPrinter(io.Discard), handoverOptions{port: port, lockPath: lockPath},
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
		"reserved":     {err: accessDeniedListenError(18290), want: "the configured port 18290 " + loopback.DeniedReason + rest},
		"another case": {err: errors.New("no buffer space"), want: "the configured port 18290 cannot be used (no buffer space)" + rest},
	} {
		t.Run(name, func(t *testing.T) {
			if got := noServerThereError(18290, 18291, tt.err).Error(); got != tt.want {
				t.Errorf("noServerThereError() = %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A hand-over gives the old server 10 s to exit, twice the time its shutdown
// may take. The new one gets 13 s to answer: the 10 s it may wait for the
// history, and the 3 s that open gives a server to start.
func TestHandOver_WaitsTenSecondsForTheOldServerAndThirteenForTheNewOne(t *testing.T) {
	t.Run("the old server runs on", func(t *testing.T) {
		old := newStoppable(t)
		h := startHandOver(t, old)

		h.awaitWait(t, old.asked, 10*time.Second)
		h.clock.Advance(10 * time.Second)

		h.assertFailed(t, false, fmt.Sprintf("the server on port %d was asked to stop, but still answers after 10s; "+
			"once it has stopped, run loadline open", old.port))
	})

	t.Run("the new server does not answer", func(t *testing.T) {
		old := newStoppable(t)
		h := startHandOver(t, old)

		h.awaitWait(t, old.asked, 10*time.Second)
		old.end()
		h.clock.Advance(50 * time.Millisecond)
		h.awaitWait(t, h.spawned, 13*time.Second)
		h.clock.Advance(13 * time.Second)

		h.assertFailed(t, true, fmt.Sprintf("the old server stopped, but the new one did not start: "+
			"the server started on port %d did not answer within 13s; run loadline open", old.port))
	})
}

// handOverHangs is how long a step of a hand-over may take before the test
// takes it to have hung.
const handOverHangs = 30 * time.Second

// handOverRun is a hand-over whose waits run on clock.
type handOverRun struct {
	clock *clocktest.Clock
	// spawned gets a value when it starts the new server.
	spawned chan struct{}
	done    chan handOverResult
}

type handOverResult struct {
	stoppedOld bool
	err        error
}

// startHandOver hands old over to a server that never answers.
func startHandOver(t *testing.T, old *stoppable) *handOverRun {
	t.Helper()
	h := &handOverRun{
		clock:   clocktest.New(time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)),
		spawned: make(chan struct{}, 1), done: make(chan handOverResult, 1),
	}
	o := handoverOptions{
		port: old.port, exe: "loadline", lockPath: filepath.Join(t.TempDir(), "server.lock"), replaced: true, after: h.clock.AfterFunc,
		spawn: func(string, ...string) error {
			h.spawned <- struct{}{}
			return nil
		},
	}
	go func() {
		stoppedOld, err := handOver(t.Context(), console.NewPrinter(io.Discard), o)
		h.done <- handOverResult{stoppedOld: stoppedOld, err: err}
	}()
	return h
}

// awaitWait waits for begun, and then until the hand-over looks at a server
// every 50 ms for up to limit.
func (h *handOverRun) awaitWait(t *testing.T, begun <-chan struct{}, limit time.Duration) {
	t.Helper()
	select {
	case <-begun:
	case <-time.After(handOverHangs):
		t.Fatalf("the hand-over did not get to its wait of %v", limit)
	}
	h.clock.WaitForTimers(t, 2)
	if got, want := h.clock.Pending(), []time.Duration{50 * time.Millisecond, limit}; !slices.Equal(got, want) {
		t.Fatalf("the hand-over waits %v, want %v", got, want)
	}
}

func (h *handOverRun) assertFailed(t *testing.T, stoppedOld bool, want string) {
	t.Helper()
	select {
	case got := <-h.done:
		if got.stoppedOld != stoppedOld || got.err == nil || got.err.Error() != want {
			t.Errorf("handOver() = %v, %v\nwant %v, %s", got.stoppedOld, got.err, stoppedOld, want)
		}
	case <-time.After(handOverHangs):
		t.Fatal("the hand-over did not end")
	}
}

// stoppable stands in for a server that takes a stop request and answers on.
type stoppable struct {
	port int
	// asked gets a value when it is asked to stop.
	asked   chan struct{}
	server  *httptest.Server
	process *exetest.Process
}

func newStoppable(t *testing.T) *stoppable {
	t.Helper()
	s := &stoppable{asked: make(chan struct{}, 1), process: exetest.Start(t)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"app":"loadline","version":"0.1.1"}`)
	})
	mux.HandleFunc("POST /api/stop", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"stopping":true,"pid":%d}`, s.process.PID())
		s.asked <- struct{}{}
	})
	s.server = httptest.NewServer(mux)
	t.Cleanup(s.server.Close)
	address, ok := s.server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", s.server.Listener.Addr())
	}
	s.port = address.Port
	return s
}

// end ends the server, its process last.
func (s *stoppable) end() {
	s.server.Close()
	s.process.End()
}
