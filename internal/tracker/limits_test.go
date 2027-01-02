package tracker_test

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// pctOf is a shown window's usage, or -1 when none is shown.
func pctOf(w *tracker.WindowView) float64 {
	if w == nil {
		return -1
	}
	return w.UsedPct
}

// heldPct is a window's usage, or -1 when there is no window.
func heldPct(w *domain.Window) float64 {
	if w == nil {
		return -1
	}
	return w.UsedPct
}

// sampledAt returns the limits sampled at at, and whether any were.
func sampledAt(h *harness, at time.Time) (domain.Limits, bool) {
	_, _, samples, _ := h.rec.recorded()
	for _, s := range samples {
		if s.limits.ObservedAt.Equal(at) {
			return s.limits, true
		}
	}
	return domain.Limits{}, false
}

// Each session's status line carries the rate limits of that session's own
// last response, so one that sits idle goes on reporting an older reading
// while a busy one reports the current one. Within one window, told by its
// reset time, usage never goes down.
func TestTracker_AReadingIsJudgedAgainstTheWindowHeld(t *testing.T) {
	later, earlier := weekResets.Add(7*24*time.Hour), weekResets.Add(-24*time.Hour)
	for name, tc := range map[string]struct {
		held, reading *domain.Window
		want          *domain.Window
		taken         bool // the reading replaced the window, or confirmed it
		sampled       bool
	}{
		"the same window, lower: older news": {
			held: window(100, weekResets), reading: window(97, weekResets), want: window(100, weekResets),
		},
		"the same window, as high: observed afresh": {
			held: window(100, weekResets), reading: window(100, weekResets), want: window(100, weekResets), taken: true,
		},
		"the same window, higher": {
			held: window(97, weekResets), reading: window(100, weekResets), want: window(100, weekResets), taken: true, sampled: true,
		},
		"a later reset: a new window": {
			held: window(100, weekResets), reading: window(3, later), want: window(3, later), taken: true, sampled: true,
		},
		"an earlier reset: a window gone by": {
			held: window(3, weekResets), reading: window(100, earlier), want: window(3, weekResets),
		},
		"no reset known, lower: older news while the window lasts": {
			held: window(100, time.Time{}), reading: window(97, time.Time{}), want: window(100, time.Time{}),
		},
		"no reset known, higher": {
			held: window(97, time.Time{}), reading: window(100, time.Time{}), want: window(100, time.Time{}), taken: true, sampled: true,
		},
		"one reset known, lower: older news while the window lasts": {
			held: window(100, weekResets), reading: window(97, time.Time{}), want: window(100, weekResets),
		},
		"the held window has reset: any reading": {
			held: window(100, at(20)), reading: window(5, time.Time{}), want: window(5, time.Time{}), taken: true, sampled: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Apply(withWindows(statusLine(0, s1), nil, tc.held))
			h.clock.Set(at(30))

			h.tr.Apply(withWindows(statusLine(30, s2), nil, tc.reading))

			got := h.account(dirA).SevenDay
			if got == nil || got.UsedPct != tc.want.UsedPct || !time.Time(got.ResetsAt).Equal(tc.want.ResetsAt) {
				t.Errorf("weekly window %+v, want %v%% resetting at %v", got, tc.want.UsedPct, tc.want.ResetsAt)
			}
			wantObserved := at(0)
			if tc.taken {
				wantObserved = at(30)
			}
			if got != nil && !time.Time(got.ObservedAt).Equal(wantObserved) {
				t.Errorf("observed at %v, want %v", time.Time(got.ObservedAt), wantObserved)
			}
			if _, sampled := sampledAt(h, at(30)); sampled != tc.sampled {
				t.Errorf("sampled the reading: %v, want %v: only a reading taken is kept", sampled, tc.sampled)
			}
		})
	}
}

// Claude Code drops a window from the line once it resets. A session that has
// not had a window yet leaves it out too, so a window whose reset is still to
// come stays. Whether it goes does not hang on the line's other window, here
// older news.
func TestTracker_AWindowALineLeavesOut(t *testing.T) {
	for name, tc := range map[string]struct {
		fiveHour *domain.Window
		kept     bool
	}{
		"its reset still to come: kept": {fiveHour: window(40, at(3*3600)), kept: true},
		"its reset passed: gone":        {fiveHour: window(40, at(20))},
		"its reset unknown: gone":       {fiveHour: window(40, time.Time{})},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Apply(withWindows(statusLine(0, s1), tc.fiveHour, window(50, weekResets)))

			h.tr.Apply(withWindows(statusLine(30, s2), nil, window(45, weekResets)))

			_, accounts, _, _ := h.rec.recorded()
			held := accounts[len(accounts)-1].Limits.FiveHour
			if kept := held != nil; kept != tc.kept {
				t.Errorf("five-hour window held %+v, want kept: %v", held, tc.kept)
			}
		})
	}
}

// A line can be news of one window and older news of the other: it is
// observed all the same, and only the window it changed is reported.
func TestTracker_OneWindowTakenTheOtherOlderNews(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	fiveHourResets := at(3 * 3600)
	h.tr.Apply(withWindows(statusLine(0, s1), window(30, fiveHourResets), window(100, weekResets)))

	h.tr.Apply(withWindows(statusLine(30, s2), window(35, fiveHourResets), window(97, weekResets)))

	a := h.account(dirA)
	if pctOf(a.FiveHour) != 35 || pctOf(a.SevenDay) != 100 {
		t.Errorf("five-hour %+v and weekly %+v, want 35%% and the 100%% held", a.FiveHour, a.SevenDay)
	}
	if !time.Time(a.SevenDay.ObservedAt).Equal(at(30)) {
		t.Errorf("observed at %v, want %v: the line was news of the five-hour window", time.Time(a.SevenDay.ObservedAt), at(30))
	}
	_, accounts, _, _ := h.rec.recorded()
	if last := accounts[len(accounts)-1].Limits; heldPct(last.FiveHour) != 35 || heldPct(last.SevenDay) != 100 {
		t.Errorf("account recorded with five-hour %+v and weekly %+v, want 35%% and 100%%", last.FiveHour, last.SevenDay)
	}
	if sampled, ok := sampledAt(h, at(30)); !ok || heldPct(sampled.FiveHour) != 35 || sampled.SevenDay != nil {
		t.Errorf("sampled %+v, want the five-hour window alone", sampled)
	}
}

// Without the reset time, a lower reading can be told from an older one only by
// age. Taking the same reading again does not make it any younger.
func TestTracker_WithoutAResetTimeALowerReadingWaitsOutTheWindow(t *testing.T) {
	for name, tc := range map[string]struct {
		length   time.Duration
		withLine func(st domain.Status, w *domain.Window) domain.Status
		shown    func(tracker.AccountView) *tracker.WindowView
	}{
		"five-hour": {
			length:   5 * time.Hour,
			withLine: func(st domain.Status, w *domain.Window) domain.Status { return withWindows(st, w, nil) },
			shown:    func(a tracker.AccountView) *tracker.WindowView { return a.FiveHour },
		},
		"seven-day": {
			length:   7 * 24 * time.Hour,
			withLine: func(st domain.Status, w *domain.Window) domain.Status { return withWindows(st, nil, w) },
			shown:    func(a tracker.AccountView) *tracker.WindowView { return a.SevenDay },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			length := int(tc.length / time.Second)
			apply := func(sec int, id domain.SessionID, pct float64) {
				h.clock.Set(at(sec))
				h.tr.Apply(tc.withLine(statusLine(sec, id), window(pct, time.Time{})))
			}
			apply(0, s1, 100)
			apply(length-60, s1, 100)

			apply(length, s2, 20)
			if got := tc.shown(h.account(dirA)); pctOf(got) != 100 {
				t.Fatalf("window %+v a window's length after the reading held was first taken, want the 100%% held", got)
			}
			apply(length+1, s2, 20)
			if got := tc.shown(h.account(dirA)); pctOf(got) != 20 {
				t.Errorf("window %+v past a window's length, want the 20%% reading", got)
			}
		})
	}
}

