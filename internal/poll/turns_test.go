package poll_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/poll"
)

// folders stands in for `claude agents --json` in folders that take a while to
// answer, on the wall clock, which synctest fakes. It notes when each listing
// began, counted from when it was made.
type folders struct {
	// takes is how long each listing of a dir takes. The last one stands for
	// all that follow; a dir without any answers at once.
	takes map[domain.ConfigDir][]time.Duration
	fail  map[domain.ConfigDir]error
	since time.Time

	mu      sync.Mutex
	began   map[domain.ConfigDir][]time.Duration
	running map[domain.ConfigDir]bool
	doubled bool
}

// list ignores ctx, as a call into a file system that does not answer would.
func (f *folders) list(_ context.Context, dir domain.ConfigDir, at time.Time) ([]domain.Poll, error) {
	f.mu.Lock()
	n := len(f.began[dir])
	f.began[dir] = append(f.began[dir], time.Since(f.since))
	f.doubled = f.doubled || f.running[dir]
	f.running[dir] = true
	f.mu.Unlock()

	if takes := f.takes[dir]; len(takes) > 0 {
		time.Sleep(takes[min(n, len(takes)-1)])
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[dir] = false
	return []domain.Poll{{At: at, Dir: dir, Session: "s1", Status: "busy"}}, f.fail[dir]
}

func (f *folders) assertBegan(t *testing.T, dir domain.ConfigDir, want ...time.Duration) {
	t.Helper()
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := f.began[dir]; !slices.Equal(got, want) {
		t.Errorf("polls of %s began at %v, want %v", dir, got, want)
	}
	if f.doubled {
		t.Error("two polls of one folder ran at once")
	}
}

// assertApplied checks when the polls of dir that the sink got were taken, in
// the order it got them.
func (f *folders) assertApplied(t *testing.T, s *sink, dir domain.ConfigDir, want ...time.Duration) {
	t.Helper()
	synctest.Wait()
	var got []time.Duration
	for _, a := range s.applications() {
		if a.dir == dir {
			got = append(got, a.at.Sub(f.since))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("polls of %s applied: those of %v, want %v", dir, got, want)
	}
}

func (s *sink) setDirs(dirs ...domain.ConfigDir) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirs = dirs
}

// newTurns returns a poller of s, not yet running, whose folders take as long
// as takes says.
func newTurns(s *sink, takes map[domain.ConfigDir][]time.Duration) (*poll.Poller, *folders) {
	f := &folders{
		takes:   takes,
		fail:    make(map[domain.ConfigDir]error),
		since:   time.Now(),
		began:   make(map[domain.ConfigDir][]time.Duration),
		running: make(map[domain.ConfigDir]bool),
	}
	return &poll.Poller{List: f.list, Sink: s, Fast: fast, Slow: slow, Debounce: debounce}, f
}

// runTurns runs p until the test ends, and waits for it to return.
func runTurns(t *testing.T, p *poll.Poller) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(t.Context())
	}()
	t.Cleanup(func() { <-done })
}

func seconds(s ...float64) []time.Duration {
	ds := make([]time.Duration, 0, len(s))
	for _, v := range s {
		ds = append(ds, time.Duration(v*float64(time.Second)))
	}
	return ds
}

// Windows holds a call about a share that does not answer for some 21 seconds.
func TestPoller_AFolderThatHangsHoldsUpNoOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSink(dirA, dirB)
		s.setLive(true)
		p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(21)})
		runTurns(t, p)

		time.Sleep(32 * time.Second)

		f.assertBegan(t, dirA, seconds(0, 26)...)
		f.assertBegan(t, dirB, seconds(0, 5, 10, 15, 20, 25, 30)...)
	})
}

// The pause after a kick lets the session's process catch up with its hook, and
// a poll that already runs when the kick comes cannot tell how far it has.
func TestPoller_AKickIsFollowedByAPollAfterAPause(t *testing.T) {
	tests := map[string]struct {
		live  bool
		kicks []time.Duration
		began []time.Duration
	}{
		"during a poll":                     {kicks: seconds(2), began: seconds(0, 10.5)},
		"several during a poll":             {kicks: seconds(2, 4, 4.1, 9.8), began: seconds(0, 10.5)},
		"during a poll and the pause after": {kicks: seconds(2, 10.2, 10.4), began: seconds(0, 10.5)},
		"during the poll it asked for":      {kicks: seconds(2, 12), began: seconds(0, 10.5, 21)},
		"between polls":                     {kicks: seconds(12, 12.3), began: seconds(0, 12.5)},
		"just before a poll on schedule":    {live: true, kicks: seconds(14.8), began: seconds(0, 15, 25)},
		"before and during that poll":       {live: true, kicks: seconds(14.8, 20), began: seconds(0, 15, 25)},
		"before the first poll and later":   {kicks: seconds(0, 10.2), began: seconds(0, 10.5)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSink(dirA)
				s.setLive(tt.live)
				p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(10)})
				for _, at := range tt.kicks {
					if at == 0 {
						p.Kick()
						continue
					}
					time.AfterFunc(at, p.Kick)
				}
				runTurns(t, p)

				time.Sleep(slow)

				f.assertBegan(t, dirA, tt.began...)
			})
		})
	}
}

