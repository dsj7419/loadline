package tracker_test

import (
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// week drives dirA's week, one step after another.
type week struct{ *harness }

func newWeek(t *testing.T, cfg tracker.Config) week {
	t.Helper()
	return week{newSubscribedHarness(t, cfg)}
}

// call has the tracker hear, at the second it ends, of a model call of id.
func (w week) call(sec int, id domain.SessionID, costUSD float64) {
	w.clock.Set(at(sec))
	w.tr.RecordAPI(request(at(sec), id, "Opus 5.5", costUSD))
}

// longCall is call for one of s1 that took twenty seconds.
func (w week) longCall(sec int, costUSD float64) {
	r := request(at(sec), s1, "Opus 5.5", costUSD)
	r.DurationMS = 20_000
	w.clock.Set(at(sec))
	w.tr.RecordAPI(r)
}

func (w week) line(st domain.Status) {
	w.clock.Set(st.At)
	w.tr.Apply(st)
}

// value is the value per percent the view shows for dirA.
func (w week) value() *tracker.ValuePerPctView {
	w.t.Helper()
	return w.account(dirA).ValuePerPct
}

// assertValue checks that the view shows usd a percent since sinceSec.
func (w week) assertValue(usd float64, sinceSec int) {
	w.t.Helper()
	if got := w.value(); got == nil || !near(got.USD, usd) || !time.Time(got.Since).Equal(at(sinceSec)) {
		w.t.Errorf("value per percent %+v, want $%v since %v", got, usd, at(sinceSec))
	}
}

func (w week) assertNoValue(when string) {
	w.t.Helper()
	if got := w.value(); got != nil {
		w.t.Errorf("value per percent $%v since %v %s, want none", got.USD, time.Time(got.Since), when)
	}
}

// fromThirtyTo45 has the window read 30% at 10 s, after a call of five
// dollars, and 45% at 610 s, after three dollars more.
func (w week) fromThirtyTo45() {
	w.call(5, s1, 5)
	w.line(weekly(10, 30))
	w.call(300, s1, 1)
	w.line(weekly(301, 38))
	w.call(600, s1, 2)
	w.line(weekly(610, 45))
}

// reading is the weekly window read at pct by a line at sec, from a process
// whose newest response came at freshSec.
type reading struct {
	sec, freshSec int
	pct           float64
}

// counted is a count that began at first, came to spendUSD by latest, and has
// waitingUSD to count since.
func counted(first, latest reading, spendUSD, waitingUSD float64) tracker.ValueBase {
	return tracker.ValueBase{
		Reading:    domain.Sample{At: at(first.sec), UsedPct: first.pct, ResetsAt: weekResets},
		SpendUSD:   spendUSD,
		Latest:     tracker.CountedReading{At: at(latest.sec), FreshAs: at(latest.freshSec), UsedPct: latest.pct},
		WaitingUSD: waitingUSD,
	}
}

// thirtyTo45 is a count of three dollars from 30% to 45%, a minute ago.
func thirtyTo45() tracker.ValueBase {
	return counted(reading{-600, -605, 30}, reading{-60, -65, 45}, 3, 0)
}

// restoredWeek is dirA as a new run finds it: the history kept base, the
// window as its latest reading has it, and the working sessions s1 and s2.
func restoredWeek(t *testing.T, cfg tracker.Config, base tracker.ValueBase) week {
	t.Helper()
	w := week{newHarness(t, cfg)}
	w.tr.Restore(tracker.Restored{
		Accounts: []domain.Account{{
			Dir: dirA, Auth: domain.AuthSubscription,
			Limits: domain.Limits{SevenDay: window(base.Latest.UsedPct, base.Reading.ResetsAt), ObservedAt: base.Latest.At},
		}},
		Sessions:   []domain.Session{restoredSession(s1, domain.StateWorking, at(-300)), restoredSession(s2, domain.StateWorking, at(-60))},
		ValueBases: map[domain.ConfigDir]tracker.ValueBase{dirA: base},
	})
	return w
}

// heard has the tracker hear at sec of a call of id that ran from beganSec to
// endedSec.
func (w week) heard(sec, beganSec, endedSec int, id domain.SessionID, costUSD float64) {
	r := request(at(endedSec), id, "Opus 5.5", costUSD)
	r.DurationMS = int64(endedSec-beganSec) * 1000
	w.clock.Set(at(sec))
	w.tr.RecordAPI(r)
}

// lineAfter is a line at sec of the process pid of id, which has spent apiSec
// seconds on calls and reads the weekly window at pct.
func (w week) lineAfter(sec, pid int, id domain.SessionID, apiSec int, pct float64) {
	st := weeklyFrom(sec, id, pct)
	st.PID, st.APIDurationMS = pid, int64(apiSec)*1000
	w.line(st)
}

func TestTracker_ValuePerPctCountsCallsSinceTheWindowsFirstReading(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()
	w.assertValue(0.2, 10)

	// The records of calls that ended before the reading, or with it, can come
	// after it.
	w.tr.RecordAPI(request(at(8), s1, "Opus 5.5", 7))
	w.tr.RecordAPI(request(at(10), s1, "Opus 5.5", 7))
	w.assertValue(0.2, 10)
}

func TestTracker_ValuePerPctWaitsForFivePoints(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(weekly(10, 30))
	w.call(300, s1, 1)
	w.line(weekly(310, 34))
	w.assertNoValue("after four points")

	w.call(320, s1, 0)
	w.line(weekly(321, 35))
	w.assertValue(0.2, 10)
}

// Until a response has been seen, a status line may be repeating a reading
// from long ago, with usage since then that no call accounts for.
func TestTracker_ValuePerPctIgnoresAReadingOfUnknownAge(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.line(weekly(0, 20))
	w.line(weekly(5, 30))
	w.assertNoValue("with no response seen")

	// The same reading, now of known age, though it is no new sample.
	w.call(8, s1, 5)
	w.line(weekly(10, 30))
	w.call(300, s1, 3)
	w.line(weekly(310, 45))
	w.assertValue(0.2, 10)
}

func TestTracker_ValuePerPctNeedsAKnownResetTime(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(withWindows(statusLine(10, s1), nil, window(30, time.Time{})))
	w.call(300, s1, 3)
	w.line(withWindows(statusLine(310, s1), nil, window(45, time.Time{})))

	w.assertNoValue("with no reset time known")
}

func TestTracker_ValuePerPctStartsAgainWithANewWindow(t *testing.T) {
	const day = 24 * hour
	next := weekResets.Add(7 * 24 * time.Hour)
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()

	w.clock.Set(weekResets)
	w.assertNoValue("once the window has reset")
	w.call(6*day, s1, 4)
	w.line(withWindows(statusLine(6*day+5, s1), nil, window(50, next)))
	w.assertNoValue("at the new window's first reading")
	w.call(6*day+300, s1, 1)
	w.line(withWindows(statusLine(6*day+305, s1), nil, window(60, next)))
	w.assertValue(0.1, 6*day+5)
}

// After a restart the first line to report a new window may be of unknown age.
// The count is of the window before, and says nothing of this one.
func TestTracker_ValuePerPctOfAnotherWindowIsNotShown(t *testing.T) {
	w := restoredWeek(t, tracker.Config{}, thirtyTo45())
	w.assertValue(0.2, -600)

	w.line(withWindows(statusLine(5, s1), nil, window(60, weekResets.Add(24*time.Hour))))

	w.assertNoValue("for a window that no count has begun in")
}

// A window can start over before its time and keep its reset time. The usage
// from before that is gone, so the count begins again, at the first reading
// that is known to be from after it.
func TestTracker_ValuePerPctStartsAgainWhenTheWindowStartsOver(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.call(2, s2, 1)
	w.line(weeklyFrom(3, s2, 30))
	w.call(300, s2, 3)
	w.line(weeklyFrom(301, s2, 95))
	w.line(weeklyFrom(320, s1, 0))
	w.assertValue(3.0/65, 3)

	w.call(1200, s1, 1)
	w.line(weekly(1210, 0))
	w.assertNoValue("at the first reading since the window started over")

	// s2 has had no response since, and goes on reporting what it last heard.
	w.line(weeklyFrom(1220, s2, 95))
	w.call(1800, s1, 8)
	w.line(weekly(1810, 40))
	w.line(weeklyFrom(1820, s2, 95))
	w.assertValue(0.2, 1210)
}

// After a restart an idle session can repeat, once more, a reading from before
// its window started over. That says nothing against a lower one that is known
// to be fresher than the count.
func TestTracker_ValuePerPctStartsAgainBesideAnIdleSessionAfterARestart(t *testing.T) {
	w := restoredWeek(t, tracker.Config{}, thirtyTo45())
	w.line(weeklyFrom(5, s2, 45))
	w.heard(8, 3, 8, s1, 0.5)
	w.line(weekly(10, 2))

	w.call(1000, s1, 1)
	w.line(weekly(1001, 12))
	w.assertValue(0.1, 10)
}

func TestTracker_ValuePerPctKeepsItsBaseWhenAReadingRepeats(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(weekly(10, 30))
	w.call(100, s1, 1)
	w.line(weekly(110, 30))
	w.call(300, s1, 2)
	w.line(weekly(310, 45))

	w.assertValue(0.2, 10)
}

// A line of another window is an old one when its response came before the
// latest reading was taken, whether that window resets earlier or later.
func TestTracker_ValuePerPctDoesNotGoBackToAStaleWindow(t *testing.T) {
	for name, resets := range anotherWeek {
		t.Run(name, func(t *testing.T) {
			w := newWeek(t, tracker.Config{})
			w.fromThirtyTo45()
			w.heard(620, 605, 620, s2, 0)
			w.line(withWindows(statusLine(621, s2), nil, window(20, resets)))

			w.call(700, s1, 1)
			w.line(weekly(701, 50))
			w.assertValue(0.2, 10)
		})
	}
}

// anotherWeek is when the week of another subscription resets.
var anotherWeek = map[string]time.Time{
	"the other week resets a day earlier": weekResets.Add(-24 * time.Hour),
	"the other week resets a day later":   weekResets.Add(24 * time.Hour),
}

// Signing in to another subscription in the same folder brings in its window,
// and signing back brings the first one in again. In each a percent costs
// twenty cents, and no count goes on across the change.
func TestTracker_ValuePerPctBeginsAgainWithEachSubscriptionInOneFolder(t *testing.T) {
	for name, resets := range anotherWeek {
		t.Run(name, func(t *testing.T) {
			w := newWeek(t, tracker.Config{})
			w.fromThirtyTo45()
			sec, first, other := 700, 45.0, 2.0
			workOn := func(email string, pct *float64, resets time.Time) {
				w.tr.SetAccount(domain.Account{Dir: dirA, Auth: domain.AuthSubscription, Email: email})
				began := sec + 1
				for i := range 10 {
					w.call(sec, s1, 0.4)
					*pct += 2
					w.line(withWindows(statusLine(sec+1, s1), nil, window(*pct, resets)))
					sec += 600
					if i == 0 {
						w.assertNoValue("at the first reading on " + email)
					}
				}
				w.assertValue(0.2, began)
			}

			workOn("other@example.com", &other, resets)
			workOn("dev@example.com", &first, weekResets)
			workOn("other@example.com", &other, resets)
		})
	}
}

// A call that began after the week has reset is not of that week, though no
// reading of the next one has come. One under way at the reset is.
func TestTracker_ValuePerPctLeavesOutCallsAfterTheReset(t *testing.T) {
	resets := int(weekResets.Sub(t0) / time.Second)
	for name, tt := range map[string]struct {
		beganSec int
		counts   bool
	}{
		"begun before it": {beganSec: resets - 1, counts: true},
		"begun with it":   {beganSec: resets},
		"begun days on":   {beganSec: resets + 40*24*hour},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWeek(t, tracker.Config{})
			w.fromThirtyTo45()
			w.heard(tt.beganSec+20, tt.beganSec, tt.beganSec+20, s1, 1)

			_, _, _, usage := w.rec.recorded()
			if last := usage[len(usage)-1].counted; (last != nil) != tt.counts {
				t.Errorf("the call is recorded with the count %+v, want one: %v", last, tt.counts)
			}
		})
	}
}

