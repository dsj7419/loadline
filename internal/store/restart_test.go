package store_test

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

const days = 86400

// heldTicker never runs what it is given: the tests take each view they read.
type heldTicker struct{}

func (heldTicker) AfterFunc(time.Duration, func()) func() bool { return func() bool { return true } }

// creditsRun is one stretch of an account's usage, as a tracker sees it.
type creditsRun struct {
	grants []domain.CreditGrant
	// play drives the tracker, from the account's sign-in to just before
	// the restart.
	play func(c *clocktest.Clock, tr *tracker.Tracker)
	// check holds the tracker that never restarted, under a thirty-day
	// retention, to what the scenario says it reports, so that two trackers
	// wrong alike cannot pass.
	check func(t *testing.T, credits *tracker.CreditsView)
}

// newCreditsTracker is a tracker as the server sets one up for a history
// that keeps retentionDays.
func newCreditsTracker(t *testing.T, c *clocktest.Clock, grants []domain.CreditGrant, retentionDays int, rec tracker.Recorder) *tracker.Tracker {
	t.Helper()
	tr := tracker.New(c.Now, tracker.Config{
		Accounts:    map[domain.ConfigDir]domain.AccountConfig{dirA: {Credits: grants}},
		HistoryDays: retentionDays,
		Alerts:      domain.AlertConfig{WeeklyPct: 90, ContextPct: 85, NeedsYouAfter: 20 * time.Second},
		Location:    time.UTC,
		Ticker:      heldTicker{},
	}, rec)
	t.Cleanup(tr.Close)
	return tr
}

// signIn starts the scenario at sec with dirA signed in to a subscription,
// the only kind of account that has usage credits.
func signIn(c *clocktest.Clock, tr *tracker.Tracker, sec int) {
	c.Set(at(sec))
	tr.SetAccount(domain.Account{Dir: dirA, Auth: domain.AuthSubscription})
}

func limitsLine(sec int, sevenDay *domain.Window) domain.Status {
	return domain.Status{At: at(sec), Dir: dirA, Session: s1, Limits: domain.Limits{SevenDay: sevenDay, ObservedAt: at(sec)}}
}

func callAt(sec int, costUSD float64) domain.APIRequest {
	return domain.APIRequest{At: at(sec), Session: s1, Model: opus, Input: 100, Output: 50, CostUSD: costUSD}
}

// creditsState is what the page shows of dirA's credits: the account's
// credits and the credit alerts.
func creditsState(t *testing.T, v tracker.View) (credits *tracker.CreditsView, page string) {
	t.Helper()
	var alerts []tracker.AlertView
	for _, a := range v.Alerts {
		if a.Kind == domain.AlertCreditsActive || a.Kind == domain.AlertCreditsLow {
			alerts = append(alerts, a)
		}
	}
	for _, a := range v.Accounts {
		if a.Dir == dirA {
			credits = a.Credits
		}
	}
	data, err := json.Marshal(struct {
		Credits *tracker.CreditsView `json:"credits"`
		Alerts  []tracker.AlertView  `json:"alerts"`
	}{credits, alerts})
	if err != nil {
		t.Fatalf("encode the credits: %v", err)
	}
	return credits, string(data)
}

// A span on credits that opened before the days the history keeps and reset
// within them, with a call made inside it, and a long stretch at a limit
// whose reset is unknown.
var creditsRuns = map[string]creditsRun{
	"a span opened before the days kept holds a call made within them": {
		grants: []domain.CreditGrant{{USD: 20, AddedAt: at(-40 * days)}},
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			signIn(c, tr, -31*days)
			tr.Apply(limitsLine(-31*days, &domain.Window{UsedPct: 100, ResetsAt: at(-24 * days)}))
			c.Set(at(-29 * days))
			tr.RecordAPI(callAt(-29*days, 5))
			tr.Snapshot()
			c.Set(at(-23 * days))
			tr.Apply(limitsLine(-23*days, &domain.Window{UsedPct: 40, ResetsAt: at(-17 * days)}))
			tr.Snapshot()
		},
		check: func(t *testing.T, credits *tracker.CreditsView) {
			t.Helper()
			if credits == nil || credits.SpentUSD != 5 || credits.RemainingUSD != 15 {
				t.Errorf("credits %+v, want the $5 spent 29 days ago still counted", credits)
			}
		},
	},
	"a long stretch at a limit with no known reset keeps its start": {
		grants: []domain.CreditGrant{{USD: 100, AddedAt: at(-40 * days)}},
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			signIn(c, tr, -31*days)
			for d := -31; d <= 0; d++ {
				c.Set(at(d * days))
				tr.Apply(limitsLine(d*days, &domain.Window{UsedPct: 100}))
				tr.RecordAPI(callAt(d*days+10, 1))
				tr.Snapshot()
			}
		},
		check: func(t *testing.T, credits *tracker.CreditsView) {
			t.Helper()
			if credits == nil || !credits.Active || !time.Time(credits.OnCreditsSince).Equal(at(-31*days)) || credits.SpentUSD != 30 {
				t.Errorf("credits %+v, want $30 spent over the 30 days kept, on credits since %v", credits, at(-31*days))
			}
		},
	},
}

// restartAt is when the server restarts in these tests.
var restartAt = at(60)

// restart plays run on a tracker that records to a new history keeping
// retentionDays, lets prune have the history as the downtime left it, and
// restarts: it restores a new tracker from what the history loads at restartAt,
// an hour less than the server would load. It returns the credits the tracker
// that ran on shows at restartAt, and what the page shows of them from both
// trackers.
func restart(t *testing.T, run creditsRun, retentionDays int, prune func(t *testing.T, s *store.SQLite, since time.Time)) (ranOn *tracker.CreditsView, ranOnPage, restartedPage string) {
	t.Helper()
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	clock := clocktest.New(time.Time{})
	live := newCreditsTracker(t, clock, run.grants, retentionDays, rec)
	run.play(clock, live)
	closeRecorder(t, rec)
	if rec.Dropped() != 0 || rec.Errors() != 0 {
		t.Fatalf("the history missed %d changes and lost %d", rec.Dropped(), rec.Errors())
	}
	clock.Set(restartAt)
	ranOn, ranOnPage = creditsState(t, live.Snapshot())

	since := restartAt.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	prune(t, s, since)
	restarted := newCreditsTracker(t, clock, run.grants, retentionDays, nil)
	restarted.Restore(load(t, s, since))
	_, restartedPage = creditsState(t, restarted.Snapshot())
	return ranOn, ranOnPage, restartedPage
}

func TestRestart_RebuildsTheCreditsTheTrackerHeld(t *testing.T) {
	histories := map[string]func(t *testing.T, s *store.SQLite, since time.Time){
		"pruned at the restart": func(t *testing.T, s *store.SQLite, since time.Time) {
			t.Helper()
			must(t, s.Prune(t.Context(), since))
		},
		"pruned a day before": func(t *testing.T, s *store.SQLite, since time.Time) {
			t.Helper()
			must(t, s.Prune(t.Context(), since.Add(-24*time.Hour)))
		},
		"not pruned since": notPruned,
	}
	for name, run := range creditsRuns {
		for history, prune := range histories {
			t.Run(name+", "+history, func(t *testing.T) {
				ranOn, want, got := restart(t, run, 30, prune)

				run.check(t, ranOn)
				if got != want {
					t.Errorf("after the restart\n got %s\nwant %s, as the tracker that ran on has it", got, want)
				}
			})
		}
	}
}

// A history kept for fewer than thirty days holds fewer days of spend, and
// the tracker counts no more than it, so a restart changes nothing.
func TestRestart_CreditsCountTheDaysTheHistoryKeeps(t *testing.T) {
	run := creditsRuns["a long stretch at a limit with no known reset keeps its start"]

	ranOn, want, got := restart(t, run, 7, func(t *testing.T, s *store.SQLite, since time.Time) {
		t.Helper()
		must(t, s.Prune(t.Context(), since))
	})

	if ranOn == nil || ranOn.SpentUSD != 7 || ranOn.Days != 7 || !time.Time(ranOn.OnCreditsSince).Equal(at(-31*days)) {
		t.Errorf("credits %+v, want $7 spent over the 7 days kept, on credits since %v", ranOn, at(-31*days))
	}
	if got != want {
		t.Errorf("after the restart\n got %s\nwant %s, as the tracker that ran on has it", got, want)
	}
}

// limitReachedAt is when atTheLimitWithOneCall's account reaches its limit,
// ten seconds into a minute.
const limitReachedAt = -110

// atTheLimitWithOneCall is an account that reaches its weekly limit, where it
// stays, and makes one call, which began at beganSec and ended at endedSec,
// after the limit. It has no credits recorded.
func atTheLimitWithOneCall(beganSec, endedSec int, check func(t *testing.T, credits *tracker.CreditsView)) creditsRun {
	return creditsRun{
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			signIn(c, tr, -600)
			tr.Apply(limitsLine(-600, &domain.Window{UsedPct: 99, ResetsAt: at(5 * days)}))
			c.Set(at(limitReachedAt))
			tr.Apply(limitsLine(limitReachedAt, &domain.Window{UsedPct: 100, ResetsAt: at(5 * days)}))
			c.Set(at(endedSec))
			call := callAt(endedSec, 2)
			call.DurationMS = int64(endedSec-beganSec) * 1000
			tr.RecordAPI(call)
		},
		check: check,
	}
}

func notPruned(*testing.T, *store.SQLite, time.Time) {}

// assertARestartChangesNothing checks that the tracker that ran on shows what
// run says, and that one restored from the history shows the same.
func assertARestartChangesNothing(t *testing.T, run creditsRun) {
	t.Helper()
	ranOn, want, got := restart(t, run, 30, notPruned)
	run.check(t, ranOn)
	if got != want {
		t.Errorf("after the restart\n got %s\nwant %s, as the tracker that ran on has it", got, want)
	}
}

// The usual end of a day's work at the limit: the last call ends just after
// it, nobody works on, and the idle server exits. The next one knows from its
// history alone that the call began before the limit.
func TestTracker_ACallUnderWayAtTheLimitStaysOffCreditsAfterARestart(t *testing.T) {
	for name, endedSec := range map[string]int{
		"ended in the limit's minute": limitReachedAt + 20,
		"ended in a later minute":     limitReachedAt + 80,
	} {
		t.Run(name, func(t *testing.T) {
			run := atTheLimitWithOneCall(limitReachedAt-240, endedSec, func(t *testing.T, credits *tracker.CreditsView) {
				t.Helper()
				if credits != nil {
					t.Errorf("credits %+v, want none: the call began before the limit", credits)
				}
			})

			assertARestartChangesNothing(t, run)
		})
	}
}

