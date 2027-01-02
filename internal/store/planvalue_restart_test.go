package store_test

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

// usdPerPct is what each percent of the week costs in these tests, whichever
// call uses it.
const usdPerPct = 0.2

// workEvent is a call's record or a session's event, as it arrives.
type workEvent struct {
	at    time.Time
	call  *domain.APIRequest
	event domain.Event
}

// work is some hours of dirA's week: sessions that work side by side, the
// last silent of them without a status line. The calls of a turn may run side
// by side too. A line reports the usage as the last call of its turn began,
// and is drawn again while the session waits.
type work struct {
	sessions, silent int
	hours            int
	sideBySide       bool
	// startsOverAt is when the window starts over and keeps its reset time,
	// zero for never.
	startsOverAt time.Duration
	// stepAt is when the clock is moved by step.
	stepAt, step time.Duration
}

func (w work) sessionID(i int) domain.SessionID { return domain.SessionID(fmt.Sprintf("work-%d", i)) }

// stamp is what the clock says once passed has gone by.
func (w work) stamp(passed time.Duration) time.Time {
	if w.step != 0 && passed >= w.stepAt {
		passed += w.step
	}
	return at(0).Add(passed)
}

type workCall struct {
	session      int
	began, ended time.Duration
	costUSD      float64
}

// turns are the calls of each session, turn by turn.
func (w work) turns(rng *rand.Rand) [][]workCall {
	upTo := func(d time.Duration) time.Duration {
		return time.Duration(rng.Int64N(d.Milliseconds())+1) * time.Millisecond
	}
	var turns [][]workCall
	for i := range w.sessions {
		for now := upTo(time.Minute); now < time.Duration(w.hours)*time.Hour; {
			calls := 1
			if w.sideBySide && rng.IntN(4) == 0 {
				calls += 1 + rng.IntN(3)
			}
			var turn []workCall
			end := now
			for range calls {
				began := now + upTo(2*time.Second)
				call := workCall{session: i, began: began, ended: began + 2*time.Second + upTo(90*time.Second), costUSD: 0.002 + rng.Float64()*0.03}
				turn, end = append(turn, call), max(end, call.ended)
			}
			turns = append(turns, turn)
			now = end + upTo(time.Minute)
		}
	}
	return turns
}

func (w work) events(rng *rand.Rand) []workEvent {
	turns := w.turns(rng)
	calls := slices.Concat(turns...)
	usedPct := func(when time.Duration) float64 {
		pct, since := 3.0, time.Duration(0)
		if w.startsOverAt > 0 && when >= w.startsOverAt {
			pct, since = 0, w.startsOverAt
		}
		for _, call := range calls {
			if call.ended > since && call.ended <= when {
				pct += call.costUSD / usdPerPct
			}
		}
		return math.Floor(pct)
	}
	type timedEvent struct {
		workEvent
		passed time.Duration
	}
	var events []timedEvent
	apiMS := make([]int64, w.sessions)
	for _, turn := range turns {
		id := w.sessionID(turn[0].session)
		var lastBegan, end time.Duration
		for _, call := range turn {
			r := domain.APIRequest{At: w.stamp(call.ended), Session: id, Model: opus, CostUSD: call.costUSD, DurationMS: (call.ended - call.began).Milliseconds()}
			events = append(events, timedEvent{workEvent{call: &r}, call.ended + time.Duration(rng.IntN(5000))*time.Millisecond})
			lastBegan, end = max(lastBegan, call.began), max(end, call.ended)
			apiMS[turn[0].session] += r.DurationMS
		}
		if turn[0].session >= w.sessions-w.silent {
			continue
		}
		pct := usedPct(lastBegan)
		for range 1 + rng.IntN(4) {
			end += time.Duration(100+rng.IntN(500)) * time.Millisecond
			line := domain.Status{
				At: w.stamp(end), Dir: dirA, Session: id, PID: 100 + turn[0].session, APIDurationMS: apiMS[turn[0].session],
				Limits: domain.Limits{SevenDay: &domain.Window{UsedPct: pct, ResetsAt: at(5 * days)}, ObservedAt: w.stamp(end)},
			}
			events = append(events, timedEvent{workEvent{event: line}, end})
		}
	}
	slices.SortStableFunc(events, func(a, b timedEvent) int { return cmp.Compare(a.passed, b.passed) })
	arriving := make([]workEvent, 0, len(events))
	for _, e := range events {
		e.at = w.stamp(e.passed)
		arriving = append(arriving, e.workEvent)
	}
	return arriving
}

// currentValue is the value per percent tr shows for dirA, nil for none.
func currentValue(tr *tracker.Tracker) *tracker.ValuePerPctView {
	for _, a := range tr.Snapshot().Accounts {
		if a.Dir == dirA {
			return a.ValuePerPct
		}
	}
	return nil
}

func sameValue(a, b *tracker.ValuePerPctView) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(a.USD-b.USD) < 1e-9 && time.Time(a.Since).Equal(time.Time(b.Since))
}