// The window held then comes from the history, and its reading's age is not
// known, but that of the latest one counted is.
func TestTracker_ValuePerPctStartsAgainWhenTheWindowStartedOverBetweenRuns(t *testing.T) {
	w := restoredWeek(t, tracker.Config{}, counted(reading{-600, -605, 30}, reading{-60, -65, 95}, 13, 0))
	w.line(weekly(0, 2))
	w.assertValue(0.2, -600)

	w.call(8, s1, 1)
	w.line(weekly(10, 2))
	w.assertNoValue("at the first reading known to be from after the restart")

	w.call(300, s1, 10)
	w.line(weekly(310, 42))
	w.assertValue(0.25, 10)
}

func TestTracker_ValuePerPctLeavesOutCallsOnCredits(t *testing.T) {
	fiveHourResets := at(1000)
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(withWindows(statusLine(10, s1), window(90, fiveHourResets), window(30, weekResets)))
	w.call(95, s1, 1)
	w.line(withWindows(statusLine(100, s1), window(100, fiveHourResets), window(35, weekResets)))
	// One under way as the window filled, one begun after, and one begun once
	// the window had reset.
	w.longCall(110, 0.5)
	w.longCall(140, 50)
	w.longCall(1100, 1.5)
	w.line(weekly(1110, 45))

	w.assertValue(0.2, 10)
}

