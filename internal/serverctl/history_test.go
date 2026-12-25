package serverctl_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/timer"
)

// The configured port, and one a server may have from before it changed.
const configured, elsewhere = 18290, 18291

func TestHistory_TellsWhoHoldsIt(t *testing.T) {
	record := func(port int, given bool) serverlock.Holder {
		return serverlock.Holder{Port: port, PID: os.Getpid(), PortGiven: given}
	}
	for name, tt := range map[string]struct {
		// record is what the lock's file holds, unless it is the zero Holder.
		record serverlock.Holder
		// free has nobody hold the lock, as after a crash.
		free bool
		// lockless has the file system take no lock.
		lockless                       bool
		held, heldFor, sincePortChange bool
	}{
		"nobody, as after a crash":           {record: record(configured, false), free: true},
		"a server on the configured port":    {record: record(configured, false), held: true, heldFor: true},
		"a server from before a port change": {record: record(elsewhere, false), held: true, sincePortChange: true},
		"a server given its port":            {record: record(elsewhere, true), held: true},
		"a server that recorded nothing":     {held: true, heldFor: true},
		"a file system that takes no lock":   {record: record(configured, false), lockless: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := serverctl.History{LockPath: filepath.Join(t.TempDir(), "server.lock")}
			leaveLock(t, h.LockPath, tt.record, !tt.free)
			if tt.lockless {
				h.Acquire = func(context.Context, string, time.Duration, timer.AfterFunc) (*serverlock.Lock, error) {
					return nil, fmt.Errorf("lock: %w", serverlock.ErrUnsupported)
				}
			}

			// Holder first: taking a free lock clears the record a crash left.
			holder, recorded := h.Holder()

			if want := tt.held && tt.record != (serverlock.Holder{}); recorded != want || recorded && holder != tt.record {
				t.Errorf("Holder = %+v, %v; want %+v, %v", holder, recorded, tt.record, want)
			}
			if got := h.HeldFor(configured); got != tt.heldFor {
				t.Errorf("HeldFor(%d) = %v, want %v", configured, got, tt.heldFor)
			}
			if got := h.HeldSincePortChange(configured); got != tt.sincePortChange {
				t.Errorf("HeldSincePortChange(%d) = %v, want %v", configured, got, tt.sincePortChange)
			}
		})
	}
}

// Whoever asks who holds the history waits for no lock, and keeps none.
func TestHistory_AsksForTheLockWithoutWaitingAndLetsGoOfIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.lock")
	asked := 0
	h := serverctl.History{LockPath: path, Acquire: func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error) {
		asked++
		if wait != 0 {
			t.Errorf("asked for the lock with a wait of %v, want none", wait)
		}
		return serverlock.Acquire(ctx, path, wait, after)
	}}

	if h.HeldFor(configured) || asked != 1 {
		t.Errorf("HeldFor = true, or asked for the lock %d times; want it free, asked for once", asked)
	}

	lock, err := serverlock.Acquire(t.Context(), path, 0, nil)
	if err != nil {
		t.Fatalf("take the lock once HeldFor has looked: %v", err)
	}
	_ = lock.Release()
}

// Recorded goes by the file and the process it names, and leaves both the
// file and the lock as they are.
func TestHistory_RecordedNamesTheServerWhoseProcessRuns(t *testing.T) {
	gone := exetest.Start(t)
	gone.End()
	for name, tt := range map[string]struct {
		record serverlock.Holder
		cannot bool
		want   bool
	}{
		"its process runs":                {record: serverlock.Holder{Port: elsewhere, PID: os.Getpid()}, want: true},
		"its process has exited":          {record: serverlock.Holder{Port: elsewhere, PID: gone.PID()}},
		"its process cannot be watched":   {record: serverlock.Holder{Port: elsewhere, PID: gone.PID()}, cannot: true, want: true},
		"the lock's file records nothing": {},
	} {
		t.Run(name, func(t *testing.T) {
			h := serverctl.History{
				LockPath: filepath.Join(t.TempDir(), "server.lock"),
				Acquire: func(context.Context, string, time.Duration, timer.AfterFunc) (*serverlock.Lock, error) {
					t.Error("Recorded asked for the lock")
					return nil, serverlock.ErrHeld
				},
			}
			if tt.cannot {
				h.Watch = cannotWatch
			}
			leaveLock(t, h.LockPath, tt.record, false)
			before := readLock(t, h.LockPath)

			holder, runs := h.Recorded()

			want := serverlock.Holder{}
			if tt.want {
				want = tt.record
			}
			if runs != tt.want || holder != want {
				t.Errorf("Recorded = %+v, %v; want %+v, %v", holder, runs, want, tt.want)
			}
			if after := readLock(t, h.LockPath); after != before {
				t.Errorf("the lock's file holds %q, want it left at %q", after, before)
			}
		})
	}

	t.Run("no server ever ran", func(t *testing.T) {
		h := serverctl.History{LockPath: filepath.Join(t.TempDir(), "server.lock")}

		if holder, runs := h.Recorded(); runs {
			t.Errorf("Recorded = %+v, true; want false", holder)
		}
		if _, err := os.Stat(h.LockPath); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Recorded made the lock's file (stat = %v)", err)
		}
	})
}
