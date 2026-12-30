// Package eachdir runs a piece of work for each folder when it is due, at
// most one at a time for each.
package eachdir

import (
	"context"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/timer"
)

// Schedule is when the work for each dir is due. The exported fields are set
// before Run is called and not changed after. Its methods are safe to call
// concurrently.
type Schedule struct {
	// Work does the work for dir, and returns how long dir then waits until it
	// is due again.
	Work func(ctx context.Context, dir domain.ConfigDir) time.Duration
	// Clock reads the time.
	Clock func() time.Time
	// AfterFunc waits for the next dir to be due. Nil means wall-clock timers.
	AfterFunc timer.AfterFunc

	mu   sync.Mutex
	dirs map[domain.ConfigDir]*turn

	wakeOnce sync.Once
	wake     chan struct{}
}

// turn is the next run of the work for one dir.
type turn struct {
	// due is when it starts; the zero time means at once.
	due time.Time
	// running holds it back while the run before it has not returned.
	running bool
}

// Add makes dir due at once and reports true, unless the schedule has it
// already. It never blocks: the work runs on Run's behalf.
func (s *Schedule) Add(dir domain.ConfigDir) (added bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.dirs[dir]; known {
		return false
	}
	if s.dirs == nil {
		s.dirs = make(map[domain.ConfigDir]*turn)
	}
	s.dirs[dir] = &turn{}
	s.signal()
	return true
}

// Remove takes dir off the schedule until it is added again. Work already
// running for it finishes, and is not followed by more.
func (s *Schedule) Remove(dir domain.ConfigDir) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dirs, dir)
	// Run may be waiting for dir.
	s.signal()
}

// Run does the work for each dir when it is due, until ctx ends. It starts
// none after that, and returns once all the work it started has. Dirs are
// worked on side by side, so a slow one holds up no other.
func (s *Schedule) Run(ctx context.Context) {
	var work sync.WaitGroup
	defer work.Wait()
	for ctx.Err() == nil {
		stop := func() bool { return false }
		if wait, waiting := s.startDue(ctx, &work); waiting {
			stop = s.AfterFunc.Start(wait, s.signal)
		}
		select {
		case <-ctx.Done():
		case <-s.woken():
		}
		stop()
	}
}

// startDue starts the work for every dir that is due and has none running, and
// returns how long until the next of the others is due. waiting is false when
// there is no other.
func (s *Schedule) startDue(ctx context.Context, work *sync.WaitGroup) (wait time.Duration, waiting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Clock()
	for dir, next := range s.dirs {
		if next.running {
			continue
		}
		if !next.due.After(now) {
			next.running = true
			work.Go(func() { s.finish(dir, s.Work(ctx, dir)) })
			continue
		}
		if left := next.due.Sub(now); !waiting || left < wait {
			wait, waiting = left, true
		}
	}
	return wait, waiting
}

// finish notes that the work for dir has returned, and has it due again after
// wait.
func (s *Schedule) finish(dir domain.ConfigDir, wait time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, known := s.dirs[dir]
	if !known {
		// Removed while the work ran.
		return
	}
	next.running = false
	next.due = s.Clock().Add(wait)
	s.signal()
}

// signal has Run look at the schedule again.
func (s *Schedule) signal() { timer.Notify(s.woken())() }

func (s *Schedule) woken() chan struct{} {
	s.wakeOnce.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}