func TestTracker_ACallBegunAfterTheLimitStaysOnCreditsAfterARestart(t *testing.T) {
	for name, endedSec := range map[string]int{
		"ended in the limit's minute": limitReachedAt + 20,
		"ended in a later minute":     limitReachedAt + 80,
	} {
		t.Run(name, func(t *testing.T) {
			run := atTheLimitWithOneCall(limitReachedAt+10, endedSec, func(t *testing.T, credits *tracker.CreditsView) {
				t.Helper()
				if credits == nil || !credits.Active || !time.Time(credits.OnCreditsSince).Equal(at(limitReachedAt)) {
					t.Errorf("credits %+v, want on credits since %v", credits, at(limitReachedAt))
				}
			})

			assertARestartChangesNothing(t, run)
		})
	}
}

func TestRestart_ACheckStaysNoSignOfCredits(t *testing.T) {
	for name, mark := range map[string]func(r *domain.APIRequest){
		"a check":             func(r *domain.APIRequest) { r.Check = true },
		"a reply that failed": func(r *domain.APIRequest) { r.Failed = true },
	} {
		t.Run(name, func(t *testing.T) {
			assertARestartChangesNothing(t, creditsRun{
				play: func(c *clocktest.Clock, tr *tracker.Tracker) {
					signIn(c, tr, -600)
					tr.Apply(limitsLine(-600, &domain.Window{UsedPct: 100, ResetsAt: at(5 * days)}))
					c.Set(at(-300))
					call := callAt(-300, 2)
					mark(&call)
					tr.RecordAPI(call)
				},
				check: func(t *testing.T, credits *tracker.CreditsView) {
					t.Helper()
					if credits != nil {
						t.Errorf("credits %+v, want none", credits)
					}
				},
			})
		})
	}
}

// run has a new tracker go through one run of the server over s, at sec: it
// restores what the history kept and records what play does. It returns what
// the tracker shows at the end.
func run(t *testing.T, s *store.SQLite, sec int, play func(tr *tracker.Tracker)) tracker.View {
	t.Helper()
	return runFrom(t, s, sec, func(_ *clocktest.Clock, tr *tracker.Tracker) { play(tr) })
}

// runFrom is run for a server that starts at sec and goes on from there.
func runFrom(t *testing.T, s *store.SQLite, sec int, play func(c *clocktest.Clock, tr *tracker.Tracker)) tracker.View {
	t.Helper()
	clock := clocktest.New(time.Time{})
	clock.Set(at(sec))
	restored, _, err := s.Load(t.Context(), at(sec-30*days))
	must(t, err)
	rec, _ := newRecorder(t, s)
	tr := newCreditsTracker(t, clock, nil, 30, rec)
	tr.Restore(restored)
	play(clock, tr)
	v := tr.Snapshot()
	closeRecorder(t, rec)
	return v
}

// The accounts share their transcripts, so a session can end on one and go on
// at once on another.
func TestRestart_ASessionOnTwoAccountsInOneMinuteLeavesEachItsUsage(t *testing.T) {
	type call struct {
		dir domain.ConfigDir
		usd float64
	}
	for name, tt := range map[string]struct {
		calls        []call
		wantA, wantB float64
	}{
		"from A to B":          {calls: []call{{dirA, 2}, {dirB, 3}}, wantA: 2, wantB: 3},
		"from B to A":          {calls: []call{{dirB, 3}, {dirA, 2}}, wantA: 2, wantB: 3},
		"from A to B and back": {calls: []call{{dirA, 2}, {dirB, 3}, {dirA, 4}}, wantA: 6, wantB: 3},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			ranOn := run(t, s, 51, func(tr *tracker.Tracker) {
				for i, c := range tt.calls {
					tr.Apply(domain.Status{At: at(10 * i), Session: s1, Dir: c.dir, PID: 11 + i})
					tr.RecordAPI(callAt(10*i+5, c.usd))
				}
			})

			restarted := run(t, s, 52, func(*tracker.Tracker) {})

			for when, v := range map[string]tracker.View{"before the restart": ranOn, "after it": restarted} {
				if a, b := v.Accounts[0], v.Accounts[1]; a.Dir != dirA || a.SpendTodayUSD != tt.wantA || b.SpendTodayUSD != tt.wantB {
					t.Errorf("%s: $%v on %s and $%v on %s, want $%v and $%v", when, a.SpendTodayUSD, a.Dir, b.SpendTodayUSD, b.Dir, tt.wantA, tt.wantB)
				}
			}
		})
	}
}

// heard is a status line at sec of the process pid, which has spent apiSec on API
// calls and reports the week at pct.
func heard(sec int, id domain.SessionID, pid, apiSec int, pct float64) domain.Status {
	st := limitsLine(sec, &domain.Window{UsedPct: pct, ResetsAt: at(4 * days)})
	st.Session, st.PID, st.APIDurationMS = id, pid, int64(apiSec)*1000
	return st
}

// The week was at 100% and was then cleared before its reset. s1 has been idle
// since before that, and s2 has told of it. After each restart one of them says
// what it heard last.
func TestRestart_TheWeekIsWhatTheNewestResponseSaid(t *testing.T) {
	const idle, busy = 11, 22
	clearedEarly := []domain.Status{
		heard(0, s1, idle, 50, 90), heard(60, s1, idle, 60, 100),
		heard(70, s2, busy, 5, 100), heard(120, s2, busy, 10, 5),
	}
	type restarted struct {
		lines []domain.Status
		want  float64
	}
	after := func(want float64, lines ...domain.Status) restarted { return restarted{lines, want} }
	for name, tc := range map[string]struct {
		before []domain.Status
		after  []restarted
	}{
		"an idle session": {clearedEarly, []restarted{
			after(5, heard(200, s1, idle, 60, 100)), after(5, heard(260, s1, idle, 60, 100)), after(5, heard(320, s2, busy, 10, 5)),
		}},
		"an idle session that no response is known of": {
			[]domain.Status{heard(0, s1, idle, 60, 100), heard(70, s2, busy, 5, 100), heard(120, s2, busy, 10, 5)},
			[]restarted{after(5, heard(200, s1, idle, 60, 100)), after(5, heard(260, s1, idle, 60, 100))},
		},
		"an idle process of the session that told of it": {
			[]domain.Status{heard(0, s1, idle, 50, 90), heard(60, s1, idle, 60, 100), heard(70, s1, busy, 5, 100), heard(120, s1, busy, 10, 5)},
			[]restarted{after(5, heard(200, s1, idle, 60, 100))},
		},
		"one with a response meanwhile, at the limit": {clearedEarly, []restarted{
			after(100, heard(200, s1, idle, 70, 100), heard(205, s2, busy, 10, 5)), after(100, heard(260, s2, busy, 10, 5)),
		}},
		"one with a response meanwhile, lower still": {clearedEarly, []restarted{
			after(5, heard(200, s1, idle, 70, 3)), after(5, heard(260, s1, idle, 70, 3)),
			after(3, heard(320, s1, idle, 70, 3), heard(330, s1, idle, 75, 3)),
		}},
		"the first response known of comes meanwhile": {
			[]domain.Status{heard(0, s1, idle, 60, 100), heard(70, s2, busy, 5, 100), heard(120, s2, busy, 10, 5)},
			[]restarted{
				after(100, heard(200, s1, idle, 62, 100)), after(7, heard(260, s2, busy, 10, 5), heard(270, s2, busy, 14, 7)),
				after(7, heard(320, s1, idle, 62, 100)),
			},
		},
		"one refused at the limit meanwhile": {
			[]domain.Status{heard(0, s1, idle, 50, 97), heard(60, s1, idle, 60, 98), heard(70, s2, busy, 5, 98), heard(120, s2, busy, 10, 99)},
			[]restarted{after(100, heard(200, s1, idle, 60, 100))},
		},
		"one refused at the limit before that": {
			[]domain.Status{heard(0, s1, idle, 50, 97), heard(60, s1, idle, 60, 98), heard(70, s2, busy, 5, 98), heard(120, s2, busy, 10, 99), heard(130, s1, idle, 60, 100)},
			[]restarted{
				after(100, heard(200, s2, busy, 10, 99)), after(100, heard(260, s1, idle, 60, 100)), after(5, heard(320, s2, busy, 10, 99), heard(330, s2, busy, 12, 5)),
			},
		},
		"one resumed meanwhile, counting on":  {clearedEarly, []restarted{after(100, heard(200, s1, 33, 60, 100))}},
		"one resumed meanwhile, from nothing": {clearedEarly, []restarted{after(100, heard(200, s1, 33, 3, 100))}},
		"a session begun meanwhile":           {clearedEarly, []restarted{after(100, heard(200, "s9", 33, 3, 100))}},
		"one that names no process": {
			[]domain.Status{heard(0, s1, 0, 50, 90), heard(60, s1, 0, 60, 100), heard(70, s2, busy, 5, 100), heard(120, s2, busy, 10, 5)},
			[]restarted{after(100, heard(200, s1, 0, 60, 100))},
		},
		"one that reports no API time": {
			[]domain.Status{heard(60, s1, idle, 0, 100), heard(70, s2, busy, 5, 100), heard(120, s2, busy, 10, 5)},
			[]restarted{after(100, heard(200, s1, idle, 0, 100))},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			play := func(lines []domain.Status) tracker.View {
				start := int(lines[0].At.Sub(at(0)).Seconds()) - 1
				return runFrom(t, s, start, func(c *clocktest.Clock, tr *tracker.Tracker) {
					for _, line := range lines {
						c.Set(line.At)
						tr.Apply(line)
					}
				})
			}
			play(tc.before)
			for i, r := range tc.after {
				v := play(r.lines)

				if got := v.Accounts[0].SevenDay; got == nil || got.UsedPct != r.want {
					t.Errorf("after restart %d the week is at %+v, want %v%%", i+1, got, r.want)
				}
				if reached := len(v.Alerts) > 0; reached != (r.want == 100) {
					t.Errorf("after restart %d the alerts are %+v, want one only at 100%%", i+1, v.Alerts)
				}
			}
		})
	}
}