// A folder that a hook names for the first time is polled after the pause, once,
// and not when some other folder has answered.
func TestPoller_AKickPollsANewFolderBesideOneThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSink(dirA)
		p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(21)})
		runTurns(t, p)

		time.Sleep(2 * time.Second)
		s.addDir(dirB)
		p.Kick()
		time.Sleep(200 * time.Millisecond)
		p.Kick()
		time.Sleep(20 * time.Second)

		f.assertBegan(t, dirA, seconds(0, 21.5)...)
		f.assertBegan(t, dirB, seconds(2.5)...)
	})
}

// What a poll lists can be older than what the next one does, however long
// each takes.
func TestPoller_ALateAnswerIsAppliedBeforeANewerOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSink(dirA)
		p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(21, 0)})
		runTurns(t, p)

		time.Sleep(time.Second)
		p.Kick()
		time.Sleep(25 * time.Second)

		f.assertApplied(t, s, dirA, seconds(0, 21.5)...)
	})
}

// Each poll starts a `claude` process.
func TestPoller_PollsInTenMinutes(t *testing.T) {
	tests := map[string]struct {
		takes map[domain.ConfigDir][]time.Duration
		live  bool
		fail  bool
		want  map[domain.ConfigDir]int
	}{
		"one that answers at once":           {live: true, want: map[domain.ConfigDir]int{dirA: 120}},
		"one without a live session":         {want: map[domain.ConfigDir]int{dirA: 20}},
		"one that fails":                     {live: true, fail: true, want: map[domain.ConfigDir]int{dirA: 120}},
		"two that answer at once":            {live: true, want: map[domain.ConfigDir]int{dirA: 120, dirB: 120}},
		"one that takes 7 s":                 {takes: map[domain.ConfigDir][]time.Duration{dirA: seconds(7)}, live: true, want: map[domain.ConfigDir]int{dirA: 50}},
		"one that takes 7 s and a quick one": {takes: map[domain.ConfigDir][]time.Duration{dirA: seconds(7)}, live: true, want: map[domain.ConfigDir]int{dirA: 50, dirB: 120}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSink()
				for dir := range tt.want {
					s.addDir(dir)
				}
				s.setLive(tt.live)
				p, f := newTurns(s, tt.takes)
				if tt.fail {
					f.fail[dirA] = errors.New("claude: exit status 3")
				}
				runTurns(t, p)

				time.Sleep(10*time.Minute - time.Nanosecond)

				f.mu.Lock()
				defer f.mu.Unlock()
				for dir, want := range tt.want {
					if got := len(f.began[dir]); got != want {
						t.Errorf("%s polled %d times, want %d", dir, got, want)
					}
				}
			})
		})
	}
}

func TestPoller_LooksForALiveSessionWhenThePollComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSink(dirA)
		p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(2)})
		runTurns(t, p)

		time.Sleep(time.Second)
		s.setLive(true)
		time.Sleep(10 * time.Second)

		f.assertBegan(t, dirA, seconds(0, 7)...)
	})
}

func TestPoller_PollsAFolderOnlyWhileItIsKnown(t *testing.T) {
	tests := map[string]struct {
		gone  time.Duration
		polls []time.Duration
	}{
		"gone between two polls": {gone: 2 * time.Second, polls: seconds(0)},
		"gone during a poll":     {gone: 6500 * time.Millisecond, polls: seconds(0, 6)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSink(dirA, dirB)
				s.setLive(true)
				p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(1)})
				runTurns(t, p)

				time.Sleep(tt.gone)
				s.setDirs(dirB)
				time.Sleep(21*time.Second - tt.gone)
				f.assertBegan(t, dirA, tt.polls...)
				f.assertApplied(t, s, dirA, tt.polls...)

				// Known again, it is polled when the poller next looks.
				s.setDirs(dirA, dirB)
				time.Sleep(6 * time.Second)
				f.assertBegan(t, dirA, append(tt.polls, 25*time.Second)...)
			})
		})
	}
}

// answeredSink lets a test in between the answer to a call of KnownDirs and its
// return.
type answeredSink struct {
	*sink
	next atomic.Pointer[func()]
}

func (s *answeredSink) KnownDirs() []domain.ConfigDir {
	dirs := s.sink.KnownDirs()
	if answered := s.next.Swap(nil); answered != nil {
		(*answered)()
	}
	return dirs
}

func (s *answeredSink) onNextAnswer(f func()) { s.next.Store(&f) }