// Whether a call was made on credits is settled when its record comes. A line
// that would have shown it only comes later, which leaves its cost counted.
func TestTracker_ValuePerPctKeepsACallALaterLineShowsOnCredits(t *testing.T) {
	fiveHourResets := at(1000)
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(withWindows(statusLine(10, s1), window(90, fiveHourResets), window(30, weekResets)))
	w.longCall(140, 3)

	w.tr.Apply(withWindows(statusLine(100, s1), window(100, fiveHourResets), window(45, weekResets)))

	w.assertValue(0.2, 10)
}

func TestTracker_ValuePerPctOnlyForSubscriptions(t *testing.T) {
	for auth, shown := range map[domain.AuthKind]bool{
		domain.AuthSubscription: true, domain.AuthUnknown: false, domain.AuthAPIKey: false, domain.AuthThirdParty: false,
	} {
		w := newWeek(t, tracker.Config{})
		w.fromThirtyTo45()
		w.tr.SetAccount(domain.Account{Dir: dirA, Auth: auth})

		if got := w.value(); (got != nil) != shown {
			t.Errorf("%v: value per percent %+v, want it shown: %v", auth, got, shown)
		}
	}
}

func TestTracker_ValuePerPctNeedsAWeekOfHistory(t *testing.T) {
	for days, shown := range map[int]bool{3: false, 6: false, 7: true, 30: true, 0: true} {
		live := newWeek(t, tracker.Config{HistoryDays: days})
		live.fromThirtyTo45()
		restored := restoredWeek(t, tracker.Config{HistoryDays: days}, thirtyTo45())

		for name, w := range map[string]week{"live": live, "restored": restored} {
			if got := w.value(); (got != nil) != shown {
				t.Errorf("%d days, %s: value per percent %+v, want it shown: %v", days, name, got, shown)
			}
		}
	}
}

