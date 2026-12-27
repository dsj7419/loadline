package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/procwatch"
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
func SendCall(t *testing.T, client forward.Client, session string, at time.Time) {
	t.Helper()
	sendCall(t, client, session, at)
}

// TapSendTimeout returns the bound on the tap's post.
func TapSendTimeout() time.Duration { return tapSendTimeout }

// HookSendTimeout returns the bound on the hook's post.
func HookSendTimeout() time.Duration { return hookSendTimeout }

// SetTapSendTimeout replaces the bound on the tap's post for the rest of the
// test.
func SetTapSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := tapSendTimeout
	tapSendTimeout = timeout
	t.Cleanup(func() { tapSendTimeout = previous })
}

// SetHookSendTimeout replaces the bound on the hook's post for the rest of
// the test.
func SetHookSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := hookSendTimeout
	hookSendTimeout = timeout
	t.Cleanup(func() { hookSendTimeout = previous })
}

// TrustFoldersFrom makes the check of the data directory take dir, with every
// folder above it, as folders only the user can move, and returns what undoes
// it. Tests work in temporary folders whose permissions they do not choose. It
// sets SealedPlatform, so a platform or options copied from that earlier keep
// the folder they had.
func TrustFoldersFrom(dir string) (restore func()) {
	previous := SealedPlatform.TrustFrom
	SealedPlatform.TrustFrom = dir
	return func() { SealedPlatform.TrustFrom = previous }
}

// SealedPlatform is the platform the suite's TestMain installs: the sealed
// config's port, which nothing listens on, the paths under the seal, and the
// folder that TrustFoldersFrom set. Tests pass it to a command so that one
// forgetting its config reaches the sealed port, never a developer's own. A test
// that needs another port copies it and changes the port. Tests that run a
// command with their own home leave Paths at config.DefaultPaths, which follows
// their LOADLINE_HOME.
var SealedPlatform config.Platform

// FailAsideHousekeeping makes install's finding and removing of the binaries
// earlier upgrades moved aside fail with err, besides doing their work, for the
// rest of the test.
func FailAsideHousekeeping(t *testing.T, err error) {
	t.Helper()

	find, remove := asideBinaries, removeAside
	asideBinaries = func(dataDir string) ([]string, error) {
		found, findErr := find(dataDir)
		return found, errors.Join(findErr, err)
	}
	removeAside = func(dataDir string) ([]string, error) {
		removed, removeErr := remove(dataDir)
		return removed, errors.Join(removeErr, err)
	}
	t.Cleanup(func() { asideBinaries, removeAside = find, remove })
}

// SetRotateLockWait replaces how long token rotate waits for the history's
// lock on each try, for the rest of the test.
func SetRotateLockWait(t *testing.T, wait time.Duration) {
	t.Helper()

	previous := rotateLockWait
	rotateLockWait = wait
	t.Cleanup(func() { rotateLockWait = previous })
}

// SetStopWait replaces how long loadline stop waits for the server it asked
// to stop, for the rest of the test.
func SetStopWait(t *testing.T, wait time.Duration) {
	t.Helper()

	previous := stopWait
	stopWait = wait
	t.Cleanup(func() { stopWait = previous })
}

// SetServerHealthTimeout replaces how long a command gives a server to
// answer a health check, for the rest of the test.
func SetServerHealthTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := serverHealthTimeout
	serverHealthTimeout = timeout
	t.Cleanup(func() { serverHealthTimeout = previous })
}

// ConnectNever has status and open wait in vain for each connection to the
// server, as on a computer that stalls, for the rest of the test.
func ConnectNever(t *testing.T) {
	t.Helper()

	previous := serverHTTP
	serverHTTP = connectsNever(t)
	t.Cleanup(func() { serverHTTP = previous })
}

// connectsNever returns a client whose connections never come about. The
// transport goes on waiting for one after its request has given up, so the
// end of the test ends that.
func connectsNever(t *testing.T) *http.Client {
	t.Helper()
	ended := t.Context()
	return &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			<-ended.Done()
			return nil, ended.Err()
		},
	}}
}

// OldServerInstruction says how to end a server of goos on port that cannot
// be asked to stop, and then start the new one.
func OldServerInstruction(goos string, port int) string {
	return oldServerInstruction(goos, port)
}

// SetServerSpawn makes install start the server with spawn, for the rest of
// the test.
func SetServerSpawn(t *testing.T, spawn func(exe string, args ...string) error) {
	t.Helper()

	previous := spawnServer
	spawnServer = spawn
	t.Cleanup(func() { spawnServer = previous })
}

