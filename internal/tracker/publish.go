package tracker

import (
	"slices"
	"sync"
	"time"
)

const (
	// publishInterval spaces published views, so subscribers see at most
	// four a second however fast events arrive.
	publishInterval = 250 * time.Millisecond
	// needsYouRecheck is how often the alerts are evaluated again while a
	// session waits on the user and its alert is still to come, so the alert
	// appears on time without another event.
	needsYouRecheck = time.Second
	// resetRecheck is the longest a recheck waits for a window to reset. A timer
	// can stand still while the computer sleeps, and then comes too late.
	resetRecheck = time.Minute
)

// Ticker runs a function once after a delay.
type Ticker interface {
	// AfterFunc arranges for f to run once d has passed, and returns a
	// function that cancels it, reporting whether it stopped f from running.
	// f must not run within AfterFunc itself.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

// wallTicker is a Ticker on wall-clock timers.
type wallTicker struct{}

func (wallTicker) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

// publisher is the tracker's subscribers and the timers that feed them. The
// tracker's lock guards it.
type publisher struct {
	subscribers map[chan View]struct{}
	lastAt      time.Time
	// lastAlerts are the alerts of the last view published. A recheck publishes
	// only when they change: how long a session has waited, the page counts by
	// itself.
	lastAlerts []AlertView
	// nextReset is when the first window that a page shows resets, zero when none
	// has a known reset. A page that opens can show one that the last view
	// published no longer had, if the clock went back in between.
	nextReset time.Time
	// flushing says whether a coalesced publish is scheduled. stopFlush cancels
	// it, and stopRecheck the recheck.
	flushing               bool
	stopFlush, stopRecheck func() bool
	closed                 bool
}

// Subscribe returns a channel that receives the current view and then each
// one published, none older than the one before it, and a function that ends
// the subscription and closes the channel. The channel holds one view: a
// subscriber that falls behind finds only the latest, and never holds up the
// tracker. After Close, the channel is closed at once.
func (t *Tracker) Subscribe() (<-chan View, func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ch := make(chan View, 1)
	if t.pub.closed {
		close(ch)
		return ch, func() {}
	}
	now := t.now()
	v := t.buildView(now)
	ch <- v
	t.pub.subscribers[ch] = struct{}{}
	t.pub.nextReset = sooner(t.pub.nextReset, firstReset(v.Accounts))
	t.scheduleRecheck(now)

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if _, ok := t.pub.subscribers[ch]; ok {
				delete(t.pub.subscribers, ch)
				close(ch)
				t.scheduleRecheck(t.now())
			}
		})
	}
}

// Close stops the tracker's timers and ends every subscription. The tracker
// still applies events afterwards, but publishes nothing.
func (t *Tracker) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pub.closed {
		return
	}
	t.pub.closed = true
	if t.pub.stopFlush != nil {
		t.pub.stopFlush()
	}
	if t.pub.stopRecheck != nil {
		t.pub.stopRecheck()
	}
	for ch := range t.pub.subscribers {
		close(ch)
	}
	clear(t.pub.subscribers)
}

// changed notes that an event changed the state.
func (t *Tracker) changed() {
	t.settle()
	t.schedulePublish()
}

// schedulePublish has the view go out. The first change after a quiet
// interval goes out at once; later ones wait for the interval to end and go
// out together. The wait never exceeds the interval, even when the clock
// steps back.
func (t *Tracker) schedulePublish() {
	if t.pub.closed || t.pub.flushing {
		return
	}
	wait := min(publishInterval, t.pub.lastAt.Add(publishInterval).Sub(t.now()))
	if wait <= 0 {
		t.publish()
		return
	}
	t.pub.flushing = true
	t.pub.stopFlush = t.ticker.AfterFunc(wait, t.flush)
}

func (t *Tracker) flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pub.closed {
		return
	}
	t.pub.flushing, t.pub.stopFlush = false, nil
	t.publish()
}

// publish builds the view and hands it to every subscriber, replacing any
// view a subscriber has not taken yet.
func (t *Tracker) publish() {
	now := t.now()
	v := t.buildView(now)
	t.pub.lastAt, t.pub.lastAlerts, t.pub.nextReset = now, v.Alerts, firstReset(v.Accounts)
	for ch := range t.pub.subscribers {
		select {
		case <-ch:
		default:
		}
		// Only the tracker sends, and it holds the lock, so the slot just
		// emptied is still free.
		ch <- v
	}
	t.scheduleRecheck(now)
}

// firstReset returns the earliest known reset of the windows of accounts.
func firstReset(accounts []AccountView) time.Time {
	var first time.Time
	for _, a := range accounts {
		for _, w := range []*WindowView{a.FiveHour, a.SevenDay} {
			if w != nil {
				first = sooner(first, time.Time(w.ResetsAt))
			}
		}
	}
	return first
}

// sooner returns the earlier of two resets. One that is not known is zero.
func sooner(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// scheduleRecheck arranges the next recheck, in place of any before, while
// somebody looks and a session waits on the user without its alert yet or a
// window is to reset.
func (t *Tracker) scheduleRecheck(now time.Time) {
	if t.pub.stopRecheck != nil {
		t.pub.stopRecheck()
		t.pub.stopRecheck = nil
	}
	var wait time.Duration
	switch {
	case len(t.pub.subscribers) == 0:
		return
	case t.awaitingNeedsYouAlert(now):
		wait = needsYouRecheck
	case !t.pub.nextReset.IsZero():
		wait = min(resetRecheck, t.pub.nextReset.Sub(now))
	default:
		return
	}
	t.pub.stopRecheck = t.ticker.AfterFunc(wait, t.recheck)
}

func (t *Tracker) recheck() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pub.closed {
		return
	}
	now := t.now()
	hasReset := !t.pub.nextReset.IsZero() && !now.Before(t.pub.nextReset)
	if hasReset || !slices.Equal(t.buildView(now).Alerts, t.pub.lastAlerts) {
		// The next recheck is arranged as this is published.
		t.schedulePublish()
		return
	}
	t.scheduleRecheck(now)
}
