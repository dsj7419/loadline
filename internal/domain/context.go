package domain

import "math"

const (
	// contextPctRounding is how far ContextPct can be from the share it was
	// worked out from: in the example of its page, Claude Code gives a whole
	// number.
	contextPctRounding = 0.5
	// maxWindowError is how far off a window worked out from ContextPct may be,
	// as a share of it. At 6% it is within that, and at 5% it can be 11% off.
	// Below 6%, the percentages of two windows can also be too close to tell
	// which of them ContextPct is of.
	maxWindowError = 0.1
)

// ContextLeft returns how many tokens are left of the window that ContextPct
// is of, and whether that is a rounded estimate. It is 0 when it can't be told.
//
// From 2.1.336 on, Claude Code's percentage is of its auto-compact window,
// which can be smaller than the model's, ContextSize, and which it reports
// nowhere. So a percentage higher than the tokens used make of ContextSize
// gives the window: used / percentage.
func (m Metrics) ContextLeft() (tokens int64, estimated bool) {
	if m.ContextSize <= 0 || m.ContextUsed <= 0 {
		// Nothing used is 0% of any window.
		return 0, false
	}
	if contextPctRounding > maxWindowError*(m.ContextPct-contextPctRounding) {
		return 0, false
	}
	used := float64(m.ContextUsed)
	if m.ContextPct-100*used/float64(m.ContextSize) <= contextPctRounding {
		return max(0, m.ContextSize-m.ContextUsed), false
	}
	left := used*100/m.ContextPct - used
	return max(0, roundedTokens(left)), true
}

// roundedTokens rounds an estimate to ten thousand tokens, or to a thousand
// when there are fewer than that.
func roundedTokens(n float64) int64 {
	step := 10_000.0
	if n < step {
		step = 1_000
	}
	return int64(math.Round(n/step) * step)
}
