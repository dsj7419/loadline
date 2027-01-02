package tracker_test

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/outputtest"
	"github.com/dsj7419/loadline/internal/tracker"
)

// A time sync that corrects a clock running an hour fast sets it back by the
// hour. Everything stamped before the correction is then dated in the future,
// and would make all that is observed after it look stale. The tracker moves
// what it holds back by the step.

const hour = 3600

func newSteppingHarness(t *testing.T) (*harness, *outputtest.Buffer) {
	t.Helper()
	logs := &outputtest.Buffer{}
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts, Log: slog.New(slog.NewTextHandler(logs, nil))})
	return h, logs
}

func TestTracker_ClockSetBackStillTakesWhatIsObservedAfter(t *testing.T) {
	h, logs := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "PermissionRequest"))
	h.tr.Apply(withWindows(withContext(statusLine(hour, s1), 40), nil, window(50, at(48*hour))))

	h.clock.Set(at(5))
	h.tr.ApplyPoll(dirA, at(5), []domain.Poll{busyPoll(5, s1)})
	if got := h.session(s1); got.State != domain.StateWorking {
		t.Errorf("a busy poll after the step leaves the session %v, want working", got.State)
	}

	h.clock.Set(at(10))
	h.tr.Apply(withWindows(withContext(statusLine(10, s1), 90), nil, window(97, at(48*hour))))
	if got := h.session(s1); got.ContextPct != 90 {
		t.Errorf("a status line after the step leaves the context at %v%%, want 90%%", got.ContextPct)
	}
	if w := h.account(dirA).SevenDay; w == nil || w.UsedPct != 97 {
		t.Errorf("a status line after the step leaves the week at %+v, want 97%%", w)
	}

	h.clock.Set(at(60))
	h.tr.Apply(sessionEnd(60, s1, "prompt_input_exit"))
	got := h.session(s1)
	if got.State != domain.StateEnded || h.tr.HasLive() {
		t.Errorf("SessionEnd after the step leaves the session %v, live %t; want it ended", got.State, h.tr.HasLive())
	}
	for _, tr := range got.Timeline {
		if tr.At.After(at(60)) {
			t.Errorf("timeline entry %v dated %s, after the clock's %s", tr.State, tr.At, at(60))
		}
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Errorf("logged %d warnings, want one for the step:\n%s", n, logs.String())
	}
}

func TestTracker_ClockSetBackStillTakesTheStopOfASubagent(t *testing.T) {
	ofAgent := func(sec int, name string) domain.Hook {
		h := hook(sec, s1, name)
		h.AgentID = "agent-1"
		return h
	}
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "UserPromptSubmit"))
	h.tr.Apply(ofAgent(hour, "SubagentStart"))

	h.clock.Set(at(5))
	h.tr.ApplyPoll(dirA, at(5), []domain.Poll{busyPoll(5, s1)})
	h.clock.Set(at(10))
	h.tr.Apply(ofAgent(10, "SubagentStop"))

	if got := h.session(s1).Subagents; got != 0 {
		t.Errorf("%d subagents run after the stop, want none", got)
	}
}

// Ten minutes back or less is taken as it is.
func TestTracker_ClockSetBackTenMinutesMovesNothing(t *testing.T) {
	h, logs := newSteppingHarness(t)
	h.clock.Set(at(600))
	h.tr.Apply(hook(600, s1, "PermissionRequest"))

	h.clock.Set(at(0))
	h.tr.ApplyPoll(dirA, at(0), []domain.Poll{busyPoll(0, s1)})

	if got := h.session(s1); got.State != domain.StateNeedsYou || !got.StateAt.Equal(at(600)) {
		t.Errorf("session %v since %s, want needs_you since %s as before", got.State, got.StateAt, at(600))
	}
	if logs.String() != "" {
		t.Errorf("logged %q, want nothing", logs.String())
	}
}

// A poll stamped before the step and applied after it is dated now, so that
// it does not date the session ahead of what follows.
func TestTracker_PollStampedBeforeTheStepIsDatedNow(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "UserPromptSubmit"))

	h.clock.Set(at(0))
	idle := busyPoll(hour+1, s1)
	idle.Status = "idle"
	h.tr.ApplyPoll(dirA, at(hour+1), []domain.Poll{idle})
	h.tr.ApplyPoll(dirA, at(5), []domain.Poll{busyPoll(5, s1)})

	if got := h.session(s1); got.State != domain.StateWorking {
		t.Errorf("session %v, want working: the poll after the late one is not stale", got.State)
	}
}