// Without a reset time to tell windows apart, a reading as high as the one
// held is news of it: the window is observed afresh, and learns the reset
// time the reading brings.
func TestTracker_WithoutAResetTimeAnEqualReadingIsNews(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Apply(withWindows(statusLine(0, s1), nil, window(50, time.Time{})))

	h.tr.Apply(withWindows(statusLine(10, s2), nil, window(50, time.Time{})))
	if got := h.account(dirA).SevenDay; got == nil || !time.Time(got.ObservedAt).Equal(at(10)) {
		t.Errorf("weekly window %+v, want the 50%% observed afresh at +10s", got)
	}

	h.tr.Apply(withWindows(statusLine(20, s2), nil, window(50, weekResets)))
	if got := h.account(dirA).SevenDay; got == nil || !time.Time(got.ResetsAt).Equal(weekResets) {
		t.Errorf("weekly window %+v, want it to reset at %v, as the reading at +20s says", got, weekResets)
	}
}

// A restored window's reading dates from when it was observed, so a restart
// takes no older reading for news.
func TestTracker_ARestoredWindowIsJudgedAsOfItsObservation(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Restore(tracker.Restored{Accounts: []domain.Account{{
		Dir:    dirA,
		Limits: domain.Limits{SevenDay: window(100, time.Time{}), ObservedAt: at(-60)},
	}}})

	h.tr.Apply(withWindows(statusLine(0, s2), nil, window(97, time.Time{})))

	if got := h.account(dirA).SevenDay; pctOf(got) != 100 {
		t.Errorf("weekly window %+v, want the 100%% observed a minute before", got)
	}
}

// Only the readings taken are recorded, so the spans a restart rebuilds from
// the samples are those the tracker held.
func TestTracker_RecordsOnlyTheReadingsItTakes(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	for sec := 0; sec < 300; sec += 5 {
		h.clock.Set(at(sec))
		h.tr.Apply(withWindows(statusLine(sec, s1), nil, window(100, weekResets)))
		h.tr.Apply(withWindows(statusLine(sec+2, s2), nil, window(97, weekResets)))
	}

	samples := recordedWeeklySamples(h)
	spans := domain.OnCreditsSpans(domain.WindowSamples{SevenDay: samples}, at(300))
	if len(spans) != 1 || !spans[0].From.Equal(at(0)) || !spans[0].To.IsZero() {
		t.Errorf("%d spans of the %d samples recorded, the first %v, want one open since %v", len(spans), len(samples), spans[:min(len(spans), 2)], at(0))
	}
}

// recordedWeeklySamples returns the weekly window's samples the tracker
// recorded, which are what a restart rebuilds its spans from.
func recordedWeeklySamples(h *harness) []domain.Sample {
	_, _, recorded, _ := h.rec.recorded()
	var samples []domain.Sample
	for _, r := range recorded {
		if w := r.limits.SevenDay; w != nil {
			samples = append(samples, domain.Sample{At: r.limits.ObservedAt, UsedPct: w.UsedPct, ResetsAt: w.ResetsAt})
		}
	}
	return samples
}

// withAPITime is st with the session's API time at ms.
func withAPITime(st domain.Status, ms int64) domain.Status {
	st.APIDurationMS = ms
	return st
}

// weeklyFrom is a status line of id at sec that reports the weekly window at
// pct, resetting at weekResets.
func weeklyFrom(sec int, id domain.SessionID, pct float64) domain.Status {
	return withWindows(statusLine(sec, id), nil, window(pct, weekResets))
}

// shownWeekly applies st and returns the weekly usage shown after it.
func shownWeekly(h *harness, st domain.Status) float64 {
	h.t.Helper()
	h.clock.Set(st.At)
	h.tr.Apply(st)
	return pctOf(h.account(dirA).SevenDay)
}

