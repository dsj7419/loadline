package serverctl

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/timer"
)

// pollEvery spaces the checks of a server that is starting or stopping.
const pollEvery = 50 * time.Millisecond

// ErrNoAnswer is the error of a Start whose server did not answer in time.
var ErrNoAnswer = errors.New("the server that was started did not answer")

// StartOptions is what Start needs.
type StartOptions struct {
	// Exe is the binary the server runs.
	Exe string
	// Spawn starts it. Nil means launch.SpawnDetached.
	Spawn func(exe string, args ...string) error
	// After schedules the wait for it to answer. Nil means wall-clock timers.
	After timer.AfterFunc
	// Wait bounds that wait.
	Wait time.Duration
}

// Start starts the server and waits, for up to o.Wait, until client finds one
// answering. That need not be the one it started: another, or a demo, may have
// taken the port first. Its version is that program's own text, unchecked:
// print it through serverclient.ShownVersion. Where none answers, the error is
// ErrNoAnswer.
func Start(ctx context.Context, client serverclient.Client, o StartOptions) (serverclient.Info, error) {
	spawn := o.Spawn
	if spawn == nil {
		spawn = launch.SpawnDetached
	}
	if err := spawn(o.Exe, "serve", "--no-open"); err != nil {
		return serverclient.Info{}, fmt.Errorf("start the server: %w", err)
	}
	server, answers, err := AwaitAnswer(ctx, client, o.After, o.Wait)
	if err == nil && !answers {
		err = ErrNoAnswer
	}
	return server, err
}

// AwaitAnswer waits on after, for up to wait, until client finds a server
// answering, and returns what that server says of itself. Its version is
// unchecked, as Start's is. It fails only when ctx ends first.
func AwaitAnswer(ctx context.Context, client serverclient.Client, after timer.AfterFunc, wait time.Duration) (server serverclient.Info, answers bool, err error) {
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := after.Start(wait, cancel)
	defer stop()
	for {
		if server, answers := client.ServerInfo(waiting); answers {
			return server, true, nil
		}
		if after.Sleep(waiting, pollEvery) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return serverclient.Info{}, false, fmt.Errorf("wait for the server: %w", err)
		}
		return serverclient.Info{}, false, nil
	}
}
