// Package accounts keeps each account's identity current: who its config
// dir is signed in as, and how, as `claude auth status` reports it.
package accounts

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/eachdir"
	"github.com/dsj7419/loadline/internal/timer"
)

const (
	// DefaultEvery is how often each account is probed again.
	DefaultEvery = 6 * time.Hour
	// firstRetry is how soon a failed probe is tried again. A probe fails
	// for a moment, as while claude is being updated, more often than for
	// good.
	firstRetry = 5 * time.Minute
)

// Prober asks who each observed account is: once when its config dir is
// first observed, and again on a schedule: Every after a probe that worked,
// and sooner after one that failed, until it is forgotten. The exported
// fields are set before Run is called and not changed after. Run, Observe
// and Forget are safe to call concurrently.
type Prober struct {
	// Status asks claude who the account in dir is signed in as.
	Status func(ctx context.Context, dir domain.ConfigDir) (claudecli.AuthStatus, error)
	// Set receives the account each successful probe found.
	Set func(domain.Account)
	// Label returns the display name the config gives the account in dir,
	// empty when it gives none.
	Label func(dir domain.ConfigDir) string
	// Every spaces the probes of one dir while they work, and bounds the
	// wait after one that failed. Zero means DefaultEvery.
	Every time.Duration
	// Clock reads the time. Nil means time.Now.
	Clock func() time.Time
	// AfterFunc schedules the next probe. Nil means wall-clock timers.
	AfterFunc timer.AfterFunc

	dirs eachdir.Schedule

	mu sync.Mutex
	// retry is how long to wait should the next probe of a dir fail, where
	// that is not firstRetry.
	retry map[domain.ConfigDir]time.Duration
}

// Observe notes dir as an account to probe. The first Observe of a dir has
// it probed at once; later ones change nothing. It never blocks: the probe
// runs on Run's behalf.
func (p *Prober) Observe(dir domain.ConfigDir) {
	// Holding mu until retry is reset keeps the wait that the new probe sets
	// there, should it fail at once.
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dirs.Add(dir) {
		delete(p.retry, dir)
	}
}

// Forget stops probing dir until it is observed again, which probes it at
// once. A probe of it already running finishes, and schedules nothing.
func (p *Prober) Forget(dir domain.ConfigDir) { p.dirs.Remove(dir) }

// Run probes each observed dir when it is due, until ctx ends, and returns
// once every probe it started has returned. Dirs are probed side by side, so
// a slow `claude` for one account holds up no other. A probe that fails sets
// nothing, leaving the account as the last probe found it. It is tried again
// after five minutes, then after twice as long each time it fails again, up
// to Every.
func (p *Prober) Run(ctx context.Context) {
	p.dirs.Work, p.dirs.Clock, p.dirs.AfterFunc = p.probe, p.now, p.AfterFunc
	p.dirs.Run(ctx)
}

// probe asks who the account in dir is, sets what it finds, and returns how
// long to wait before the next probe.
func (p *Prober) probe(ctx context.Context, dir domain.ConfigDir) time.Duration {
	status, err := p.Status(ctx, dir)
	if err == nil {
		p.Set(status.Account(dir, p.Label(dir), p.now()))
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		delete(p.retry, dir)
		return p.every()
	}
	wait := min(cmp.Or(p.retry[dir], firstRetry), p.every())
	if p.retry == nil {
		p.retry = make(map[domain.ConfigDir]time.Duration)
	}
	p.retry[dir] = 2 * wait
	return wait
}

func (p *Prober) every() time.Duration {
	if p.Every > 0 {
		return p.Every
	}
	return DefaultEvery
}

func (p *Prober) now() time.Time {
	if p.Clock == nil {
		return time.Now()
	}
	return p.Clock()
}