// One account's weekly window as a working session and an idle one report it in
// turn, all with the same reset. The window shown never falls below the
// freshest reading.
func TestTracker_AlternatingSessionsShowTheFreshestReading(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	working, idle := s1, s2
	h.tr.RecordAPI(request(at(5), idle, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(6, idle, 72))

	for i, step := range []struct {
		id        domain.SessionID
		callSec   int // the working session's call before its line, 0 for none
		sec       int
		pct, want float64
	}{
		{working, 10, 11, 74, 74},
		{working, 20, 21, 75, 75},
		{idle, 0, 26, 72, 75},
		{idle, 0, 31, 72, 75},
		{working, 35, 36, 78, 78},
		{idle, 0, 41, 72, 78},
		{working, 45, 46, 80, 80},
	} {
		if step.callSec > 0 {
			h.tr.RecordAPI(request(at(step.callSec), step.id, "Opus 5.5", 0.1))
		}
		if got := shownWeekly(h, weeklyFrom(step.sec, step.id, step.pct)); got != step.want {
			t.Errorf("reading %d, %v%% from %s: shown %v%%, want %v%%", i+1, step.pct, step.id, got, step.want)
		}
	}
}

// A window that resets before its time, and keeps its reset time, goes from 95%
// to 0%. The busy session's next response reports the 0%, which is news however
// much lower it is, and the 95% an idle session goes on reporting from its
// older response is not, however much higher. Here the tracker knows how fresh
// each reading is from the sessions' calls alone.
func TestTracker_AResetThatKeepsItsResetTimeShowsFromTheNextResponse(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	busy, idle := s1, s2
	h.tr.RecordAPI(request(at(0), idle, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(1, idle, 95))
	h.tr.RecordAPI(request(at(10), busy, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(11, busy, 95))

	h.tr.RecordAPI(request(at(60), busy, "Opus 5.5", 0.1))
	if got := shownWeekly(h, weeklyFrom(61, busy, 0)); got != 0 {
		t.Errorf("shown %v%% after the busy session's response since the reset, want 0%%", got)
	}
	if got := shownWeekly(h, weeklyFrom(66, idle, 95)); got != 0 {
		t.Errorf("shown %v%% after the idle session's older reading, want the 0%% still", got)
	}
	if sampled, ok := sampledAt(h, at(61)); !ok || heldPct(sampled.SevenDay) != 0 {
		t.Errorf("sampled %+v at the busy session's reading, want 0%%", sampled)
	}
	if sampled, ok := sampledAt(h, at(66)); ok {
		t.Errorf("sampled %+v at the idle session's older reading, want nothing kept", sampled)
	}
}

// The same reset, with the tracker knowing how fresh each reading is from the
// sessions' API time alone: a line on which it has grown came with a response
// the session got since its last line.
func TestTracker_FreshnessFromTheStatusLinesAPITime(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	busy, idle := s1, s2
	shownWeekly(h, withAPITime(weeklyFrom(0, busy, 95), 1000))
	shownWeekly(h, withAPITime(weeklyFrom(1, idle, 95), 5000))
	shownWeekly(h, withAPITime(weeklyFrom(10, busy, 95), 1200))
	shownWeekly(h, withAPITime(weeklyFrom(12, idle, 95), 5100))

	if got := shownWeekly(h, withAPITime(weeklyFrom(60, busy, 0), 1500)); got != 0 {
		t.Errorf("shown %v%% once the busy session's API time grew past the reset, want 0%%", got)
	}
	if got := shownWeekly(h, withAPITime(weeklyFrom(61, idle, 95), 5100)); got != 0 {
		t.Errorf("shown %v%% after the idle session's line, its API time as it was, want the 0%% still", got)
	}
	if got := shownWeekly(h, withAPITime(weeklyFrom(65, busy, 0), 1500)); got != 0 {
		t.Errorf("shown %v%% when the busy session reports its reading again, want 0%%", got)
	}
}

// A call delivered after a later one, as batches of events can be, leaves the
// session as fresh as the later one made it.
func TestTracker_AnOlderCallDeliveredLateKeepsTheSessionFresh(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	busy, other := s1, s2
	h.tr.RecordAPI(request(at(10), busy, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(11, busy, 95))
	h.tr.RecordAPI(request(at(30), other, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(31, other, 95))

	h.tr.RecordAPI(request(at(60), busy, "Opus 5.5", 0.1))
	h.tr.RecordAPI(request(at(5), busy, "Opus 5.5", 0.1))

	if got := shownWeekly(h, weeklyFrom(61, busy, 0)); got != 0 {
		t.Errorf("shown %v%%, want the 0%% of the busy session's response at %v", got, at(60))
	}
}

// A line of a session older than its last, delivered late, says nothing of
// its responses: the next line's API time is judged against the newest line's.
func TestTracker_ALateLineDoesNotMakeTheNextOneFresh(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	late, other := s1, s2
	shownWeekly(h, withAPITime(weeklyFrom(0, late, 95), 1000))
	shownWeekly(h, withAPITime(weeklyFrom(10, late, 95), 1200))
	h.tr.RecordAPI(request(at(12), other, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(13, other, 96))

	h.tr.Apply(withAPITime(weeklyFrom(9, late, 95), 1100))

	if got := shownWeekly(h, withAPITime(weeklyFrom(15, late, 95), 1200)); got != 96 {
		t.Errorf("shown %v%%, want the 96%% of the fresher session: the late line's API time had not grown since", got)
	}
}

// A process takes its readings in the order it heard them, so its line is
// never dated before the response it last heard from. Its API time grows by
// more than the time between its lines when its calls run side by side, as
// two subagents' half-minute calls do here, and the growth alone would date
// the line before the response its last line came with.
func TestTracker_ALineIsNeverDatedBeforeItsProcesssLastResponse(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.RecordAPI(request(at(100), s1, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(101, s1, 97), 10_000))

	if got := shownWeekly(h, withAPITime(weeklyFrom(130, s1, 98), 70_000)); got != 98 {
		t.Errorf("shown %v%%, want the 98%% the process heard after its 97%%", got)
	}
}

// A process makes three 20-second calls back to back, from 65 s, and its line
// at 126 s counts them all: its API time grew by a minute, which dates the line
// at 66 s. A reset before its time, which kept the reset time, came at 99 s,
// after another session's line dated 98 s held 100%, so only the last call,
// begun at 105 s, heard it, and the line reports that call's 0%. The calls'
// records show the reset: at that very line when they come before it, and
// otherwise at the next, even one whose own growth, from subagents' calls side
// by side, dates it before the other session's reading.
func TestTracker_AResetTheLastOfSeveralCallsHeardShowsOnceTheirRecordsCome(t *testing.T) {
	records := func(h *harness) {
		for _, end := range []int{85, 105, 125} {
			r := request(at(end), s1, "Opus 5.5", 0.1)
			r.DurationMS = 20_000
			h.tr.RecordAPI(r)
		}
	}
	for name, play := range map[string]func(h *harness) float64{
		"the records come before the line": func(h *harness) float64 {
			records(h)
			return shownWeekly(h, withAPITime(weeklyFrom(126, s1, 0), 65_000))
		},
		"the records come after it": func(h *harness) float64 {
			shownWeekly(h, withAPITime(weeklyFrom(126, s1, 0), 65_000))
			records(h)
			// Three subagents' half-minute calls, side by side from 127 s,
			// whose records are still to come.
			return shownWeekly(h, withAPITime(weeklyFrom(158, s1, 0), 155_000))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			shownWeekly(h, withAPITime(weeklyFrom(10, s2, 100), 1_000))
			shownWeekly(h, withAPITime(weeklyFrom(40, s1, 100), 5_000))
			shownWeekly(h, withAPITime(weeklyFrom(100, s2, 100), 3_000))

			if got := play(h); got != 0 {
				t.Errorf("shown %v%%, want the 0%% the last call heard at 105 s, after the 100%% dated 98 s", got)
			}
		})
	}
}

// A garbled count can put a response's start further back than a duration
// reaches, or after the call that brought it. Dated ahead of the line or call
// that brought it, the response would make its process's readings the freshest
// from then on.
func TestTracker_AGarbledCountDatesNoResponseAhead(t *testing.T) {
	for name, garbled := range map[string]func(h *harness){
		"a line's API time grown past what a duration holds": func(h *harness) {
			shownWeekly(h, withAPITime(weeklyFrom(20, s1, 97), 1000))
			shownWeekly(h, withAPITime(weeklyFrom(30, s1, 97), math.MaxInt64))
		},
		"a line's API time grown from below zero past what an int64 holds": func(h *harness) {
			shownWeekly(h, withAPITime(weeklyFrom(20, s1, 97), -1))
			shownWeekly(h, withAPITime(weeklyFrom(30, s1, 97), math.MaxInt64))
		},
		"a call that took longer than a duration holds": func(h *harness) {
			r := request(at(25), s1, "Opus 5.5", 0.1)
			r.DurationMS = math.MaxInt64
			h.tr.RecordAPI(r)
			shownWeekly(h, weeklyFrom(30, s1, 97))
		},
		"a call that took less than no time": func(h *harness) {
			r := request(at(5), s1, "Opus 5.5", 0.1)
			r.DurationMS = -60_000
			h.tr.RecordAPI(r)
			shownWeekly(h, weeklyFrom(30, s1, 97))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.RecordAPI(request(at(10), s2, "Opus 5.5", 0.1))
			shownWeekly(h, weeklyFrom(11, s2, 100))

			garbled(h)

			if got := pctOf(h.account(dirA).SevenDay); got != 100 {
				t.Errorf("shown %v%%, want the 100%% heard at 10 s: the garbled reading is no fresher", got)
			}
		})
	}
}

// A line's API time that grows from below zero by less than an int64 holds
// grew by just that much: it dates the line a second before it here, after
// the reading heard at 10 s, and not as long ago as a duration reaches.
func TestTracker_AnAPITimeGrownFromBelowZeroDatesTheLineByItsGrowth(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.RecordAPI(request(at(10), s2, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(11, s2, 100))
	shownWeekly(h, withAPITime(weeklyFrom(20, s1, 97), -1))

	if got := shownWeekly(h, withAPITime(weeklyFrom(30, s1, 97), 1000)); got != 97 {
		t.Errorf("shown %v%%, want the 97%% heard about 29 s, after the 100%% heard at 10 s", got)
	}
}

// What a session reports that the tracker has seen no response from is older
// than any reading whose response the tracker knows (see compareFreshness).
func TestTracker_AReadingOfUnknownFreshnessIsOlderNews(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	busy, idle := s1, s2
	h.tr.RecordAPI(request(at(10), busy, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(11, busy, 95))
	shownWeekly(h, withAPITime(weeklyFrom(12, idle, 95), 4000))

	h.tr.RecordAPI(request(at(60), busy, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(61, busy, 0))
	if got := shownWeekly(h, withAPITime(weeklyFrom(66, idle, 95), 4000)); got != 0 {
		t.Errorf("shown %v%% after a session the tracker knows no response of reported 95%%, want the 0%% still", got)
	}
}

// Freshness is judged against a window that still stands: once the one held
// has reset, a session's reading of the window begun since is news, however
// little the tracker knows of its responses.
func TestTracker_OnceTheWindowHeldHasResetAnyReadingIsNews(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	resets := at(100)
	h.tr.RecordAPI(request(at(10), s1, "Opus 5.5", 0.1))
	h.clock.Set(at(11))
	h.tr.Apply(withWindows(statusLine(11, s1), nil, window(95, resets)))

	h.clock.Set(at(120))
	h.tr.Apply(withWindows(statusLine(120, s3), nil, window(3, resets.Add(7*24*time.Hour))))

	if got := h.account(dirA).SevenDay; got == nil || got.UsedPct != 3 {
		t.Errorf("weekly window %+v, want the 3%% of the window begun at the reset", got)
	}
}

// With a history that knows of no responses, the tracker judges every reading by
// its window until a session's next response, which a reset that kept its reset
// time then shows from.
func TestTracker_AfterARestartFreshnessIsUnknownUntilTheNextResponse(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Restore(tracker.Restored{
		Accounts: []domain.Account{{Dir: dirA, Limits: domain.Limits{SevenDay: window(95, weekResets), ObservedAt: at(-60)}}},
		Sessions: []domain.Session{restoredSession(s1, domain.StateIdle, at(-60))},
	})

	if got := shownWeekly(h, withAPITime(weeklyFrom(0, s1, 0), 3000)); got != 95 {
		t.Errorf("shown %v%% from the first line after the restart, want the 95%% held: the line's freshness is unknown", got)
	}
	if got := shownWeekly(h, withAPITime(weeklyFrom(5, s1, 0), 3000)); got != 95 {
		t.Errorf("shown %v%% from a line with the same API time, want the 95%% held", got)
	}
	if got := shownWeekly(h, withAPITime(weeklyFrom(10, s1, 0), 3400)); got != 0 {
		t.Errorf("shown %v%% once the session's API time grew, want 0%%", got)
	}
}

// processLine is a status line at sec of the process pid of id, which has spent
// apiSec on API calls and reports the week at pct.
func processLine(sec int, id domain.SessionID, pid, apiSec int, pct float64) domain.Status {
	st := withAPITime(weeklyFrom(sec, id, pct), int64(apiSec)*1000)
	st.PID = pid
	return st
}

// keptBefore is what a store kept of an account whose week is at pct as of a
// response at freshSec, and of the processes of s1, s2 and s3.
func keptBefore(pct float64, freshSec int, processes ...tracker.ProcessReport) tracker.Restored {
	kept := tracker.Restored{
		Accounts: []domain.Account{{
			Dir: dirA, Limits: domain.Limits{SevenDay: window(pct, weekResets), ObservedAt: at(-10)}, FreshAs: domain.WindowTimes{SevenDay: at(freshSec)},
		}},
		Processes: processes,
	}
	for _, id := range []domain.SessionID{s1, s2, s3} {
		kept.Sessions = append(kept.Sessions, restoredSession(id, domain.StateIdle, at(-60)))
	}
	return kept
}

func saidBefore(id domain.SessionID, pid, apiSec, respondedSec int, pct float64) tracker.ProcessReport {
	return tracker.ProcessReport{Session: id, PID: pid, APIDurationMS: int64(apiSec) * 1000, RespondedAt: at(respondedSec), SevenDay: window(pct, weekResets)}
}

// Nothing tells whether a process had a response while no server ran, and so
// neither which of the two readings is the older. The one that stays is not to
// give way to one from before, after the next restart either.
func TestTracker_AReadingThatMayBeFromWhileNoServerRanGivesWayToNoneFromBefore(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.clock.Set(at(5))
	h.tr.Restore(keptBefore(5, -50, saidBefore(s2, 22, 10, -40, 5)))

	if got := shownWeekly(h, processLine(10, s1, 11, 60, 100)); got != 100 {
		t.Fatalf("shown %v%%, want the 100%% of a process that may have had a response", got)
	}
	if got := shownWeekly(h, processLine(15, s2, 22, 10, 5)); got != 100 {
		t.Errorf("shown %v%% once one that had none says its 5%% again, want the 100%% still", got)
	}
	_, accounts, _, _ := h.rec.recorded()
	if got := accounts[len(accounts)-1].FreshAs.SevenDay; !got.Equal(at(5)) {
		t.Errorf("recorded the week as of a response at %s, want %s, by when the server was back", got, at(5))
	}
	if got := shownWeekly(h, processLine(30, s2, 22, 14, 7)); got != 7 {
		t.Errorf("shown %v%% after the next response, want its 7%%", got)
	}
}

// A request that is refused at the limit brings the limits and no API time. The
// session s2 has the newest response, at 63%.
func TestTracker_ALineWithOtherLimitsTellsOfAResponse(t *testing.T) {
	leftOut := func(st domain.Status) domain.Status {
		st.Limits.FiveHour = nil
		return st
	}
	withFiveHour := func(st domain.Status) domain.Status {
		st.Limits.FiveHour = window(20, at(3*hour))
		return st
	}
	unlimited := processLine(40, s3, 33, 0, 0)
	unlimited.Limits = domain.Limits{}
	for name, tc := range map[string]struct {
		lines []domain.Status
		want  float64
	}{
		"refused at the limit":            {[]domain.Status{processLine(60, s1, 11, 2, 100)}, 100},
		"and the other one says its 63%":  {[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(70, s2, 22, 2, 63)}, 100},
		"refused twice":                   {[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(65, s1, 11, 2, 100)}, 100},
		"the first request of a session":  {[]domain.Status{unlimited, processLine(60, s3, 33, 0, 100)}, 100},
		"refused beside calls that ended": {[]domain.Status{processLine(60, s1, 11, 52, 100)}, 100},
		"a lower number, from then or before the 63%": {
			[]domain.Status{processLine(60, s1, 11, 2, 5)}, 63,
		},
		"a lower number, from after the 63%": {
			[]domain.Status{processLine(50, s1, 11, 2, 62), processLine(60, s1, 11, 2, 5)}, 5,
		},
		"a lower number, by calls that began before the 63%": {
			[]domain.Status{processLine(50, s1, 11, 2, 62), processLine(60, s1, 11, 52, 5)}, 63,
		},
		"a higher one, by calls that began before the 63%": {
			[]domain.Status{processLine(60, s1, 11, 52, 64)}, 63,
		},
		"the other one is cleared after that": {
			[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(70, s2, 22, 5, 5)}, 5,
		},
		"the other one is cleared, by a call that began before that": {
			[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(62, s2, 22, 9, 5)}, 100,
		},
		"and by the next one": {
			[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(62, s2, 22, 9, 5), processLine(70, s2, 22, 12, 5)}, 5,
		},
		"both are refused, and then it is cleared": {
			[]domain.Status{processLine(60, s1, 11, 2, 100), processLine(70, s2, 22, 2, 100), processLine(80, s1, 11, 5, 5)}, 5,
		},
		"a window that has reset is left out": {
			[]domain.Status{
				withFiveHour(processLine(40, s1, 11, 9, 64)), processLine(50, s2, 22, 5, 5), leftOut(processLine(60, s1, 11, 9, 64)),
			}, 5,
		},
		"an old line of it comes late": {
			[]domain.Status{processLine(50, s1, 11, 2, 62), processLine(5, s1, 11, 1, 61), processLine(60, s1, 11, 2, 62)}, 63,
		},
		"its lines come in the wrong order": {
			[]domain.Status{
				processLine(42, s1, 11, 5, 65), processLine(41, s1, 11, 2, 62), processLine(50, s2, 22, 5, 5), processLine(60, s1, 11, 5, 65),
			}, 5,
		},
	} {
		for _, which := range []domain.LimitWindow{domain.SevenDayWindow, domain.FiveHourWindow} {
			t.Run(name+", "+string(which), func(t *testing.T) {
				h := newHarness(t, tracker.Config{})
				shown := func(lines ...domain.Status) float64 {
					for _, line := range lines {
						if which == domain.FiveHourWindow {
							line.Limits.FiveHour, line.Limits.SevenDay = line.Limits.SevenDay, line.Limits.FiveHour
						}
						h.applied(line)
					}
					if which == domain.FiveHourWindow {
						return pctOf(h.account(dirA).FiveHour)
					}
					return pctOf(h.account(dirA).SevenDay)
				}
				if got := shown(processLine(0, s1, 11, 1, 60), processLine(10, s1, 11, 2, 62), processLine(20, s2, 22, 1, 60), processLine(30, s2, 22, 2, 63)); got != 63 {
					t.Fatalf("shown %v%%, want the 63%% of the newest response", got)
				}

				if got := shown(tc.lines...); got != tc.want {
					t.Errorf("shown %v%%, want %v%%", got, tc.want)
				}
			})
		}
	}
}

// s1 reached the limit of the week before by a call that began at 18 s, and s2
// heard of the new week at 28 s. Another process can end the session in between.
func TestTracker_ALimitReachedBeforeTheLastLineIsNoNewerThanThat(t *testing.T) {
	said := func(sec, apiSec int, pct float64) domain.Status {
		st := processLine(sec, s1, 11, apiSec, pct)
		st.Limits.SevenDay.ResetsAt = weekResets.Add(-hour * time.Second)
		return st
	}
	for name, between := range map[string][]domain.Event{"": nil, "the session ended": {hook(55, s1, "SessionEnd")}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.applied(said(0, 1, 60), said(10, 2, 62), processLine(20, s2, 22, 1, 1), processLine(30, s2, 22, 3, 2), said(50, 2, 62))
			for _, e := range between {
				h.clock.Set(at(55))
				h.tr.Apply(e)
			}

			h.applied(said(60, 44, 100))

			if got := pctOf(h.account(dirA).SevenDay); got != 2 {
				t.Errorf("shown %v%%, want the 2%% of the new week", got)
			}
		})
	}
}

// The process was idle as the server was back, and another one has had a response
// since.
func TestTracker_ARefusalAsAProcessIsFirstHeardAfterARestart(t *testing.T) {
	for name, apiSec := range map[string]int{"with no call since": 10, "after a call": 20} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Restore(keptBefore(62, -50, saidBefore(s1, 11, 10, -50, 62), saidBefore(s2, 22, 10, -60, 60)))
			shownWeekly(h, processLine(5, s2, 22, 10, 60))
			if got := shownWeekly(h, processLine(20, s2, 22, 12, 63)); got != 63 {
				t.Fatalf("shown %v%%, want the 63%% of the newest response", got)
			}

			if got := shownWeekly(h, processLine(60, s1, 11, apiSec, 100)); got != 100 {
				t.Errorf("shown %v%% once the other one is refused, want 100%%", got)
			}
		})
	}
}

// A limit that holds steady is sampled all the same, as each line of the process
// that it is from observes it afresh.
func TestTracker_TheProcessBehindAReadingGoesOnObservingItAfterARestart(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Restore(keptBefore(5, -50, saidBefore(s1, 11, 60, -50, 5), saidBefore(s2, 22, 60, -90, 5)))

	for _, tc := range []struct {
		line domain.Status
		want int
	}{{processLine(10, s1, 11, 60, 5), 10}, {processLine(20, s2, 22, 60, 5), 10}} {
		shownWeekly(h, tc.line)
		if got := time.Time(h.account(dirA).SevenDay.ObservedAt); !got.Equal(at(tc.want)) {
			t.Errorf("after the line of the process %d the week was observed at %s, want %s", tc.line.PID, got, at(tc.want))
		}
	}
}

// Of a request that is refused at the limit, the API time may not tell.
func TestTracker_AnotherReadingWithTheSameAPITimeCountsAfterARestart(t *testing.T) {
	for name, want := range map[string][2]float64{"the 5-hour limit": {100, 40}, "the week": {40, 100}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			fiveHour := window(40, at(3*hour))
			kept := keptBefore(40, -50, tracker.ProcessReport{
				Session: s1, PID: 11, APIDurationMS: 60_000, RespondedAt: at(-90), FiveHour: fiveHour, SevenDay: window(40, weekResets),
			})
			kept.Accounts[0].Limits.FiveHour, kept.Accounts[0].FreshAs.FiveHour = fiveHour, at(-50)
			h.tr.Restore(kept)

			h.tr.Apply(onProcess(withAPITime(withWindows(statusLine(0, s1), window(want[0], at(3*hour)), window(want[1], weekResets)), 60_000), 11))

			if a := h.account(dirA); pctOf(a.FiveHour) != want[0] || pctOf(a.SevenDay) != want[1] {
				t.Errorf("the 5-hour limit at %v%% and the week at %v%%, want %v", pctOf(a.FiveHour), pctOf(a.SevenDay), want)
			}
			_, accounts, _, _ := h.rec.recorded()
			if got, want := accounts[len(accounts)-1].FreshAs, (domain.WindowTimes{FiveHour: at(0), SevenDay: at(0)}); got != want {
				t.Errorf("recorded the limits as of responses at %v, want %v, by when the server was back", got, want)
			}
		})
	}
}

