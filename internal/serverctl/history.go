package serverctl

import (
	"context"
	"errors"
	"time"

	"github.com/dsj7419/loadline/internal/procwatch"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/timer"
)

// History is a data directory's history, seen from outside the server that
// holds it.
type History struct {
	// LockPath is the file of the lock on the history.
	LockPath string
	// Acquire takes that lock. Nil means serverlock.Acquire.
	Acquire func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error)
	// Watch watches the process that the lock's file names. Nil means
	// procwatch.Watch.
	Watch procwatch.WatchFunc
}

// held reports whether another server holds the history's lock. It takes a free
// lock to find out, and lets go of it at once, which clears the record that a
// server which crashed left there. It takes no context, as it never waits for
// the lock.
func (h History) held() bool {
	acquire := h.Acquire
	if acquire == nil {
		acquire = serverlock.Acquire
	}
	lock, err := acquire(context.Background(), h.LockPath, 0, nil)
	if err != nil {
		return errors.Is(err, serverlock.ErrHeld)
	}
	_ = lock.Release()
	return false
}

// Holder returns what the server that holds the history's lock recorded of
// itself, or false when none holds it or its holder recorded nothing.
func (h History) Holder() (serverlock.Holder, bool) {
	if !h.held() {
		return serverlock.Holder{}, false
	}
	return serverlock.ReadHolder(h.LockPath)
}

// HeldFor reports whether another server holds the history's lock and may serve
// port. A holder without a record may serve any: it may be about to write one,
// or have failed to.
func (h History) HeldFor(port int) bool {
	if !h.held() {
		return false
	}
	holder, known := serverlock.ReadHolder(h.LockPath)
	return !known || holder.Port == port
}

// HeldSincePortChange reports whether the server that holds the history's lock
// took the port the config named when it started, and port, which it names now,
// is another.
func (h History) HeldSincePortChange(port int) bool {
	holder, recorded := h.Holder()
	return recorded && Handover{Port: port, Holder: &holder}.Decide() == MoveHolder
}

// Recorded returns the server that recorded itself in the lock's file, while
// the process it recorded runs. It is for the commands that only look: unlike
// Holder it does not take the lock to find out, and it creates nothing.
//
// It is good enough to name a server, and for no more. A server that crashed or
// was ended leaves its record behind, and the system may since have given its
// process ID to another program. So nothing is stopped on the word of the
// record: stop and install ask the server that answers on a port, and wait for
// the process that its answer names.
func (h History) Recorded() (serverlock.Holder, bool) {
	holder, known := serverlock.ReadHolder(h.LockPath)
	if !known || !h.Watch.Runs(holder.PID) {
		return serverlock.Holder{}, false
	}
	return holder, true
}
