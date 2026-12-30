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
	// AfterFunc waits for the next dir to be due, and for the pauses of DueAfter.
	// Nil means wall-clock timers.
	AfterFunc timer.AfterFunc

	mu   sync.Mutex
	dirs map[domain.ConfigDir]*turn
	// running holds back the next turn of a dir whose work has not returned,
	// also when the dir has been removed and added again since.
	running map[domain.ConfigDir]bool

	wakeOnce sync.Once
	wake     chan struct{}
}

// turn is when the work for one dir runs next.
type turn struct {
	// ready has it run at once.
	ready bool
	// due is when it runs on schedule; the zero time before the first run.
	due time.Time
	// asked is whether DueAfter has asked for a run that is still to begin.
	asked bool
	// pause is how long that run is still to wait; zero once the wait has begun.
	pause time.Duration
}

// Add makes dir due at once and reports true, unless the schedule has it
// already. It never blocks: the work runs on Run's behalf.
func (s *Schedule) Add(dir domain.ConfigDir) (added bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.dirs[dir]; known {
		return false
	}
	s.put(dir, &turn{ready: true})
	s.signal()
	return true
}

// DueAfter has the work for dir run once more after pause, which is more than
// zero, and adds dir if need be. The pause begins now, or when work for dir that
// runs or is due by now has returned. A run on schedule does not stand in for
// this one, and calls that come before it begins add nothing. It never blocks.
func (s *Schedule) DueAfter(dir domain.ConfigDir, pause time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, known := s.dirs[dir]
	if !known {
		next = &turn{}
		s.put(dir, next)
	}
	if next.asked {
		return
	}
	next.asked, next.pause = true, pause
	s.signal()
}

func (s *Schedule) put(dir domain.ConfigDir, next *turn) {
	if s.dirs == nil {
		s.dirs = make(map[domain.ConfigDir]*turn)
	}
	s.dirs[dir] = next
}

func (t *turn) dueBy(now time.Time) bool {
	return t.ready || !t.due.IsZero() && !t.due.After(now)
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
	// armed is what the timer is set for; the zero time when none is.
	var armed time.Time
	var ranOut chan struct{}
	stop := func() bool { return false }
	defer func() { stop() }()
	for ctx.Err() == nil {
		// While the next time stays the same, so does the timer: a wake for
		// something else costs none of the wait.
		if next := s.startDue(ctx, &work); !next.Equal(armed) {
			stop()
			armed, ranOut = next, nil
			if !next.IsZero() {
				out := make(chan struct{})
				ranOut = out
				stop = s.AfterFunc.Start(next.Sub(s.Clock()), func() { close(out) })
			}
		}
		select {
		case <-ctx.Done():
		case <-s.woken():
		case <-ranOut:
			armed, ranOut = time.Time{}, nil
		}
	}
}

// startDue starts the work for every dir that is due and has none running, and
// the pause of every other that has one to begin. It returns when the next of the
// others is due on schedule; the zero time when none is.
func (s *Schedule) startDue(ctx context.Context, work *sync.WaitGroup) (earliest time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Clock()
	for dir, next := range s.dirs {
		if s.running[dir] {
			continue
		}
		if next.dueBy(now) {
			if next.ready {
				// With its pause still to begin, the run asked for is a later one.
				next.ready, next.asked = false, next.pause > 0
			}
			if s.running == nil {
				s.running = make(map[domain.ConfigDir]bool)
			}
			s.running[dir] = true
			work.Go(func() { s.finish(dir, next, s.Work(ctx, dir)) })
			continue
		}
		if next.pause > 0 {
			pause := next.pause
			next.pause = 0
			work.Go(func() { s.readyAfter(ctx, next, pause) })
		}
		if !next.due.IsZero() && (earliest.IsZero() || next.due.Before(earliest)) {
			earliest = next.due
		}
	}
	return earliest
}

// finish notes that the work of dir's turn done has returned, and has dir due
// again after wait. If dir was removed meanwhile, or given a new turn, done is
// off the schedule, and its time changes nothing.
func (s *Schedule) finish(dir domain.ConfigDir, done *turn, wait time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, dir)
	done.due = s.Clock().Add(wait)
	s.signal()
}

// readyAfter makes next ready once pause has passed, unless ctx ends first.
func (s *Schedule) readyAfter(ctx context.Context, next *turn, pause time.Duration) {
	if !s.AfterFunc.Sleep(ctx, pause) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next.ready = true
	s.signal()
}

// signal has Run look at the schedule again.
func (s *Schedule) signal() { timer.Notify(s.woken())() }

func (s *Schedule) woken() chan struct{} {
	s.wakeOnce.Do(func() { s.wake = make(chan struct{}, 1) })
	return s.wake
}