func describe(v *tracker.ValuePerPctView) string {
	if v == nil {
		return "none"
	}
	return fmt.Sprintf("$%.4f since %v", v.USD, time.Time(v.Since))
}

// isNearTheCost reports whether v is within a third of what a percent costs.
// Five points read in whole percent can be a fifth off, and a call counts when
// it ends but shows in the usage a little later.
func isNearTheCost(v *tracker.ValuePerPctView) bool {
	return v == nil || math.Abs(v.USD/usdPerPct-1) < 1.0/3
}

// restartedFrom is a new run's tracker, restored from s and recording to a new
// recorder.
func restartedFrom(t *testing.T, s *store.SQLite, clock *clocktest.Clock, recording func(tracker.Recorder) tracker.Recorder) (*tracker.Tracker, *store.AsyncRecorder) {
	t.Helper()
	tr := newCreditsTracker(t, clock, nil, 30, nil)
	tr.Restore(load(t, s, clock.Now().Add(-30*24*time.Hour)))
	rec, _ := newRecorder(t, s)
	tr.RecordTo(recording(rec))
	return tr, rec
}

// writeCount counts what a tracker reports to its recorder.
type writeCount struct {
	tracker.Recorder
	calls, withAccount, alone int
}

func (c *writeCount) AccountChanged(a domain.Account, counted *tracker.ValueBase) {
	if counted != nil {
		c.withAccount++
	}
	c.Recorder.AccountChanged(a, counted)
}

func (c *writeCount) UsageRecorded(dir domain.ConfigDir, r domain.APIRequest, counted *tracker.ValueBase) {
	c.calls++
	c.Recorder.UsageRecorded(dir, r, counted)
}

func (c *writeCount) ValueBaseSet(dir domain.ConfigDir, base tracker.ValueBase) {
	c.alone++
	c.Recorder.ValueBaseSet(dir, base)
}

// Whenever the server restarts, the value is what it was, and the count goes on
// from the same reading, whatever was under way at the time.
func TestTracker_ValuePerPctSurvivesRestartsAtAnyTime(t *testing.T) {
	for name, w := range map[string]work{
		"one session":                                {sessions: 1, hours: 8},
		"four sessions":                              {sessions: 4, hours: 3},
		"four sessions, calls side by side":          {sessions: 4, hours: 3, sideBySide: true},
		"two sessions beside two without a line":     {sessions: 4, silent: 2, hours: 3, sideBySide: true},
		"four sessions, the window starts over":      {sessions: 4, hours: 4, startsOverAt: 2 * time.Hour},
		"four sessions, the clock is set back":       {sessions: 4, hours: 3, stepAt: 80 * time.Minute, step: -time.Hour},
		"four sessions, the clock is set an hour on": {sessions: 4, hours: 3, stepAt: 80 * time.Minute, step: time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			const seeds = 2
			restarts, shown, lines, began := 0, 0, 0, 0
			writes := &writeCount{}
			for seed := range uint64(seeds) {
				rng := rand.New(rand.NewPCG(seed, 11)) //nolint:gosec // G404: a seed that repeats is the point
				s, _ := openStore(t)
				rec, _ := newRecorder(t, s)
				recording := func(rec tracker.Recorder) tracker.Recorder {
					writes.Recorder = rec
					return writes
				}
				clock := clocktest.New(time.Time{})
				tr := newCreditsTracker(t, clock, nil, 30, recording(rec))
				signIn(clock, tr, 0)
				for i := range w.sessions {
					tr.Apply(domain.Hook{At: at(0), Dir: dirA, Session: w.sessionID(i), PID: 100 + i, Name: "SessionStart"})
				}
				since := map[time.Time]bool{}
				for i, e := range w.events(rng) {
					clock.Set(e.at)
					if i > 50 && rng.IntN(60) == 0 {
						closeRecorder(t, rec)
						if lost := rec.Dropped() + rec.Errors(); lost > 0 {
							t.Fatalf("the history lost %d changes", lost)
						}
						before := currentValue(tr)
						tr, rec = restartedFrom(t, s, clock, recording)
						restarts++
						if after := currentValue(tr); !sameValue(after, before) {
							t.Errorf("seed %d, event %d: %s after a restart, want %s as before it", seed, i, describe(after), describe(before))
						}
					}
					if e.call != nil {
						tr.RecordAPI(*e.call)
					} else {
						tr.Apply(e.event)
						lines++
					}
					v := currentValue(tr)
					if !isNearTheCost(v) {
						t.Fatalf("seed %d, event %d: %s, want about $%v", seed, i, describe(v), usdPerPct)
					}
					if v != nil {
						shown++
						since[time.Time(v.Since)] = true
					}
				}
				began += len(since)
				closeRecorder(t, rec)
			}
			wantBegan := seeds
			if w.startsOverAt > 0 || w.step < 0 {
				wantBegan *= 2
			}
			if began != wantBegan || restarts < 20 || shown == 0 {
				t.Errorf("the value was shown %d times, from %d first readings over %d restarts, want %d", shown, began, restarts, wantBegan)
			}
			// A line is drawn many times over; only a newer response is written.
			if written := writes.withAccount + writes.alone; written > writes.calls {
				t.Errorf("%d readings of %d lines were written for %d calls, want no more than one for each", written, lines, writes.calls)
			}
			t.Logf("%d restarts, %d lines, %d calls; the count was written %d times with the account and %d times alone", restarts, lines, writes.calls, writes.withAccount, writes.alone)
		})
	}
}

