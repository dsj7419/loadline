package domain_test

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

func ago(minutes int) time.Time { return t0.Add(-time.Duration(minutes) * time.Minute) }

func later(hours int) time.Time { return t0.Add(time.Duration(hours) * time.Hour) }

func sampleAgo(minutes int, usedPct float64) domain.Sample {
	return domain.Sample{At: ago(minutes), UsedPct: usedPct}
}

// resettingAt gives each of samples the reset time resetsAt.
func resettingAt(resetsAt time.Time, samples ...domain.Sample) []domain.Sample {
	for i := range samples {
		samples[i].ResetsAt = resetsAt
	}
	return samples
}

func near(got, want float64) bool { return math.Abs(got-want) <= 0.01 }

func nearTime(got, want time.Time) bool { return got.Sub(want).Abs() <= time.Second }

func TestProject_TooFewSamplesUnknown(t *testing.T) {
	for name, samples := range map[string][]domain.Sample{
		"no samples": nil,
		"two samples over an hour": {
			sampleAgo(60, 50), sampleAgo(0, 60),
		},
		"three samples over under ten minutes": {
			sampleAgo(9, 50), sampleAgo(5, 52), sampleAgo(0, 54),
		},
		"three samples at one instant": {
			sampleAgo(30, 50), sampleAgo(30, 55), sampleAgo(30, 60),
		},
		"enough samples but all older than the window": {
			sampleAgo(180, 50), sampleAgo(150, 55), sampleAgo(130, 60),
		},
		"only two samples left after a reset": {
			sampleAgo(40, 90), sampleAgo(30, 95), sampleAgo(20, 2), sampleAgo(0, 4),
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := domain.Project(samples, later(3), t0); got != (domain.Projection{}) {
				t.Errorf("Project() = %+v, want unknown", got)
			}
		})
	}
}

func TestProject_ThreeSamplesOverTenMinutesKnown(t *testing.T) {
	got := domain.Project([]domain.Sample{sampleAgo(10, 50), sampleAgo(5, 51), sampleAgo(0, 52)}, later(3), t0)

	if !got.Known {
		t.Fatalf("Project() = %+v, want known: three samples over exactly ten minutes are enough", got)
	}
	if !near(got.RatePerHour, 12) {
		t.Errorf("RatePerHour = %v, want 12", got.RatePerHour)
	}
}

func TestProject_SteadyBurnRunsOutBeforeReset(t *testing.T) {
	samples := []domain.Sample{sampleAgo(60, 80), sampleAgo(30, 85), sampleAgo(0, 90)}

	got := domain.Project(samples, later(3), t0)

	if !got.Known {
		t.Fatalf("Project() = %+v, want known", got)
	}
	if !near(got.RatePerHour, 10) {
		t.Errorf("RatePerHour = %v, want 10", got.RatePerHour)
	}
	if !nearTime(got.ETA, later(1)) {
		t.Errorf("ETA = %v, want an hour from now (%v)", got.ETA, later(1))
	}
	if !got.RunsOutBeforeReset {
		t.Error("RunsOutBeforeReset = false, want true: the limit is hit in an hour, the reset is in three")
	}
	if got.AtReset != 100 {
		t.Errorf("AtReset = %v, want it capped at 100", got.AtReset)
	}
}

func TestProject_GoesOnFromNowWhenTheNewestReadingIsOld(t *testing.T) {
	samples := []domain.Sample{sampleAgo(90, 70), sampleAgo(60, 75), sampleAgo(30, 80)}

	got := domain.Project(samples, later(1), t0)

	if !got.Known || !near(got.RatePerHour, 10) {
		t.Fatalf("Project() = %+v, want known, at 10 an hour", got)
	}
	if !nearTime(got.ETA, later(2)) {
		t.Errorf("ETA = %v, want two hours from now (%v)", got.ETA, later(2))
	}
	if !near(got.AtReset, 90) {
		t.Errorf("AtReset = %v, want 90, an hour's use more than the newest reading", got.AtReset)
	}
}