// s1 was refused at the limit while no server ran, so after the last response
// known of it. Once the history has what it said, saying it again is old news. So
// the limit must be there first.
func TestRestart_ALimitReachedStaysWhereverTheHistoryBreaksOff(t *testing.T) {
	refused := heard(200, s1, 11, 60, 100)
	for stops := 0; ; stops++ {
		s, _ := openStore(t)
		runFrom(t, s, 0, func(c *clocktest.Clock, tr *tracker.Tracker) {
			for _, line := range []domain.Status{heard(0, s1, 11, 50, 97), heard(60, s1, 11, 60, 98), heard(70, s2, 22, 5, 98), heard(120, s2, 22, 10, 99)} {
				c.Set(line.At)
				tr.Apply(line)
			}
		})
		clock, left := clocktest.New(time.Time{}), stops
		clock.Set(refused.At)
		tr, rec := restartedFrom(t, s, clock, func(rec tracker.Recorder) tracker.Recorder { return cutOff{rec, &left} })
		tr.Apply(refused)
		closeRecorder(t, rec)
		if left > 0 {
			break
		}

		v := run(t, s, 260, func(tr *tracker.Tracker) { tr.Apply(heard(260, s1, 11, 60, 100)) })
		if got := v.Accounts[0].SevenDay; got == nil || got.UsedPct != 100 {
			t.Errorf("stopped after change %d: the week is at %+v, want 100%%", stops, got)
		}
	}
}

// A page that stays open takes an alert with another date for a new one. The week
// is ahead since 600 s, and at 1200 s the 5-hour limit is reached and hides it.
func TestRestart_ALimitAheadKeepsItsDate(t *testing.T) {
	line := func(sec int, fiveHour, sevenDay float64) domain.Status {
		st := limitsLine(sec, &domain.Window{UsedPct: sevenDay, ResetsAt: at(4 * days)})
		st.Limits.FiveHour = &domain.Window{UsedPct: fiveHour, ResetsAt: at(3000)}
		return st
	}
	s, _ := openStore(t)
	for i, r := range []struct {
		from  int
		lines []domain.Status
		until int
		want  []int
	}{
		{0, []domain.Status{line(0, 90, 40), line(300, 90, 41), line(600, 90, 42)}, 660, []int{600}},
		{700, nil, 700, []int{600}},
		{800, []domain.Status{line(900, 90, 43), line(1200, 100, 44)}, 1260, []int{1200}},
		{1300, nil, 1300, []int{1200}},
		{3060, nil, 3060, []int{600}},
		// Two hours without a reading tell nothing of how the usage goes on.
		{9000, nil, 9000, nil},
		{9100, []domain.Status{line(9200, 90, 50), line(9500, 90, 52), line(9800, 90, 54)}, 9860, []int{9800}},
	} {
		v := runFrom(t, s, r.from, func(c *clocktest.Clock, tr *tracker.Tracker) {
			for _, line := range r.lines {
				c.Set(line.At)
				tr.Apply(line)
			}
			c.Set(at(r.until))
		})

		var got []int
		for _, a := range v.Alerts {
			got = append(got, int(a.Since.Sub(at(0)).Seconds()))
		}
		if !slices.Equal(got, r.want) {
			t.Errorf("run %d, at %d s: the alerts are since %v, want %v", i+1, r.until, got, r.want)
		}
	}
}

// The week is ahead since 600 s, and then nothing comes in for a while. Whoever
// has a page open on Friday is to hear of it on Monday again.
func TestRestart_ALimitAheadIsNewAfterALongBreak(t *testing.T) {
	line := func(sec int, usedPct float64) domain.Status {
		return limitsLine(sec, &domain.Window{UsedPct: usedPct, ResetsAt: at(4 * days)})
	}
	before := []domain.Status{line(0, 40), line(300, 42), line(600, 44)}
	for name, tc := range map[string]struct {
		back  int
		since func(back int) int
	}{
		"an hour":     {600 + 3600, func(int) int { return 600 }},
		"three hours": {600 + 3*3600, func(back int) int { return back + 600 }},
		"nine hours":  {600 + 9*3600, func(back int) int { return back + 600 }},
		"three days":  {600 + 3*days, func(back int) int { return back + 600 }},
	} {
		after := []domain.Status{line(tc.back, 46), line(tc.back+300, 48), line(tc.back+600, 50)}
		for server, runs := range map[string][][]domain.Status{"ran on": {append(slices.Clone(before), after...)}, "restarted": {before, after}} {
			t.Run(name+", the server "+server, func(t *testing.T) {
				s, _ := openStore(t)
				var v tracker.View
				for _, lines := range runs {
					v = runFrom(t, s, int(lines[0].At.Sub(at(0)).Seconds()), func(c *clocktest.Clock, tr *tracker.Tracker) {
						for _, line := range lines {
							c.Set(line.At)
							tr.Apply(line)
						}
					})
				}

				if want := at(tc.since(tc.back)); len(v.Alerts) != 1 || !v.Alerts[0].Since.Equal(want) {
					t.Errorf("alerts %+v, want one since %s", v.Alerts, want)
				}
			})
		}
	}
}

// The limit is ahead since 600 s, and by the last reading, at 3000 s, no more. The
// account itself is kept as of 600 s, as its limits have not moved since.
func TestRestart_ALimitThatIsSoonAheadAgainKeepsItsDate(t *testing.T) {
	const resets = 9000
	line := func(sec int, usedPct float64, resetsAt int) domain.Status {
		st := limitsLine(sec, nil)
		st.Limits.FiveHour = &domain.Window{UsedPct: usedPct, ResetsAt: at(resetsAt)}
		return st
	}
	flat := func(from, to int) (lines []domain.Status) {
		for sec := from; sec <= to; sec += 300 {
			lines = append(lines, line(sec, 70, resets))
		}
		return lines
	}
	for name, tc := range map[string]struct {
		from  int
		lines []domain.Status
		want  int
	}{
		"half an hour after the last reading": {4500, append(flat(4600, 4600), line(4800, 89, resets)), 600},
		"longer after it":                     {4500, append(flat(4600, 4600), line(4801, 89, resets)), 4801},
		"in a new window": {
			9100, []domain.Status{line(9200, 10, resets+18000), line(9500, 40, resets+18000), line(9800, 70, resets+18000)}, 9800,
		},
	} {
		for _, window := range []domain.LimitWindow{domain.FiveHourWindow, domain.SevenDayWindow} {
			t.Run(name+", "+string(window), func(t *testing.T) {
				s, _ := openStore(t)
				apply := func(lines []domain.Status) func(*clocktest.Clock, *tracker.Tracker) {
					return func(c *clocktest.Clock, tr *tracker.Tracker) {
						for _, line := range lines {
							if window == domain.SevenDayWindow {
								line.Limits.FiveHour, line.Limits.SevenDay = nil, line.Limits.FiveHour
							}
							c.Set(line.At)
							tr.Apply(line)
						}
					}
				}
				before := runFrom(t, s, 0, apply(append([]domain.Status{line(0, 50, resets), line(300, 60, resets)}, flat(600, 3000)...)))
				if len(before.Alerts) != 0 {
					t.Fatalf("before the restart: alerts %+v, want none", before.Alerts)
				}

				v := runFrom(t, s, tc.from, apply(tc.lines))

				if len(v.Alerts) != 1 || !v.Alerts[0].Since.Equal(at(tc.want)) {
					t.Errorf("alerts %+v, want one since %s", v.Alerts, at(tc.want))
				}
			})
		}
	}
}

// Nothing else tells how much is spent behind a gateway, and while nobody works
// there no status line comes for a long time.
func TestRestart_ASpendLimitStandsAsLongAsWithoutOne(t *testing.T) {
	const reported, spent = 600, 300
	report := func(sec int, usedUSD float64, resetsAt time.Time) domain.Status {
		return domain.Status{
			At: at(sec), Dir: dirA, Session: s1, PID: 4242,
			SpendLimit: &domain.SpendLimit{UsedUSD: usedUSD, LimitUSD: 50, ResetsAt: resetsAt},
		}
	}
	for name, tc := range map[string]struct {
		resetsAt time.Time
		ends     int
	}{
		"an hour after the report": {ends: reported + 3600},
		"with its period":          {resetsAt: at(reported + 900), ends: reported + 900},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			run(t, s, reported, func(tr *tracker.Tracker) {
				for _, e := range []domain.Status{
					report(spent-100, 39, tc.resetsAt), report(spent, 40, tc.resetsAt), report(reported, 45, tc.resetsAt),
				} {
					tr.Apply(e)
				}
			})

			for _, sec := range []int{reported + 1, tc.ends - 1, tc.ends} {
				v := run(t, s, sec, func(*tracker.Tracker) {})

				if sec == tc.ends {
					if v.Accounts[0].Credits != nil || len(v.Alerts) != 0 {
						t.Errorf("restarted at %d s: credits %+v and alerts %+v, want none", sec, v.Accounts[0].Credits, v.Alerts)
					}
					continue
				}
				want := tracker.CreditsView{BalanceUSD: 50, SpentUSD: 45, RemainingUSD: 5, Days: 30, Source: domain.CreditSourceReported}
				if got := v.Accounts[0].Credits; got == nil || *got != want {
					t.Errorf("restarted at %d s: credits %+v, want %+v", sec, got, want)
				}
				if len(v.Alerts) != 1 || v.Alerts[0].Kind != domain.AlertCreditsLow || !v.Alerts[0].Since.Equal(at(spent)) {
					t.Errorf("restarted at %d s: alerts %+v, want the one since %s", sec, v.Alerts, at(spent))
				}
			}
		})
	}
}

