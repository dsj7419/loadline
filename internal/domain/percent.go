package domain

import (
	"fmt"
	"math"
)

// Percent writes a percentage as a whole number, half a percent up, as the
// dashboard does. Only zero reads 0%, and nothing below 100 reads 100%: they
// read <1% and >99%.
func Percent(pct float64) string {
	whole := math.Round(pct)
	switch {
	case whole == 0 && pct > 0:
		return "<1%"
	case whole == 100 && pct < 100:
		return ">99%"
	default:
		return fmt.Sprintf("%.0f%%", whole)
	}
}
