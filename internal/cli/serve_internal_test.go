package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/spool"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/wire"
)

var idleT0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// idleWatch runs waitIdle on a manual clock.
type idleWatch struct {
	clock  *clocktest.Clock
	live   atomic.Bool
	cancel context.CancelFunc
	done   chan bool
}

// startIdleWatch runs waitIdle until it returns or the test ends.
func startIdleWatch(t *testing.T, idleAfter time.Duration, live bool) *idleWatch {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w := &idleWatch{clock: clocktest.New(idleT0), cancel: cancel, done: make(chan bool, 1)}
	w.live.Store(live)
	go func() { w.done <- waitIdle(ctx, w.live.Load, idleAfter, w.clock.Now, w.clock.AfterFunc) }()
	t.Cleanup(cancel)
	return w
}

// check moves the clock to the next check once the watch has armed it.
func (w *idleWatch) check(t *testing.T) {
	t.Helper()
	w.clock.WaitForTimers(t, 1)
	w.clock.Advance(idleCheckEvery)
}

func (w *idleWatch) assertWaiting(t *testing.T) {
	t.Helper()
	w.clock.WaitForTimers(t, 1)
	select {
	case idle := <-w.done:
		t.Fatalf("waitIdle returned %v after %v", idle, w.clock.Now().Sub(idleT0))
	default:
	}
}