// A page that is open throughout knows an alert by its date, so each time at a limit
// has one of its own, and keeps it.
func TestRestart_TheAlertOfALimitReachedKeepsItsDate(t *testing.T) {
	// reading is what a status line says of both windows.
	type reading struct {
		sec            int
		fiveHour, week float64
	}
	const firstReset, secondReset = 2 * 3600, 7 * 3600
	show := func(c *clocktest.Clock, tr *tracker.Tracker, readings ...reading) (v tracker.View) {
		for _, r := range readings {
			resets := firstReset
			if r.sec >= firstReset {
				resets = secondReset
			}
			c.Set(at(r.sec))
			tr.Apply(domain.Status{At: at(r.sec), Dir: dirA, Session: s1, Limits: domain.Limits{
				FiveHour:   &domain.Window{UsedPct: r.fiveHour, ResetsAt: at(resets)},
				SevenDay:   &domain.Window{UsedPct: r.week, ResetsAt: at(5 * days)},
				ObservedAt: at(r.sec),
			}})
			v = tr.Snapshot()
		}
		return v
	}
	for name, tc := range map[string]struct {
		before []reading
		after  reading
		want   int
	}{
		"still at it":                    {before: []reading{{0, 90, 20}, {600, 100, 20}, {1200, 100, 20}}, after: reading{1800, 100, 20}, want: 600},
		"still at the weekly one":        {before: []reading{{0, 20, 95}, {600, 20, 100}, {1200, 20, 100}}, after: reading{1800, 20, 100}, want: 600},
		"on pace to reach it before":     {before: []reading{{0, 10, 20}, {600, 40, 20}, {1200, 70, 20}, {1800, 100, 20}}, after: reading{2400, 100, 20}, want: 1800},
		"reached as the server was away": {before: []reading{{0, 10, 20}, {600, 40, 20}, {1200, 70, 20}}, after: reading{1800, 100, 20}, want: 1800},
		"reached again after its reset":  {before: []reading{{0, 90, 20}, {600, 100, 20}}, after: reading{firstReset, 100, 20}, want: firstReset},
		"the other one ahead since then": {before: []reading{{5400, 90, 20}, {6000, 100, 30}, {6600, 100, 40}}, after: reading{firstReset, 0, 50}, want: 6600},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			rec, _ := newRecorder(t, s)
			clock := clocktest.New(at(0))
			ranOn := newCreditsTracker(t, clock, nil, 30, rec)
			show(clock, ranOn, tc.before...)
			closeRecorder(t, rec)
			restarted := newCreditsTracker(t, clock, nil, 30, nil)
			restarted.Restore(load(t, s, at(-30*days)))

			for when, v := range map[string]tracker.View{
				"from the server that ran on": show(clock, ranOn, tc.after),
				"after a restart":             show(clock, restarted, tc.after),
			} {
				if len(v.Alerts) != 1 || v.Alerts[0].Kind != domain.AlertRunsOut || !v.Alerts[0].Since.Equal(at(tc.want)) {
					t.Errorf("%s: alerts %+v, want one %s since %s", when, v.Alerts, domain.AlertRunsOut, at(tc.want))
				}
			}
		})
	}
}

// A run that cannot read a session's row keeps nothing of what the session
// does, so the row and its timeline never tell two stories. To the next run
// that can read the row, it is as if the server had been off meanwhile.
func TestRestart_ASessionWhoseRowCouldNotBeReadMeanwhile(t *testing.T) {
	poll := func(status string) []domain.Poll {
		return []domain.Poll{{At: at(7200), Dir: dirA, Session: s1, PID: 4242, Status: status}}
	}
	for name, tt := range map[string]struct {
		before, meanwhile string
		shown             domain.State
		polls             []domain.Poll
		want              []tracker.TransitionView
	}{
		"it ended": {
			before: "PermissionRequest", meanwhile: "SessionEnd", shown: domain.StateEnded,
			want: []tracker.TransitionView{
				{At: at(-3600), State: domain.StateNeedsYou, Reason: "permission prompt"}, {At: at(7200), State: domain.StateEnded, Reason: "lost"},
			},
		},
		"it went idle and is busy again": {
			before: "UserPromptSubmit", meanwhile: "Stop", shown: domain.StateIdle, polls: poll("busy"),
			want: []tracker.TransitionView{{At: at(-3600), State: domain.StateWorking}},
		},
		"it went idle and still is": {
			before: "UserPromptSubmit", meanwhile: "Stop", shown: domain.StateIdle, polls: poll("idle"),
			want: []tracker.TransitionView{{At: at(-3600), State: domain.StateWorking}, {At: at(7200), State: domain.StateIdle}},
		},
	} {
		for _, server := range []string{"on", "off"} {
			t.Run(name+", server "+server, func(t *testing.T) {
				s, path := openStore(t)
				db := rawDB(t, path)
				hook := func(name string, sec int) func(*tracker.Tracker) {
					return func(tr *tracker.Tracker) {
						tr.Apply(domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: name})
					}
				}
				run(t, s, -3600, hook(tt.before, -3600))
				if server == "on" {
					execDB(t, db, `UPDATE sessions SET kind = 'remote'`)
					if v := run(t, s, 0, hook(tt.meanwhile, 0)); len(v.Sessions) != 1 || v.Sessions[0].State != tt.shown {
						t.Errorf("the run that cannot read the row shows %+v, want s1 %v", v.Sessions, tt.shown)
					}
					execDB(t, db, `UPDATE sessions SET kind = 'interactive'`)
				}

				v := run(t, s, 7200, func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(7200), tt.polls) })

				if len(v.Sessions) != 1 || !reflect.DeepEqual(v.Sessions[0].Timeline, tt.want) {
					t.Fatalf("after its first poll the run shows %+v, want s1 with the timeline %+v", v.Sessions, tt.want)
				}
				if got, last := v.Sessions[0], tt.want[len(tt.want)-1]; got.State != last.State || !got.StateAt.Equal(last.At) {
					t.Errorf("s1 is %v since %v, and its timeline ends in %v at %v", got.State, got.StateAt, last.State, last.At)
				}
				var kept []tracker.TransitionView
				for _, change := range load(t, s, at(-3600)).Timelines[s1] {
					kept = append(kept, tracker.TransitionView{At: change.At, State: change.State, Reason: change.Reason})
				}
				if !reflect.DeepEqual(kept, tt.want) {
					t.Errorf("the history keeps the timeline %+v, want %+v", kept, tt.want)
				}
			})
		}
	}
}

// The end waited in the spool while the server was down. One session, one end: in
// the timeline too, whatever came first.
func TestRestart_ASessionClosedWhileTheServerWasDownHasEndedThen(t *testing.T) {
	list := func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(7200), nil) }
	queue := func(tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(60), Dir: dirA, Session: s1, PID: 4242, Name: "SessionEnd", Reason: "logout"})
	}
	want := []tracker.TransitionView{
		{At: at(0), State: domain.StateNeedsYou, Reason: "permission prompt"}, {At: at(60), State: domain.StateEnded, Reason: "logout"},
	}
	for name, runs := range map[string][]func(*tracker.Tracker){
		"the queue first":               {func(tr *tracker.Tracker) { queue(tr); list(tr) }},
		"the list first":                {func(tr *tracker.Tracker) { list(tr); queue(tr) }},
		"the queue in the run after it": {list, queue},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			run(t, s, 0, func(tr *tracker.Tracker) {
				tr.Apply(domain.Hook{At: at(0), Dir: dirA, Session: s1, PID: 4242, Name: "PermissionRequest"})
			})

			// The last run shows what the history kept.
			for i, play := range append(runs, func(*tracker.Tracker) {}) {
				v := run(t, s, 7200+i, play)
				if i < len(runs)-1 {
					continue
				}
				if len(v.Sessions) != 1 || len(v.Alerts) != 0 {
					t.Fatalf("run %d shows %+v with the alerts %+v, want s1 and none", i, v.Sessions, v.Alerts)
				}
				if got := v.Sessions[0]; got.State != domain.StateEnded || got.Lost || !got.StateAt.Equal(at(60)) || !reflect.DeepEqual(got.Timeline, want) {
					t.Errorf("run %d shows s1 %v since %v, lost %t, with the timeline %+v; want it ended, not lost, with %+v",
						i, got.State, got.StateAt, got.Lost, got.Timeline, want)
				}
			}
		})
	}
}

// The history does not keep the tool a session waits on, neither for itself nor
// within a reason. A session that still waits after a restart shows none until
// it asks again.
func TestRestart_ForgetsWhatASessionWaitsOnUntilItAsksAgain(t *testing.T) {
	s, _ := openStore(t)
	ask := func(sec int, tool string) func(*tracker.Tracker) {
		return func(tr *tracker.Tracker) {
			tr.Apply(domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: "PermissionRequest", ToolName: tool})
		}
	}
	poll := func(tr *tracker.Tracker) {
		tr.ApplyPoll(dirA, at(60), []domain.Poll{{
			At: at(60), Dir: dirA, Session: s1, PID: 4242, Status: "waiting", WaitingFor: "permission prompt",
		}})
	}
	for _, step := range []struct {
		name  string
		sec   int
		play  func(*tracker.Tracker)
		tool  string
		since time.Time
	}{
		{"when it asks", 0, ask(0, "Bash"), "Bash", at(0)},
		{"after a restart, listed as waiting", 60, poll, "", at(0)},
		{"after another, when it asks again", 120, ask(120, "Edit"), "Edit", at(120)},
	} {
		v := run(t, s, step.sec, step.play)
		if len(v.Sessions) != 1 {
			t.Fatalf("%s: %d sessions, want s1", step.name, len(v.Sessions))
		}
		got := v.Sessions[0]
		wantTimeline := []tracker.TransitionView{{At: at(0), State: domain.StateNeedsYou, Reason: "permission prompt"}}
		if got.WaitReason != "permission prompt" || !reflect.DeepEqual(got.Timeline, wantTimeline) {
			t.Errorf("%s: wait reason %q, timeline %+v; want %q, %+v", step.name, got.WaitReason, got.Timeline, "permission prompt", wantTimeline)
		}
		kept := load(t, s, at(-3600))
		if len(kept.Sessions) != 1 || kept.Sessions[0].WaitReason != "permission prompt" ||
			!reflect.DeepEqual(kept.Timelines[s1], []domain.Transition{{At: at(0), State: domain.StateNeedsYou, Reason: "permission prompt"}}) {
			t.Errorf("%s: the history keeps %+v with the timeline %+v, want the reason alone", step.name, kept.Sessions, kept.Timelines[s1])
		}
		if got.State != domain.StateNeedsYou || !got.StateAt.Equal(at(0)) {
			t.Errorf("%s: %v since %v, want needs_you since %v", step.name, got.State, got.StateAt, at(0))
		}
		if got.WaitTool != step.tool || !time.Time(got.WaitSince).Equal(step.since) {
			t.Errorf("%s: waiting on %q since %v, want %q since %v", step.name, got.WaitTool, time.Time(got.WaitSince), step.tool, step.since)
		}
	}
}