// So are the absences of a poll dated more than ten minutes ahead: a session
// it misses ends as of now, not ahead of everything that follows.
func TestTracker_PollDatedAheadDatesItsAbsencesNow(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.tr.Apply(statusLine(0, s1))

	h.clock.Set(at(60))
	h.tr.ApplyPoll(dirA, at(hour+60), nil)

	got := h.session(s1)
	if got.State != domain.StateEnded || !got.StateAt.Equal(at(60)) {
		t.Errorf("session %v since %s, want ended since %s", got.State, got.StateAt, at(60))
	}
}

func TestTracker_ClockSetBackExpiresWaitingCallsOnTime(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.RecordAPI(request(at(hour), s1, "Opus 5.5", 1))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.clock.Set(at(11 * 60))
	h.tr.Apply(hook(11*60, s1, "SessionStart"))

	if got := h.session(s1).Models; len(got) != 0 {
		t.Errorf("session models %+v, want none: the call waited over ten minutes for it", got)
	}
}

func TestTracker_ClockSetBackKeepsSharesToTheirWindow(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "SessionStart"))
	h.tr.Apply(hook(hour, s2, "SessionStart"))
	h.tr.RecordAPI(request(at(hour), s1, "Opus 5.5", 1))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.clock.Set(at(61 * 60))
	h.tr.RecordAPI(request(at(61*60), s2, "Opus 5.5", 1))

	if got := h.session(s1).Share; got != 0 {
		t.Errorf("s1's share is %v, want 0: its spend is more than an hour old", got)
	}
	if got := h.session(s2).Share; got != 1 {
		t.Errorf("s2's share is %v, want 1", got)
	}
}

func TestTracker_ClockSetBackKeepsAlertsDatedInThePast(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(withWindows(statusLine(hour, s1), nil, window(95, at(48*hour))))
	h.tr.Snapshot()

	h.clock.Set(at(5))
	for _, a := range h.tr.Snapshot().Alerts {
		if a.Since.After(at(5)) {
			t.Errorf("%s alert dated %s, after the clock's %s", a.Kind, a.Since, at(5))
		}
	}
}

// The week's usage is sampled once a minute while it holds steady.
func TestTracker_ClockSetBackKeepsSamplingTheLimits(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(withWindows(statusLine(hour, s1), nil, window(50, at(48*hour))))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.clock.Set(at(61))
	h.tr.Apply(withWindows(statusLine(61, s1), nil, window(50, at(48*hour))))

	if _, _, samples, _ := h.rec.recorded(); len(samples) != 2 {
		t.Errorf("recorded %d samples, want 2: a minute passed between the status lines", len(samples))
	}
}

// A window with no known reset takes a lower reading once the one held was
// first taken longer ago than the window lasts, as the step moved it.
func TestTracker_ClockSetBackKeepsAReadingsAge(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(withWindows(statusLine(hour, s1), window(100, time.Time{}), nil))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.clock.Set(at(5*hour + 1))
	h.tr.Apply(withWindows(statusLine(5*hour+1, s2), window(20, time.Time{}), nil))

	if got := h.account(dirA).FiveHour; got == nil || got.UsedPct != 20 {
		t.Errorf("five-hour window %+v, want the 20%% reading: the 100%% held was taken over five hours before", got)
	}
}

// How fresh a reading is follows the step too: a response after it is
// fresher than one before, and a session that has had none since reports
// older news.
func TestTracker_ClockSetBackKeepsReadingsInOrderOfFreshness(t *testing.T) {
	h, _ := newSteppingHarness(t)
	busy, other := s1, s2
	h.clock.Set(at(hour))
	h.tr.RecordAPI(request(at(hour), busy, "Opus 5.5", 0.1))
	h.tr.Apply(withWindows(statusLine(hour+1, busy), nil, window(95, weekResets)))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.tr.RecordAPI(request(at(5), other, "Opus 5.5", 0.1))
	h.tr.Apply(withWindows(statusLine(6, other), nil, window(0, weekResets)))
	if got := h.account(dirA).SevenDay; got == nil || got.UsedPct != 0 {
		t.Fatalf("weekly window %+v, want the 0%% of the response after the step", got)
	}
	h.clock.Set(at(11))
	h.tr.Apply(withWindows(statusLine(11, busy), nil, window(95, weekResets)))

	if got := h.account(dirA).SevenDay; got == nil || got.UsedPct != 0 {
		t.Errorf("weekly window %+v, want the 0%% still: the 95%% came with a response before the step", got)
	}
}

