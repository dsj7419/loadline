package eachdir_test

import (
	"context"
	"slices"
	"sync"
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
		s, w := newSchedule(map[domain.ConfigDir]job{dirA: {again: time.Hour}, dirB: {again: time.Hour}})
		ctx, cancel := context.WithCancel(t.Context())
		// Run stops its timer first when it is woken.
		s.AfterFunc = func(time.Duration, func()) (stop func() bool) {
			return func() bool { cancel(); return true }
		}
		go s.Run(ctx)
		s.Add(dirA)
		w.assertBegan(t, dirA, 0)

		s.Add(dirB)

		w.assertBegan(t, dirB)
	})
}

func TestSchedule_KeepsOneTimerForTheDirDueNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := newSchedule(map[domain.ConfigDir]job{
			dirA: {again: 5 * time.Second},
			dirB: {again: 30 * time.Second},
		})
		clock := clocktest.New(time.Now())
		s.Clock, s.AfterFunc = clock.Now, clock.AfterFunc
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
		go s.Run(ctx)

		// Each wake goes through the dirs in an order of its own.
		for range 20 {
			s.Remove("/home/me/.claude-never-added")
			assertPending("both ran", 5*time.Second)
		}
		s.Remove(dirA)
		assertPending("the one due next removed", 30*time.Second)
		cancel()
		assertPending("Run returned")
	})
}
