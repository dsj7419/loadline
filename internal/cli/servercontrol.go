package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/dsj7419/loadline/internal/procwatch"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/timer"
)

// watchProcess watches the processes of servers. Nil means procwatch.Watch.
// Tests replace it: no process at hand refuses to be watched.
var watchProcess procwatch.WatchFunc

// stopWait bounds the wait for a server asked to stop to stop answering and
// exit. Its process ends a little after it has let go of the history's lock,
// though on Linux and macOS a call that hangs in the system can keep it from
// ending. Tests shorten it.
var stopWait = serverlock.ReleaseWithin

// stopServer asks the server at client's address to stop, and waits up to
// stopWait on after until it has.
func stopServer(ctx context.Context, client serverclient.Client, after timer.AfterFunc) serverctl.Outcome {
	return serverctl.Stop(ctx, client, serverctl.StopOptions{Wait: stopWait, After: after, Watch: watchProcess})
}

// startServer starts a server as start says, and returns what then answers on
// port, where client asks, says of itself. What to run when it fails is the
// caller's to say.
func startServer(ctx context.Context, client serverclient.Client, port int, start serverctl.StartOptions) (serverclient.Info, error) {
	server, err := serverctl.Start(ctx, client, start)
	if errors.Is(err, serverctl.ErrNoAnswer) {
		err = fmt.Errorf("the server started on port %d did not answer within %v", port, start.Wait)
	}
	return server, err
}

// handoverStartWait bounds the wait for a server that takes the place of one
// that was stopped: it may first wait out the lock on the history, which the
// server before it lets go of last. Tests shorten it.
var handoverStartWait = serverlock.ReleaseWithin + serverStartWait

// nextServer puts the next server on port, where client asks, once a command
// has stopped the one before it, and returns what answers there. That may be
// one that a session started the moment the port was free: a second one would
// find the port taken. An elevated command starts none, and then it may be that
// none answers. A server that it started would run elevated for as long as it
// lived, and it runs the claude that a config the user can write names.
func nextServer(ctx context.Context, client serverclient.Client, port int, elevated bool, start serverctl.StartOptions) (next serverclient.Info, answers bool, err error) {
	if next, answers = client.ServerInfo(ctx); answers || elevated {
		return next, answers, nil
	}
	start.Wait = handoverStartWait
	next, err = startServer(ctx, client, port, start)
	return next, err == nil, err
}

// acquireLock is serverlock.Acquire, for every command that looks at the
// history or takes it. Tests replace it: no file system at hand refuses locks.
var acquireLock = serverlock.Acquire

// historyAt is the history whose lock is at lockPath.
func historyAt(lockPath string) serverctl.History {
	return serverctl.History{LockPath: lockPath, Acquire: acquireLock, Watch: watchProcess}
}