// A reported spend limit stands for an hour after it was reported, as the
// step moved it.
func TestTracker_ClockSetBackKeepsAReportToItsHour(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(2 * hour))
	h.tr.Apply(spendLimitLine(2*hour, 12.5, 50))

	h.clock.Set(at(0))
	h.tr.Snapshot()

	h.clock.Set(at(hour - 1))
	if got := h.account(dirA).Credits; got == nil || got.Source != domain.CreditSourceReported {
		t.Fatalf("credits %+v just under an hour after the report, want the reported figures", got)
	}
	h.clock.Set(at(hour))
	if got := h.account(dirA).Credits; got != nil {
		t.Errorf("credits %+v an hour after the report, as the step moved it, want none", got)
	}
}

func TestTracker_ClockSetBackKeepsSinceWhenASpendLimitIsLow(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(2 * hour))
	h.tr.Apply(spendLimitLine(2*hour-60, 40, 50))
	h.tr.Apply(spendLimitLine(2*hour, 45, 50))

	h.clock.Set(at(0))

	if low := alertsOfKind(h.tr.Snapshot(), domain.AlertCreditsLow); len(low) != 1 || !low[0].Since.Equal(at(-60)) {
		t.Errorf("credits_low alerts %+v, want one since %s: a minute before the step", low, at(-60))
	}
	_, accounts, _, _ := h.rec.recorded()
	want := domain.SpendReport{SpendLimit: domain.SpendLimit{UsedUSD: 45, LimitUSD: 50}, At: at(0), LowSince: at(-60)}
	if got := accounts[len(accounts)-1].Spend; got != want {
		t.Errorf("recorded the report %+v, want %+v", got, want)
	}
}

// What came after the step is newer than all that a process can have heard while
// no server ran before it.
func TestTracker_ClockSetBackAfterARestartKeepsReadingsInOrder(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Restore(keptBefore(5, hour-50, saidBefore(s2, 22, 10, hour-50, 5)))
	shownWeekly(h, processLine(hour+5, s1, 11, 60, 4))

	h.clock.Set(at(0))
	h.tr.Snapshot()

	_, accounts, _, _ := h.rec.recorded()
	if got := accounts[len(accounts)-1].FreshAs.SevenDay; !got.Equal(at(-55)) {
		t.Errorf("recorded the week as of a response at %s, want %s", got, at(-55))
	}
	moved := []tracker.ProcessReport{saidBefore(s1, 11, 60, 0, 4), saidBefore(s2, 22, 10, -55, 5)}
	moved[0].RespondedAt = time.Time{}
	if got := h.rec.processes[len(h.rec.processes)-2:]; !reflect.DeepEqual(got, moved) {
		t.Errorf("recorded\n got %+v\nwant %+v", got, moved)
	}
	shownWeekly(h, processLine(10, s2, 22, 10, 5))
	if got := time.Time(h.account(dirA).SevenDay.ObservedAt); !got.Equal(at(10)) {
		t.Errorf("the week was observed at %s, want %s, by the process that it is from", got, at(10))
	}
	shownWeekly(h, processLine(20, s2, 22, 12, 6))
	if got := shownWeekly(h, processLine(30, s3, 33, 60, 100)); got != 6 {
		t.Errorf("shown %v%% once a process not heard of before said 100%%, want the 6%% of the response after the step", got)
	}
	if got := shownWeekly(h, processLine(40, s1, 11, 62, 7)); got != 7 {
		t.Errorf("shown %v%% after the next response, want its 7%%", got)
	}
}