// cutOff passes on the first left changes and loses the rest, as a server that
// is stopped does.
type cutOff struct {
	tracker.Recorder
	left *int
}

func (c cutOff) passes() bool {
	*c.left--
	return *c.left >= 0
}

func (c cutOff) SessionChanged(s domain.Session) {
	if c.passes() {
		c.Recorder.SessionChanged(s)
	}
}

func (c cutOff) AccountChanged(a domain.Account, counted *tracker.ValueBase) {
	if c.passes() {
		c.Recorder.AccountChanged(a, counted)
	}
}

func (c cutOff) LimitSampled(dir domain.ConfigDir, l domain.Limits) {
	if c.passes() {
		c.Recorder.LimitSampled(dir, l)
	}
}

func (c cutOff) UsageRecorded(dir domain.ConfigDir, r domain.APIRequest, counted *tracker.ValueBase) {
	if c.passes() {
		c.Recorder.UsageRecorded(dir, r, counted)
	}
}

func (c cutOff) ValueBaseSet(dir domain.ConfigDir, base tracker.ValueBase) {
	if c.passes() {
		c.Recorder.ValueBaseSet(dir, base)
	}
}

func (c cutOff) ProcessReported(r tracker.ProcessReport) {
	if c.passes() {
		c.Recorder.ProcessReported(r)
	}
}

// The window starts over after 45% and keeps its reset time. Wherever the
// history breaks off, no count from before that is shown beside a reading from
// after it, or measured by one.
func TestTracker_ValuePerPctAfterAStopAtEachChange(t *testing.T) {
	play := func(c *clocktest.Clock, tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(-600), Dir: dirA, Session: s1, PID: 4242, Name: "SessionStart"})
		call(c, tr, -500, 1)
		read(c, tr, -490, 30)
		for i := range 15 {
			call(c, tr, -400+i*20, usdPerPct)
			read(c, tr, -399+i*20, 31+float64(i))
		}
		call(c, tr, -50, 0)
		read(c, tr, -40, 2)
	}
	stops := 0
	for ; ; stops++ {
		s, _ := openStore(t)
		rec, _ := newRecorder(t, s)
		clock := clocktest.New(time.Time{})
		left := stops
		first := newCreditsTracker(t, clock, nil, 30, cutOff{rec, &left})
		signIn(clock, first, -600)
		play(clock, first)
		closeRecorder(t, rec)
		if left > 0 {
			break
		}

		clock.Set(restartAt)
		tr, _ := restartedFrom(t, s, clock, everyChange)
		tr.SetAccount(domain.Account{Dir: dirA, Auth: domain.AuthSubscription})
		for _, a := range tr.Snapshot().Accounts {
			if a.SevenDay != nil && a.SevenDay.UsedPct == 2 && a.ValuePerPct != nil {
				t.Errorf("stopped after change %d: %s beside a window at 2%%, want none", stops, describe(a.ValuePerPct))
			}
		}
		for i := range 40 {
			call(clock, tr, 100+i*20, usdPerPct)
			read(clock, tr, 101+i*20, 3+float64(i))
			if v := currentValue(tr); !isNearTheCost(v) {
				t.Fatalf("stopped after change %d, at %d%%: %s, want about $%v", stops, 3+i, describe(v), usdPerPct)
			}
		}
		if currentValue(tr) == nil {
			t.Errorf("stopped after change %d: no value at 42%%", stops)
		}
	}
	if stops < 60 {
		t.Errorf("the history was broken off at %d changes, want one for each reading and call", stops)
	}
}

// Once a count's week has reset, the calls that follow leave its row alone, so
// a prune is not undone.
func TestTracker_ValuePerPctStaysPrunedAfterItsWeek(t *testing.T) {
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	clock := clocktest.New(time.Time{})
	tr := newCreditsTracker(t, clock, nil, 7, rec)
	signIn(clock, tr, 0)
	call(clock, tr, 5, 1)
	read(clock, tr, 10, 30)
	call(clock, tr, 4*days, 1)
	closeRecorder(t, rec)
	if got := load(t, s, at(0)).ValueBases; len(got) != 1 {
		t.Fatalf("value bases %+v before the week has reset, want one", got)
	}
	must(t, s.Prune(t.Context(), at(7*days)))

	rec, _ = newRecorder(t, s)
	tr.RecordTo(rec)
	call(clock, tr, 14*days, 1)
	closeRecorder(t, rec)

	if got := load(t, s, at(0)).ValueBases; len(got) != 0 {
		t.Errorf("value bases %+v after the prune and one more call, want none", got)
	}
}