// A prompt's hook that the server took but answered too late was spooled as
// well, and a server started since does not know that it has had it.
func TestRestart_AnOlderPromptThatComesInAgainNamesNothing(t *testing.T) {
	s, _ := openStore(t)
	ask := func(sec int, tool string) domain.Hook {
		return domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: "PermissionRequest", ToolName: tool}
	}
	run(t, s, 6, func(tr *tracker.Tracker) { tr.Apply(ask(0, "Bash")); tr.Apply(ask(5, "Edit")) })

	v := run(t, s, 9, func(tr *tracker.Tracker) { tr.Apply(ask(0, "Bash")) })

	if len(v.Sessions) != 1 || v.Sessions[0].State != domain.StateNeedsYou || v.Sessions[0].WaitTool != "" {
		t.Errorf("sessions %+v, want s1 in needs_you, waiting on nothing known", v.Sessions)
	}
}

// The history keeps no time of the last activity. A run that restores a session
// dates it by what the session itself did, however long it was listed after.
func TestTracker_RestoredSessionsTakeTheirLastActivityFromTheirOwnEvents(t *testing.T) {
	record := func(sec int) domain.Poll {
		return domain.Poll{At: at(sec), Dir: dirA, Session: s1, Kind: domain.KindBackground, BgState: "failed", StartedAt: at(-3600)}
	}
	for name, tc := range map[string]struct {
		play func(tr *tracker.Tracker)
		want time.Time
	}{
		"its last status line came before it failed": {
			play: func(tr *tracker.Tracker) {
				tr.Apply(domain.Status{At: at(-90), Dir: dirA, Session: s1})
				tr.ApplyPoll(dirA, at(-60), []domain.Poll{record(-60)})
				tr.ApplyPoll(dirA, at(0), []domain.Poll{record(0)})
			},
			want: at(-60),
		},
		"its last status line came after its state changed": {
			play: func(tr *tracker.Tracker) {
				tr.Apply(domain.Hook{At: at(-60), Dir: dirA, Session: s1, PID: 4242, Name: "UserPromptSubmit"})
				tr.Apply(domain.Status{At: at(-30), Dir: dirA, Session: s1})
				tr.ApplyPoll(dirA, at(0), []domain.Poll{{At: at(0), Dir: dirA, Session: s1, PID: 4242, Status: "busy"}})
			},
			want: at(-30),
		},
		"it ended by its own hook": {
			play: func(tr *tracker.Tracker) {
				tr.Apply(domain.Hook{At: at(-90), Dir: dirA, Session: s1, PID: 4242, Name: "UserPromptSubmit"})
				tr.Apply(domain.Hook{At: at(-60), Dir: dirA, Session: s1, PID: 4242, Name: "SessionEnd"})
				tr.ApplyPoll(dirA, at(0), []domain.Poll{{At: at(0), Dir: dirA, Session: s1, PID: 4242, Status: "idle"}})
			},
			want: at(-60),
		},
		"it never had a status line": {
			play: func(tr *tracker.Tracker) {
				tr.ApplyPoll(dirA, at(-60), []domain.Poll{record(-60)})
				tr.ApplyPoll(dirA, at(0), []domain.Poll{record(0)})
			},
			want: at(-60),
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			ranOn := run(t, s, 0, tc.play)
			restarted := run(t, s, 3600, func(*tracker.Tracker) {})

			for when, v := range map[string]tracker.View{"before the restart": ranOn, "after it": restarted} {
				if len(v.Sessions) != 1 {
					t.Fatalf("%s: sessions %+v, want s1", when, v.Sessions)
				}
				got := v.Sessions[0]
				if !got.LastActivityAt.Equal(tc.want) || !got.LastSeenAt.Equal(at(0)) {
					t.Errorf("%s: last active at %s and last seen at %s, want %s and %s",
						when, got.LastActivityAt, got.LastSeenAt, tc.want, at(0))
				}
			}
		})
	}
}

// failedADayAgo has a background session with a high context fail 25 hours
// before 0 s, its process living on, and has a second run of the server find
// it a minute before 0 s.
func failedADayAgo(t *testing.T, s *store.SQLite) {
	t.Helper()
	const failed = -25 * 3600
	run(t, s, failed, func(tr *tracker.Tracker) {
		tr.Apply(domain.Status{At: at(failed - 10), Dir: dirA, Session: s1, PID: 4242, Metrics: domain.Metrics{ContextPct: 90, CostUSD: 3}})
		tr.ApplyPoll(dirA, at(failed-5), []domain.Poll{backgroundEntry(failed-5, 4242, "working", "busy")})
		tr.Apply(domain.Hook{At: at(failed), Dir: dirA, Session: s1, PID: 4242, Name: "StopFailure"})
	})
	v := run(t, s, -60, func(tr *tracker.Tracker) {
		tr.ApplyPoll(dirA, at(-60), []domain.Poll{backgroundEntry(-60, 4242, "working", "idle")})
	})
	assertFailedADayAgo(t, "before the restart", v)
}

// backgroundEntry is s1 as a poll of dirA at sec lists it: a background
// session that started 26 hours before 0 s.
func backgroundEntry(sec, pid int, bgState, status string) domain.Poll {
	return domain.Poll{
		At: at(sec), Dir: dirA, Session: s1, Kind: domain.KindBackground, PID: pid,
		BgState: bgState, Status: status, StartedAt: at(-26 * 3600),
	}
}

// assertFailedADayAgo checks that v shows the session of failedADayAgo as it
// was, in process 4242 and with its context alert.
func assertFailedADayAgo(t *testing.T, when string, v tracker.View) {
	t.Helper()
	if len(v.Sessions) != 1 {
		t.Fatalf("%s: %d sessions, want one", when, len(v.Sessions))
	}
	got := v.Sessions[0]
	if got.State != domain.StateError || !got.StateAt.Equal(at(-25*3600)) || !got.LastActivityAt.Equal(at(-25*3600)) ||
		got.ContextPct != 90 || got.CostUSD != 3 {
		t.Errorf("%s: %v since %s, last active at %s, context %v%%, cost $%v; want it failed and last active at %s, 90%% and $3",
			when, got.State, got.StateAt, got.LastActivityAt, got.ContextPct, got.CostUSD, at(-25*3600))
	}
	if got.PID != 4242 || got.Exited {
		t.Errorf("%s: process %d, exited %t; want it running in process 4242", when, got.PID, got.Exited)
	}
	if len(v.Alerts) != 1 || v.Alerts[0].Kind != domain.AlertContextHigh || v.Alerts[0].Session != s1 {
		t.Errorf("%s: alerts %+v, want one, for its context", when, v.Alerts)
	}
}

// assertNothingShown checks that v has no session and no alert.
func assertNothingShown(t *testing.T, when string, v tracker.View) {
	t.Helper()
	if len(v.Sessions) != 0 || len(v.Alerts) != 0 {
		t.Errorf("%s: sessions %+v and alerts %+v, want none", when, v.Sessions, v.Alerts)
	}
}

// Whether the process of a failed session lives on is not in the history. A
// restart must not take the session for finished before a poll has said.
func TestRestart_KeepsALivingSessionThatFailedOverADayAgo(t *testing.T) {
	for _, tc := range []struct{ name, bgState, status string }{
		{"listed as working, its turn over", "working", "idle"},
		{"listed as idle", "", "idle"},
		{"listed as working, in an unknown status", "working", "paused"},
		{"listed as failed", "failed", "idle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openStore(t)
			failedADayAgo(t, s)
			listed := func(sec int) func(*tracker.Tracker) {
				return func(tr *tracker.Tracker) {
					tr.ApplyPoll(dirA, at(sec), []domain.Poll{backgroundEntry(sec, 4242, tc.bgState, tc.status)})
				}
			}

			assertFailedADayAgo(t, "after the first poll", run(t, s, 5, listed(5)))
			assertNothingShown(t, "restarted again, before a poll", run(t, s, 60, func(*tracker.Tracker) {}))
			assertFailedADayAgo(t, "after the poll that followed", run(t, s, 65, listed(65)))
		})
	}

	t.Run("at work again", func(t *testing.T) {
		s, _ := openStore(t)
		failedADayAgo(t, s)
		atWork := func(sec int) func(*tracker.Tracker) {
			return func(tr *tracker.Tracker) {
				tr.ApplyPoll(dirA, at(sec), []domain.Poll{backgroundEntry(sec, 4242, "working", "busy")})
			}
		}
		run(t, s, 6, func(tr *tracker.Tracker) {
			atWork(5)(tr)
			// A subagent that asks is no change of the session's own state.
			tr.Apply(domain.Hook{At: at(6), Dir: dirA, Session: s1, PID: 4242, Name: "PermissionRequest", ToolName: "Bash", AgentID: "agent-1"})
		})
		v := run(t, s, 65, atWork(65))
		if len(v.Sessions) != 1 || len(v.Alerts) != 1 {
			t.Fatalf("%d sessions and alerts %+v, want one of each", len(v.Sessions), v.Alerts)
		}
		if got := v.Sessions[0]; got.State != domain.StateWorking || !got.StateAt.Equal(at(5)) || got.ContextPct != 90 || got.CostUSD != 3 {
			t.Errorf("%v since %s, context %v%%, cost $%v; want it working since the first poll, 90%% and $3",
				got.State, got.StateAt, got.ContextPct, got.CostUSD)
		}
	})
}

// The history keeps a time to the millisecond, and a hook is stamped more finely.
func TestRestart_APromptThatStillWaitsAlertsAsItDid(t *testing.T) {
	s, _ := openStore(t)
	asked := at(10).Add(123_456_789 * time.Nanosecond)
	hook := func(at time.Time, name, tool string) domain.Hook {
		return domain.Hook{At: at, Dir: dirA, Session: s1, PID: 4242, Name: name, ToolName: tool}
	}
	listed := func(tr *tracker.Tracker, sec int, status, waitingFor string) {
		tr.ApplyPoll(dirA, at(sec), []domain.Poll{{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Status: status, WaitingFor: waitingFor}})
	}
	assertOneAlert := func(when string, v tracker.View) {
		t.Helper()
		if len(v.Alerts) != 1 || !v.Alerts[0].Since.Truncate(time.Millisecond).Equal(asked.Truncate(time.Millisecond)) {
			t.Errorf("%s: alerts %+v, want one since %s", when, v.Alerts, asked)
		}
	}

	assertOneAlert("before the restart", run(t, s, 40, func(tr *tracker.Tracker) {
		listed(tr, 5, "busy", "")
		tr.Apply(hook(asked, "PermissionRequest", "Bash"))
		listed(tr, 15, "waiting", "permission prompt")
		tr.Apply(hook(at(20), "PostToolUse", "Read"))
	}))
	assertOneAlert("after it", run(t, s, 60, func(*tracker.Tracker) {}))
	assertOneAlert("once a tool has finished beside it", run(t, s, 90, func(tr *tracker.Tracker) {
		listed(tr, 65, "waiting", "permission prompt")
		tr.Apply(hook(at(70), "PostToolUse", "Bash"))
		listed(tr, 71, "waiting", "permission prompt")
	}))
}

