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

// acquireLock is serverlock.Acquire, for every command that looks at the
// history or takes it. Tests replace it: no file system at hand refuses locks.
var acquireLock = serverlock.Acquire

// historyAt is the history whose lock is at lockPath.
func historyAt(lockPath string) serverctl.History {
	return serverctl.History{LockPath: lockPath, Acquire: acquireLock, Watch: watchProcess}
}