func TestProject_SlowBurnOnPace(t *testing.T) {
	samples := []domain.Sample{sampleAgo(60, 50), sampleAgo(30, 51), sampleAgo(0, 52)}

	got := domain.Project(samples, later(10), t0)

	if !got.Known {
		t.Fatalf("Project() = %+v, want known", got)
	}
	if !near(got.RatePerHour, 2) {
		t.Errorf("RatePerHour = %v, want 2", got.RatePerHour)
	}
	if !near(got.AtReset, 72) {
		t.Errorf("AtReset = %v, want 72", got.AtReset)
	}
	if !nearTime(got.ETA, later(24)) {
		t.Errorf("ETA = %v, want 24 hours from now", got.ETA)
	}
	if got.RunsOutBeforeReset {
		t.Error("RunsOutBeforeReset = true, want false: the limit would be hit a day from now, the reset is in ten hours")
	}
}

func TestProject_IgnoresSamplesBeforeAReset(t *testing.T) {
	newWindow := resettingAt(later(3), sampleAgo(30, 5), sampleAgo(15, 6), sampleAgo(0, 7))
	for name, tc := range map[string]struct {
		samples  []domain.Sample
		wantRate float64
	}{
		"one reset": {
			samples: []domain.Sample{
				sampleAgo(40, 93), sampleAgo(35, 94), sampleAgo(30, 1), sampleAgo(15, 2), sampleAgo(0, 3),
			},
			wantRate: 4,
		},
		"the last of two resets wins": {
			samples: []domain.Sample{
				sampleAgo(90, 80), sampleAgo(80, 10), sampleAgo(70, 30), sampleAgo(30, 5), sampleAgo(15, 6), sampleAgo(0, 7),
			},
			wantRate: 4,
		},
		"a fall of exactly five points is a reset": {
			samples: []domain.Sample{
				sampleAgo(40, 60), sampleAgo(30, 55), sampleAgo(15, 56), sampleAgo(0, 57),
			},
			wantRate: 4,
		},
		"a known reset is one when usage falls less": {
			samples:  slices.Concat(resettingAt(ago(35), sampleAgo(60, 1), sampleAgo(40, 9)), newWindow),
			wantRate: 4,
		},
		"a known reset is one when usage rises": {
			samples:  slices.Concat(resettingAt(ago(30), sampleAgo(60, 1), sampleAgo(40, 1)), newWindow),
			wantRate: 4,
		},
		"a known reset is one after a reading that lacks it": {
			samples:  slices.Concat(resettingAt(ago(35), sampleAgo(60, 1)), []domain.Sample{sampleAgo(40, 1)}, newWindow),
			wantRate: 4,
		},
		"a known reset is one before readings that lack theirs": {
			samples: slices.Concat(resettingAt(ago(35), sampleAgo(60, 1), sampleAgo(40, 1)), []domain.Sample{
				sampleAgo(30, 5), sampleAgo(15, 6), sampleAgo(0, 7),
			}),
			wantRate: 4,
		},
		"a reading of the old window that comes after the reset": {
			samples:  slices.Concat(resettingAt(ago(35), sampleAgo(60, 1), sampleAgo(40, 1), sampleAgo(34, 1)), newWindow),
			wantRate: 4,
		},
		"a reset time corrected to an earlier one, which then comes": {
			samples:  slices.Concat(resettingAt(later(4), sampleAgo(60, 1)), resettingAt(ago(35), sampleAgo(40, 1)), newWindow),
			wantRate: 4,
		},
		"a fall ends the reset known before it": {
			samples: slices.Concat(resettingAt(ago(20), sampleAgo(60, 50), sampleAgo(40, 51)), []domain.Sample{
				sampleAgo(30, 5), sampleAgo(15, 6), sampleAgo(0, 7),
			}),
			wantRate: 4,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Project(tc.samples, later(3), t0)

			if !got.Known || !near(got.RatePerHour, tc.wantRate) {
				t.Errorf("Project() = %+v, want known at %v%%/h", got, tc.wantRate)
			}
		})
	}
}

func TestProject_ACorrectedResetTimeIsNotAReset(t *testing.T) {
	for name, first := range map[string]time.Time{"to later": ago(10), "to earlier": later(4)} {
		t.Run(name, func(t *testing.T) {
			samples := slices.Concat(
				resettingAt(first, sampleAgo(60, 50), sampleAgo(45, 51), sampleAgo(30, 52)),
				resettingAt(later(3), sampleAgo(15, 53), sampleAgo(0, 54)))

			got := domain.Project(samples, later(3), t0)

			if !got.Known || !near(got.RatePerHour, 4) {
				t.Errorf("Project() = %+v, want known at 4%%/h", got)
			}
		})
	}
}