// SetElevated makes install take itself to run elevated, or not, for the
// rest of the test.
func SetElevated(t *testing.T, elevated bool) {
	t.Helper()

	previous := isElevated
	isElevated = func() bool { return elevated }
	t.Cleanup(func() { isElevated = previous })
}

// AfterAsideRemoval runs after each try install makes at removing the binaries
// earlier upgrades moved aside, for the rest of the test.
func AfterAsideRemoval(t *testing.T, after func()) {
	t.Helper()

	remove := removeAside
	removeAside = func(dataDir string) ([]string, error) {
		removed, err := remove(dataDir)
		after()
		return removed, err
	}
	t.Cleanup(func() { removeAside = remove })
}

// CannotWatchProcesses makes every process loadline stop and install wait
// for one that cannot be watched, as Windows refuses to let some be, for
// the rest of the test.
func CannotWatchProcesses(t *testing.T) {
	t.Helper()

	previous := watchProcess
	watchProcess = func(pid int) (*procwatch.Process, error) {
		return nil, fmt.Errorf("open process %d: %w", pid, procwatch.ErrCannotWatch)
	}
	t.Cleanup(func() { watchProcess = previous })
}

// SetHandoverStartWait replaces how long install waits for the server it
// starts in a hand-over to answer, for the rest of the test.
func SetHandoverStartWait(t *testing.T, wait time.Duration) {
	t.Helper()

	previous := handoverStartWait
	handoverStartWait = wait
	t.Cleanup(func() { handoverStartWait = previous })
}

// HandoverStartWait is how long install waits for the server it starts in a
// hand-over to answer, unless a test has replaced it.
func HandoverStartWait() time.Duration { return handoverStartWait }

// ServerStartWait bounds the wait for a server that open started to answer.
const ServerStartWait = serverStartWait

// refuseLock stands in for serverlock.Acquire on a file system that takes no
// lock, as some network shares do not.
func refuseLock(_ context.Context, path string, _ time.Duration, _ timer.AfterFunc) (*serverlock.Lock, error) {
	return nil, fmt.Errorf("lock %s: %w", path, serverlock.ErrUnsupported)
}

// LocksUnsupported makes the data directory's file system take no lock from a
// command, for the rest of the test. A server the test runs has its own
// (ServeOptions.WithoutLocks).
func LocksUnsupported(t *testing.T) {
	t.Helper()

	previous := acquireLock
	acquireLock = refuseLock
	t.Cleanup(func() { acquireLock = previous })
}

// AfterHistoryLock runs f each time a command has taken the history's lock, or
// has failed to with err, before it goes on, for the rest of the test.
func AfterHistoryLock(t *testing.T, f func(err error)) {
	t.Helper()

	previous := acquireLock
	acquireLock = func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error) {
		lock, err := previous(ctx, path, wait, after)
		f(err)
		return lock, err
	}
	t.Cleanup(func() { acquireLock = previous })
}

// WithoutLocks makes the data directory's file system take no lock from the
// server.
func (o *ServeOptions) WithoutLocks() { o.acquire = refuseLock }

// AfterLock has the server run f once it has taken the history's lock, or has
// failed to with err, before it goes on.
func (o *ServeOptions) AfterLock(f func(err error)) {
	o.acquire = func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error) {
		lock, err := serverlock.Acquire(ctx, path, wait, after)
		f(err)
		return lock, err
	}
}

// AfterRemovingAside has the server run f once it has removed the binaries
// earlier upgrades moved aside, and fail at that with what f returns.
func (o *ServeOptions) AfterRemovingAside(f func() error) {
	o.removeAside = func(dataDir string) ([]string, error) {
		removed, err := install.RemoveAside(dataDir)
		return removed, errors.Join(err, f())
	}
}

// FindPhysicalPathsWith replaces how the server finds the path a session's
// folder really has.
func (o *ServeOptions) FindPhysicalPathsWith(f func(path string) (string, error)) {
	o.physicalPath = f
}

// BeforeHistoryClose has the server run f as it shuts down, just before it
// writes what the history still holds and closes it.
func (o *ServeOptions) BeforeHistoryClose(f func()) { o.beforeHistoryClose = f }

// ServeOn has the server serve on what listen returns for its port.
func (o *ServeOptions) ServeOn(listen func(ctx context.Context, port int) (net.Listener, error)) {
	o.listen = listen
}
