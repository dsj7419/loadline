package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/dsj7419/loadline/internal/forward"
)

// portState is what a look at a port finds there (lookAtPort).
type portState int

const (
	// portFree: nothing has the port.
	portFree portState = iota
	// portServing: a Loadline server answers.
	portServing
	// portSilent: something has the port, but did not answer in time, as a
	// server that is starting, or on a computer too busy to run it, does not.
	portSilent
	// portTaken: another program answers.
	portTaken
)

// lookAtPort finds what has the port at client's address, giving it client's
// HealthTimeout to answer. Only a connection that failed before that time was
// up tells that nothing has the port: one still being made then may be to a
// server too busy to take it. A port that nothing has costs no wait: Go has
// Windows, too, refuse a loopback connection at once rather than retry it.
func lookAtPort(ctx context.Context, client forward.Client) portState {
	var failed atomic.Bool
	ctx, answered := forward.NoteAnswer(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		ConnectDone: func(_, _ string, err error) {
			gaveUp := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
			if err != nil && !gaveUp {
				failed.Store(true)
			}
		},
	}))
	switch {
	case client.Healthy(ctx):
		return portServing
	case answered():
		return portTaken
	case failed.Load():
		return portFree
	default:
		return portSilent
	}
}

// takenPortError says that another program has port.
func takenPortError(port int) error {
	return fmt.Errorf("port %d is in use by another program", port)
}

// silentPortError says that what has port has not answered within waited.
func silentPortError(port int, waited time.Duration) error {
	return fmt.Errorf("port %d is in use, but what has it did not answer within %v: it may be a Loadline server that is busy, "+
		"or another program; try again in a moment, or run loadline doctor", port, waited)
}