func (w *idleWatch) assertIdle(t *testing.T, after time.Duration) {
	t.Helper()
	select {
	case idle := <-w.done:
		if !idle {
			t.Fatal("waitIdle returned false, want idle")
		}
		if got := w.clock.Now().Sub(idleT0); got != after {
			t.Errorf("idle after %v, want %v", got, after)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitIdle did not return")
	}
}

func TestWaitIdle_ReturnsOnceNoSessionWasLiveForTheWholeSpan(t *testing.T) {
	w := startIdleWatch(t, time.Minute, false)

	for range 3 {
		w.check(t)
		w.assertWaiting(t)
	}
	w.check(t)

	w.assertIdle(t, time.Minute)
}

func TestWaitIdle_ALiveSessionStartsTheSpanAgain(t *testing.T) {
	w := startIdleWatch(t, time.Minute, false)
	w.check(t)
	w.check(t)
	w.assertWaiting(t)
	w.live.Store(true)
	w.check(t) // 45 s: live
	w.assertWaiting(t)
	w.live.Store(false)

	// Idle is first seen at 60 s, so the span ends at 120 s.
	for range 4 {
		w.check(t)
		w.assertWaiting(t)
	}
	w.check(t)

	w.assertIdle(t, 2*time.Minute)
}

func TestWaitIdle_StopsWithItsContext(t *testing.T) {
	w := startIdleWatch(t, time.Minute, true)
	w.clock.WaitForTimers(t, 1)

	w.cancel()

	select {
	case idle := <-w.done:
		if idle {
			t.Error("waitIdle returned true after its context ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitIdle did not return after its context ended")
	}
	if pending := w.clock.Pending(); len(pending) != 0 {
		t.Errorf("timers %v left pending", pending)
	}
}

// noClaude is a Runner for tests that must never run claude.
type noClaude struct{ t *testing.T }

func (c noClaude) Run(context.Context, domain.ConfigDir, ...string) ([]byte, error) {
	c.t.Error("ran claude")
	return nil, errors.New("no claude here")
}

// A drain that shutdown interrupts, here in the first event, is not a failure
// of the events it did not reach: they stay spooled for the next server, none
// of them set aside. A drain that begins after the shutdown takes none either.
func TestDrain_ShutdownLeavesTheRestSpooled(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir, SpoolDir: filepath.Join(dir, "spool")}
	queue := spool.Queue{Dir: paths.SpoolDir}
	for i := range 3 {
		env := protocol.Envelope{
			V: protocol.SchemaVersion, ID: fmt.Sprintf("%016x", i+1), Kind: protocol.KindHook, At: idleT0,
			ConfigDir: dir, Payload: json.RawMessage(fmt.Sprintf(`{"session_id":"s%d","hook_event_name":"Stop"}`, i)),
		}
		if err := queue.Put(env); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	clock := clocktest.New(idleT0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var draining atomic.Bool
	now := func() time.Time {
		if draining.Load() { // the server dates an event as it takes it
			cancel()
		}
		return clock.Now()
	}
	s := newInstance(t.Context(), ServeOptions{Paths: paths, Home: dir, Runner: noClaude{t}, Clock: now, Ticker: clock},
		config.Defaults(), nil, porttest.Free(t), []byte(strings.Repeat("ab", 32)), slog.New(slog.DiscardHandler))
	defer s.tracker.Close()
	draining.Store(true)

	for _, drain := range []string{"the drain that shutdown interrupts", "a drain that begins after it"} {
		s.drain(ctx)

		left, err := filepath.Glob(filepath.Join(paths.SpoolDir, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 2 {
			t.Errorf("after %s the spool holds %d events, want the two that the first had not reached", drain, len(left))
		}
		if got := s.tracker.Snapshot().Sessions; len(got) != 1 {
			t.Errorf("after %s %d sessions are applied, want that of the event the first was in as shutdown began", drain, len(got))
		}
	}
}

// A stop request repeated while the server stops is answered as the first
// was, and asks nothing more of it.
func TestInstance_AnswersAStopRequestRepeatedWhileItStops(t *testing.T) {
	const port = 40001 // named in the Host header only; nothing listens
	token := []byte(strings.Repeat("ab", 32))
	dir := t.TempDir()
	o := ServeOptions{Paths: config.Paths{DataDir: dir, SpoolDir: filepath.Join(dir, "spool")}, Demo: true, NoOpen: true}
	s := newInstance(t.Context(), o, config.Defaults(), nil, port, token, slog.New(slog.DiscardHandler))
	t.Cleanup(s.tracker.Close)

	for i := range 2 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/stop", http.NoBody)
		req.Host = fmt.Sprintf("127.0.0.1:%d", port)
		req.Header.Set("X-Loadline-Token", string(token))
		rec := httptest.NewRecorder()
		s.srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("stop request %d = %d %q, want 200", i+1, rec.Code, rec.Body.String())
		}
	}
	select {
	case <-s.stopAsked:
	default:
		t.Error("the server was not asked to stop")
	}
}

// connListener hands a server the connections sent on conns. Unlike a socket,
// it can be waited on in a synctest bubble.
type connListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *connListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// stuckOnceWriting is a context that holds up whoever asks when it ends, from
// the moment the history is being written until release is closed. A write it
// is given to holds the database's one connection as a disk that no longer
// answers would. It has to be the only write: during another one it would be
// held up while it asks for the connection, with the pool locked. It closes
// stuck once it holds one up.
type stuckOnceWriting struct {
	context.Context
	other          *sql.DB
	stuck, release chan struct{}
	once           sync.Once
}

func (c *stuckOnceWriting) Done() <-chan struct{} {
	if c.writing() {
		c.once.Do(func() { close(c.stuck) })
		<-c.release
	}
	return c.Context.Done()
}

// writing reports whether the history is being written: only one connection
// at a time gets to.
func (c *stuckOnceWriting) writing() bool {
	tx, err := c.other.BeginTx(c.Context, nil)
	if err != nil {
		return true
	}
	_ = tx.Rollback()
	return false
}

// The next server, install and loadline stop all allow a server that stops
// serverlock.ReleaseWithin. Serve lets go of the lock as soon as run has
// returned, so run has to return within it even when a request that does not
// end uses up the shutdown, a poll that does not end the wait for the workers,
// and a write that does not end the wait to close the database.
//
// One limit does not run out here: the 500 ms that the recorder allows a write
// it has abandoned. Only a write of its own can take that long, and here the
// database's one connection is with the other write.
func TestInstance_StopsInTimeForTheNextServerWhenAllItsLimitsRunOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const port = 40001 // named in the Host header only; nothing listens
		dir := t.TempDir()
		paths := config.Paths{DataDir: dir, SpoolDir: filepath.Join(dir, "spool"), DBFile: filepath.Join(dir, "loadline.db")}
		token := strings.Repeat("ab", 32)
		ready := make(chan struct{})
		var closing time.Time
		home := filepath.Join(dir, "home")
		if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		pollHeld, releasePoll := hold(t)
		claude := hungClaude{hang: []string{"agents"}, release: pollHeld}
		o := ServeOptions{
			Paths: paths, Home: home, NoOpen: true, Runner: claude,
			Ready:              func(string) { close(ready) },
			beforeHistoryClose: func() { closing = time.Now() },
		}
		var logged bytes.Buffer
		s := newInstance(t.Context(), o, config.Defaults(), nil, port, []byte(token), slog.New(slog.NewTextHandler(&logged, nil)))
		if s.history == nil {
			t.Fatalf("the history did not open:\n%s", logged.String())
		}
		listener := &connListener{conns: make(chan net.Conn), closed: make(chan struct{})}
		returned := make(chan error, 1)
		go func() { returned <- s.run(t.Context(), listener) }()
		<-ready

		request, theirs := net.Pipe()
		defer func() { _ = request.Close() }()
		listener.conns <- theirs
		if _, err := fmt.Fprintf(request, "POST %s HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n%s: %s\r\nContent-Length: 9\r\n\r\n",
			wire.HookPath, port, wire.TokenHeader, token); err != nil {
			t.Fatalf("begin a request: %v", err)
		}
		other, err := sql.Open("sqlite", paths.DBFile+"?_txlock=immediate&_busy_timeout=0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = other.Close() }()
		writeHeld, releaseWrite := hold(t)
		write := &stuckOnceWriting{Context: t.Context(), other: other, stuck: make(chan struct{}), release: writeHeld}
		synctest.Wait() // for the prune that the server starts with
		if write.writing() {
			t.Fatal("the history is being written already")
		}
		written := make(chan struct{})
		go func() {
			defer close(written)
			_ = s.history.db.Prune(write, time.Time{}) // the database closes under it
		}()
		<-write.stuck
		synctest.Wait()

		stopped := time.Now()
		// Not the end of its context, which would tell the workers by itself.
		close(s.stopAsked)
		err = awaitStop(t, returned)
		took := time.Since(stopped)

		if err != nil {
			t.Errorf("run: %v, want nil", err)
		}
		if shutdown := closing.Sub(stopped); shutdown != 5*time.Second || !strings.Contains(logged.String(), shutdownTimedOutMessage) {
			t.Errorf("the shutdown took %v, want it to run out of its 5 s; the log:\n%s", shutdown, logged.String())
		}
		if !strings.Contains(logged.String(), `work="listing the sessions"`) {
			t.Errorf("the wait for the poll did not run out; the log:\n%s", logged.String())
		}
		if took <= closing.Sub(stopped) {
			t.Error("closing the database did not wait for the write")
		}
		releasePoll()
		synctest.Wait() // for the poll to end
		// The next server has the lock by now, and may read the history before
		// this process, and its write, have ended.
		if next, err := store.Open(t.Context(), paths.DBFile); err != nil {
			t.Errorf("open the history beside the write that hangs: %v", err)
		} else {
			if _, _, err := next.Load(t.Context(), time.Time{}); err != nil {
				t.Errorf("read the history beside the write that hangs: %v", err)
			}
			if err := next.Close(); err != nil {
				t.Error(err)
			}
		}
		releaseWrite()
		<-written
		// database/sql asks write on goroutines of its own too, and their look at
		// the database must be over before its folder goes.
		synctest.Wait()
	})
}