// allowTimeFor gives other goroutines time to bring done about, but returns
// without it too: they may be waiting for the caller.
func allowTimeFor(done *atomic.Bool) {
	for range 100_000 {
		if done.Load() {
			return
		}
		runtime.Gosched()
	}
}

// A folder that was missing is dropped by its own poll, and a hook can name it
// again as that poll comes back.
func TestPoller_KeepsAKickForAFolderThatWasJustDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &answeredSink{sink: newSink(dirA, dirB)}
		p, f := newTurns(s.sink, map[domain.ConfigDir][]time.Duration{dirA: seconds(1, 0), dirB: seconds(21, 0)})
		p.Sink = s
		runTurns(t, p)

		time.Sleep(500 * time.Millisecond)
		s.setDirs(dirB)
		s.onNextAnswer(func() {
			s.setDirs(dirA, dirB)
			var kicked atomic.Bool
			go func() {
				p.Kick()
				kicked.Store(true)
			}()
			allowTimeFor(&kicked)
		})
		time.Sleep(20 * time.Second)

		f.assertBegan(t, dirA, seconds(0, 1.5)...)
	})
}

// No poll of a known folder has to come back first, and none has to be known.
func TestPoller_FindsANewFolderWithinTheInterval(t *testing.T) {
	tests := map[string]struct {
		before []domain.ConfigDir
		gone   bool
		want   time.Duration
	}{
		"beside a slow one":            {before: []domain.ConfigDir{dirA}, want: 40 * time.Second},
		"with none known yet":          {want: 30 * time.Second},
		"with none known any more":     {before: []domain.ConfigDir{dirA}, gone: true, want: 40 * time.Second},
		"with several known no longer": {before: []domain.ConfigDir{dirA, dirB}, gone: true, want: 30 * time.Second},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSink(tt.before...)
				p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(10)})
				runTurns(t, p)

				time.Sleep(time.Second)
				if tt.gone {
					s.setDirs()
				}
				time.Sleep(20 * time.Second)
				s.addDir(dirC)
				time.Sleep(20 * time.Second)

				f.assertBegan(t, dirC, tt.want)
			})
		})
	}
}

func TestPoller_RunReturnsOnceItsPollsHave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSink(dirA, dirB)
		p, f := newTurns(s, map[domain.ConfigDir][]time.Duration{dirA: seconds(21)})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(800*time.Millisecond, p.Kick)
		time.AfterFunc(time.Second, cancel)

		p.Run(ctx)

		if got := time.Since(f.since); got != 21*time.Second {
			t.Errorf("Run returned after %v, want 21s, when its last poll had", got)
		}
		f.assertBegan(t, dirA, 0)
		f.assertBegan(t, dirB, 0)
	})
}

// A server that shuts down still takes requests in for a while.
func TestPoller_AKickIsNotWaitedForOnceTheContextHasEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, f := newTurns(newSink(dirA), nil)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, p.Kick)
		time.AfterFunc(1200*time.Millisecond, cancel)

		p.Run(ctx)
		p.Kick()

		if got := time.Since(f.since); got != 1200*time.Millisecond {
			t.Errorf("Run returned after %v, want 1.2s, when its context ended", got)
		}
		time.Sleep(time.Minute)
		f.assertBegan(t, dirA, 0)
	})
}

func TestPoller_PollsNothingOnceItsContextHasEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, f := newTurns(newSink(dirA), nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		p.Run(ctx)

		f.assertBegan(t, dirA)
	})
}

// Two polls come back at once: for the first only the other's folder is known,
// and for the second only the first's. It catches a turn that lets others in
// between adding folders and removing its own, but how often is a matter of
// chance.
func TestPoller_AlwaysLeavesAKnownFolderItsTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A folder that hangs, named again and again, keeps each turn busy adding
		// folders, so that the other can add its own before either removes one.
		many := slices.Repeat([]domain.ConfigDir{dirC}, 100_000)
		only := func(dir domain.ConfigDir) []domain.ConfigDir { return append([]domain.ConfigDir{dir}, many...) }
		s := &answeredSink{sink: newSink(dirA, dirB, dirC)}
		p, f := newTurns(s.sink, map[domain.ConfigDir][]time.Duration{dirA: seconds(1, 0), dirC: seconds(60)})
		p.Sink = s
		list, comeBack := p.List, make(chan struct{})
		p.List = func(ctx context.Context, dir domain.ConfigDir, at time.Time) ([]domain.Poll, error) {
			if dir == dirB {
				<-comeBack
			}
			return list(ctx, dir, at)
		}
		runTurns(t, p)

		time.Sleep(500 * time.Millisecond)
		s.setDirs(only(dirB)...)
		s.onNextAnswer(func() {
			s.setDirs(only(dirA)...)
			var asked atomic.Bool
			s.onNextAnswer(func() { asked.Store(true) })
			close(comeBack)
			allowTimeFor(&asked)
		})
		time.Sleep(20 * time.Second)

		f.assertBegan(t, dirA, seconds(0, 1)...)
	})
}
