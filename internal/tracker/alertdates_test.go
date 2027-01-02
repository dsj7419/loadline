package tracker_test

import (
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// datedAlert is an alert as a page tells it from the others.
type datedAlert struct {
	kind    domain.AlertKind
	session domain.SessionID
	window  domain.LimitWindow
	since   time.Duration
}

func datedAlerts(v tracker.View) []datedAlert {
	alerts := make([]datedAlert, len(v.Alerts))
	for i, a := range v.Alerts {
		alerts[i] = datedAlert{a.Kind, a.Session, a.Window, a.Since.Sub(t0)}
	}
	return alerts
}

func aheadOf(window domain.LimitWindow, sinceSec int) []datedAlert {
	return []datedAlert{{kind: domain.AlertRunsOut, window: window, since: time.Duration(sinceSec) * time.Second}}
}

// limitsAt is a status line of s1 at sec. The 5-hour limit at fiveHour percent
// resets at resetsAt, and the week at sevenDay percent in five days. Each line comes
// with a response of its own.
func limitsAt(sec int, fiveHour float64, resetsAt time.Time, sevenDay float64) domain.Status {
	return withAPITime(withWindows(statusLine(sec, s1), window(fiveHour, resetsAt), window(sevenDay, weekResets)), int64(sec+1)*100)
}

// fiveHourAt is limitsAt with the week at rest.
func fiveHourAt(sec int, pct float64, resetSec int) domain.Status {
	return limitsAt(sec, pct, at(resetSec), 10)
}

// inEachWindow has a line of fiveHourAt say of each window what it says of the
// 5-hour one.
var inEachWindow = map[domain.LimitWindow]func(domain.Status) domain.Status{
	domain.FiveHourWindow: func(st domain.Status) domain.Status { return st },
	domain.SevenDayWindow: func(st domain.Status) domain.Status {
		st.Limits.FiveHour, st.Limits.SevenDay = st.Limits.SevenDay, st.Limits.FiveHour
		return st
	},
}

// applied has each event come in at its own time.
func (h *harness) applied(lines ...domain.Status) {
	h.t.Helper()
	for _, line := range lines {
		h.clock.Set(line.At)
		h.tr.Apply(line)
	}
}

func TestTracker_AlertsDoNotDependOnWhoLooksWhen(t *testing.T) {
	seconds := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	contextAt := func(sec float64, id domain.SessionID, pct float64) domain.Event {
		st := withContext(statusLine(0, id), pct)
		st.At = t0.Add(seconds(sec))
		return st
	}
	timeOf := func(e domain.Event) time.Time {
		if st, ok := e.(domain.Status); ok {
			return st.At
		}
		return e.(domain.Hook).At
	}
	var flatThenSteep []domain.Event
	for sec := 0; sec <= 6000; sec += 600 {
		flatThenSteep = append(flatThenSteep, fiveHourAt(sec, 40, 5*hour))
	}
	flatThenSteep = append(flatThenSteep, fiveHourAt(6300, 44, 5*hour), fiveHourAt(6600, 48, 5*hour))
	ofB := func(st domain.Status) domain.Status {
		st.Dir, st.Session = dirB, s2
		return st
	}
	bothWeeks := []datedAlert{{kind: domain.AlertWeeklyThreshold}, {kind: domain.AlertWeeklyThreshold, since: seconds(30)}}
	for name, tc := range map[string]struct {
		events []domain.Event
		// look is when somebody else looks, and sees seen.
		look float64
		seen []datedAlert
		// end is when the page looks, and sees want.
		end  float64
		want []datedAlert
	}{
		"a context that is high again at once": {
			events: []domain.Event{contextAt(0, s2, 90), contextAt(10, s3, 90), contextAt(20, s2, 40), contextAt(20.1, s2, 95)},
			look:   20.05, seen: []datedAlert{{kind: domain.AlertContextHigh, session: s3, since: seconds(10)}},
			end: 21, want: []datedAlert{
				{kind: domain.AlertContextHigh, session: s3, since: seconds(10)},
				{kind: domain.AlertContextHigh, session: s2, since: seconds(20.1)},
			},
		},
		"two accounts with much of their week used": {
			events: []domain.Event{limitsAt(0, 10, at(hour), 95), ofB(limitsAt(30, 10, at(hour), 95)), hook(40, s1, "Stop")},
			look:   35, seen: bothWeeks, end: 45, want: bothWeeks,
		},
		"a clock that went back a little": {
			events: []domain.Event{hook(100, s3, "Stop"), contextAt(95, s2, 90)},
			look:   94, seen: []datedAlert{},
			end: 96, want: []datedAlert{{kind: domain.AlertContextHigh, session: s2, since: seconds(95)}},
		},
		"the next prompt of a wait that got long enough between two events": {
			events: []domain.Event{hook(0, s1, "PermissionRequest"), hook(30, s1, "PermissionRequest")},
			look:   25, seen: []datedAlert{{kind: domain.AlertNeedsYou, session: s1}},
			end: 35, want: []datedAlert{{kind: domain.AlertNeedsYou, session: s1}},
		},
		// Without news the usage is taken to go on from where it was, so the limit
		// moves away with the time, past the reset.
		"a limit ahead that time alone took away": {
			events: []domain.Event{fiveHourAt(0, 60, 2700), fiveHourAt(300, 65, 2700), fiveHourAt(600, 70, 2700), fiveHourAt(1020, 79, 2700)},
			look:   1010, seen: []datedAlert{},
			end: 1030, want: aheadOf(domain.FiveHourWindow, 600),
		},
		// The flat stretch is too old to count by then.
		"a limit ahead that time alone brought": {
			events: append(slices.Clone(flatThenSteep), hook(12700, s1, "Stop")),
			look:   12650, seen: []datedAlert{},
			end: 12710, want: aheadOf(domain.FiveHourWindow, 12700),
		},
	} {
		t.Run(name, func(t *testing.T) {
			for who, looks := range map[string]func(h *harness){
				"nobody": func(*harness) {},
				"somebody who asks once": func(h *harness) {
					if got := datedAlerts(h.tr.Snapshot()); !slices.Equal(got, tc.seen) {
						t.Errorf("at %s somebody sees %v, want %v", seconds(tc.look), got, tc.seen)
					}
				},
				"a page that is open": func(h *harness) { h.ticker.fire() },
			} {
				h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
				if who == "a page that is open" {
					h.subscribe()
				}
				look := t0.Add(seconds(tc.look))
				for i, e := range tc.events {
					if timeOf(e).After(look) && (i == 0 || !timeOf(tc.events[i-1]).After(look)) {
						h.clock.Set(look)
						looks(h)
					}
					h.clock.Set(timeOf(e))
					h.tr.Apply(e)
				}
				h.clock.Set(t0.Add(seconds(tc.end)))

				if got := datedAlerts(h.tr.Snapshot()); !slices.Equal(got, tc.want) {
					t.Errorf("when %s looks before, the alerts are %v, want %v", who, got, tc.want)
				}
			}
		})
	}
}

// A clock set back while no server ran leaves samples dated after the reading that
// reaches the limit, and nothing then tells since when it has been reached. With the
// date of the limit ahead, a page would take it for that one and not tell of it.
func TestTracker_ALimitReachedAtAnUnknownTimeIsNews(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	resets := at(3 * hour)
	sample := func(sec int, pct float64) domain.Sample {
		return domain.Sample{At: at(sec), UsedPct: pct, ResetsAt: resets}
	}
	h.clock.Set(at(800))
	h.tr.Restore(tracker.Restored{
		Accounts: []domain.Account{{
			Dir: dirA, Limits: domain.Limits{FiveHour: window(70, resets), ObservedAt: at(600)}, AheadSince: domain.WindowTimes{FiveHour: at(300)},
		}},
		Samples: map[domain.ConfigDir]domain.WindowSamples{dirA: {FiveHour: []domain.Sample{sample(0, 50), sample(300, 60), sample(600, 70), sample(900, 70)}}},
	})
	if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(domain.FiveHourWindow, 300); !slices.Equal(got, want) {
		t.Fatalf("alerts %v, want %v", got, want)
	}

	h.applied(fiveHourAt(810, 100, 3*hour))

	if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(domain.FiveHourWindow, 810); !slices.Equal(got, want) {
		t.Errorf("once the limit is reached: alerts %v, want %v", got, want)
	}
	h.applied(fiveHourAt(820, 100, 3*hour))
	if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(domain.FiveHourWindow, 810); !slices.Equal(got, want) {
		t.Errorf("as the limit stays reached: alerts %v, want %v", got, want)
	}
}

func TestTracker_APageHearsOfALimitAheadWithTheEventThatBroughtIt(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	views, _ := h.subscribe()
	var last tracker.View
	for _, line := range []domain.Status{fiveHourAt(0, 50, 1800), fiveHourAt(300, 60, 1800), fiveHourAt(600, 70, 1800)} {
		h.applied(line)
		last = receive(t, views)
	}

	if got, want := datedAlerts(last), aheadOf(domain.FiveHourWindow, 600); !slices.Equal(got, want) {
		t.Errorf("the page was sent the alerts %v, want %v", got, want)
	}
}

// At the limit, another alert tells of it, until the account goes on with credits.
func TestTracker_TheWeeklyThresholdKeepsItsDateAtTheLimit(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	h.tr.SetAccount(domain.Account{Dir: dirA, Auth: domain.AuthSubscription})
	h.applied(weekly(0, 95), weekly(60, 100))
	h.clock.Set(at(90))
	if got := alertsOfKind(h.tr.Snapshot(), domain.AlertWeeklyThreshold); len(got) != 0 {
		t.Fatalf("weekly_threshold alerts %+v at the limit, want none", got)
	}

	h.tr.RecordAPI(request(at(90), s1, "Opus 5.5", 1))
	h.clock.Set(at(100))

	if got := alertsOfKind(h.tr.Snapshot(), domain.AlertWeeklyThreshold); len(got) != 1 || !got[0].Since.Equal(at(0)) {
		t.Errorf("weekly_threshold alerts %+v on credits, want one since %s", got, at(0))
	}
}

// An account has one alert of its limits at a time.
func TestTracker_AWeeklyLimitAheadKeepsItsDateBehindTheFiveHourOne(t *testing.T) {
	const reset = 1800
	for name, tc := range map[string]struct {
		before []domain.Status
		first  []datedAlert
		want   []datedAlert
	}{
		"it was there first": {
			[]domain.Status{limitsAt(0, 90, at(reset), 40), limitsAt(300, 90, at(reset), 41), limitsAt(600, 90, at(reset), 42), limitsAt(900, 100, at(reset), 43)},
			aheadOf(domain.FiveHourWindow, 900), aheadOf(domain.SevenDayWindow, 600),
		},
		"it came later": {
			[]domain.Status{limitsAt(0, 100, at(reset), 40), limitsAt(600, 100, at(reset), 40), limitsAt(1200, 100, at(reset), 41)},
			aheadOf(domain.FiveHourWindow, 0), aheadOf(domain.SevenDayWindow, 1200),
		},
		"both came together": {
			[]domain.Status{limitsAt(0, 50, at(reset), 40), limitsAt(300, 60, at(reset), 41), limitsAt(600, 70, at(reset), 42)},
			aheadOf(domain.FiveHourWindow, 600), aheadOf(domain.SevenDayWindow, 600),
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			h.applied(tc.before...)
			if got := datedAlerts(h.tr.Snapshot()); !slices.Equal(got, tc.first) {
				t.Errorf("before the 5-hour reset the alerts are %v, want %v", got, tc.first)
			}

			h.applied(limitsAt(reset+10, 1, at(reset+5*hour), 44))

			if got := datedAlerts(h.tr.Snapshot()); !slices.Equal(got, tc.want) {
				t.Errorf("after the 5-hour reset the alerts are %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTracker_ALimitAheadInANewWindowIsNews(t *testing.T) {
	const next = 1800 + 5*hour
	first := []domain.Status{fiveHourAt(0, 50, 1800), fiveHourAt(300, 60, 1800), fiveHourAt(600, 70, 1800)}
	gone := append(slices.Clone(first), fiveHourAt(1200, 70, 1800))
	little := []domain.Status{fiveHourAt(0, 1, 17000), fiveHourAt(300, 3, 17000), fiveHourAt(600, 5, 17000)}
	leftOut := fiveHourAt(1810, 0, 0)
	leftOut.Limits.FiveHour = nil
	for name, tc := range map[string]struct {
		first, next []domain.Status
		since       int
	}{
		"after the reset":                      {first, []domain.Status{fiveHourAt(1810, 20, next), fiveHourAt(2110, 40, next), fiveHourAt(2410, 60, next)}, 2410},
		"after the reset, and gone before it":  {gone, []domain.Status{fiveHourAt(1810, 20, next), fiveHourAt(2110, 40, next), fiveHourAt(2410, 60, next)}, 2410},
		"after the reset, which a line showed": {first, []domain.Status{leftOut, fiveHourAt(1820, 20, next), fiveHourAt(2120, 40, next), fiveHourAt(2420, 60, next)}, 2420},
		"cleared early, with the reset it had": {first, []domain.Status{fiveHourAt(700, 5, 1800), fiveHourAt(1000, 40, 1800), fiveHourAt(1300, 80, 1800)}, 1300},
		"cleared early, with little used":      {little, []domain.Status{fiveHourAt(700, 4, 17100), fiveHourAt(1000, 9, 17100)}, 1000},
	} {
		for which, inWindow := range inEachWindow {
			t.Run(name+", "+string(which), func(t *testing.T) {
				h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
				read := func(lines []domain.Status) []datedAlert {
					for _, line := range lines {
						h.applied(inWindow(line))
					}
					return datedAlerts(h.tr.Snapshot())
				}
				if got, want := read(tc.first[:3]), aheadOf(which, 600); !slices.Equal(got, want) {
					t.Fatalf("in the first window the alerts are %v, want %v", got, want)
				}

				read(tc.first[3:])

				if got, want := read(tc.next), aheadOf(which, tc.since); !slices.Equal(got, want) {
					t.Errorf("in the next one the alerts are %v, want %v", got, want)
				}
			})
		}
	}
}

// At the edge, a reading can bring a limit ahead and the next one take it away.
// This one is ahead for the last time at 2700 s.
func TestTracker_ALimitThatIsSoonAheadAgainKeepsItsDate(t *testing.T) {
	const resets = 9000
	for name, tc := range map[string]struct{ flatUntil, back, since int }{
		"after half an hour":                 {4200, 4500, 600},
		"after longer":                       {4200, 4501, 4501},
		"after longer, with readings so far": {4800, 4801, 4801},
		"after longer, with none since":      {3000, 4501, 4501},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			h.applied(fiveHourAt(0, 50, resets), fiveHourAt(300, 60, resets))
			for sec := 600; sec <= tc.flatUntil; sec += 300 {
				h.applied(fiveHourAt(sec, 70, resets))
				var want []datedAlert
				if sec < 3000 {
					want = aheadOf(domain.FiveHourWindow, 600)
				}
				if got := datedAlerts(h.tr.Snapshot()); !slices.Equal(got, want) {
					t.Errorf("at %d s: alerts %v, want %v", sec, got, want)
				}
			}

			h.applied(fiveHourAt(tc.back, 99, resets))

			if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(domain.FiveHourWindow, tc.since); !slices.Equal(got, want) {
				t.Errorf("once it is back: alerts %v, want %v", got, want)
			}
		})
	}
}

func TestTracker_RecordsSinceWhenALimitIsAhead(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	h.applied(
		limitsAt(0, 50, at(1800), 40), limitsAt(300, 60, at(1800), 41), limitsAt(600, 70, at(1800), 42),
		limitsAt(900, 80, at(1800), 43), limitsAt(1200, 100, at(1800), 44),
	)

	_, accounts, _, _ := h.rec.recorded()
	var ahead []domain.WindowTimes
	for _, a := range accounts {
		ahead = append(ahead, a.AheadSince)
	}
	want := []domain.WindowTimes{{}, {FiveHour: at(600), SevenDay: at(600)}, {SevenDay: at(600)}}
	if got := slices.Compact(ahead); !slices.Equal(got, want) {
		t.Errorf("recorded limits ahead since %v, want %v", got, want)
	}
}
