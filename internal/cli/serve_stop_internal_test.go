package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/logfile"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/spool"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

// hungClaude is a Runner whose calls hang, for the commands that hang names,
// until release is closed, whatever becomes of their context: no call to the
// system takes one, and on a network drive whose server is gone it can take
// 20 s. A poll that has hung lists no session, as one of a folder that cannot
// be looked at does.
type hungClaude struct {
	// agents is what a poll that does not hang lists.
	agents  string
	hang    []string
	release chan struct{}
}

func (c hungClaude) Run(_ context.Context, _ domain.ConfigDir, args ...string) ([]byte, error) {
	if slices.Contains(c.hang, args[0]) {
		<-c.release
		return []byte("[]"), nil
	}
	if args[0] == "agents" {
		return []byte(c.agents), nil
	}
	return []byte(`{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com"}`), nil
}

// hold returns a channel for stand-ins to hang on, and what closes it. The end
// of the test closes it too, so that a test that fails in between ends.
func hold(t *testing.T) (held chan struct{}, release func()) {
	t.Helper()
	held = make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	return held, release
}

// awaitStop returns what a server that was asked to stop returned. It fails
// the test after serverlock.ReleaseWithin, when whoever waits for such a
// server gives up: the next server, loadline stop and install.
func awaitStop(t *testing.T, returned <-chan error) error {
	t.Helper()
	select {
	case err := <-returned:
		return err
	case <-time.After(serverlock.ReleaseWithin):
		t.Fatalf("the server had not stopped %v after it was asked to", serverlock.ReleaseWithin)
		return nil
	}
}

// watchedHistory says when it is about to be read, and notes when it is
// closed. With pruned set, a prune goes on until pruned is closed, unless its
// context ends before.
type watchedHistory struct {
	historyDB
	reading func()
	pruned  <-chan struct{}
	closed  *time.Time
}

func (h watchedHistory) Load(ctx context.Context, since time.Time) (tracker.Restored, store.Skipped, error) {
	h.reading()
	return h.historyDB.Load(ctx, since)
}

func (h watchedHistory) Prune(ctx context.Context, before time.Time) error {
	if h.pruned == nil {
		return h.historyDB.Prune(ctx, before)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.pruned:
		return nil
	}
}

func (h watchedHistory) Close() error {
	*h.closed = time.Now()
	return h.historyDB.Close()
}

