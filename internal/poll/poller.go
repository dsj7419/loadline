// Package poll keeps the live state in step with `claude agents --json`,
// the source of truth for sessions. It polls every known config dir, each in
// its own time: often while any session is live and seldom while none is, and
// once more soon after a hook says something changed.
package poll

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/eachdir"
	"github.com/dsj7419/loadline/internal/timer"
)

const (
	// DefaultFast spaces polls while any session is live.
	DefaultFast = 5 * time.Second
	// DefaultSlow spaces polls while no session is live. They find the
	// sessions that started before any hook could report them.
	DefaultSlow = 30 * time.Second
	// DefaultDebounce is how long after a Kick the poll it asks for comes,
	// so that the session's process has caught up with what its hook said.
	DefaultDebounce = 500 * time.Millisecond
)

// Sink is the live state a Poller feeds. *tracker.Tracker is one.
type Sink interface {
	// ApplyPoll folds in one poll of dir, taken at at.
	ApplyPoll(dir domain.ConfigDir, at time.Time, polls []domain.Poll)
	// KnownDirs returns the config dirs to poll.
	KnownDirs() []domain.ConfigDir
	// HasLive reports whether any session is live.
	HasLive() bool
}

// Poller polls the sessions of every dir its Sink knows. The exported fields
// are set before Run is called and not changed after. Run and Kick are safe
// to call concurrently.
type Poller struct {
	// List returns the sessions of the account in dir, each stamped at.
	List func(ctx context.Context, dir domain.ConfigDir, at time.Time) ([]domain.Poll, error)
	Sink Sink
	// Fast and Slow space the polls while a session is live and while none
	// is, and Debounce is how long a Kick waits. Zero means DefaultFast,
	// DefaultSlow and DefaultDebounce.
	Fast, Slow, Debounce time.Duration
	// Clock reads the time. Nil means time.Now.
	Clock func() time.Time
	// AfterFunc schedules the next poll. Nil means wall-clock timers.
	AfterFunc timer.AfterFunc
	// OnPoll is called with the time of each poll of a dir that succeeded.
	// Nil means nothing is called.
	OnPoll func(at time.Time)

	dirs eachdir.Schedule

	// mu is taken before any lock of Sink or dirs, and never while one is held.
	mu sync.Mutex
	// started is whether dirs is ready to be asked.
	started bool
	// kicked is whether a Kick came before that.
	kicked bool
}

// Run polls every known dir at once, and again at an interval from when its
// poll came back, until ctx ends. Then it starts no poll, and returns once all
// it started have come back. Dirs are polled side by side, one poll at a time
// for each, so a slow `claude` for one account holds up no other. A poll that
// fails is skipped: it says nothing of which sessions are gone. So is one that
// comes back after ctx has ended: what held it up may have kept it from seeing
// them.
func (p *Poller) Run(ctx context.Context) {
	p.start()
	var running sync.WaitGroup
	defer running.Wait()
	running.Go(func() { p.dirs.Run(ctx) })
	// Each turn looks for new dirs, once there is a dir to take turns.
	for ctx.Err() == nil && len(p.addKnownDirs()) == 0 {
		p.AfterFunc.Sleep(ctx, p.interval())
	}
}

// addKnownDirs has each known dir that takes no turns yet polled at once, and
// returns every known dir.
func (p *Poller) addKnownDirs() []domain.ConfigDir {
	known := p.Sink.KnownDirs()
	for _, dir := range known {
		p.dirs.Add(dir)
	}
	return known
}

// takeTurn polls dir, unless it is not known any more, and returns how long
// until its next turn.
func (p *Poller) takeTurn(ctx context.Context, dir domain.ConfigDir) time.Duration {
	if p.follow(dir) {
		p.pollDir(ctx, dir)
		p.follow(dir)
	}
	return p.interval()
}

// follow adds the dirs that have come to be known, and ends dir's turns once it
// is not known any more. It reports whether dir is known. While no dir is, dir
// keeps its turns, as the poller looks for new dirs at them.
func (p *Poller) follow(dir domain.ConfigDir) bool {
	// A Kick or another turn that finds dir known again waits until this one is
	// through, or the turn it gives dir would be taken away here.
	p.mu.Lock()
	defer p.mu.Unlock()
	known := p.addKnownDirs()
	if slices.Contains(known, dir) {
		return true
	}
	if len(known) > 0 {
		p.dirs.Remove(dir)
	}
	return false
}

// Kick asks for one more poll of every known dir, to confirm what a hook
// reported: Debounce from now, or from when a poll of the dir that runs has come
// back, as that one may have missed it. A poll on schedule that begins before
// that does not stand in for it; if that one still runs then, the one asked for
// follows as soon as it is back. Kicks add nothing while the poll they ask for is
// still to begin. It never waits for a poll.
func (p *Poller) Kick() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		p.kicked = true
		return
	}
	p.askAgain()
}

// start has every known dir polled at once, and again for a Kick that has come
// already.
func (p *Poller) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dirs.Work, p.dirs.Clock, p.dirs.AfterFunc = p.takeTurn, p.now, p.AfterFunc
	p.addKnownDirs()
	if p.kicked {
		p.askAgain()
	}
	p.started = true
}

func (p *Poller) askAgain() {
	for _, dir := range p.Sink.KnownDirs() {
		p.dirs.DueAfter(dir, p.debounce())
	}
}

// pollDir polls one dir. The time is read before listing, so that a hook
// that arrives while `claude agents` runs counts as newer than the poll.
func (p *Poller) pollDir(ctx context.Context, dir domain.ConfigDir) {
	at := p.now()
	polls, err := p.List(ctx, dir, at)
	if err != nil || ctx.Err() != nil {
		return
	}
	p.Sink.ApplyPoll(dir, at, polls)
	if p.OnPoll != nil {
		p.OnPoll(at)
	}
}

func (p *Poller) interval() time.Duration {
	if p.Sink.HasLive() {
		return orDefault(p.Fast, DefaultFast)
	}
	return orDefault(p.Slow, DefaultSlow)
}

func (p *Poller) debounce() time.Duration { return orDefault(p.Debounce, DefaultDebounce) }

func (p *Poller) now() time.Time {
	if p.Clock == nil {
		return time.Now()
	}
	return p.Clock()
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}
