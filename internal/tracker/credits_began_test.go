package tracker_test

import (
	"math"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// limitReachedAt is when crossTheWeeklyLimit's account reaches its limit.
const limitReachedAt = 60

// crossTheWeeklyLimit plays an account that works in s2 while s1's status line
// reports the weekly limit reached, at limitReachedAt.
func crossTheWeeklyLimit(t *testing.T, credits map[domain.ConfigDir]domain.AccountConfig) *harness {
	t.Helper()
	h := newSubscribedHarness(t, tracker.Config{Accounts: credits, Alerts: defaultAlerts})
	h.tr.Apply(statusLine(0, s2))
	h.tr.Apply(weekly(0, 99))
	h.tr.Apply(weekly(limitReachedAt, 100))
	return h
}

// callBetween is a call of s2 that began at fromSec and ended at toSec.
func callBetween(fromSec, toSec int, costUSD float64) domain.APIRequest {
	r := request(at(toSec), s2, "Opus 5.5", costUSD)
	r.DurationMS = int64(toSec-fromSec) * 1000
	return r
}

// onPlan and onCredits are the credits shown of an account that crossed its
// weekly limit and has spent spentUSD of the twenty dollars recorded.
func onPlan(spentUSD float64) tracker.CreditsView {
	return tracker.CreditsView{
		BalanceUSD: 20, SpentUSD: spentUSD, RemainingUSD: 20 - spentUSD, Days: 30, Source: domain.CreditSourceEstimate,
	}
}

func onCredits(spentUSD float64) tracker.CreditsView {
	v := onPlan(spentUSD)
	v.Active, v.OnCreditsSince = true, tracker.Timestamp(at(limitReachedAt))
	return v
}

// assertOnPlan checks that the account shows want, nil being no credits at
// all, and raises no credits_active alert.
func assertOnPlan(t *testing.T, h *harness, want *tracker.CreditsView) {
	t.Helper()
	got := h.account(dirA).Credits
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Errorf("credits %+v, want %+v", got, want)
	}
	if active := alertsOfKind(h.tr.Snapshot(), domain.AlertCreditsActive); len(active) != 0 {
		t.Errorf("credits_active alerts %+v, want none", active)
	}
}

// assertOnCredits checks that the account shows want, and one credits_active
// alert since the limit was reached.
func assertOnCredits(t *testing.T, h *harness, want tracker.CreditsView) {
	t.Helper()
	if got := h.account(dirA).Credits; got == nil || *got != want {
		t.Errorf("credits %+v, want %+v", got, want)
	}
	active := alertsOfKind(h.tr.Snapshot(), domain.AlertCreditsActive)
	if len(active) != 1 || active[0].Dir != dirA || !active[0].Since.Equal(at(limitReachedAt)) {
		t.Errorf("credits_active alerts %+v, want one for %s since %v", active, dirA, at(limitReachedAt))
	}
}

// The plan let the call in, so its end says nothing of credits, however long
// the account then sits at its limit without another.
func TestTracker_ACallUnderWayAtTheLimitIsNotOnCredits(t *testing.T) {
	spentNothing := onPlan(0)
	for name, tc := range map[string]struct {
		grants map[domain.ConfigDir]domain.AccountConfig
		want   *tracker.CreditsView
	}{
		"nothing recorded": {},
		"grants recorded":  {twentyDollars, &spentNothing},
	} {
		t.Run(name, func(t *testing.T) {
			h := crossTheWeeklyLimit(t, tc.grants)
			h.tr.RecordAPI(callBetween(-150, 90, 2))

			for _, sec := range []int{90, 4 * 86400} {
				h.clock.Set(at(sec))
				assertOnPlan(t, h, tc.want)
			}
		})
	}
}

func TestTracker_ACallBegunAfterTheLimitIsOnCredits(t *testing.T) {
	unrecorded := tracker.CreditsView{
		Days: 30, OnCreditsSince: tracker.Timestamp(at(limitReachedAt)), Active: true, Source: domain.CreditSourceUnrecorded,
	}
	for name, tc := range map[string]struct {
		grants map[domain.ConfigDir]domain.AccountConfig
		want   tracker.CreditsView
	}{
		"nothing recorded": {nil, unrecorded},
		"grants recorded":  {twentyDollars, onCredits(2)},
	} {
		for began, fromSec := range map[string]int{"as it was reached": limitReachedAt, "after it": limitReachedAt + 1} {
			t.Run(name+", "+began, func(t *testing.T) {
				h := crossTheWeeklyLimit(t, tc.grants)
				h.tr.RecordAPI(callBetween(fromSec, 90, 2))
				h.clock.Set(at(90))

				assertOnCredits(t, h, tc.want)
			})
		}
	}
}

func TestTracker_OnlyTheCallBegunAfterTheLimitIsSpentFromCredits(t *testing.T) {
	underWay := callBetween(-150, 90, 2)
	for name, calls := range map[string][]domain.APIRequest{
		"the later one ends first": {callBetween(70, 80, 4), underWay},
		"the later one ends last":  {underWay, callBetween(95, 100, 4)},
	} {
		t.Run(name, func(t *testing.T) {
			h := crossTheWeeklyLimit(t, twentyDollars)
			for _, call := range calls {
				h.tr.RecordAPI(call)
			}
			h.clock.Set(at(110))

			assertOnCredits(t, h, onCredits(4))
		})
	}
}