// The process's first line came before its call ended, so the growth dates the
// response, but one before it can have gone unseen.
func TestTracker_ACallUnderWayAtARestartCountsAsTheWindowTells(t *testing.T) {
	for _, tc := range []struct{ said, want float64 }{{100, 100}, {60, 98}} {
		h := newHarness(t, tracker.Config{})
		h.tr.Restore(keptBefore(98, -20))
		shownWeekly(h, processLine(5, s1, 11, 10, 97))

		if got := shownWeekly(h, processLine(60, s1, 11, 110, tc.said)); got != tc.want {
			t.Errorf("shown %v%% after a call since %s said %v%%, want %v%%", got, at(-40), tc.said, tc.want)
		}
	}
}

// A reading that may be from while no server ran can also be as old as the
// process's last known response. What is older than that one is old all the same.
func TestTracker_AReadingTakenInDoubtIsNoOlderThanTheOneBefore(t *testing.T) {
	old := saidBefore(s3, 33, 60, -50, 100)
	for name, tc := range map[string]struct {
		kept  tracker.Restored
		lines []domain.Status
		want  float64
	}{
		"the one before is from a known response": {
			keptBefore(5, -20, old), []domain.Status{processLine(5, s1, 11, 10, 7)}, 7,
		},
		"it is from a call under way at the restart": {
			keptBefore(98, -60, old), []domain.Status{processLine(5, s1, 11, 10, 98.5), processLine(60, s1, 11, 110, 99)}, 99,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Restore(tc.kept)
			for _, line := range tc.lines {
				shownWeekly(h, line)
			}

			if got := shownWeekly(h, processLine(70, s3, 33, 60, 100)); got != tc.want {
				t.Errorf("shown %v%% once a process says again what it heard at %s, want %v%%", got, at(-50), tc.want)
			}
		})
	}
}