func TestTracker_ClockSetBackKeepsARefusalInOrder(t *testing.T) {
	// The session s2 has the newest response as the clock is set back from an hour
	// to zero.
	for name, tc := range map[string]struct {
		before, after []domain.Status
		want          float64
	}{
		"the refusal is after it": {
			nil, []domain.Status{processLine(10, s1, 11, 2, 100)}, 100,
		},
		"the next response is after it": {
			[]domain.Status{processLine(hour, s1, 11, 2, 100)}, []domain.Status{processLine(10, s2, 22, 5, 5), processLine(20, s1, 11, 2, 100)}, 5,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newSteppingHarness(t)
			h.applied(append([]domain.Status{
				processLine(hour-60, s1, 11, 2, 62), processLine(hour-40, s2, 22, 1, 60), processLine(hour-30, s2, 22, 2, 63),
			}, tc.before...)...)
			h.clock.Set(at(hour))
			h.tr.Snapshot()
			h.clock.Set(at(0))
			h.tr.Snapshot()

			h.applied(tc.after...)

			if got := pctOf(h.account(dirA).SevenDay); got != tc.want {
				t.Errorf("shown %v%%, want %v%%", got, tc.want)
			}
		})
	}
}

// What a store kept can be dated ahead, when the clock was set back while no
// server ran. The next responses count all the same.
func TestTracker_RestoredResponsesFromTheFutureHoldUpNoNewer(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Restore(keptBefore(5, 2*hour, saidBefore(s1, 11, 60, 2*hour, 4)))

	for i, line := range []domain.Status{
		processLine(10, s1, 11, 60, 4), processLine(20, s2, 22, 10, 5), processLine(30, s2, 22, 12, 6),
		processLine(40, s1, 11, 62, 7), processLine(50, s2, 22, 14, 3),
	} {
		want := []float64{5, 5, 6, 7, 3}[i]
		if got := shownWeekly(h, line); got != want {
			t.Errorf("shown %v%% after line %d, want %v%%", got, i+1, want)
		}
	}
}

func TestTracker_ClockSetBackMovesSinceWhenALimitIsAhead(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.applied(limitsAt(hour, 50, at(hour+1800), 40), limitsAt(hour+300, 60, at(hour+1800), 41), limitsAt(hour+600, 70, at(hour+1800), 42))

	h.clock.Set(at(600))

	if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(domain.FiveHourWindow, 600); !slices.Equal(got, want) {
		t.Errorf("alerts %v, want %v", got, want)
	}
	_, accounts, _, _ := h.rec.recorded()
	if got, want := accounts[len(accounts)-1].AheadSince, (domain.WindowTimes{FiveHour: at(600), SevenDay: at(600)}); got != want {
		t.Errorf("recorded the limits as ahead since %v, want %v", got, want)
	}
}

func TestTracker_ClockSetBackMovesSinceWhenALimitIsNoLongerAhead(t *testing.T) {
	const resets, step = 9000, 650
	for name, inWindow := range inEachWindow {
		// The limit is ahead for the last time at 2700 s.
		for when, stepped := range map[string]int{"just then": 2700, "later": 4500} {
			t.Run(string(name)+", "+when, func(t *testing.T) {
				h, _ := newSteppingHarness(t)
				apiMS := int64(0)
				read := func(sec int, pct float64) {
					apiMS += 100
					h.applied(withAPITime(inWindow(fiveHourAt(sec, pct, resets)), apiMS))
				}
				read(0, 50)
				read(300, 60)
				for sec := 600; sec <= stepped; sec += 300 {
					read(sec, 70)
				}
				h.clock.Set(at(stepped - step))
				h.tr.Snapshot()
				for sec := stepped + 300; sec <= 4500; sec += 300 {
					read(sec-step, 70)
				}

				read(4501-step, 89)

				if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(name, 4501-step); !slices.Equal(got, want) {
					t.Errorf("alerts %v, want %v: it was gone for more than 30 minutes", got, want)
				}
			})
		}
	}
}

