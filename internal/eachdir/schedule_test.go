package eachdir_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/eachdir"
)

const (
	dirA domain.ConfigDir = "/home/me/.claude"
	dirB domain.ConfigDir = "/home/me/.claude-b"
)

// job is what the work for one dir does: it takes a while, and is due again
// some time after.
type job struct{ takes, again time.Duration }

// worker does the jobs and notes when each run began, counted from when the
// worker was made.
type worker struct {
	jobs  map[domain.ConfigDir]job
	since time.Time

	mu    sync.Mutex
	began map[domain.ConfigDir][]time.Duration
}

// newSchedule returns a schedule of jobs that runs on the wall clock, which
// synctest fakes.
func newSchedule(jobs map[domain.ConfigDir]job) (*eachdir.Schedule, *worker) {
	w := &worker{jobs: jobs, since: time.Now(), began: make(map[domain.ConfigDir][]time.Duration)}
	return &eachdir.Schedule{Work: w.work, Clock: time.Now}, w
}

// work ignores ctx, as a call into a file system that does not answer would.
func (w *worker) work(_ context.Context, dir domain.ConfigDir) time.Duration {
	w.mu.Lock()
	w.began[dir] = append(w.began[dir], time.Since(w.since))
	w.mu.Unlock()
	time.Sleep(w.jobs[dir].takes)
	return w.jobs[dir].again
}

// run runs s until the test ends, and waits for it to return.
func run(t *testing.T, s *eachdir.Schedule) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(t.Context())
	}()
	t.Cleanup(func() { <-done })
}

func (w *worker) assertBegan(t *testing.T, dir domain.ConfigDir, want ...time.Duration) {
	t.Helper()
	synctest.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if got := w.began[dir]; !slices.Equal(got, want) {
		t.Errorf("work for %s began at %v, want %v", dir, got, want)
	}
}

func TestSchedule_CountsTheWaitFromWhenTheWorkReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: 2 * time.Second, again: 10 * time.Second}})
		run(t, s)

		s.Add(dirA)
		time.Sleep(30 * time.Second)

		w.assertBegan(t, dirA, 0, 12*time.Second, 24*time.Second)
	})
}

func TestSchedule_SlowWorkHoldsUpNoOtherDirAndIsNotDoubled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{
			dirA: {takes: 21 * time.Second, again: time.Hour},
			dirB: {again: 5 * time.Second},
		})
		s.Add(dirA)
		s.Add(dirB)
		run(t, s)

		time.Sleep(20 * time.Second)

		w.assertBegan(t, dirA, 0)
		w.assertBegan(t, dirB, 0, 5*time.Second, 10*time.Second, 15*time.Second, 20*time.Second)
	})
}

func TestSchedule_AddOfADirItHasChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: 10 * time.Second}})
		run(t, s)

		if !s.Add(dirA) {
			t.Error("Add of a new dir reported false")
		}
		time.Sleep(4 * time.Second)
		if s.Add(dirA) {
			t.Error("Add of a dir on the schedule reported true")
		}
		time.Sleep(10 * time.Second)

		w.assertBegan(t, dirA, 0, 10*time.Second)
	})
}

func TestSchedule_RemovedDirWaitsToBeAddedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: 10 * time.Second}})
		run(t, s)
		s.Add(dirA)
		time.Sleep(5 * time.Second)

		s.Remove(dirA)
		time.Sleep(time.Minute)
		w.assertBegan(t, dirA, 0)

		if !s.Add(dirA) {
			t.Error("Add of a removed dir reported false")
		}
		w.assertBegan(t, dirA, 0, 65*time.Second)
	})
}

func TestSchedule_RemovedWhileItsWorkRunsIsNotDueAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: 2 * time.Second, again: 10 * time.Second}})
		run(t, s)
		s.Add(dirA)
		time.Sleep(time.Second)

		s.Remove(dirA)
		time.Sleep(time.Minute)

		w.assertBegan(t, dirA, 0)
	})
}

// Were dir free again once the first run returned, a third could start beside
// the second.
func TestSchedule_RemovedAndAddedWhileItsWorkRunsIsDueOnceMoreAfterIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: 21 * time.Second, again: 10 * time.Second}})
		run(t, s)
		s.Add(dirA)

		for range 3 {
			time.Sleep(2 * time.Second)
			s.Remove(dirA)
			if !s.Add(dirA) {
				t.Error("Add of a removed dir reported false")
			}
		}
		time.Sleep(time.Minute)

		w.assertBegan(t, dirA, 0, 21*time.Second, 52*time.Second)
	})
}