func TestTracker_ValuePerPctShiftsWithTheClock(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.clock.Set(at(hour))
	w.call(hour+5, s1, 5)
	w.line(weekly(hour+10, 30))
	w.call(hour+300, s1, 1)

	// The clock goes back by an hour, which leaves the reading 290 s old.
	w.clock.Set(at(300))
	w.tr.Snapshot()
	w.call(400, s1, 2)
	w.line(weekly(410, 45))

	w.assertValue(0.2, 10)
	first := reading{10, 5, 30}
	if got := w.rec.valueBases(); len(got) != 3 || got[1] != (valueBase{dir: dirA, base: counted(first, first, 0, 1)}) {
		t.Errorf("value bases recorded %+v, want the second moved by the step with what was spent", got)
	}
}

// The recorder hears of the count with each reading and each call that changes
// it, together with the window as the reading leaves it.
func TestTracker_RecordsWhatTheValuePerPctIsCountedFrom(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()

	at30, at38, at45 := reading{10, 5, 30}, reading{301, 300, 38}, reading{610, 600, 45}
	want := []valueBase{
		{dir: dirA, base: counted(at30, at30, 0, 0)},
		{dir: dirA, base: counted(at30, at38, 1, 0)},
		{dir: dirA, base: counted(at30, at45, 3, 0)},
	}
	if got := w.rec.valueBases(); !slices.Equal(got, want) {
		t.Errorf("value bases recorded with the account\n got %+v\nwant %+v", got, want)
	}
	_, _, _, usage := w.rec.recorded()
	if len(usage) != 3 {
		t.Fatalf("usage recorded %+v, want three calls", usage)
	}
	if usage[0].counted != nil {
		t.Errorf("the call before the reading is recorded with %+v, want nothing counted", *usage[0].counted)
	}
	for i, want := range []tracker.ValueBase{counted(at30, at30, 0, 1), counted(at30, at38, 1, 2)} {
		if got := usage[i+1].counted; got == nil || *got != want {
			t.Errorf("call %d is recorded with %+v, want %+v", i+1, got, want)
		}
	}
}

