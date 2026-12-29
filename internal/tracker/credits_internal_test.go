package tracker

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// limitReset is when the weekly window of atWeeklyLimit resets.
var limitReset = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

// subscribed is an account that may have usage credits.
var subscribed = domain.Account{Auth: domain.AuthSubscription}

// atWeeklyLimit is an account whose weekly window reached its limit at since,
// having been one point short of it a minute before.
func atWeeklyLimit(since time.Time) *accountEntry {
	return &accountEntry{account: subscribed, samples: domain.WindowSamples{SevenDay: []domain.Sample{
		{At: since.Add(-time.Minute), UsedPct: 99, ResetsAt: limitReset},
		{At: since, UsedPct: 100, ResetsAt: limitReset},
	}}}
}

func TestCreditEstimate_OnCreditsWithNothingRecordedStillShows(t *testing.T) {
	since := time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)
	entry := atWeeklyLimit(since)
	entry.credits.recordCall(domain.CreditCall{BeganAt: since.Add(-30 * time.Second), CostUSD: 1})
	entry.credits.recordCall(domain.CreditCall{BeganAt: since.Add(5 * time.Minute), CostUSD: 2.5})
	entry.credits.recordCall(domain.CreditCall{BeganAt: since.Add(8 * time.Minute), CostUSD: 4})

	got, show := entry.creditEstimate(nil, since.Add(10*time.Minute))

	want := domain.CreditEstimate{OnCreditsSince: since, Active: true, Source: domain.CreditSourceUnrecorded}
	if !show || got != want {
		t.Errorf("creditEstimate() = %+v, shown %v; want %+v, shown", got, show, want)
	}
}

func TestCreditEstimate_NothingRecordedAndNotOnCreditsShowsNothing(t *testing.T) {
	since := time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)
	belowLimit := &accountEntry{account: subscribed, samples: domain.WindowSamples{SevenDay: []domain.Sample{
		{At: since, UsedPct: 99, ResetsAt: limitReset},
	}}}
	for name, tc := range map[string]struct {
		entry       *accountEntry
		called, now time.Time
	}{
		"below the limit":                     {belowLimit, since.Add(time.Minute), since.Add(2 * time.Minute)},
		"at the limit, no call made since":    {atWeeklyLimit(since), since.Add(-30 * time.Second), since.Add(2 * time.Minute)},
		"on credits until the window's reset": {atWeeklyLimit(since), since.Add(time.Minute), limitReset},
	} {
		t.Run(name, func(t *testing.T) {
			tc.entry.credits.recordCall(domain.CreditCall{BeganAt: tc.called, CostUSD: 2.5})

			if got, show := tc.entry.creditEstimate(nil, tc.now); show || got.Active {
				t.Errorf("creditEstimate() = %+v, shown %v; want it off credits and not shown", got, show)
			}
		})
	}
}

// The calls an estimate reads, and those pruning keeps, are those found by
// looking through every span for each call, whatever order the calls were
// recorded in.
func TestAccountCredits_OnePassAgreesWithLookingThroughEverySpan(t *testing.T) {
	rng := rand.New(rand.NewPCG(243, 2026)) //nolint:gosec // G404: a fixed seed; nothing secret
	base := time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	byTime := func(a, b domain.CreditCall) int { return a.BeganAt.Compare(b.BeganAt) }
	held := func(spans []domain.OnCreditsSpan, call domain.CreditCall) bool {
		return slices.ContainsFunc(spans, func(s domain.OnCreditsSpan) bool { return s.Holds(call.BeganAt) })
	}
	for range 3000 {
		var spans []domain.OnCreditsSpan
		sec := 0
		for range rng.IntN(8) {
			from := sec + rng.IntN(300)
			sec = from + 1 + rng.IntN(300)
			spans = append(spans, domain.OnCreditsSpan{From: at(from), To: at(sec)})
		}
		if len(spans) > 0 && rng.IntN(2) == 0 {
			spans[len(spans)-1].To = time.Time{}
		}
		end := sec + 300
		var credits accountCredits
		var recorded []domain.CreditCall
		for range rng.IntN(40) {
			call := domain.CreditCall{BeganAt: at(rng.IntN(end)), CostUSD: float64(rng.IntN(4))}
			credits.recordCall(call)
			recorded = append(recorded, call)
		}
		slices.SortStableFunc(recorded, byTime)
		if !slices.Equal(credits.calls, recorded) {
			t.Fatalf("calls held %v, want those recorded in time order %v", credits.calls, recorded)
		}

		var want []domain.CreditCall
		for _, call := range recorded {
			if held(spans, call) {
				want = append(want, call)
			}
		}
		if got := credits.callsIn(spans); !slices.Equal(got, want) {
			t.Fatalf("spans %v\ncalls %v\ncallsIn() = %v, want %v", spans, recorded, got, want)
		}

		oldest := at(rng.IntN(end))
		horizon := oldest.Add(time.Duration(rng.IntN(end)) * time.Second)
		credits.prune(spans, horizon, oldest)
		kept := slices.DeleteFunc(slices.Clone(recorded), func(call domain.CreditCall) bool {
			return call.BeganAt.Before(oldest) || (call.BeganAt.Before(horizon) && !held(spans, call))
		})
		if !slices.Equal(credits.calls, kept) {
			t.Fatalf("spans %v\ncalls %v\npruned before %v, horizon %v: kept %v, want %v", spans, recorded, oldest, horizon, credits.calls, kept)
		}
	}
}
