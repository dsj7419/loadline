package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/tracker"
)

// IdleCheckEvery is how often a server checks whether it has been idle long
// enough to exit.
const IdleCheckEvery = idleCheckEvery

// ShutdownTimedOutMessage is the message of the log record that says a
// server's graceful shutdown ran out of time.
const ShutdownTimedOutMessage = shutdownTimedOutMessage

// ShutdownTimeout bounds a server's graceful shutdown, and the writing of its
// history.
const ShutdownTimeout = shutdownTimeout

// EveryRow returns each table of the history at path with all its rows, and
// fails the test when one of them has none.
func EveryRow(t *testing.T, path string) map[string][][]any {
	t.Helper()
	return everyRow(t, path)
}

// StoredProcess leaves in the history at path what the process of s1 last
// reported.
func StoredProcess(t *testing.T, path string) {
	t.Helper()
	storedProcess(t, path)
}

// KeepValueBase stores base for dir's account as a server does.
func KeepValueBase(t *testing.T, history *store.SQLite, dir domain.ConfigDir, base tracker.ValueBase) {
	t.Helper()
	keepValueBase(t, history, dir, base)
}

// Record writes change to history through a real AsyncRecorder and waits for
// it, as a server does.
func Record(t *testing.T, history *store.SQLite, change func(tracker.Recorder)) {
	t.Helper()
	record(t, history, change)
}

// SendCall sends the server the usage record of a call session made, which
// ended at the time at and cost 1.5 dollars.
func SendCall(t *testing.T, client serverclient.Client, session string, at time.Time) {
	t.Helper()
	sendCall(t, client, session, at)
}

// WithoutLocks makes the data directory's file system take no lock from the
// server.
func (o *Options) WithoutLocks() {
	o.acquire = func(_ context.Context, path string, _ time.Duration, _ timer.AfterFunc) (*serverlock.Lock, error) {
		return nil, fmt.Errorf("lock %s: %w", path, serverlock.ErrUnsupported)
	}
}

// AfterLock has the server run f once it has taken the history's lock, or has
// failed to with err, before it goes on.
func (o *Options) AfterLock(f func(err error)) {
	o.acquire = func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error) {
		lock, err := serverlock.Acquire(ctx, path, wait, after)
		f(err)
		return lock, err
	}
}

// AfterRemovingAside has the server run f once it has removed the binaries
// earlier upgrades moved aside, and fail at that with what f returns.
func (o *Options) AfterRemovingAside(f func() error) {
	o.removeAside = func(dataDir string) ([]string, error) {
		removed, err := selfinstall.RemoveAside(dataDir)
		return removed, errors.Join(err, f())
	}
}

// FindPhysicalPathsWith replaces how the server finds the path a session's
// folder really has.
func (o *Options) FindPhysicalPathsWith(f func(path string) (string, error)) {
	o.physicalPath = f
}

// BeforeHistoryClose has the server run f as it shuts down, just before it
// writes what the history still holds and closes it.
func (o *Options) BeforeHistoryClose(f func()) { o.beforeHistoryClose = f }

// DropWhileSecuring has the server find n events dropped from the spool once it has
// secured the data directory, and fail at that with err when it is not nil.
func (o *Options) DropWhileSecuring(n int, err error) {
	o.secure = func(dir, trustFrom string) (int, error) {
		_, secureErr := datadir.Secure(dir, trustFrom)
		return n, errors.Join(secureErr, err)
	}
}

// ServeOn has the server serve on what listen returns for its port.
func (o *Options) ServeOn(listen func(ctx context.Context, port int) (net.Listener, error)) {
	o.listen = listen
}