// A page that is open throughout knows an alert by its date.
func TestRestart_TheAlertKeepsTheDateOfWhatStillWaits(t *testing.T) {
	const permission = "permission prompt"
	hook := func(sec int, name, tool, agent string) domain.Hook {
		return domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: name, ToolName: tool, AgentID: agent}
	}
	list := func(tr *tracker.Tracker, sec int) {
		tr.ApplyPoll(dirA, at(sec), []domain.Poll{{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Status: "waiting", WaitingFor: permission}})
	}
	for name, tc := range map[string]struct {
		before []domain.Hook
		// spooled came in while no server ran.
		spooled []domain.Hook
		want    int
	}{
		"the next prompt, after a denial":          {before: []domain.Hook{hook(10, "PermissionRequest", "Bash", ""), hook(40, "PermissionRequest", "Edit", "")}, want: 40},
		"a subagent's prompt, beside another's":    {before: []domain.Hook{hook(10, "PermissionRequest", "Bash", "agent-1"), hook(25, "PermissionRequest", "Bash", "agent-2")}, want: 25},
		"a tool finished beside it in between":     {before: []domain.Hook{hook(10, "PermissionRequest", "Bash", "")}, spooled: []domain.Hook{hook(47, "PostToolUse", "Read", "")}, want: 10},
		"the next prompt came while no server ran": {before: []domain.Hook{hook(10, "PermissionRequest", "Bash", "")}, spooled: []domain.Hook{hook(47, "PermissionRequest", "Edit", "")}, want: 47},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			run(t, s, 45, func(tr *tracker.Tracker) {
				for _, h := range tc.before {
					tr.Apply(h)
					list(tr, int(h.At.Sub(at(0)).Seconds())+1)
				}
			})
			run(t, s, 50, func(tr *tracker.Tracker) {
				for _, h := range tc.spooled {
					tr.Apply(h)
				}
				list(tr, 50)
			})
			v := run(t, s, 90, func(tr *tracker.Tracker) { list(tr, 90) })

			if len(v.Alerts) != 1 || !v.Alerts[0].Since.Equal(at(tc.want)) || !time.Time(v.Sessions[0].WaitSince).Equal(at(tc.want)) {
				t.Errorf("alerts %+v and sessions %+v, want one of each, waiting since %s", v.Alerts, v.Sessions, at(tc.want))
			}
		})
	}
}

// Claude Code names no value of claude agents for this wait, so nothing but the
// history tells the next server of it.
func TestRestart_ASessionThatWaitsForEnterStillDoes(t *testing.T) {
	s, _ := openStore(t)
	idle := func(tr *tracker.Tracker, sec int) {
		tr.ApplyPoll(dirA, at(sec), []domain.Poll{{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Status: "idle"}})
	}
	before := run(t, s, 60, func(tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(5), Dir: dirA, Session: s1, PID: 4242, Name: "StopFailure"})
		tr.Apply(domain.Hook{At: at(10), Dir: dirA, Session: s1, PID: 4242, Name: "Notification", NotificationType: "quota_auto_resume_stale"})
		idle(tr, 11)
	})
	after := run(t, s, 120, func(tr *tracker.Tracker) { idle(tr, 120) })

	if len(before.Alerts) != 1 || !before.Alerts[0].Since.Equal(at(10)) || !reflect.DeepEqual(after.Alerts, before.Alerts) {
		t.Errorf("alerts %+v, and after the restart %+v; want one since %s, and the same", before.Alerts, after.Alerts, at(10))
	}
	if answered := run(t, s, 180, func(tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(180), Dir: dirA, Session: s1, PID: 4242, Name: "UserPromptSubmit"})
	}); len(answered.Alerts) != 0 {
		t.Errorf("once it goes on: alerts %+v, want none", answered.Alerts)
	}
}

// A blocked session without a process keeps no server up. Each server that
// starts meanwhile shows it in the wait that has alerted already, until its
// answer starts a process, whose hooks say so.
func TestRestart_ABlockedSessionWaitsOnSinceItsFirstPoll(t *testing.T) {
	s, _ := openStore(t)
	listed := func(sec, pid int, status string) func(*tracker.Tracker) {
		return func(tr *tracker.Tracker) {
			tr.ApplyPoll(dirA, at(sec), []domain.Poll{backgroundEntry(sec, pid, "blocked", status)})
			if live := pid != 0; tr.HasLive() != live || !tr.HasOpenIn(dirA) {
				t.Errorf("at %d s, in process %d: live %t, open in its account %t; want %t, and open", sec, pid, tr.HasLive(), tr.HasOpenIn(dirA), live)
			}
		}
	}
	run(t, s, 5, listed(5, 4242, "idle"))
	for _, sec := range []int{65, 2 * days} {
		v := run(t, s, sec, listed(sec, 0, ""))
		if len(v.Sessions) != 1 || v.Sessions[0].State != domain.StateNeedsYou || v.Sessions[0].PID != 0 {
			t.Fatalf("at %d s: sessions %+v, want it waiting, in no process", sec, v.Sessions)
		}
		if len(v.Alerts) != 1 || v.Alerts[0].Kind != domain.AlertNeedsYou || !v.Alerts[0].Since.Equal(at(5)) {
			t.Errorf("at %d s: alerts %+v, want the one since %s", sec, v.Alerts, at(5))
		}
	}

	const answered = 2*days + 60
	v := run(t, s, answered, func(tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(answered - 1), Dir: dirA, Session: s1, PID: 4343, Name: "SessionStart", Source: "resume"})
		tr.Apply(domain.Hook{At: at(answered), Dir: dirA, Session: s1, PID: 4343, Name: "UserPromptSubmit"})
		if !tr.HasLive() {
			t.Error("answered, it does not count as live")
		}
	})
	if len(v.Sessions) != 1 || v.Sessions[0].State != domain.StateWorking || v.Sessions[0].PID != 4343 || len(v.Alerts) != 0 {
		t.Errorf("answered: sessions %+v and alerts %+v, want it at work in process 4343, and none", v.Sessions, v.Alerts)
	}
}

// The process of a background session can end before the server does, and its next
// one start after it. A subagent's hooks can come in after that end, or only after
// the server's restart.
func TestRestart_SubagentsCarryOverToTheNextProcess(t *testing.T) {
	subagent := func(sec int, name string) domain.Hook {
		return domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: name, AgentID: "agent-1"}
	}
	start, startAgain := subagent(10, "SubagentStart"), subagent(15, "SubagentStart")
	end := domain.Hook{At: at(20), Dir: dirA, Session: s1, PID: 4242, Name: "SessionEnd", Reason: "other"}
	resume := domain.Hook{At: at(110), Dir: dirA, Session: s1, PID: 5151, Name: "SessionStart", Source: "resume"}
	for name, tc := range map[string]struct {
		first, second []domain.Hook
		want          int
	}{
		"runs on":                          {[]domain.Hook{start, end}, []domain.Hook{resume}, 1},
		"stopped only between two starts":  {[]domain.Hook{start, startAgain, end, subagent(13, "SubagentStop")}, []domain.Hook{resume}, 1},
		"stopped after both of its starts": {[]domain.Hook{start, end, subagent(19, "SubagentStop")}, []domain.Hook{startAgain, resume}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			run(t, s, 60, func(tr *tracker.Tracker) {
				tr.ApplyPoll(dirA, at(5), []domain.Poll{backgroundEntry(5, 4242, "working", "busy")})
				for _, h := range tc.first {
					tr.Apply(h)
				}
			})

			v := run(t, s, 120, func(tr *tracker.Tracker) {
				for _, h := range tc.second {
					tr.Apply(h)
				}
				tr.ApplyPoll(dirA, at(111), []domain.Poll{backgroundEntry(111, 5151, "working", "busy")})
			})

			if len(v.Sessions) != 1 || v.Sessions[0].Subagents != tc.want {
				t.Errorf("sessions %+v, want one with %d of its subagents", v.Sessions, tc.want)
			}
		})
	}
}

// While no poll succeeds, no run shows the session and each keeps it, so the
// first poll that lists its process finds all it had.
func TestRestart_KeepsAFailedSessionUntilAPollSucceeds(t *testing.T) {
	for name, tc := range map[string]struct {
		listed []domain.Poll
		lives  bool
	}{
		"its process lives on":      {[]domain.Poll{backgroundEntry(185, 4242, "failed", "idle")}, true},
		"its record has no process": {[]domain.Poll{backgroundEntry(185, 0, "failed", "")}, false},
		"its record is gone":        {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			failedADayAgo(t, s)
			for _, sec := range []int{5, 65, 125} {
				assertNothingShown(t, "with no poll", run(t, s, sec, func(*tracker.Tracker) {}))
			}

			v := run(t, s, 185, func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(185), tc.listed) })
			if tc.lives {
				assertFailedADayAgo(t, "after the first poll", v)
			} else {
				assertNothingShown(t, "after the first poll", v)
			}
		})
	}
}

// assertKeptItsHistory checks that s1, which failedADayAgo left, is the only
// session shown, with the start, context and cost it had.
func assertKeptItsHistory(t *testing.T, when string, v tracker.View) {
	t.Helper()
	if len(v.Sessions) != 1 {
		t.Fatalf("%s: %d sessions, want one", when, len(v.Sessions))
	}
	if got := v.Sessions[0]; !got.StartedAt.Equal(at(-26*3600)) || got.ContextPct != 90 || got.CostUSD != 3 || got.Exited {
		t.Errorf("%s: %v, exited %t, started at %s, context %v%%, cost $%v; want it running, started at %s, 90%% and $3",
			when, got.State, got.Exited, got.StartedAt, got.ContextPct, got.CostUSD, at(-26*3600))
	}
}