// A server that stops waits for its workers, though for no longer than their
// limit, and only then writes the rest of its history. A poll that hangs costs
// the history nothing, and the log does not say it does. One that comes back
// after the stop with no session in it does not end those the history has at
// work. A server whose context ends before its workers start has none to wait
// for.
func TestInstance_WaitsForItsWorkersUpToTheirLimit(t *testing.T) {
	const stopping, stopped = "level=INFO msg=\"loadline stopping\" reason=\"stop requested\"\n", "level=INFO msg=\"loadline stopped\"\n"
	for name, tt := range map[string]struct {
		// restoring has the stop come while the server reads its history.
		restoring bool
		hang      []string
		// ends is when what hangs ends, counted from the stop. Zero means once
		// the server has stopped.
		ends time.Duration
		took time.Duration
		log  string
	}{
		"nothing hangs":                      {log: stopping + stopped},
		"a poll that ends within the limit":  {hang: []string{"agents"}, ends: 2 * time.Second, took: 2 * time.Second, log: stopping + stopped},
		"a probe that ends within the limit": {hang: []string{"auth"}, ends: 2 * time.Second, took: 2 * time.Second, log: stopping + stopped},
		// No dashboard opens then, and the log does not say that one does.
		"a browser profile that is refused within the limit": {hang: []string{"profile"}, ends: 2 * time.Second, took: 2 * time.Second, log: stopping + stopped},
		"a prune, which the stop ends":                       {hang: []string{"prune"}, log: stopping + stopped},
		"a poll that does not end": {
			hang: []string{"agents"}, took: 3 * time.Second,
			log: stopping + "level=WARN msg=\"gave up waiting for work that has not ended; a folder or drive that does not answer can hold it up\" " +
				"work=\"listing the sessions\"\n" + stopped,
		},
		"stopped while it restores": {restoring: true, hang: []string{"agents", "auth"}, log: stopping + stopped},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoreRun(t)
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				held, release := hold(t)
				claude := hungClaude{
					agents: `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy"}]`,
					hang:   tt.hang, release: held,
				}
				ready := make(chan struct{})
				var opened atomic.Bool
				o := ServeOptions{
					Paths: r.paths, Home: r.home, Runner: claude, Ready: func(string) { close(ready) },
					Clock:    func() time.Time { return restartT0.Add(time.Since(began)) },
					BootTime: func() (time.Time, error) { return restartT0, nil },
					Open:     func(string, browser.Browser) error { opened.Store(true); return nil },
				}
				var logged bytes.Buffer
				log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
					if a.Key == slog.TimeKey {
						return slog.Attr{}
					}
					return a
				}}))
				s := newInstance(t.Context(), o, config.Defaults(), nil, 40001, r.token, log)
				if s.history == nil {
					t.Fatalf("the history did not open:\n%s", logged.String())
				}
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				var asked, closed time.Time
				var before int
				askToStop := func() {
					before, asked = logged.Len(), time.Now()
					stop()
				}
				history := watchedHistory{historyDB: s.history.db, closed: &closed, reading: func() {
					if tt.restoring {
						askToStop()
					}
				}}
				if slices.Contains(tt.hang, "prune") {
					history.pruned = held
				}
				s.history.db = history
				s.opener.browser = func() (browser.Browser, error) {
					if slices.Contains(tt.hang, "profile") {
						<-held
						return browser.Browser{}, errors.New("no profile here")
					}
					return browser.Browser{}, nil
				}
				returned := make(chan error, 1)
				go func() { returned <- s.run(ctx, &connListener{conns: make(chan net.Conn), closed: make(chan struct{})}) }()
				<-ready
				if !tt.restoring {
					time.Sleep(openDelay + time.Second)
					synctest.Wait()
					s.tracker.Apply(domain.Hook{At: o.Clock(), Dir: r.account, Session: "s2", Name: "SessionStart"})
					askToStop()
				}
				if tt.ends > 0 {
					time.Sleep(tt.ends)
					release()
				}
				err := awaitStop(t, returned)

				if took := time.Since(asked); err != nil || took != tt.took {
					t.Errorf("the server stopped after %v with the error %v, want %v and none", took, err, tt.took)
				}
				if waited := closed.Sub(asked); waited != tt.took {
					t.Errorf("the history was closed after %v, want it closed once the wait for the workers was over, after %v", waited, tt.took)
				}
				if got := logged.String()[before:]; got != tt.log {
					t.Errorf("the log says\n%s\nof the stop, want\n%s", got, tt.log)
				}
				if want := !tt.restoring && !slices.Contains(tt.hang, "profile"); opened.Load() != want {
					t.Errorf("a dashboard was opened: %t, want %t", opened.Load(), want)
				}
			})
			// What was held has come back by now.
			kept := map[domain.SessionID]domain.State{}
			for _, session := range r.kept(t).Sessions {
				kept[session.ID] = session.State
			}
			want := map[domain.SessionID]domain.State{"s1": domain.StateWorking}
			if !tt.restoring {
				want["s2"] = domain.StateStarting // just before the stop
			}
			if !maps.Equal(kept, want) {
				t.Errorf("the history keeps %v, want %v", kept, want)
			}
		})
	}
}

// hungPrune is a history whose prune hangs until release is closed.
type hungPrune struct {
	historyDB
	release chan struct{}
}

func (h hungPrune) Prune(ctx context.Context, before time.Time) error {
	<-h.release
	return h.historyDB.Prune(ctx, before)
}

// hungClock is a clock that runs from restartT0. Once hang is set, the next to
// read it waits until release is closed.
type hungClock struct {
	began   time.Time
	hang    atomic.Bool
	release chan struct{}
}

func (c *hungClock) now() time.Time {
	if c.hang.CompareAndSwap(true, false) {
		<-c.release
	}
	return restartT0.Add(time.Since(c.began))
}