// Claude Code leaves a window out once it has reset.
func TestTracker_AProcessThatLeavesAWindowOutCanSayTheSameAgain(t *testing.T) {
	fiveHour, sevenDay := window(100, at(3*hour)), window(100, weekResets)
	for name, tc := range map[string]struct {
		line    domain.Limits
		freshAs domain.WindowTimes
		shown   func(tracker.AccountView) *tracker.WindowView
	}{
		"the week": {
			domain.Limits{FiveHour: fiveHour},
			domain.WindowTimes{FiveHour: at(-50), SevenDay: at(-90)},
			func(a tracker.AccountView) *tracker.WindowView { return a.FiveHour },
		},
		"the 5-hour one": {
			domain.Limits{SevenDay: sevenDay},
			domain.WindowTimes{FiveHour: at(-90), SevenDay: at(-50)},
			func(a tracker.AccountView) *tracker.WindowView { return a.SevenDay },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			kept := keptBefore(5, 0, tracker.ProcessReport{
				Session: s1, PID: 11, APIDurationMS: 60_000, RespondedAt: at(-70), FiveHour: fiveHour, SevenDay: sevenDay,
			})
			kept.Accounts[0].Limits.FiveHour, kept.Accounts[0].FreshAs = window(5, at(3*hour)), tc.freshAs
			h.tr.Restore(kept)

			h.tr.Apply(onProcess(withAPITime(withWindows(statusLine(0, s1), tc.line.FiveHour, tc.line.SevenDay), 60_000), 11))

			if got := pctOf(tc.shown(h.account(dirA))); got != 5 {
				t.Errorf("the other limit is at %v%%, want the 5%% of the newer response", got)
			}
		})
	}
}