// Credits paid for a call that began on them, though the window reset before
// it ended.
func TestTracker_ACallBegunOnCreditsIsSpentThoughItOutlastsTheSpan(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	resets := at(100)
	h.tr.Apply(withWindows(statusLine(0, s1), nil, window(100, resets)))
	h.tr.Apply(statusLine(0, s2))
	h.tr.RecordAPI(callBetween(90, 110, 2))
	h.tr.RecordAPI(callBetween(105, 115, 4))
	h.clock.Set(at(120))

	spent := onPlan(2)
	assertOnPlan(t, h, &spent)
}

// A duration that is unknown or cannot be one says nothing of when a call
// began, so the call counts by when it ended. One longer than the session has
// lasted dates it that far back, before the limit.
func TestTracker_ACallsStartIsWorkedOutFromItsDuration(t *testing.T) {
	const aDayMS = 86400 * 1000
	for name, tc := range map[string]struct {
		durationMS int64
		onCredits  bool
	}{
		"unknown":                       {0, true},
		"negative":                      {-240_000, true},
		"longer than the session":       {aDayMS, false},
		"longer than any time.Duration": {math.MaxInt64, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := crossTheWeeklyLimit(t, twentyDollars)
			r := request(at(90), s2, "Opus 5.5", 2)
			r.DurationMS = tc.durationMS
			h.tr.RecordAPI(r)
			h.clock.Set(at(100))

			if tc.onCredits {
				assertOnCredits(t, h, onCredits(2))
				return
			}
			spentNothing := onPlan(0)
			assertOnPlan(t, h, &spentNothing)
		})
	}
}

// A restored row counts by the earliest start of its calls, and by its minute
// when it has none, as one from before starts were kept.
func TestTracker_RestoredUsageCountsByItsEarliestStart(t *testing.T) {
	limitAt := at(30)
	for name, tc := range map[string]struct {
		row          tracker.UsageRow
		wantSpentUSD float64
	}{
		"a start before the limit, in a later minute":    {tracker.UsageRow{Minute: at(60), BeganAt: at(29)}, 0},
		"a start after the limit, in the limit's minute": {tracker.UsageRow{Minute: at(0), BeganAt: at(31)}, 2},
		"no start, in the limit's minute":                {tracker.UsageRow{Minute: at(0)}, 0},
		"no start, in a later minute":                    {tracker.UsageRow{Minute: at(60)}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
			row := tc.row
			row.Dir, row.Session, row.Model, row.CostUSD, row.Requests = dirA, s1, "Opus 5.5", 2, 1
			h.clock.Set(at(120))
			h.tr.Restore(tracker.Restored{
				Samples: map[domain.ConfigDir]domain.WindowSamples{dirA: {SevenDay: []domain.Sample{
					{At: limitAt, UsedPct: 100, ResetsAt: weekResets},
				}}},
				Usage: []tracker.UsageRow{row},
			})

			got := h.account(dirA).Credits

			if got == nil || got.SpentUSD != tc.wantSpentUSD || got.Active != (tc.wantSpentUSD > 0) {
				t.Errorf("credits %+v, want $%v spent on credits", got, tc.wantSpentUSD)
			}
			if spend := h.account(dirA).SpendTodayUSD; spend != 2 {
				t.Errorf("spend today $%v, want the row's $2 whenever its calls began", spend)
			}
		})
	}
}

// The clock set back moves when a call began along with the limit it is
// judged against.
func TestTracker_ClockSetBackKeepsACallUnderWayOffCredits(t *testing.T) {
	const hour = 3600
	h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
	h.clock.Set(at(hour))
	h.tr.Apply(statusLine(hour, s2))
	h.tr.Apply(weekly(hour, 100))
	h.tr.RecordAPI(callBetween(hour-5, hour+30, 2))
	h.tr.RecordAPI(callBetween(hour+5, hour+35, 4))
	h.clock.Set(at(hour + 40))
	h.tr.Snapshot()

	h.clock.Set(at(100))

	if got := h.account(dirA).Credits; got == nil || got.SpentUSD != 4 || !got.Active {
		t.Errorf("credits %+v after the clock was set back, want the $4 of the call begun at the limit alone", got)
	}
}

// A call's record comes a few seconds after the call ends. When the clock is
// set back in between, the limit has moved back with it and the record's times
// have not, and the call still counts by which of the two came first.
func TestTracker_ACallRecordedAfterTheClockIsSetBackKeepsItsSideOfTheLimit(t *testing.T) {
	const hour = 3600
	for name, tc := range map[string]struct {
		beganSec     int
		wantSpentUSD float64
	}{
		"under way at the limit": {hour - 240, 0},
		"begun after the limit":  {hour + 5, 2},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSubscribedHarness(t, tracker.Config{Accounts: twentyDollars, Alerts: defaultAlerts})
			h.clock.Set(at(hour))
			h.tr.Apply(statusLine(hour, s2))
			h.tr.Apply(weekly(hour, 100))
			h.clock.Set(at(hour + 32))
			h.tr.Snapshot()

			h.clock.Set(at(34))
			h.tr.RecordAPI(callBetween(tc.beganSec, hour+30, 2))

			for _, sec := range []int{34, 86400} {
				h.clock.Set(at(sec))
				onCredits := tc.wantSpentUSD > 0
				if got := h.account(dirA).Credits; got == nil || got.SpentUSD != tc.wantSpentUSD || got.Active != onCredits {
					t.Errorf("credits %+v at %d s, want $%v spent, on credits %v", got, sec, tc.wantSpentUSD, onCredits)
				}
				if active := alertsOfKind(h.tr.Snapshot(), domain.AlertCreditsActive); (len(active) == 1) != onCredits {
					t.Errorf("credits_active alerts %+v at %d s, want one: %v", active, sec, onCredits)
				}
			}
		})
	}
}