func TestProject_SmallFallIsNotAReset(t *testing.T) {
	// A dip of 4.9 points keeps the earlier samples, which makes the trend fall.
	samples := []domain.Sample{sampleAgo(40, 60), sampleAgo(30, 55.1), sampleAgo(15, 56), sampleAgo(0, 57)}

	got := domain.Project(samples, later(3), t0)

	want := domain.Projection{Known: true, RatePerHour: 0, AtReset: 57}
	if got != want {
		t.Errorf("Project() = %+v, want %+v", got, want)
	}
}

func TestProject_FlatOrFalling(t *testing.T) {
	for name, tc := range map[string]struct {
		samples []domain.Sample
		last    float64
	}{
		"flat":    {[]domain.Sample{sampleAgo(60, 40), sampleAgo(30, 40), sampleAgo(0, 40)}, 40},
		"falling": {[]domain.Sample{sampleAgo(60, 40), sampleAgo(30, 39), sampleAgo(0, 38)}, 38},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Project(tc.samples, later(3), t0)

			want := domain.Projection{Known: true, RatePerHour: 0, AtReset: tc.last}
			if got != want {
				t.Errorf("Project() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestProject_ResetInPastUnknown(t *testing.T) {
	samples := []domain.Sample{sampleAgo(60, 80), sampleAgo(30, 85), sampleAgo(0, 90)}

	for name, resetsAt := range map[string]time.Time{
		"already past": ago(5),
		"right now":    t0,
		"not reported": {},
	} {
		t.Run(name, func(t *testing.T) {
			if got := domain.Project(samples, resetsAt, t0); got != (domain.Projection{}) {
				t.Errorf("Project() = %+v, want unknown", got)
			}
		})
	}
}

func TestProject_WindowBoundary(t *testing.T) {
	t.Run("a sample exactly 120 minutes old is used", func(t *testing.T) {
		got := domain.Project([]domain.Sample{sampleAgo(120, 40), sampleAgo(60, 45), sampleAgo(0, 50)}, later(3), t0)

		if !got.Known || !near(got.RatePerHour, 5) {
			t.Errorf("Project() = %+v, want known at 5%%/h", got)
		}
	})
	t.Run("a sample older than that is not", func(t *testing.T) {
		got := domain.Project([]domain.Sample{sampleAgo(121, 30), sampleAgo(60, 45), sampleAgo(0, 50)}, later(3), t0)

		if got != (domain.Projection{}) {
			t.Errorf("Project() = %+v, want unknown: only two samples are inside the window", got)
		}
	})
	t.Run("an old sample does not tilt the trend", func(t *testing.T) {
		got := domain.Project([]domain.Sample{sampleAgo(200, 10), sampleAgo(60, 40), sampleAgo(30, 45), sampleAgo(0, 50)}, later(3), t0)

		if !got.Known || !near(got.RatePerHour, 10) {
			t.Errorf("Project() = %+v, want known at 10%%/h", got)
		}
	})
}

func TestProject_UnsortedSamplesAreSortedWithoutTouchingTheCaller(t *testing.T) {
	sorted := []domain.Sample{sampleAgo(60, 80), sampleAgo(45, 83), sampleAgo(20, 87), sampleAgo(0, 90)}
	shuffled := []domain.Sample{sorted[2], sorted[0], sorted[3], sorted[1]}
	before := append([]domain.Sample(nil), shuffled...)

	got := domain.Project(shuffled, later(3), t0)

	if want := domain.Project(sorted, later(3), t0); got != want {
		t.Errorf("Project(shuffled) = %+v, want what the sorted samples give: %+v", got, want)
	}
	if !reflect.DeepEqual(shuffled, before) {
		t.Errorf("Project reordered the caller's slice: %v, was %v", shuffled, before)
	}
}

func TestProject_NonFiniteSamplesAreIgnored(t *testing.T) {
	good := []domain.Sample{sampleAgo(60, 80), sampleAgo(30, 85), sampleAgo(0, 90)}
	noisy := append([]domain.Sample{
		sampleAgo(50, math.NaN()), sampleAgo(40, math.Inf(1)), sampleAgo(20, math.Inf(-1)),
	}, good...)

	got := domain.Project(noisy, later(3), t0)

	if want := domain.Project(good, later(3), t0); got != want {
		t.Errorf("Project() = %+v, want %+v, as if the non-finite samples were absent", got, want)
	}
}

func TestProject_OverflowIsUnknownNotNaN(t *testing.T) {
	samples := []domain.Sample{sampleAgo(60, 0), sampleAgo(30, math.MaxFloat64), sampleAgo(0, math.MaxFloat64)}

	got := domain.Project(samples, later(3), t0)

	if got != (domain.Projection{}) {
		t.Errorf("Project() = %+v, want unknown", got)
	}
}

func TestProject_NegligibleSlopeKeepsETAFinite(t *testing.T) {
	// The limit would be a few hundred trillion years away: the ETA must stay
	// after the reset, not wrap around into the past.
	creeping := math.Nextafter(50, 51)
	samples := []domain.Sample{sampleAgo(60, 50), sampleAgo(30, 50), sampleAgo(0, creeping)}

	got := domain.Project(samples, later(3), t0)

	if !got.Known || got.RatePerHour <= 0 {
		t.Fatalf("Project() = %+v, want known with a positive rate", got)
	}
	if got.RunsOutBeforeReset || !got.ETA.After(later(3)) {
		t.Errorf("Project() = %+v, want an ETA after the reset", got)
	}
}

func TestProject_ETAExactlyBeyondADurationSaturates(t *testing.T) {
	// The limit is exactly 2^63 ns away, the first span a Duration cannot
	// hold. A power-of-two rate and samples an hour apart keep the fit exact,
	// so the time to the limit lands on that edge and not beside it.
	const ratePerHour = 0x1p-16
	hoursToLimit := float64(math.MaxInt64) / float64(time.Hour)
	last := 100 - hoursToLimit*ratePerHour
	samples := []domain.Sample{
		{At: ago(120), UsedPct: last - 2*ratePerHour},
		{At: ago(60), UsedPct: last - ratePerHour},
		{At: t0, UsedPct: last},
	}

	got := domain.Project(samples, later(3), t0)

	if !got.Known || got.RatePerHour != ratePerHour {
		t.Fatalf("Project() = %+v, want known at exactly %v points an hour", got, ratePerHour)
	}
	if want := t0.Add(math.MaxInt64); !got.ETA.Equal(want) || got.RunsOutBeforeReset {
		t.Errorf("ETA = %v, runs out before reset %t; want the latest a Duration reaches, %v, and not running out",
			got.ETA, got.RunsOutBeforeReset, want)
	}
}

func TestProject_AlreadyAtTheLimit(t *testing.T) {
	for name, samples := range map[string][]domain.Sample{
		"at 100":   {sampleAgo(60, 90), sampleAgo(30, 95), sampleAgo(0, 100)},
		"over 100": {sampleAgo(60, 94), sampleAgo(30, 98.5), sampleAgo(0, 103)},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Project(samples, later(3), t0)

			if !got.Known || !got.RunsOutBeforeReset {
				t.Fatalf("Project() = %+v, want known and running out", got)
			}
			if !got.ETA.Equal(t0) {
				t.Errorf("ETA = %v, want now (%v): the limit is already reached", got.ETA, t0)
			}
			if got.AtReset != 100 {
				t.Errorf("AtReset = %v, want 100", got.AtReset)
			}
		})
	}
}

func TestWindow_BeginsAfter(t *testing.T) {
	resets := at(9000)
	held := &domain.Window{UsedPct: 70, ResetsAt: resets}
	for name, tc := range map[string]struct {
		next, before *domain.Window
		want         bool
	}{
		"more used":              {&domain.Window{UsedPct: 80, ResetsAt: resets}, held, false},
		"a little less":          {&domain.Window{UsedPct: 65.1, ResetsAt: resets}, held, false},
		"much less":              {&domain.Window{UsedPct: 65, ResetsAt: resets}, held, true},
		"a later reset":          {&domain.Window{UsedPct: 70, ResetsAt: resets.Add(time.Second)}, held, true},
		"no longer in the line":  {nil, held, true},
		"in the line once again": {held, nil, true},
	} {
		if got := tc.next.BeginsAfter(tc.before); got != tc.want {
			t.Errorf("%s: BeginsAfter() = %v, want %v", name, got, tc.want)
		}
	}
}