func TestTracker_RestoreKeepsTheCountThatHasBegun(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()

	w.tr.Restore(tracker.Restored{ValueBases: map[domain.ConfigDir]tracker.ValueBase{dirA: counted(reading{-600, -605, 10}, reading{-60, -65, 90}, 100, 0)}})

	w.assertValue(0.2, 10)
}

// A line is drawn many times over while its session waits. Only one that
// reports a newer response is worth a write.
func TestTracker_RecordsALatestReadingOnceForEachResponse(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()
	before := len(w.rec.valueBases())
	w.call(700, s1, 1)
	for sec := 701; sec < 900; sec++ {
		w.line(weekly(sec, 45))
	}

	want := valueBase{dir: dirA, base: counted(reading{10, 5, 30}, reading{701, 700, 45}, 4, 0), alone: true}
	if got := w.rec.valueBases()[before:]; len(got) != 1 || got[0] != want {
		t.Errorf("199 lines after one response recorded %+v, want %+v once", got, want)
	}
}

// The clock is set back by a minute, too little for the tracker to follow,
// while a call is under way. The call's record is stamped before the step and
// its line after it, so the reading seems to come before its own response.
// Drawn again, the line is still no newer.
func TestTracker_ValuePerPctGoesOnWhenTheClockIsSetBackDuringACall(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.lineAfter(1, 11, s1, 100, 30)
	w.heard(6, 3, 6, s1, 5)
	w.lineAfter(7, 11, s1, 103, 30)
	w.heard(600, 595, 600, s1, 3)
	w.lineAfter(601, 11, s1, 108, 45)
	w.assertValue(0.2, 7)

	w.heard(900, 895, 900, s1, 0.2)
	w.lineAfter(841, 11, s1, 113, 46)
	w.assertValue(0.2, 7)
	before := len(w.rec.valueBases())
	for sec := 842; sec < 850; sec++ {
		w.lineAfter(sec, 11, s1, 113, 46)
	}

	w.assertValue(0.2, 7)
	if got := w.rec.valueBases()[before:]; len(got) != 0 {
		t.Errorf("a line drawn again 8 times recorded %d counts, want none: %+v", len(got), got)
	}
}

// A session without a status line works on after the last reading. What it
// spends counts from the next reading on, which shows what it used.
func TestTracker_ValuePerPctEndsAtItsLatestReading(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()
	w.tr.Apply(domain.Poll{At: at(620), Dir: dirA, Session: s2, Kind: domain.KindBackground, PID: 77, Status: "busy"})
	for i := range 20 {
		w.call(700+i*60, s2, 0.5)
		w.assertValue(0.2, 10)
	}

	w.call(2000, s1, 0)
	w.line(weekly(2001, 95))
	w.assertValue(0.2, 10)

	// The records of calls that ended before the latest reading, or with it, can
	// come after it.
	w.heard(2010, 1990, 1999, s2, 6.5)
	w.assertValue(19.5/65, 10)
	w.heard(2011, 1990, 2001, s2, 6.5)
	w.assertValue(26.0/65, 10)
}

