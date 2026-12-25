package store_test

import (
	"encoding/json"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

const days = 86400

// manualClock is a clock the test sets.
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// heldTicker never runs what it is given: the tests take each view they read.
type heldTicker struct{}

func (heldTicker) AfterFunc(time.Duration, func()) func() bool { return func() bool { return true } }

// creditsRun is one stretch of an account's usage, as a tracker sees it.
type creditsRun struct {
	grants []domain.CreditGrant
	// play drives the tracker, from the account's sign-in to just before
	// the restart.
	play func(c *manualClock, tr *tracker.Tracker)
	// check holds the tracker that never restarted, under a thirty-day
	// retention, to what the scenario says it reports, so that two trackers
	// wrong alike cannot pass.
	check func(t *testing.T, credits *tracker.CreditsView)
}

// newCreditsTracker is a tracker as the server sets one up for a history
// that keeps retentionDays.
func newCreditsTracker(t *testing.T, c *manualClock, grants []domain.CreditGrant, retentionDays int, rec tracker.Recorder) *tracker.Tracker {
	t.Helper()
	tr := tracker.New(c.Now, tracker.Config{
		Credits:    map[domain.ConfigDir][]domain.CreditGrant{dirA: grants},
		CreditDays: retentionDays,
		Alerts:     domain.AlertConfig{WeeklyPct: 90, ContextPct: 85, NeedsYouAfter: 20 * time.Second},
		Location:   time.UTC,
		Ticker:     heldTicker{},
	}, rec)
	t.Cleanup(tr.Close)
	return tr
}

// signIn starts the scenario at sec with dirA signed in to a subscription,
// the only kind of account that has usage credits.
func signIn(c *manualClock, tr *tracker.Tracker, sec int) {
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
		play: func(c *manualClock, tr *tracker.Tracker) {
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
		play: func(c *manualClock, tr *tracker.Tracker) {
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
// restarts as the server does: it restores a new tracker from what the
// history loads at restartAt. It returns the credits the tracker that ran on
// shows at restartAt, and what the page shows of them from both trackers.
func restart(t *testing.T, run creditsRun, retentionDays int, prune func(t *testing.T, s *store.SQLite, since time.Time)) (ranOn *tracker.CreditsView, ranOnPage, restartedPage string) {
	t.Helper()
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	clock := &manualClock{}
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

// A tracker restored from the history after a restart holds the spans, the
// spend and the time on credits that the one that ran on holds, whether the
// history was pruned at the restart, a day before it, or not since it was
// last written.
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
		play: func(c *manualClock, tr *tracker.Tracker) {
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

// run has a new tracker go through one run of the server over s, at sec: it
// restores what the history kept and records what play does. It returns what
// the tracker shows at the end.
func run(t *testing.T, s *store.SQLite, sec int, play func(tr *tracker.Tracker)) tracker.View {
	t.Helper()
	clock := &manualClock{}
	clock.Set(at(sec))
	restored, _, err := s.Load(t.Context(), at(sec-30*days))
	must(t, err)
	rec, _ := newRecorder(t, s)
	tr := newCreditsTracker(t, clock, nil, 30, rec)
	tr.Restore(restored)
	play(tr)
	v := tr.Snapshot()
	closeRecorder(t, rec)
	return v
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

// weekValue is one stretch of dirA's week, as a tracker sees it, and the value
// per percent it shows at the end.
type weekValue struct {
	play  func(c *manualClock, tr *tracker.Tracker)
	usd   float64
	since time.Time
}

// call has the tracker hear, at sec, of a call that ends then.
func call(c *manualClock, tr *tracker.Tracker, sec int, costUSD float64) {
	c.Set(at(sec))
	tr.RecordAPI(callAt(sec, costUSD))
}

// longCall is call for one that took durationSec.
func longCall(c *manualClock, tr *tracker.Tracker, sec, durationSec int, costUSD float64) {
	r := callAt(sec, costUSD)
	r.DurationMS = int64(durationSec) * 1000
	c.Set(at(sec))
	tr.RecordAPI(r)
}

// read has a status line at sec report the weekly window at pct.
func read(c *manualClock, tr *tracker.Tracker, sec int, pct float64) {
	c.Set(at(sec))
	tr.Apply(limitsLine(sec, &domain.Window{UsedPct: pct, ResetsAt: at(5 * days)}))
}

// weekValues come to twenty cents a percent since the first reading, which is
// 30 seconds into a minute. The rows of a minute hold calls from both sides of
// that reading, or of the limit, so their sum is another figure in all but the
// first.
var weekValues = map[string]weekValue{
	"calls in other minutes than the first reading": {
		play: func(c *manualClock, tr *tracker.Tracker) {
			call(c, tr, -200, 5)
			read(c, tr, -90, 30)
			call(c, tr, -20, 3)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	},
	"calls in the first reading's minute, before and after it": {
		play: func(c *manualClock, tr *tracker.Tracker) {
			call(c, tr, -95, 1)
			read(c, tr, -90, 30)
			call(c, tr, -80, 2)
			call(c, tr, -20, 1)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	},
	"a call from before the first reading, heard of after it": {
		play: func(c *manualClock, tr *tracker.Tracker) {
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
		play: func(c *manualClock, tr *tracker.Tracker) {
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
	clock := &manualClock{}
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
	anHourBack := func(c *manualClock, tr *tracker.Tracker) {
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
			play: func(c *manualClock, tr *tracker.Tracker) {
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
		play: func(c *manualClock, tr *tracker.Tracker) {
			call(c, tr, -100, 1)
			read(c, tr, -90, 30)
			call(c, tr, -60, 2.5)
			call(c, tr, -20, 0.5)
			read(c, tr, -10, 45)
		},
		usd: 0.2, since: at(-90),
	}, func(rec tracker.Recorder) tracker.Recorder { return forgetful{Recorder: rec, costUSD: 2.5} })
}