// A worker left behind can wake up once the history and the log are closed,
// when they may be another server's. It changes neither, and opens no
// dashboard, which would find no server.
func TestInstance_NamesEveryWorkerItLeavesBehindAndNoneDoesHarmLater(t *testing.T) {
	r := newRestoreRun(t)
	logPath := filepath.Join(r.paths.DataDir, logName)
	readLog := func(t *testing.T) string {
		t.Helper()
		text, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	synctest.Test(t, func(t *testing.T) {
		held, release := hold(t)
		clock := &hungClock{began: time.Now(), release: held}
		ready := make(chan struct{})
		var opened atomic.Bool
		o := ServeOptions{
			Paths: r.paths, Home: r.home, Runner: hungClaude{hang: []string{"agents", "auth"}, release: held},
			Clock: clock.now, Ready: func(string) { close(ready) },
			BootTime: func() (time.Time, error) { return restartT0, nil },
			Open:     func(string, browser.Browser) error { opened.Store(true); return nil },
		}
		logs, err := logfile.Open(logPath, logMaxBytes, logKeep)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = logs.Close() }()
		s := newInstance(t.Context(), o, config.Defaults(), nil, 40001, r.token, slog.New(slog.NewTextHandler(logs, nil)))
		if s.history == nil {
			t.Fatalf("the history did not open:\n%s", readLog(t))
		}
		s.history.db = hungPrune{historyDB: s.history.db, release: held}
		s.opener.browser = func() (browser.Browser, error) {
			<-held
			return browser.Browser{}, nil
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		returned := make(chan error, 1)
		go func() { returned <- s.run(ctx, &connListener{conns: make(chan net.Conn), closed: make(chan struct{})}) }()
		<-ready
		// The drain at 10 s reads the clock to date the event, and the check for
		// a live session at 15 s before it looks for one. No server can take an
		// event without a session.
		time.Sleep(drainEvery - time.Second)
		event := protocol.Envelope{
			V: protocol.SchemaVersion, ID: "0000000000000001", Kind: protocol.KindHook, At: restartT0,
			ConfigDir: string(r.account), Payload: json.RawMessage(`{"hook_event_name":"Stop"}`),
		}
		if err := (spool.Queue{Dir: r.paths.SpoolDir}).Put(event); err != nil {
			t.Fatal(err)
		}
		clock.hang.Store(true)
		time.Sleep(idleCheckEvery - drainEvery)
		clock.hang.Store(true)
		time.Sleep(2 * time.Second)

		asked := time.Now()
		stop()
		err = awaitStop(t, returned)

		if took := time.Since(asked); err != nil || took != workersTimeout {
			t.Errorf("the server stopped after %v with the error %v, want %v and none", took, err, workersTimeout)
		}
		const all = `work="listing the sessions, looking up the accounts, reading spooled events, deleting old history, ` +
			`opening the dashboard, checking whether the server is idle"`
		if err := logs.Close(); err != nil {
			t.Fatal(err)
		}
		log, history := readLog(t), r.everyRow(t)
		if strings.Count(log, "level=WARN") != 1 || !strings.Contains(log, all) {
			t.Errorf("the log does not hold one warning, with\n%s\nbut:\n%s", all, log)
		}

		release()
		synctest.Wait()

		if after := readLog(t); after != log {
			t.Errorf("the log says\n%s\nonce the workers have woken up, want it as it was:\n%s", after, log)
		}
		if after := r.everyRow(t); !reflect.DeepEqual(after, history) {
			t.Errorf("the history holds\n%v\nonce the workers have woken up, want it as it was:\n%v", after, history)
		}
		if opened.Load() {
			t.Error("a dashboard was opened for a server that has stopped")
		}
	})
}

// A drain that wakes up late lists the folder that the next server drains, and
// clears it of what holds no event, as that one does. It takes no event and
// loses none.
func TestDrain_LateBesideTheNextServersDrain(t *testing.T) {
	const events = 20
	dir := t.TempDir()
	spoolDir := filepath.Join(dir, "spool")
	queue := spool.Queue{Dir: spoolDir}
	for i := range events {
		env := protocol.Envelope{
			V: protocol.SchemaVersion, ID: fmt.Sprintf("%016x", i+1), Kind: protocol.KindHook, At: idleT0.Add(time.Duration(i) * time.Second),
			ConfigDir: dir, Payload: json.RawMessage(`{"session_id":"s1","hook_event_name":"SubagentStart"}`),
		}
		if err := queue.Put(env); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	// Dated before the events, so that both drains come to it.
	if err := os.WriteFile(filepath.Join(spoolDir, "1-0000abcd.json"), []byte("no event"), 0o600); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(spoolDir, ".put-1.tmp")
	if err := os.WriteFile(orphan, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(orphan, time.Time{}, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	server := func() *instance {
		clock := clocktest.New(idleT0.Add(time.Minute))
		s := newInstance(t.Context(), ServeOptions{Paths: config.Paths{DataDir: dir, SpoolDir: spoolDir}, Home: dir, Runner: noClaude{t}, Clock: clock.Now, Ticker: clock},
			config.Defaults(), nil, 40001, []byte(strings.Repeat("ab", 32)), slog.New(slog.DiscardHandler))
		t.Cleanup(s.tracker.Close)
		return s
	}
	late, next := server(), server()
	ended, end := context.WithCancel(t.Context())
	end()

	var drains sync.WaitGroup
	drains.Go(func() {
		if n := late.drain(ended); n != 0 {
			t.Errorf("the late drain took %d events, want none", n)
		}
	})
	drains.Go(func() { next.drain(t.Context()) })
	drains.Wait()
	// For an event that the late drain had open as the next server was to
	// remove it, which Windows refuses.
	next.drain(t.Context())

	if got := late.tracker.Snapshot().Sessions; len(got) != 0 {
		t.Errorf("the late drain applied %+v, want nothing", got)
	}
	if got := next.tracker.Snapshot().Sessions; len(got) != 1 || got[0].Subagents != events {
		t.Errorf("the next server has %+v, want s1 with a subagent for each of the %d events", got, events)
	}
	left, err := os.ReadDir(spoolDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].Name() != "bad" {
		t.Errorf("the spool holds %v, want only the folder of what was set aside", left)
	}
	if bad, err := os.ReadDir(filepath.Join(spoolDir, "bad")); err != nil || len(bad) != 1 {
		t.Errorf("%v was set aside (%v), want the one file without an event", bad, err)
	}
}