// A response of s1 came before the one behind the latest reading, but its line
// was drawn after it. What it says of the week is older, however much lower.
func TestTracker_ValuePerPctIgnoresAStalerReading(t *testing.T) {
	for name, pct := range map[string]float64{"a point lower": 44, "five points lower": 40, "as high": 45} {
		t.Run(name+", after a restart", func(t *testing.T) {
			w := restoredWeek(t, tracker.Config{}, thirtyTo45())
			w.lineAfter(2, 11, s1, 600, pct)
			w.lineAfter(10, 11, s1, 900, pct)
			w.assertValue(0.2, -600)
			w.heard(12, -290, 9, s1, 0.2)
			w.assertValue(0.2, -600)
			w.heard(100, 95, 100, s2, 0)
			w.lineAfter(101, 12, s2, 900, 46)
			w.assertValue(0.2, -600)
			for i := 1; i <= 14; i++ {
				w.heard(100+i*100, 95+i*100, 100+i*100, s2, 0.2)
				w.lineAfter(101+i*100, 12, s2, 900+i*5, 46+float64(i))
				w.assertValue(0.2, -600)
			}
		})

		// Calls side by side grow a process's API time by more than the time they
		// took, which dates its reading too early.
		t.Run(name+", after calls side by side", func(t *testing.T) {
			w := newWeek(t, tracker.Config{})
			w.lineAfter(1, 12, s2, 10, 30)
			w.lineAfter(2, 11, s1, 10, 30)
			w.heard(5, 3, 5, s2, 0)
			w.lineAfter(6, 12, s2, 12, 30)
			w.heard(100, 50, 100, s2, 2)
			w.lineAfter(101, 12, s2, 62, 40)
			w.assertValue(0.2, 6)
			w.lineAfter(301, 12, s2, 62+180, 45)
			for range 4 {
				w.heard(303, 240, 300, s2, 0.25)
			}
			w.assertValue(0.2, 6)

			w.lineAfter(305, 11, s1, 10+104, pct)
			w.assertValue(0.2, 6)
			w.heard(308, 200, 304, s1, 0)
			w.assertValue(0.2, 6)
			w.heard(320, 315, 320, s2, 0.2)
			w.lineAfter(321, 12, s2, 242+5, 46)
			w.assertValue(0.2, 6)
		})
	}
}

// Before a count has begun, a reading of known age can still be older than one
// of unknown age that the tracker has taken.
func TestTracker_ValuePerPctDoesNotBeginAtAStalerReading(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.lineAfter(0, 12, s2, 900, 45)
	w.heard(5, -295, 5, s1, 0.1)
	w.lineAfter(10, 11, s1, 300, 40)
	// Another as old, but higher than the one before.
	w.heard(20, -100, 20, s3, 0.1)
	w.lineAfter(21, 13, s3, 300, 43)
	w.heard(100, 95, 100, s2, 0.1)
	w.lineAfter(101, 12, s2, 905, 46)
	w.assertNoValue("at the first reading that is not staler")

	w.heard(200, 195, 200, s2, 1)
	w.lineAfter(201, 12, s2, 910, 51)
	w.assertValue(0.2, 101)
}

// A response that came at the very moment of a higher reading is no newer than
// it.
func TestTracker_ValuePerPctDoesNotBeginAtAResponseOfThatMoment(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.line(weeklyFrom(5, s2, 45))
	w.heard(8, 5, 8, s1, 0.1)
	w.line(weekly(10, 40))
	w.call(100, s1, 1)
	w.line(weekly(101, 46))
	w.assertNoValue("at the first reading that is newer")

	w.call(200, s1, 1)
	w.line(weekly(201, 51))
	w.assertValue(0.2, 101)
}