func TestSchedule_DueAfter(t *testing.T) {
	const takes, again, pause = 2 * time.Second, 10 * time.Second, time.Second
	tests := map[string]struct {
		calls []time.Duration
		began []time.Duration
	}{
		"while dir waits": {
			calls: []time.Duration{5 * time.Second, 5500 * time.Millisecond},
			began: []time.Duration{0, 6 * time.Second, 18 * time.Second},
		},
		"while its work runs": {
			calls: []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond},
			began: []time.Duration{0, 3 * time.Second, 15 * time.Second},
		},
		"while the work it asked for runs": {
			calls: []time.Duration{time.Second, 4 * time.Second},
			began: []time.Duration{0, 3 * time.Second, 6 * time.Second, 18 * time.Second},
		},
		"just before dir is due": {
			calls: []time.Duration{11500 * time.Millisecond},
			began: []time.Duration{0, 12 * time.Second, 14 * time.Second},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: takes, again: again}})
				run(t, s)
				s.Add(dirA)
				for _, at := range tt.calls {
					time.AfterFunc(at, func() { s.DueAfter(dirA, pause) })
				}

				time.Sleep(20 * time.Second)

				w.assertBegan(t, dirA, tt.began...)
			})
		})
	}
}

func TestSchedule_DueAfterAddsADir(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: 2 * time.Second, again: 10 * time.Second}})
		run(t, s)

		s.DueAfter(dirA, time.Second)
		if s.Add(dirA) {
			t.Error("Add of a dir on the schedule reported true")
		}
		time.Sleep(20 * time.Second)

		w.assertBegan(t, dirA, time.Second, 13*time.Second)
	})
}

func TestSchedule_RunReturnsOnceItsWorkHas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {takes: 21 * time.Second, again: time.Hour}})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		s.Add(dirA)

		s.Run(ctx)

		if got := time.Since(w.since); got != 21*time.Second {
			t.Errorf("Run returned after %v, want 21s, when its work had", got)
		}
		w.assertBegan(t, dirA, 0)
	})
}

func TestSchedule_StartsNothingOnceItsContextHasEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: time.Hour}})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s.Add(dirA)

		s.Run(ctx)

		w.assertBegan(t, dirA)
	})
}

// The context can end after a dir that is due has woken Run, and before Run
// starts its work.
func TestSchedule_StartsNothingWhenItsContextEndsAfterAWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Run finds both at once, and which of the two it takes is up to chance.
		for range 50 {
			s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: time.Hour}, dirB: {again: time.Hour}})
			ctx, cancel := context.WithCancel(t.Context())
			// Run sets its timer last before it waits.
			s.AfterFunc = func(time.Duration, func()) (stop func() bool) {
				s.Add(dirB)
				cancel()
				return func() bool { return true }
			}
			s.Add(dirA)

			s.Run(ctx)

			w.assertBegan(t, dirA, 0)
			w.assertBegan(t, dirB)
		}
	})
}

// A timer that runs out before the clock says that its dir is due is set again.
func TestSchedule_WaitsOnWhenTheClockWasSetBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: 10 * time.Second}})
		clock := clocktest.New(time.Now())
		s.Clock, s.AfterFunc = clock.Now, clock.AfterFunc
		run(t, s)
		s.Add(dirA)
		w.assertBegan(t, dirA, 0)

		clock.Set(clock.Now().Add(-time.Hour))
		clock.Advance(10 * time.Second)
		w.assertBegan(t, dirA, 0)
		clock.Advance(time.Hour)

		w.assertBegan(t, dirA, 0, 0)
	})
}

func TestSchedule_KeepsOneTimerForTheDirDueNext(t *testing.T) {
	const dirNew domain.ConfigDir = "/home/me/.claude-new"
	synctest.Test(t, func(t *testing.T) {
		s, _ := newSchedule(map[domain.ConfigDir]job{
			dirA:   {again: 5 * time.Second},
			dirB:   {again: 30 * time.Second},
			dirNew: {again: 2 * time.Hour},
		})
		clock := clocktest.New(time.Now())
		var timers atomic.Int32
		s.Clock = clock.Now
		s.AfterFunc = func(d time.Duration, f func()) (stop func() bool) {
			timers.Add(1)
			return clock.AfterFunc(d, f)
		}
		assertPending := func(when string, want ...time.Duration) {
			t.Helper()
			synctest.Wait()
			if got := clock.Pending(); !slices.Equal(got, want) {
				t.Errorf("%s: timers %v, want %v", when, got, want)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		s.Add(dirB)
		s.Add(dirA)
		s.DueAfter(dirNew, time.Hour) // on a timer of its own
		go s.Run(ctx)

		assertPending("both ran", 5*time.Second, time.Hour)
		before := timers.Load()
		// Each wake goes through the dirs in an order of its own.
		for range 20 {
			s.Remove("/home/me/.claude-never-added")
			assertPending("woken for nothing", 5*time.Second, time.Hour)
		}
		if got := timers.Load(); got != before {
			t.Errorf("woken for nothing, Run set its timer %d times more, want it kept", got-before)
		}
		s.Remove(dirA)
		assertPending("the one due next removed", 30*time.Second, time.Hour)
		s.Remove(dirB)
		assertPending("both removed", time.Hour)
		s.Add(dirB)
		assertPending("one added again", 30*time.Second, time.Hour)
		cancel()
		assertPending("Run returned")
	})
}
