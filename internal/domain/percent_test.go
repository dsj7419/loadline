package domain_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func TestPercent(t *testing.T) {
	for _, tc := range []struct {
		pct  float64
		want string
	}{
		{0, "0%"},
		{0.001, "<1%"},
		{0.49, "<1%"},
		{0.5, "1%"},
		{1, "1%"},
		{92.49, "92%"},
		{92.5, "93%"},
		{99.49, "99%"},
		{99.5, ">99%"},
		{99.999, ">99%"},
		{100, "100%"},
		{101.2, "101%"},
	} {
		if got := domain.Percent(tc.pct); got != tc.want {
			t.Errorf("Percent(%v) = %q, want %q", tc.pct, got, tc.want)
		}
	}
}