// A higher reading of another window, or one as high of the same, says nothing
// against the first one of known age.
func TestTracker_ValuePerPctBeginsAtAReadingNotPassed(t *testing.T) {
	for name, before := range map[string]*domain.Window{
		"a higher one of the window before": window(95, at(5)),
		"one as high of the same window":    window(45, weekResets),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWeek(t, tracker.Config{})
			w.line(withWindows(statusLine(1, s2), nil, before))
			w.heard(8, -5, 8, s1, 5)
			w.lineAfter(10, 11, s1, 100, 45)
			w.call(300, s1, 1)
			w.lineAfter(301, 11, s1, 101, 50)

			w.assertValue(0.2, 10)
		})
	}
}

// Claude Code may leave the reset time out of a line. The window held then has
// none, but the count goes by its own latest reading.
func TestTracker_ValuePerPctStartsAgainAfterALineWithoutAResetTime(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(weekly(10, 5))
	w.call(300, s1, 10)
	w.line(weekly(310, 55))
	w.assertValue(0.2, 10)
	w.call(400, s1, 0)
	w.line(withWindows(statusLine(410, s1), nil, window(55, time.Time{})))
	w.call(500, s1, 0)
	w.line(weekly(510, 0))
	w.assertNoValue("at the first reading since the window started over")

	w.call(600, s1, 2)
	w.line(weekly(610, 10))
	w.assertValue(0.2, 510)
}

// Such a line does not say which window it is of, so it is no sign of another.
func TestTracker_ValuePerPctGoesOnPastALineWithoutAResetTime(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()
	w.call(700, s1, 1)
	w.line(withWindows(statusLine(701, s1), nil, window(50, time.Time{})))
	w.call(800, s1, 1)
	w.line(weekly(801, 55))

	w.assertValue(0.2, 10)
}

// s1 has answered and sits idle while s2 works on. Once the five-hour window
// has reset, s1's line is news of that window, but not of the week.
func TestTracker_ValuePerPctIgnoresAnIdleSessionsLineAfterAFiveHourReset(t *testing.T) {
	line := func(sec int, id domain.SessionID, pct float64) domain.Status {
		return withWindows(statusLine(sec, id), window(50, at(1000)), window(pct, weekResets))
	}
	w := newWeek(t, tracker.Config{})
	w.call(5, s1, 5)
	w.line(line(10, s1, 30))
	w.call(100, s1, 2)
	w.line(line(101, s1, 40))
	w.call(300, s2, 1)
	w.line(line(301, s2, 45))
	w.assertValue(0.2, 10)

	w.line(line(1100, s1, 40))

	w.assertValue(0.2, 10)
}

// The clock ran an hour ahead and was set right while the server was down. The
// count goes on from now, or calls would go uncounted until the hour is over.
func TestTracker_ValuePerPctGoesOnFromACountInTheFuture(t *testing.T) {
	w := restoredWeek(t, tracker.Config{}, counted(reading{3500, 3495, 30}, reading{3600, 3595, 40}, 2, 0))
	w.assertValue(0.2, 0)
	for i := 1; i <= 40; i++ {
		w.heard(i*180, i*180-5, i*180, s1, 0.1)
		w.lineAfter(i*180+1, 11, s1, i*5, 40+float64(i/2))
		if got := w.value(); got == nil || got.USD < 0.19 || got.USD > 0.215 {
			t.Fatalf("value per percent %+v after %d calls, want about $0.20", got, i)
		}
	}
	w.assertValue(0.2, 0)
}

// The recorder writes on another goroutine, so what it is given stays as it was.
func TestTracker_ValuePerPctIsRecordedAsACopy(t *testing.T) {
	w := newWeek(t, tracker.Config{})
	w.fromThirtyTo45()
	_, _, _, before := w.rec.recorded()
	was := *before[1].counted
	w.call(700, s1, 1)
	w.line(weekly(701, 50))

	if got := *before[1].counted; got != was {
		t.Errorf("the count handed out became %+v, want it left at %+v", got, was)
	}
}