func onProcess(st domain.Status, pid int) domain.Status {
	st.PID = pid
	return st
}

func TestTracker_RecordsWhatAProcessSaysOnceForEachChange(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	said := func(apiSec int, respondedAt time.Time, fiveHour, sevenDay float64) tracker.ProcessReport {
		return tracker.ProcessReport{
			Session: s1, PID: 11, APIDurationMS: int64(apiSec) * 1000, RespondedAt: respondedAt,
			FiveHour: window(fiveHour, at(3*hour)), SevenDay: window(sevenDay, weekResets),
		}
	}
	want := []tracker.ProcessReport{
		said(10, time.Time{}, 20, 40), said(14, at(196), 20, 40), said(14, at(300), 20, 41), said(14, at(500), 21, 41),
	}
	for i, r := range want {
		for _, sec := range []int{200 * i, 200*i + 100} {
			fiveHour, sevenDay := r.FiveHour.Clone(), r.SevenDay.Clone()
			h.tr.Apply(onProcess(withAPITime(withWindows(statusLine(sec, s1), fiveHour, sevenDay), r.APIDurationMS), 11))
			fiveHour.UsedPct, sevenDay.UsedPct = 0, 0 // the caller's own again
		}
	}

	if !reflect.DeepEqual(h.rec.processes, want) {
		t.Errorf("recorded\n got %+v\nwant %+v", h.rec.processes, want)
	}
}

// Only the readings taken are recorded, so the reset ends the stretch on
// credits for a restart too, and an idle session's older reading at the
// limit opens no new one.
func TestTracker_AResetThatKeepsItsResetTimeEndsTheStretchOnCredits(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	busy, idle := s1, s2
	h.tr.RecordAPI(request(at(0), idle, "Opus 5.5", 0))
	shownWeekly(h, weeklyFrom(1, idle, 100))
	h.tr.RecordAPI(request(at(10), busy, "Opus 5.5", 1))
	shownWeekly(h, weeklyFrom(11, busy, 100))
	h.tr.RecordAPI(request(at(60), busy, "Opus 5.5", 0))
	shownWeekly(h, weeklyFrom(61, busy, 0))
	shownWeekly(h, weeklyFrom(66, idle, 100))
	h.tr.RecordAPI(request(at(70), busy, "Opus 5.5", 2))
	h.clock.Set(at(80))

	want := tracker.CreditsView{BalanceUSD: 20, SpentUSD: 1, RemainingUSD: 19, Days: 30, Source: domain.CreditSourceEstimate}
	if got := h.account(dirA).Credits; got == nil || *got != want {
		t.Errorf("credits %+v, want %+v", got, want)
	}
	spans := domain.OnCreditsSpans(domain.WindowSamples{SevenDay: recordedWeeklySamples(h)}, at(80))
	if len(spans) != 1 || !spans[0].From.Equal(at(1)) || !spans[0].To.Equal(at(61)) {
		t.Errorf("spans %v of the samples recorded, want one from %v to %v", spans, at(1), at(61))
	}
}

// Two processes of one session each count their own API time, so the idle one's
// high count going up from the busy one's low count says nothing of a new
// response.
func TestTracker_TwoProcessesOfOneSessionDoNotFlipTheWindow(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	shared := s1
	shownWeekly(h, withAPITime(weeklyFrom(0, shared, 97), 50_000))
	below, views := 0, 0
	api := int64(1200)
	for sec := 10; sec < 300; sec += 5 {
		api += 100
		shownWeekly(h, withAPITime(weeklyFrom(sec, shared, 100), api))
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec+2, shared, 97), 50_000)); got < 100 {
			below++
		}
		views++
	}
	if below > 0 {
		t.Errorf("weekly window fell back to 97%% after %d of %d lines from the idle process, want none", below, views)
	}
}

// onAccountB is st sent from account B, its weekly window that account's.
func onAccountB(st domain.Status) domain.Status {
	st.Dir = dirB
	st.Limits.SevenDay = window(10, weekResets.Add(48*time.Hour))
	return st
}

