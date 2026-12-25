package domain

import "math"

// minValuePoints is how many points a window's usage must have risen before
// ValuePerPct divides by them. Claude Code reports usage in whole percent, so
// each reading may be half a point off and the rise a whole one: over five
// points that puts the value at most some 20% out, and over fewer it would say
// little.
const minValuePoints = 5

// ValuePerPct estimates what one percent of a rate-limit window is worth at
// list prices: spendUSD, the cost of the calls made between two readings of
// the window, over the points its usage rose from base to current. There is
// none, and ok is false, while the usage has risen by less than
// minValuePoints, and when the rise or the spend is not finite, or nothing was
// spent.
func ValuePerPct(base, current Sample, spendUSD float64) (usd float64, ok bool) {
	risen := current.UsedPct - base.UsedPct
	if risen >= minValuePoints && !math.IsInf(risen, 1) && isSpendable(spendUSD) {
		return spendUSD / risen, true
	}
	return 0, false
}
