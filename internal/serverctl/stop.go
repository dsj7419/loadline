package serverctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dsj7419/loadline/internal/procwatch"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// maxDiagAnswer is far more than the server's diagnostics, a few hundred
	// bytes.
	maxDiagAnswer = 64 << 10
	// stopAskTimeout bounds the stop request itself, and the one that finds
	// out whether the server would take it.
	stopAskTimeout = 5 * time.Second
	// maxStopAnswer is far more than the server's answer, a small JSON
	// object.
	maxStopAnswer = 1 << 10
)

// Kind is what came of asking the server on a port to stop.
type Kind int

const (
	// NoServer means that nothing answered as a Loadline server.
	NoServer Kind = iota
	// Stopped means that the server's process has exited.
	Stopped
	// CannotAsk means that the server has no stop route, as one from before
	// 0.1.1.
	CannotAsk
	// NotOurs means that the server did not take this installation's token.
	NotOurs
	// StillRunning means that the server took the request, but its process ran
	// on, or, one that cannot be watched, answered on, past the wait.
	StillRunning
	// Unwatched means that the server stopped answering, but its process could
	// not be watched to see it exit.
	Unwatched
	// Failed means that the request failed, that its answer named no process,
	// or that the wait for the process did.
	Failed
)

// Outcome is what came of asking the server on a port to stop.
type Outcome struct {
	Kind Kind
	// PID is the server's process, as its answer named it.
	PID int
	// Answering, for StillRunning, says the server still answered.
	Answering bool
	// Err is why it failed, for Failed.
	Err error
}

// StopOptions is how Stop waits for the server it has asked to stop.
type StopOptions struct {
	// Wait bounds the wait for the server's process to exit.
	Wait time.Duration
	// After schedules the wait. Nil means wall-clock timers.
	After timer.AfterFunc
	// Watch watches that process. Nil means procwatch.Watch.
	Watch procwatch.WatchFunc
}

// Stop asks the server at client's address to stop, with client's token, and
// waits, for up to o.Wait, until the process its answer named has exited
// (awaitStop): a server stops answering well before it has written the history
// and let go of its binary. It goes by what the server answers, never by its
// version: one without the route refuses the request with 404 or 405, and one
// of another installation with 401.
func Stop(ctx context.Context, client serverclient.Client, o StopOptions) Outcome {
	if !client.Healthy(ctx) {
		return Outcome{Kind: NoServer}
	}
	pid, err := askToStop(ctx, client)
	var refused *serverclient.StatusError
	switch {
	case errors.As(err, &refused) && (refused.Code == http.StatusNotFound || refused.Code == http.StatusMethodNotAllowed):
		return Outcome{Kind: CannotAsk}
	case errors.As(err, &refused) && refused.Code == http.StatusUnauthorized:
		return Outcome{Kind: NotOurs}
	case err != nil:
		return Outcome{Kind: Failed, Err: err}
	}
	return awaitStop(ctx, client, pid, o)
}

// TokenAnswer is what a server made of a token it was sent.
type TokenAnswer int

const (
	// TokenUnknown means the server gave no clear answer: it did not respond,
	// timed out, or failed, so what token it holds is not known.
	TokenUnknown TokenAnswer = iota
	// TokenTaken means the server answered, so it holds this token.
	TokenTaken
	// TokenRefused means the server refused this token with 401, so it holds
	// another, as a server of another installation does.
	TokenRefused
)

// AskToken asks the server at client's address what it makes of client's
// token, and stops nothing to find out: it asks for the server's diagnostics,
// which every version gives for its own token alone.
func AskToken(ctx context.Context, client serverclient.Client) TokenAnswer {
	ctx, cancel := context.WithTimeout(ctx, stopAskTimeout)
	defer cancel()
	_, err := client.Get(ctx, wire.DiagPath, maxDiagAnswer)
	return TokenAnswerOf(err)
}

// TokenAnswerOf reads what a diagnostics request's error says the server made
// of the token: no error means it took it, a 401 that it refused it, and
// anything else — a timeout, a hang-up, a 500 — that the answer is unknown.
func TokenAnswerOf(err error) TokenAnswer {
	var refused *serverclient.StatusError
	switch {
	case err == nil:
		return TokenTaken
	case errors.As(err, &refused) && refused.Code == http.StatusUnauthorized:
		return TokenRefused
	default:
		return TokenUnknown
	}
}

// askToStop asks the server to stop, and returns the process its answer
// names.
func askToStop(ctx context.Context, client serverclient.Client) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, stopAskTimeout)
	defer cancel()
	body, err := client.Post(ctx, wire.StopPath, maxStopAnswer)
	if err != nil {
		return 0, err
	}
	var answer struct {
		Stopping bool `json:"stopping"`
		PID      int  `json:"pid"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || !answer.Stopping || answer.PID <= 0 {
		return 0, errors.New("the server's answer does not name the process that is stopping")
	}
	return answer.PID, nil
}

// awaitStop waits, for up to o.Wait, until the process pid has exited: with
// it, the server has written the history and let go of its binary and its
// lock, and whatever answers on the port then is another server, as one a
// status line starts the moment the port is free. The process is watched
// from the start, while it surely runs, so that no other process that takes
// its ID later is taken for it. One the system will not let be watched is
// taken to run on, as one that may not be signaled is on Unix: once the
// server is silent, there is nothing more to learn of it.
func awaitStop(ctx context.Context, client serverclient.Client, pid int, o StopOptions) Outcome {
	process, err := o.Watch.Start(pid)
	switch {
	case errors.Is(err, procwatch.ErrCannotWatch):
		process = nil
	case err != nil:
		return Outcome{Kind: Failed, PID: pid, Err: fmt.Errorf("watch the server's process %d: %w", pid, err)}
	default:
		defer process.Close()
	}
	waiting, giveUp := context.WithCancel(ctx)
	defer giveUp()
	stop := o.After.Start(o.Wait, giveUp)
	defer stop()
	answering := true
	for {
		if process != nil {
			exited, err := process.Exited()
			if err != nil {
				return Outcome{Kind: Failed, PID: pid, Err: fmt.Errorf("watch the server's process %d: %w", pid, err)}
			}
			if exited {
				return Outcome{Kind: Stopped, PID: pid}
			}
		}
		// Once silent, the server is not asked again: a server a hook starts
		// meanwhile may answer on the port.
		answering = answering && client.Healthy(ctx)
		switch {
		case !answering && process == nil:
			return Outcome{Kind: Unwatched, PID: pid}
		case o.After.Sleep(waiting, pollEvery):
			continue
		case ctx.Err() != nil:
			return Outcome{Kind: Failed, PID: pid, Err: fmt.Errorf("wait for the server to stop: %w", ctx.Err())}
		}
		return Outcome{Kind: StillRunning, PID: pid, Answering: answering}
	}
}