// Resumed in another account while no server ran, a session is still listed by
// the old one, as a failure without a process. The accounts are polled side by
// side, and whichever answers first must not cost it its history.
func TestRestart_KeepsAnOldFailureThatRunsInAnotherAccount(t *testing.T) {
	oldAccount := func(tr *tracker.Tracker) {
		tr.ApplyPoll(dirA, at(5), []domain.Poll{backgroundEntry(5, 0, "failed", "")})
	}
	itsAccount := func(tr *tracker.Tracker) {
		resumed := backgroundEntry(5, 77, "working", "idle")
		resumed.Dir, resumed.StartedAt = dirB, at(-600)
		tr.ApplyPoll(dirB, at(5), []domain.Poll{resumed})
	}
	for name, polls := range map[string][]func(*tracker.Tracker){
		"the old account answers first": {oldAccount, itsAccount},
		"its own account answers first": {itsAccount, oldAccount},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			failedADayAgo(t, s)
			play := func(tr *tracker.Tracker) {
				for _, poll := range polls {
					poll(tr)
					tr.Snapshot()
				}
			}
			for _, when := range []string{"after a restart", "after another"} {
				v := run(t, s, 5, play)
				assertKeptItsHistory(t, when, v)
				if got := v.Sessions[0]; got.Dir != dirB || got.PID != 77 {
					t.Errorf("%s: process %d in %s, want 77 in %s", when, got.PID, got.Dir, dirB)
				}
			}
		})
	}
}

// One listing can miss a session that lives.
func TestRestart_KeepsAnOldFailureThatOnePollMissed(t *testing.T) {
	s, _ := openStore(t)
	failedADayAgo(t, s)
	v := run(t, s, 35, func(tr *tracker.Tracker) {
		tr.ApplyPoll(dirA, at(5), nil)
		assertNothingShown(t, "after the poll that missed it", tr.Snapshot())
		tr.ApplyPoll(dirA, at(35), []domain.Poll{backgroundEntry(35, 4242, "failed", "idle")})
	})
	assertFailedADayAgo(t, "after the next poll", v)
}

// The record of a resumed session starts when it was resumed. If its process
// went without a turn, that makes an old failure look young, and no poll may
// take it for a session that has failed just now.
func TestRestart_ShowsNoOldFailureWithAYoungRecord(t *testing.T) {
	const resumed = -2 * 3600
	record := func(sec, pid int, status string) []domain.Poll {
		p := backgroundEntry(sec, pid, "failed", status)
		p.StartedAt = at(resumed)
		return []domain.Poll{p}
	}
	s, _ := openStore(t)
	failedADayAgo(t, s)
	run(t, s, resumed, func(tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(resumed), Dir: dirA, Session: s1, PID: 88, Name: "SessionStart", Source: "resume"})
		tr.ApplyPoll(dirA, at(resumed+5), record(resumed+5, 88, "idle"))
	})
	run(t, s, 65, func(tr *tracker.Tracker) {
		for _, sec := range []int{5, 35, 65} {
			tr.ApplyPoll(dirA, at(sec), record(sec, 0, ""))
			assertNothingShown(t, fmt.Sprintf("after the poll at %d s", sec), tr.Snapshot())
		}
	})
	kept := load(t, s, at(-60*days)).Sessions
	if len(kept) != 1 || !kept[0].StateAt.Equal(at(-25*3600)) || kept[0].Metrics.ContextPct != 90 || kept[0].Metrics.CostUSD != 3 {
		t.Errorf("the history holds %+v, want its row failed since %s, at 90%% and $3", kept, at(-25*3600))
	}
}

// The history keeps a failed session for its whole retention, and Claude Code
// can list its record for as long. Neither may bring back a month of failures.
func TestRestart_ShowsNoOldFailureUntilItsProcessShows(t *testing.T) {
	const month = 30
	oldID := func(day int) domain.SessionID { return domain.SessionID(fmt.Sprintf("old-%02d", day)) }
	failedAgo := func(id domain.SessionID, hours int) domain.Session {
		s := domain.NewSession(id, dirA, at(-(hours+1)*3600))
		s.Kind, s.PID, s.State, s.StateAt = domain.KindBackground, 4242, domain.StateError, at(-hours*3600)
		s.LastSeenAt, s.LastStatusAt = at(-hours*3600), at(-hours*3600-60)
		s.Metrics = domain.Metrics{ContextPct: 90, CostUSD: 3}
		return s
	}
	record := func(sec int, s domain.Session) domain.Poll {
		return domain.Poll{At: at(sec), Dir: dirA, Session: s.ID, Kind: domain.KindBackground, BgState: "failed", StartedAt: s.StartedAt}
	}
	recent := failedAgo("recent", 1)
	withMonth := func(t *testing.T) (*store.SQLite, []domain.Session) {
		t.Helper()
		s, _ := openStore(t)
		must(t, s.UpsertSession(t.Context(), recent))
		old := make([]domain.Session, 0, month)
		for day := range month {
			old = append(old, failedAgo(oldID(day), day*24+25))
			must(t, s.UpsertSession(t.Context(), old[day]))
		}
		return s, old
	}
	assertOnlyRecent := func(t *testing.T, when string, v tracker.View) {
		t.Helper()
		if len(v.Sessions) != 1 || v.Sessions[0].ID != recent.ID || !v.Sessions[0].Exited || len(v.Alerts) != 0 {
			t.Errorf("%s: %d sessions and alerts %+v, want only the one that failed an hour ago, and no alert", when, len(v.Sessions), v.Alerts)
		}
	}

	t.Run("the first poll finds one of them alive", func(t *testing.T) {
		s, old := withMonth(t)
		alive := old[12]
		v := run(t, s, 0, func(tr *tracker.Tracker) {
			assertOnlyRecent(t, "before a poll", tr.Snapshot())
			polls := []domain.Poll{record(5, recent)}
			for _, o := range old {
				p := record(5, o)
				if o.ID == alive.ID {
					p.PID, p.Status = 4242, "idle"
				}
				polls = append(polls, p)
			}
			tr.ApplyPoll(dirA, at(5), polls)
		})
		if len(v.Sessions) != 2 || len(v.Alerts) != 1 {
			t.Fatalf("after the poll: %d sessions and alerts %+v, want the recent one and %s, with its alert", len(v.Sessions), v.Alerts, alive.ID)
		}
		got := v.Sessions[slices.IndexFunc(v.Sessions, func(s tracker.SessionView) bool { return s.ID != recent.ID })]
		if got.ID != alive.ID || !got.StateAt.Equal(alive.StateAt) || got.ContextPct != 90 || got.CostUSD != 3 || got.Exited || got.PID != 4242 {
			t.Errorf("shown again: %+v, want %s failed since %s, in process 4242, at 90%% and $3", got, alive.ID, alive.StateAt)
		}
		if a := v.Alerts[0]; a.Kind != domain.AlertContextHigh || a.Session != alive.ID {
			t.Errorf("alert %+v, want the context of %s", a, alive.ID)
		}
		// Seen anew at each restart, the others would never leave the history.
		must(t, s.Prune(t.Context(), at(-10*days)))
		if kept := load(t, s, at(-60*days)).Sessions; len(kept) != 11 {
			t.Errorf("%d sessions kept of the last ten days, want 11: the recent one, nine of those days and %s", len(kept), alive.ID)
		}
	})

	t.Run("no poll succeeds", func(t *testing.T) {
		s, old := withMonth(t)
		for _, sec := range []int{0, 60} {
			assertOnlyRecent(t, "with no poll", run(t, s, sec, func(*tracker.Tracker) {}))
		}
		run(t, s, days, func(tr *tracker.Tracker) {
			assertNothingShown(t, "a day later", tr.Snapshot())
			if tr.HasLive() || tr.HasOpenIn(dirA) {
				t.Error("old failures count as live, which would keep the server up for good")
			}
			if got := tr.KnownDirs(); !slices.Equal(got, []domain.ConfigDir{dirA}) {
				t.Errorf("known dirs %v, want their account polled still", got)
			}
		})
		if kept := load(t, s, at(-60*days)).Sessions; len(kept) != len(old)+1 {
			t.Errorf("%d sessions kept, want all %d", len(kept), len(old)+1)
		}
	})
}

// A session that vanished was last active when it last did something, and not
// when a poll missed it, however often the server restarts.
func TestRestart_KeepsTheLastActivityOfALostSession(t *testing.T) {
	const active = -14 * 3600
	hookAt := func(sec int, name string) domain.Hook {
		return domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: name}
	}
	for name, events := range map[string][]domain.Event{
		"a status line was its last act":     {hookAt(active-60, "UserPromptSubmit"), domain.Status{At: at(active), Dir: dirA, Session: s1}},
		"a change of state was its last act": {domain.Status{At: at(active - 60), Dir: dirA, Session: s1}, hookAt(active, "PermissionRequest")},
		"its start is all that is known":     {hookAt(active, "SessionStart")},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			run(t, s, active, func(tr *tracker.Tracker) {
				for _, e := range events {
					tr.Apply(e)
				}
			})
			missed := run(t, s, 0, func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(0), nil) })
			restarted := run(t, s, 600, func(*tracker.Tracker) {})

			for when, v := range map[string]tracker.View{"missed by a poll": missed, "after a restart": restarted} {
				if len(v.Sessions) != 1 {
					t.Fatalf("%s: %d sessions, want one", when, len(v.Sessions))
				}
				got := v.Sessions[0]
				if !got.Lost || !got.StateAt.Equal(at(0)) || !got.LastActivityAt.Equal(at(active)) || !got.LastSeenAt.Equal(at(active)) {
					t.Errorf("%s: lost %t since %s, last active at %s and last seen at %s; want lost since %s, and both %s",
						when, got.Lost, got.StateAt, got.LastActivityAt, got.LastSeenAt, at(0), at(active))
				}
			}
		})
	}
}