// A time after now would put the alert behind the others until then.
func TestTracker_ARestoredLimitIsNotAheadSinceTheFuture(t *testing.T) {
	future := domain.WindowTimes{FiveHour: at(2 * hour), SevenDay: at(2 * hour)}
	rising := []domain.Sample{{At: at(-600), UsedPct: 50, ResetsAt: at(hour)}, {At: at(-300), UsedPct: 60, ResetsAt: at(hour)}, {At: at(0), UsedPct: 70, ResetsAt: at(hour)}}
	held := window(70, at(hour))
	for name, tc := range map[domain.LimitWindow]struct {
		limits  domain.Limits
		samples domain.WindowSamples
	}{
		domain.FiveHourWindow: {domain.Limits{FiveHour: held, ObservedAt: at(0)}, domain.WindowSamples{FiveHour: rising}},
		domain.SevenDayWindow: {domain.Limits{SevenDay: held, ObservedAt: at(0)}, domain.WindowSamples{SevenDay: rising}},
	} {
		t.Run(string(name), func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			h.tr.Restore(tracker.Restored{
				Accounts: []domain.Account{{Dir: dirA, Limits: tc.limits, AheadSince: future}},
				Samples:  map[domain.ConfigDir]domain.WindowSamples{dirA: tc.samples},
			})

			if got, want := datedAlerts(h.tr.Snapshot()), aheadOf(name, 0); !slices.Equal(got, want) {
				t.Errorf("alerts %v, want %v", got, want)
			}
		})
	}
}

// A report that a store kept can be dated ahead, when the clock was set back
// while no server ran.
func TestTracker_RestoredSpendLimitFromTheFutureStandsForItsHour(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	ahead := domain.SpendReport{SpendLimit: domain.SpendLimit{UsedUSD: 45, LimitUSD: 50}, At: at(2 * hour), LowSince: at(hour)}
	h.tr.Restore(tracker.Restored{Accounts: []domain.Account{{Dir: dirA, Spend: ahead}}})

	if low := alertsOfKind(h.tr.Snapshot(), domain.AlertCreditsLow); len(low) != 1 || !low[0].Since.Equal(at(0)) {
		t.Errorf("credits_low alerts %+v, want one since now, %s", low, at(0))
	}
	h.clock.Set(at(hour))
	if got := h.account(dirA).Credits; got != nil {
		t.Errorf("credits %+v an hour after the restart, want none", got)
	}
	h.tr.Apply(spendLimitLine(hour, 1, 50))
	if got := h.account(dirA).Credits; got == nil || got.SpentUSD != 1 {
		t.Errorf("credits %+v, want the $1 spent that was reported since", got)
	}
}

// A call that no status line has placed on an account by the step moves with
// it, so the line that places it after the step is not dated ahead.
func TestTracker_ClockSetBackMovesACallNoLineHasPlaced(t *testing.T) {
	h, _ := newSteppingHarness(t)
	busy, other := s1, s2
	h.clock.Set(at(hour))
	h.tr.RecordAPI(request(at(hour), busy, "Opus 5.5", 0.1))
	h.tr.Apply(withWindows(statusLine(hour, busy), nil, window(95, weekResets)))
	h.tr.RecordAPI(request(at(hour), busy, "Opus 5.5", 0.1))

	h.clock.Set(at(0))
	h.tr.Snapshot()
	h.tr.RecordAPI(request(at(5), other, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(6, other, 0))

	if got := shownWeekly(h, weeklyFrom(11, busy, 95)); got != 0 {
		t.Errorf("shown %v%%, want the 0%% of the response after the step: the busy session's last call came before it", got)
	}
}

// The clock is set back two hours while a batch of call events is on its way:
// a call the idle session made just before the step arrives after it,
// stamped by the clock before the step. The busy session's calls after the
// step came later, so its readings are the fresher ones.
func TestTracker_ACallStampedBeforeTheStepDoesNotFreshenItsSessionForHours(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	busy, idle := s1, s2
	h.clock.Set(at(7000))
	h.tr.RecordAPI(request(at(7000), idle, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(7001, idle, 97), 1000))
	h.tr.RecordAPI(request(at(7095), idle, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(7096, idle, 97), 1100))
	h.tr.RecordAPI(request(at(7100), busy, "Opus 5.5", 0.1))
	if got := shownWeekly(h, withAPITime(weeklyFrom(7101, busy, 100), 500)); got != 100 {
		t.Fatalf("shown %v%% before the step, want 100%%", got)
	}

	h.clock.Set(at(-100))
	h.tr.RecordAPI(request(at(7098), idle, "Opus 5.5", 0.1))

	below, views := 0, 0
	for sec := 0; sec < 600; sec += 10 {
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec, idle, 97), 1100)); got < 100 {
			below++
		}
		h.tr.RecordAPI(request(at(sec+3), busy, "Opus 5.5", 0.5))
		if got := shownWeekly(h, withAPITime(weeklyFrom(sec+4, busy, 100), 500+int64(sec+4))); got < 100 {
			below++
		}
		views += 2
	}
	if below > 0 {
		t.Errorf("weekly window shown below 100%% in %d of %d views over the 10 minutes after the step, want none", below, views)
	}
	h.clock.Set(at(600))
	if got := h.account(dirA).Credits; got == nil || !got.Active || got.SpentUSD < 30 {
		t.Errorf("credits %+v, want active, with the $30 the busy session spent at the limit after the step", got)
	}
}

