package domain_test

import (
	"math"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

// statusline.md, "Context window fields": the percentage is of the auto-compact
// window, or of context_window_size when auto-compact is off. Before 2.1.336 it
// was always of context_window_size. In the page's example it is a whole number.
func TestMetrics_ContextLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		pct           float64
		size, used    int64
		want          int64
		wantEstimated bool
	}{
		"of the whole window":                        {68, 1_000_000, 679_604, 320_396, false},
		"of the whole window, rounded up":            {8, 200_000, 15_500, 184_500, false},
		"of the whole window, rounded by a half":     {13, 200_000, 25_000, 175_000, false},
		"of a whole window that is full":             {100, 200_000, 203_000, 0, false},
		"of a 400K window":                           {75, 1_000_000, 300_000, 100_000, true},
		"of a 400K window, rounded down":             {31, 1_000_000, 125_000, 280_000, true},
		"of a 400K window, nearly full":              {99, 1_000_000, 396_000, 4_000, true},
		"of a 400K window that is full":              {100, 1_000_000, 401_000, 0, true},
		"of a 400K window, over full":                {104, 1_000_000, 416_000, 0, true},
		"of a 400K window, just enough to tell":      {6, 1_000_000, 24_000, 380_000, true},
		"of a 400K window, too little to tell":       {5, 1_000_000, 20_000, 0, false},
		"nothing used, which any window agrees with": {0, 1_000_000, 0, 0, false},
		"no percentage reported":                     {0, 200_000, 50_000, 0, false},
		"hardly begun, of the whole window":          {5, 200_000, 10_000, 0, false},
		"hardly begun, of a 400K window":             {0, 1_000_000, 1_900, 0, false},
		"no size reported":                           {31, 0, 62_000, 0, false},
		"no tokens reported":                         {31, 200_000, 0, 0, false},
		"a negative count":                           {31, 200_000, -10_000, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := domain.Metrics{ContextPct: tc.pct, ContextSize: tc.size, ContextUsed: tc.used}
			if got, estimated := m.ContextLeft(); got != tc.want || estimated != tc.wantEstimated {
				t.Errorf("ContextLeft() = %d, estimated %t; want %d, %t", got, estimated, tc.want, tc.wantEstimated)
			}
		})
	}
}

// The windows run from the smallest that /autocompact takes to a model's own.
// An estimate is within a tenth of the window. One of 850K or more can read as
// the model's 1M, as the two give the same rounded percentage at first.
func TestMetrics_ContextLeftIsCloseForEveryWindow(t *testing.T) {
	const size, roundedBy = 1_000_000, 5_000
	estimates, exact := 0, 0
	for window := int64(100_000); window <= size; window += 50_000 {
		for used := int64(500); used <= window; used += 500 {
			m := domain.Metrics{ContextPct: math.Round(100 * float64(used) / float64(window)), ContextSize: size, ContextUsed: used}
			got, estimated := m.ContextLeft()
			worst := window/10 + roundedBy
			switch {
			case estimated:
				estimates++
			case m.ContextPct < 6:
				if got != 0 {
					t.Fatalf("%d of %d used: %d left, want no number at %v%%", used, window, got, m.ContextPct)
				}
				continue
			default:
				exact++
				worst = size - 850_000
			}
			if off := got - (window - used); max(off, -off) > worst {
				t.Fatalf("%d of %d used: %d left, estimated %t; want %d to within %d", used, window, got, estimated, window-used, worst)
			}
		}
	}
	if estimates == 0 || exact == 0 {
		t.Errorf("%d estimates and %d exact numbers, want some of both", estimates, exact)
	}
}