// After more days off than the history keeps, a poll tells what became of a session
// that was open before them. The server can stop before that poll, and the page
// shows a session found ended for a day, so the next start must still know it.
func TestRestart_KeepsAnOpenSessionThroughMoreDaysOffThanItKeeps(t *testing.T) {
	const before = -31 * days
	working := tracker.TransitionView{At: at(before), State: domain.StateWorking}
	listed := []domain.Poll{{At: at(0), Dir: dirA, Session: s1, PID: 4242, Status: "busy", StartedAt: at(before)}}
	prune := func(t *testing.T, s *store.SQLite) { t.Helper(); must(t, s.Prune(t.Context(), at(-30*days))) }
	for name, start := range map[string]func(t *testing.T, s *store.SQLite){
		"not pruned yet":         func(*testing.T, *store.SQLite) {},
		"pruned before the poll": prune,
		"stopped before the poll": func(t *testing.T, s *store.SQLite) {
			t.Helper()
			run(t, s, -60, func(*tracker.Tracker) { prune(t, s) })
		},
	} {
		for became, tc := range map[string]struct {
			polls    []domain.Poll
			state    domain.State
			stateAt  time.Time
			timeline []tracker.TransitionView
		}{
			"lost": {
				state: domain.StateEnded, stateAt: at(0),
				timeline: []tracker.TransitionView{working, {At: at(0), State: domain.StateEnded, Reason: "lost"}},
			},
			"still at work": {
				polls: listed, state: domain.StateWorking, stateAt: at(before), timeline: []tracker.TransitionView{working},
			},
		} {
			t.Run(name+", "+became, func(t *testing.T) {
				s, _ := openStore(t)
				run(t, s, before, func(tr *tracker.Tracker) {
					tr.Apply(domain.Hook{At: at(before), Dir: dirA, Session: s1, PID: 4242, Name: "UserPromptSubmit"})
				})
				start(t, s)
				run(t, s, 0, func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(0), tc.polls) })
				v := run(t, s, 600, func(*tracker.Tracker) {})

				if len(v.Sessions) != 1 {
					t.Fatalf("sessions %+v, want one", v.Sessions)
				}
				got := v.Sessions[0]
				if got.State != tc.state || got.Lost != (tc.state == domain.StateEnded) || !got.StateAt.Equal(tc.stateAt) {
					t.Errorf("the session is %v since %s, lost %t; want %v since %s", got.State, got.StateAt, got.Lost, tc.state, tc.stateAt)
				}
				if !reflect.DeepEqual(got.Timeline, tc.timeline) {
					t.Errorf("timeline %+v, want %+v", got.Timeline, tc.timeline)
				}
			})
		}
	}
}

// The history tells a session that nobody could look at from one that a list
// lacks: only the first is back, with its alert, with its next event.
func TestRestart_AnEventBringsBackOnlyWhatNobodyCouldLookAt(t *testing.T) {
	for name, tc := range map[string]struct {
		lose func(tr *tracker.Tracker)
		want domain.State
	}{
		"nobody could look": {func(tr *tracker.Tracker) { tr.GiveUp(dirA) }, domain.StateNeedsYou},
		"a list lacked it":  {func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(0), nil) }, domain.StateEnded},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			ask := func(sec int) domain.Event {
				return domain.Hook{At: at(sec), Dir: dirA, Session: s1, PID: 4242, Name: "PermissionRequest", ToolName: "Bash"}
			}
			run(t, s, -days, func(tr *tracker.Tracker) { tr.Apply(ask(-days)) })
			run(t, s, 0, tc.lose)
			v := run(t, s, 600, func(tr *tracker.Tracker) { tr.Apply(ask(570)) })

			if len(v.Sessions) != 1 || v.Sessions[0].State != tc.want || (len(v.Alerts) == 1) != (tc.want == domain.StateNeedsYou) {
				t.Errorf("sessions %+v, alerts %+v; want one, %v, with an alert if it waits", v.Sessions, v.Alerts, tc.want)
			}
		})
	}
}

// weekValue is one stretch of dirA's week, as a tracker sees it, and the value
// per percent it shows at the end.
type weekValue struct {
	play  func(c *clocktest.Clock, tr *tracker.Tracker)
	usd   float64
	since time.Time
}

// call has the tracker hear, at sec, of a call that ends then.
func call(c *clocktest.Clock, tr *tracker.Tracker, sec int, costUSD float64) {
	c.Set(at(sec))
	tr.RecordAPI(callAt(sec, costUSD))
}

// longCall is call for one that took durationSec.
func longCall(c *clocktest.Clock, tr *tracker.Tracker, sec, durationSec int, costUSD float64) {
	r := callAt(sec, costUSD)
	r.DurationMS = int64(durationSec) * 1000
	c.Set(at(sec))
	tr.RecordAPI(r)
}

// read has a status line at sec report the weekly window at pct.
func read(c *clocktest.Clock, tr *tracker.Tracker, sec int, pct float64) {
	c.Set(at(sec))
	tr.Apply(limitsLine(sec, &domain.Window{UsedPct: pct, ResetsAt: at(5 * days)}))
}

// weekValues come to twenty cents a percent since the first reading, which is
// 30 seconds into a minute. The rows of a minute hold calls from both sides of
// that reading, or of the limit, so their sum is another figure in all but the
// first.
var weekValues = map[string]weekValue{
	"calls in other minutes than the first reading": {
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			call(c, tr, -200, 5)
			read(c, tr, -90, 30)
			call(c, tr, -20, 3)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	},
	"calls in the first reading's minute, before and after it": {
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			call(c, tr, -95, 1)
			read(c, tr, -90, 30)
			call(c, tr, -80, 2)
			call(c, tr, -20, 1)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	},
	"a call from before the first reading, heard of after it": {
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			call(c, tr, -100, 1)
			read(c, tr, -90, 30)
			c.Set(at(-85))
			tr.RecordAPI(callAt(-92, 4))
			call(c, tr, -20, 3)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	},
	"calls in one minute, begun before the limit and after it": {
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			call(c, tr, -100, 1)
			read(c, tr, -90, 30)
			call(c, tr, -55, 0)
			read(c, tr, -50, 100)
			longCall(c, tr, -40, 20, 14)
			longCall(c, tr, -20, 10, 6)
			read(c, tr, -10, 100)
		},
		usd: 0.2, since: at(-90),
	},
}

// valueShown is the value per percent tr shows for dirA.
func valueShown(t *testing.T, tr *tracker.Tracker) tracker.ValuePerPctView {
	t.Helper()
	for _, a := range tr.Snapshot().Accounts {
		if a.Dir == dirA && a.ValuePerPct != nil {
			return *a.ValuePerPct
		}
	}
	t.Fatal("no value per percent is shown")
	return tracker.ValuePerPctView{}
}

// assertValueSurvivesARestart checks that a tracker shows what week says, and
// that one restored from its history shows the same, then and after one more
// call. The first records through what recording makes of the history's
// recorder.
func assertValueSurvivesARestart(t *testing.T, week weekValue, recording func(tracker.Recorder) tracker.Recorder) {
	t.Helper()
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	clock := clocktest.New(time.Time{})
	live := newCreditsTracker(t, clock, nil, 30, recording(rec))
	signIn(clock, live, -600)
	week.play(clock, live)
	closeRecorder(t, rec)
	clock.Set(restartAt)
	ranOn := valueShown(t, live)
	if math.Abs(ranOn.USD-week.usd) > 1e-9 || !time.Time(ranOn.Since).Equal(week.since) {
		t.Errorf("the tracker that ran on shows $%v since %v, want $%v since %v", ranOn.USD, time.Time(ranOn.Since), week.usd, week.since)
	}

	restarted := newCreditsTracker(t, clock, nil, 30, nil)
	restarted.Restore(load(t, s, restartAt.Add(-30*24*time.Hour)))
	assertSameValue(t, "after the restart", valueShown(t, restarted), ranOn)

	for _, tr := range []*tracker.Tracker{live, restarted} {
		call(clock, tr, 90, 1.5)
		assertSameValue(t, "a call since the latest reading", valueShown(t, tr), ranOn)
	}
	for _, tr := range []*tracker.Tracker{live, restarted} {
		read(clock, tr, 100, 100)
	}
	assertSameValue(t, "a call and a reading after the restart", valueShown(t, restarted), valueShown(t, live))
}

func assertSameValue(t *testing.T, when string, got, ranOn tracker.ValuePerPctView) {
	t.Helper()
	if math.Abs(got.USD-ranOn.USD) > 1e-9 || !time.Time(got.Since).Equal(time.Time(ranOn.Since)) {
		t.Errorf("%s: $%v since %v, want $%v since %v, as the tracker that ran on has it",
			when, got.USD, time.Time(got.Since), ranOn.USD, time.Time(ranOn.Since))
	}
}

func everyChange(rec tracker.Recorder) tracker.Recorder { return rec }

func TestTracker_ValuePerPctSurvivesARestart(t *testing.T) {
	for name, week := range weekValues {
		t.Run(name, func(t *testing.T) { assertValueSurvivesARestart(t, week, everyChange) })
	}
}

// The step moves the first reading, and what was spent since stays. The rows
// of the hour before it stay where they were, which is now after the reading.
func TestTracker_ValuePerPctAfterAClockStepAndARestart(t *testing.T) {
	// anHourBack plays an hour's work up to 45%, and then the step.
	anHourBack := func(c *clocktest.Clock, tr *tracker.Tracker) {
		tr.Apply(domain.Hook{At: at(-600), Dir: dirA, Session: s1, PID: 4242, Name: "SessionStart"})
		call(c, tr, 1800, 6)
		call(c, tr, 3500, 1)
		read(c, tr, 3510, 30)
		call(c, tr, 3570, 3)
		read(c, tr, 3580, 45)
		c.Set(at(0))
		tr.Snapshot()
	}
	for name, week := range map[string]weekValue{
		"nothing since the step": {play: anHourBack, usd: 0.2, since: at(-70)},
		"a call since the step": {
			play: func(c *clocktest.Clock, tr *tracker.Tracker) {
				anHourBack(c, tr)
				call(c, tr, 20, 2)
				read(c, tr, 30, 55)
			},
			usd: 0.2, since: at(-70),
		},
	} {
		t.Run(name, func(t *testing.T) { assertValueSurvivesARestart(t, week, everyChange) })
	}
}

// forgetful is a recorder that drops the call of a given cost, as the history
// drops what comes while its queue is full.
type forgetful struct {
	tracker.Recorder
	costUSD float64
}

func (f forgetful) UsageRecorded(dir domain.ConfigDir, r domain.APIRequest, counted *tracker.ValueBase) {
	if r.CostUSD != f.costUSD {
		f.Recorder.UsageRecorded(dir, r, counted)
	}
}

func TestTracker_ValuePerPctMakesGoodADroppedWrite(t *testing.T) {
	assertValueSurvivesARestart(t, weekValue{
		play: func(c *clocktest.Clock, tr *tracker.Tracker) {
			call(c, tr, -100, 1)
			read(c, tr, -90, 30)
			call(c, tr, -60, 2.5)
			call(c, tr, -20, 0.5)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	}, func(rec tracker.Recorder) tracker.Recorder { return forgetful{Recorder: rec, costUSD: 2.5} })
}