// As above for sessions whose lines report no API time, whose next line takes
// a call that arrives: the call stamped before the step is dated at the step,
// as a poll stamped before it is, so it cannot keep the idle session ahead of
// the busy one's responses after the step.
func TestTracker_ACallStampedBeforeTheStepIsDatedAtTheStep(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	busy, idle := s1, s2
	h.clock.Set(at(7000))
	h.tr.RecordAPI(request(at(7000), idle, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(7001, idle, 97))
	h.tr.RecordAPI(request(at(7095), idle, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(7096, idle, 97))
	h.tr.RecordAPI(request(at(7100), busy, "Opus 5.5", 0.1))
	shownWeekly(h, weeklyFrom(7101, busy, 100))

	h.clock.Set(at(-100))
	h.tr.RecordAPI(request(at(7098), idle, "Opus 5.5", 0))
	shownWeekly(h, weeklyFrom(0, idle, 97))

	below, views := 0, 0
	for sec := 0; sec < 600; sec += 10 {
		h.tr.RecordAPI(request(at(sec+3), busy, "Opus 5.5", 0.5))
		if got := shownWeekly(h, weeklyFrom(sec+4, busy, 100)); got < 100 {
			below++
		}
		if got := shownWeekly(h, weeklyFrom(sec+10, idle, 97)); got < 100 {
			below++
		}
		views += 2
	}
	if below > 0 {
		t.Errorf("weekly window shown below 100%% in %d of %d views from the busy session's first response after the step on, want none", below, views)
	}
	// Dated at the step, the idle session's reading there is the newest until
	// the busy one's next line, so the call made in between falls outside the
	// stretch on credits; every later one is counted.
	h.clock.Set(at(610))
	if got := h.account(dirA).Credits; got == nil || !got.Active || !near(got.SpentUSD, 29.5) {
		t.Errorf("credits %+v, want active, with the $29.50 the busy session spent at the limit from its first line after the step", got)
	}
}

// The two hooks /clear fires can arrive either side of the step.
func TestTracker_ClockSetBackStillLinksAClear(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "SessionStart"))
	h.tr.Apply(hook(hour, s2, "SessionStart"))

	h.clock.Set(at(1))
	h.tr.Apply(sessionEnd(1, s1, "clear"))

	if got := h.session(s2).Replaces; got != s1 {
		t.Errorf("s2 replaces %q, want %q", got, s1)
	}
}

// What is kept across restarts follows the step.
func TestTracker_ClockSetBackIsRecorded(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.Apply(hook(hour, s1, "PermissionRequest"))
	h.tr.SetAccount(domain.Account{Dir: dirA, Email: "dev@example.com", ProbedAt: at(hour)})

	h.clock.Set(at(5))
	h.tr.Snapshot()

	sessions, accounts, _, _ := h.rec.recorded()
	if last := sessions[len(sessions)-1]; !last.StateAt.Equal(at(5)) {
		t.Errorf("the session last recorded changed state at %s, want %s", last.StateAt, at(5))
	}
	if last := accounts[len(accounts)-1]; !last.ProbedAt.Equal(at(5)) {
		t.Errorf("the account last recorded was probed at %s, want %s", last.ProbedAt, at(5))
	}
}

// A call that waits for its session across the step is dated as the step
// moved it once the session appears.
func TestTracker_ClockSetBackKeepsWaitingCallsToTheirWindow(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.RecordAPI(request(at(hour), s1, "Opus 5.5", 1))

	h.clock.Set(at(0))
	h.tr.Apply(hook(0, s1, "SessionStart"))
	h.clock.Set(at(61 * 60))
	h.tr.Apply(hook(61*60, s2, "SessionStart"))
	h.tr.RecordAPI(request(at(61*60), s2, "Opus 5.5", 1))

	if got := h.session(s1).Share; got != 0 {
		t.Errorf("s1's share is %v, want 0: its call is more than an hour old", got)
	}
}
