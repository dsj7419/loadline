package domain_test

import (
	"math"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func TestValuePerPct(t *testing.T) {
	reading := func(pct float64) domain.Sample { return domain.Sample{At: t0, UsedPct: pct} }
	for name, tt := range map[string]struct {
		base, current, spendUSD float64
		want                    float64
		ok                      bool
	}{
		"just short of five points":  {base: 30, current: 34.99, spendUSD: 2.5},
		"five points":                {base: 30, current: 35, spendUSD: 2.5, want: 0.5, ok: true},
		"from nothing to the limit":  {base: 0, current: 100, spendUSD: 250, want: 2.5, ok: true},
		"nothing spent":              {base: 30, current: 45},
		"a negative spend":           {base: 30, current: 45, spendUSD: -3},
		"usage that went down":       {base: 45, current: 30, spendUSD: 3},
		"usage down, spend negative": {base: 45, current: 30, spendUSD: -3},
		"a base that is no number":   {base: math.NaN(), current: 45, spendUSD: 3},
		"a usage that is no number":  {base: 30, current: math.NaN(), spendUSD: 3},
		"a spend that is no number":  {base: 30, current: 45, spendUSD: math.NaN()},
		"an infinite usage":          {base: 30, current: math.Inf(1), spendUSD: 3},
		"an infinitely low base":     {base: math.Inf(-1), current: 45, spendUSD: 3},
		"an infinite spend":          {base: 30, current: 45, spendUSD: math.Inf(1)},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := domain.ValuePerPct(reading(tt.base), reading(tt.current), tt.spendUSD)

			if ok != tt.ok || math.Abs(got-tt.want) > 1e-12 {
				t.Errorf("ValuePerPct(%v%%, %v%%, $%v) = %v, %v; want %v, %v", tt.base, tt.current, tt.spendUSD, got, ok, tt.want, tt.ok)
			}
		})
	}
}