// A session resumed on another account while its first process still runs,
// idle, on the first: the resumed process works on account B, while on
// account A s3 works at the limit and the old process goes on reporting A's
// older 97%. Neither B's responses nor the resumed process's API time say
// anything of how fresh the old process's reading of A is.
func TestTracker_AResumeOnAnotherAccountDoesNotFlipTheFirstAccount(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts}, dirA, dirB)
	moved, busyA := s1, s3
	h.tr.RecordAPI(request(at(0), moved, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(1, moved, 97), 50_000))
	h.tr.RecordAPI(request(at(5), busyA, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(6, busyA, 100), 2000))

	below, views := 0, 0
	sinces := map[int64]bool{}
	for sec := 10; sec < 310; sec += 10 {
		h.tr.RecordAPI(request(at(sec), moved, "Opus 5.5", 0.1))
		h.clock.Set(at(sec + 1))
		h.tr.Apply(withAPITime(onAccountB(statusLine(sec+1, moved)), 1000+int64(sec)))
		h.tr.RecordAPI(request(at(sec+3), busyA, "Opus 5.5", 0.5))
		shownWeekly(h, withAPITime(weeklyFrom(sec+4, busyA, 100), 2000+int64(sec)))
		h.clock.Set(at(sec + 6))
		h.tr.Apply(withAPITime(weeklyFrom(sec+6, moved, 97), 50_000))
		v := h.tr.Snapshot()
		for _, a := range v.Accounts {
			if a.Dir == dirA && (a.SevenDay == nil || a.SevenDay.UsedPct < 100) {
				below++
			}
		}
		for _, a := range alertsOfKind(v, domain.AlertCreditsActive) {
			if a.Dir == dirA {
				sinces[a.Since.UnixMilli()] = true
			}
		}
		views++
	}
	if below > 0 || len(sinces) != 1 {
		t.Errorf("account A shown below 100%% in %d of %d views, on credits with %d different since times; want none and 1: the old process's reading is older news", below, views, len(sinces))
	}
}

// As above with no help from API time, the old process's staying below the
// resumed one's: only the resumed process's calls, which are on B, could make
// the old process's reading of A look fresh.
func TestTracker_AResumedProcesssCallsDoNotFreshenTheOldOnesReading(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts}, dirA, dirB)
	moved, busyA := s1, s3
	h.tr.RecordAPI(request(at(0), moved, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(1, moved, 97), 500))
	h.tr.RecordAPI(request(at(5), busyA, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(6, busyA, 100), 2000))

	below, views := 0, 0
	for sec := 10; sec < 310; sec += 10 {
		h.tr.RecordAPI(request(at(sec+1), busyA, "Opus 5.5", 0.5))
		shownWeekly(h, withAPITime(weeklyFrom(sec+2, busyA, 100), 2000+int64(sec)))
		h.tr.RecordAPI(request(at(sec+3), moved, "Opus 5.5", 0.1))
		h.clock.Set(at(sec + 4))
		h.tr.Apply(withAPITime(onAccountB(statusLine(sec+4, moved)), 1000+int64(sec)))
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec+6, moved, 97), 500)); got < 100 {
			below++
		}
		views++
	}
	if below > 0 {
		t.Errorf("account A shown below 100%% in %d of %d views, want none: the resumed process's calls on B say nothing of the old process's reading of A", below, views)
	}
}

// A session's process ends, and the window resets before its time and before
// the session is resumed: the resumed process counts its API time from nothing,
// and an idle session goes on reporting its older 95%. The resumed process's 0%
// shows by its second response.
func TestTracker_ASessionResumedAfterItEndedCountsItsAPITimeAfresh(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	resumed, idle := s1, s2
	shownWeekly(h, withAPITime(weeklyFrom(0, idle, 95), 3000))
	shownWeekly(h, withAPITime(weeklyFrom(1, idle, 95), 3100))
	shownWeekly(h, withAPITime(weeklyFrom(2, resumed, 95), 40_000))
	shownWeekly(h, withAPITime(weeklyFrom(3, resumed, 95), 50_000))

	h.clock.Set(at(50))
	h.tr.Apply(sessionEnd(50, resumed, "prompt_input_exit"))
	start := hook(99, resumed, "SessionStart")
	start.Source = "resume"
	h.clock.Set(at(99))
	h.tr.Apply(start)
	// The resumed process's first line is a first line: nothing says what its
	// count started from, so it dates no response.
	if got := shownWeekly(h, withAPITime(weeklyFrom(100, resumed, 0), 800)); got != 95 {
		t.Errorf("shown %v%% from the resumed process's first line, want the 95%% held", got)
	}
	shownWeekly(h, withAPITime(weeklyFrom(105, idle, 95), 3100))

	if got := shownWeekly(h, withAPITime(weeklyFrom(110, resumed, 0), 1600)); got != 0 {
		t.Errorf("shown %v%% after the resumed process's second response, want 0%%", got)
	}
	for sec := 115; sec < 200; sec += 5 {
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec, idle, 95), 3100)); got != 0 {
			t.Fatalf("at %ds the idle session's older 95%% came back (%v%%)", sec, got)
		}
	}
}

// Resuming a session while its first process still runs starts a second
// process without ending the first: the two count their API time apart, so
// the most either has reported still holds.
func TestTracker_AResumeWhileTheFirstProcessRunsKeepsTheMostAPITime(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	shared := s1
	shownWeekly(h, withAPITime(weeklyFrom(0, shared, 97), 50_000))
	start := hook(5, shared, "SessionStart")
	start.Source, start.PID = "resume", pidB
	h.clock.Set(at(5))
	h.tr.Apply(start)

	below, views := 0, 0
	api := int64(1200)
	for sec := 10; sec < 300; sec += 5 {
		api += 100
		shownWeekly(h, withAPITime(weeklyFrom(sec, shared, 100), api))
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec+2, shared, 97), 50_000)); got < 100 {
			below++
		}
		views++
	}
	if below > 0 {
		t.Errorf("weekly window fell back to 97%% after %d of %d lines from the first process, want none", below, views)
	}
}

// fromProcess is st sent from the Claude process pid.
func fromProcess(st domain.Status, pid int) domain.Status {
	st.PID = pid
	return st
}

// A session is resumed on the same account while its first process stays open
// and idle, and a reset before its time keeps the reset time. The resumed
// process's API time growing from where its first line put it dates its 0%,
// however far below the first process's count it stays, and the first process's
// older 97% does not come back.
func TestTracker_ASameWindowResetShowsWhileAnotherProcessOfTheSessionLives(t *testing.T) {
	for name, base := range map[string]int64{
		"counting from nothing":                              0,
		"continuing from a restored count below the first's": 30_000,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			shared := s1
			first := func(sec int) domain.Status {
				return fromProcess(withAPITime(weeklyFrom(sec, shared, 97), 50_000), pidA)
			}
			shownWeekly(h, fromProcess(withAPITime(weeklyFrom(0, shared, 97), 49_000), pidA))
			shownWeekly(h, first(1))
			start := hook(5, shared, "SessionStart")
			start.Source, start.PID = "resume", pidB
			h.clock.Set(at(5))
			h.tr.Apply(start)

			if got := shownWeekly(h, fromProcess(withAPITime(weeklyFrom(10, shared, 0), base), pidB)); got != 97 {
				t.Errorf("shown %v%% from the resumed process's first line, want the 97%% held: nothing says what its count started from", got)
			}
			shownWeekly(h, first(12))
			if got := shownWeekly(h, fromProcess(withAPITime(weeklyFrom(20, shared, 0), base+400), pidB)); got != 0 {
				t.Errorf("shown %v%% once the resumed process's API time grew from %d, want 0%%", got, base)
			}
			for sec := 25; sec < 120; sec += 5 {
				if got := shownWeekly(h, first(sec)); got != 0 {
					t.Fatalf("at %ds the first process's older 97%% came back (%v%%)", sec, got)
				}
			}
		})
	}
}

