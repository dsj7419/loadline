// Package waittest waits for what a test expects, and ends a test that hangs.
package waittest

import (
	"context"
	"testing"
	"time"
)

// HangBound is how long a wait lasts before the run is taken to have hung. It
// decides nothing: each wait ends as soon as what it waits for holds, and a
// loaded machine with the race detector on can take seconds to start a server,
// open the history and restore it.
const HangBound = 30 * time.Second

// For waits until cond holds.
func For(tb testing.TB, what string, cond func() bool) {
	tb.Helper()
	for deadline := time.Now().Add(HangBound); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			tb.Fatalf("waited %v for %s", HangBound, what)
		}
	}
}

// Receive waits until ch gives a value or is closed.
func Receive[T any](tb testing.TB, what string, ch <-chan T) (value T) {
	tb.Helper()
	select {
	case value = <-ch:
	case <-time.After(HangBound):
		tb.Fatalf("waited %v for %s", HangBound, what)
	}
	return value
}

// Run runs loop until the test ends, and waits for it to return. Without that
// wait the clock of a synctest bubble stops, and work that sleeps never ends.
func Run(tb testing.TB, loop func(context.Context)) {
	tb.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop(tb.Context())
	}()
	tb.Cleanup(func() { Receive(tb, "the loop to return", done) })
}