// A line may name its process: Claude Code's documentation says so of hooks,
// and nothing of the status line. The calls waiting for a line then date the
// process whose line takes them, so a reset that keeps its reset time shows
// from the busy session's next response, as it does when lines name none.
func TestTracker_TheCallsALineTakesDateItsProcess(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	busy, idle := s1, s2
	h.tr.RecordAPI(request(at(0), idle, "Opus 5.5", 0.1))
	shownWeekly(h, fromProcess(weeklyFrom(1, idle, 95), pidA))
	h.tr.RecordAPI(request(at(10), busy, "Opus 5.5", 0.1))
	shownWeekly(h, fromProcess(weeklyFrom(11, busy, 95), pidB))

	h.tr.RecordAPI(request(at(60), busy, "Opus 5.5", 0.1))
	if got := shownWeekly(h, fromProcess(weeklyFrom(61, busy, 0), pidB)); got != 0 {
		t.Errorf("shown %v%% after the busy process's response since the reset, want 0%%", got)
	}
	if got := shownWeekly(h, fromProcess(weeklyFrom(66, idle, 95), pidA)); got != 0 {
		t.Errorf("shown %v%% after the idle process's older reading, want the 0%% still", got)
	}
}

// A process of a session goes while another stays open and idle at 97%, and the
// next process to resume the session takes the gone one's PID. It counts on
// from what the session saved, below the gone process's count, so it must be
// judged on its own count. A process that is killed leaves no end behind, as
// the poll still lists the session for the one left open; one that exits ends
// the session, though the new process's lines may come before its start does.
func TestTracker_ANewProcessOnAGoneOnesPIDCountsAfresh(t *testing.T) {
	for name, gone := range map[string]func(h *harness){
		"killed, and the new process started": func(h *harness) {
			start := hook(10, s1, "SessionStart")
			start.Source, start.PID = "resume", pidB
			h.clock.Set(at(10))
			h.tr.Apply(start)
		},
		"exited, and the new process's start not yet in": func(h *harness) {
			end := sessionEnd(10, s1, "prompt_input_exit")
			end.PID = pidB
			h.clock.Set(at(10))
			h.tr.Apply(end)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			line := func(sec, pid int, pct float64, ms int64) domain.Status {
				return fromProcess(withAPITime(weeklyFrom(sec, s1, pct), ms), pid)
			}
			shownWeekly(h, line(0, pidB, 97, 10_000))
			shownWeekly(h, line(1, pidA, 97, 49_000))
			shownWeekly(h, line(2, pidB, 97, 10_500))
			shownWeekly(h, line(5, pidA, 97, 50_000))
			gone(h)

			shownWeekly(h, line(12, pidB, 0, 8_000))
			shownWeekly(h, line(14, pidA, 97, 50_000))
			if got := shownWeekly(h, line(20, pidB, 0, 8_400)); got != 0 {
				t.Errorf("shown %v%% once the new process's API time grew from its own start, want 0%%: the gone process's count must not hold it back", got)
			}
			if got := shownWeekly(h, line(25, pidA, 97, 50_000)); got != 0 {
				t.Errorf("shown %v%% after the idle process's older reading, want the 0%% still", got)
			}
		})
	}
}

// A new process on a gone one's PID has had no response of its own when its
// first line comes, and that line may carry what the session last heard, from
// before a reset that kept its reset time.
func TestTracker_ANewProcessOnAGoneOnesPIDIsNotAsFreshAsTheGoneOne(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	line := func(sec, pid int, pct float64, ms int64) domain.Status {
		return fromProcess(withAPITime(weeklyFrom(sec, s1, pct), ms), pid)
	}
	shownWeekly(h, line(0, pidA, 20, 49_000))
	shownWeekly(h, line(1, pidB, 20, 10_000))
	shownWeekly(h, line(2, pidA, 20, 50_000))
	shownWeekly(h, line(5, pidB, 20, 10_500))
	start := hook(10, s1, "SessionStart")
	start.Source, start.PID = "resume", pidB
	h.clock.Set(at(10))
	h.tr.Apply(start)

	if got := shownWeekly(h, line(12, pidB, 97, 8_000)); got != 20 {
		t.Errorf("shown %v%% from the new process's first line, want the 20%% held: it is not as fresh as the gone process's last response", got)
	}
}

// Claude Code also fires SessionStart in a process that compacts its session,
// and a subagent's hooks may carry one: neither is a new process, and the
// process goes on with its count. Nor does a start without a PID say which
// process began, so lines without one go on being judged together. Either
// way, the process's next response shows at once.
func TestTracker_AStartOfNoNewProcessForgetsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		pid           int
		source, agent string
	}{
		"the process compacts its session":   {pid: pidA, source: "compact"},
		"a subagent of the process starts":   {pid: pidA, source: "startup", agent: "agent-1"},
		"a start and lines that name no PID": {pid: 0, source: "resume"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			line := func(sec int, pct float64, ms int64) domain.Status {
				return fromProcess(withAPITime(weeklyFrom(sec, s1, pct), ms), tc.pid)
			}
			shownWeekly(h, line(0, 95, 1000))
			shownWeekly(h, line(1, 95, 1200))
			start := hook(5, s1, "SessionStart")
			start.PID, start.Source, start.AgentID = tc.pid, tc.source, tc.agent
			h.clock.Set(at(5))
			h.tr.Apply(start)

			if got := shownWeekly(h, line(10, 0, 1500)); got != 0 {
				t.Errorf("shown %v%% after the process's next response, want 0%%: the start must not forget its count", got)
			}
		})
	}
}

// A session is resumed on account B while its first process stays open and
// idle on account A. The resumed process's API time never passes the old
// one's, so its calls wait unplaced. When the resumed process ends, the old
// process's next line counts as a first line again, but the calls that were
// waiting were made on B and must not freshen the old process's older
// reading of A.
func TestTracker_AnEndedResumeLeavesItsCallsOffTheOldProcesssAccount(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts}, dirA, dirB)
	moved, busyA := s1, s3
	onB := func(st domain.Status) domain.Status {
		st.Dir = dirB
		st.Limits.SevenDay = window(10, weekResets.Add(48*time.Hour))
		return st
	}
	h.tr.RecordAPI(request(at(0), moved, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(1, moved, 97), 50_000))
	h.tr.RecordAPI(request(at(5), busyA, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(6, busyA, 100), 2000))
	sec := 10
	for ; sec < 110; sec += 10 {
		h.tr.RecordAPI(request(at(sec+1), busyA, "Opus 5.5", 0.5))
		shownWeekly(h, withAPITime(weeklyFrom(sec+2, busyA, 100), 2000+int64(sec)))
		h.tr.RecordAPI(domain.APIRequest{At: at(sec + 3), Session: moved, Model: "Opus 5.5", CostUSD: 0.1})
		h.clock.Set(at(sec + 4))
		h.tr.Apply(withAPITime(onB(statusLine(sec+4, moved)), 1000+int64(sec)))
		shownWeekly(h, withAPITime(weeklyFrom(sec+6, moved, 97), 50_000))
	}
	end := sessionEnd(sec, moved, "prompt_input_exit")
	end.Dir, end.PID = dirB, pidB
	h.clock.Set(at(sec))
	h.tr.Apply(end)

	if got := shownWeekly(h, withAPITime(weeklyFrom(sec+1, moved, 97), 50_000)); got != 100 {
		t.Errorf("account A shown %v%% after the old process's next line, want 100%%: the calls it took were made on B", got)
	}
}
