package tracker

import (
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// minValueHistoryDays is how many days of history a value per percent needs:
// those of the window it is counted over.
const minValueHistoryDays = int(domain.SevenDayLength / (24 * time.Hour))

// ValueBase is where the count behind an account's value per percent stands
// (see ValuePerPctView): the reading of its weekly window that the count began
// at, the latest one it has taken, and what the calls between the two cost.
// The zero value says no count has begun.
//
// A reading shows the usage as its response came, and a call counts by when it
// ended, up to when the line was drawn. What other calls cost during a long
// call that a reading waits for therefore falls on the wrong side of it. At
// the latest reading the next one puts that right. At the first one nothing
// does: the calls stay uncounted, and matter less only as the count grows.
type ValueBase struct {
	// Reading is a reading of known age, and its ResetsAt says which window it
	// is of.
	Reading domain.Sample
	// SpendUSD is the cost at list prices of the calls that ended after
	// Reading and by Latest, but for those made on credits.
	SpendUSD float64
	// Latest is the latest reading of the same window counted, Reading itself
	// until another comes.
	Latest CountedReading
	// WaitingUSD is the cost of the calls that ended after Latest. They count
	// from the next reading on: until one shows what they used, their cost
	// alone would only drive the value up.
	WaitingUSD float64
}

// CountedReading is a reading of the window a ValueBase counts in, taken at
// At. FreshAs is when the response behind it came (see responseClock).
type CountedReading struct {
	At, FreshAs time.Time
	UsedPct     float64
}

func (b ValueBase) hasBegun() bool { return !b.Reading.At.IsZero() }

// begun returns a copy of b, or nil when no count has begun.
func (b ValueBase) begun() *ValueBase {
	if !b.hasBegun() {
		return nil
	}
	return &b
}

// dated returns b with each of its times as date gives it. Reset times are
// the service's, and stay as they are.
func (b ValueBase) dated(date func(time.Time) time.Time) ValueBase {
	b.Reading.At, b.Latest.At, b.Latest.FreshAs = date(b.Reading.At), date(b.Latest.At), date(b.Latest.FreshAs)
	return b
}

// countReading applies to the count the weekly window that a status line as
// fresh as freshAs reports, before the account's limits take it, and returns
// the value base when that changed it, or nil. It compares the reading with
// the latest one it counted, by when their responses came, and not with the
// window held: the age of that one's reading is unknown after a restart.
//
// A fresher reading of the same window that is no lower becomes the latest.
// Any other is either no newer than the latest, and changes nothing, or of a
// window begun since, and begins a new count; its response's time tells which.
// Usage never goes down within a window, so a lower reading is of one that has
// started over. One with another reset time, earlier or later, is of the next
// week, or of another subscription signed in to in the same folder. After
// signing back the count begins again too, rather than mix the calls of both.
// The first reading of a window does not begin a count when it is already known
// to have been passed (see passed).
//
// A new count needs a response newer than the latest reading by both of that
// one's times. A clock set back a little during a call dates the reading
// before its own response, and the same line drawn again would otherwise seem
// to come after it.
//
// A reading of unknown age changes nothing either: it may be from long ago,
// with usage since then that no call accounts for. Nor does one with no reset
// time, which does not say which window it is of.
func (a *accountEntry) countReading(l domain.Limits, freshAs time.Time) *ValueBase {
	if l.SevenDay == nil || l.SevenDay.ResetsAt.IsZero() || freshAs.IsZero() {
		return nil
	}
	reading := domain.Sample{At: l.ObservedAt, UsedPct: l.SevenDay.UsedPct, ResetsAt: l.SevenDay.ResetsAt}
	latest := CountedReading{At: reading.At, FreshAs: freshAs, UsedPct: reading.UsedPct}
	base := &a.value
	sameWindow := base.hasBegun() && reading.ResetsAt.Equal(base.Reading.ResetsAt)
	switch {
	case sameWindow && reading.UsedPct >= base.Latest.UsedPct && freshAs.After(base.Latest.FreshAs):
		base.Latest = latest
		base.SpendUSD, base.WaitingUSD = addCost(base.SpendUSD, base.WaitingUSD), 0
		return base.begun()
	case base.hasBegun() && (!freshAs.After(base.Latest.At) || !freshAs.After(base.Latest.FreshAs)):
		return nil
	case !sameWindow && passed(a.samples.SevenDay, reading, freshAs):
		return nil
	}
	*base = ValueBase{Reading: reading, Latest: latest}
	return base.begun()
}

// passed reports whether samples show the window of reading, whose response
// came at freshAs, to have been higher by then: one taken no earlier than that
// is.
func passed(samples []domain.Sample, reading domain.Sample, freshAs time.Time) bool {
	return slices.ContainsFunc(samples, func(s domain.Sample) bool {
		return s.UsedPct > reading.UsedPct && s.ResetsAt.Equal(reading.ResetsAt) && !s.At.Before(freshAs)
	})
}

// countCall adds to the account's value base a call that ran from began to
// ended, and returns the base as that leaves it, or nil when the call does not
// count: it ended by the base's reading, it began once the week had reset, or
// it was made on credits, which use up none of the week.
//
// Whether it was made on credits is settled here, by the samples taken so
// far, so that the count needs no calls kept to correct it later, and comes
// back from a history as it was. That gives up one case: a status line that
// arrives after the call's record, but shows the account at its limit from
// before the call, no longer takes the call out, and the estimate is a little
// high.
func (a *accountEntry) countCall(began, ended time.Time, costUSD float64, now time.Time) *ValueBase {
	first := a.value.Reading
	if !a.value.hasBegun() || !ended.After(first.At) || !began.Before(first.ResetsAt) || a.onCreditsAt(began, now) {
		return nil
	}
	total := &a.value.SpendUSD
	if ended.After(a.value.Latest.At) {
		total = &a.value.WaitingUSD
	}
	*total = addCost(*total, costUSD)
	return a.value.begun()
}

// onCreditsAt reports whether a call that began at at was made on credits, as
// far as the samples taken by now show.
func (a *accountEntry) onCreditsAt(at, now time.Time) bool {
	spans := domain.NewSpanCursor(domain.OnCreditsSpans(a.samples, now))
	_, held := spans.Find(at)
	return held
}

// valuePerPct returns the value per percent of a, whose current weekly window
// is weekly, or nil while there is none to show: no count has begun in that
// window, its usage has not risen enough by the latest reading counted, or the
// history is kept for less than the window lasts.
func (t *Tracker) valuePerPct(a *accountEntry, weekly *domain.Window) *ValuePerPctView {
	base := a.value
	if t.cfg.CreditDays < minValueHistoryDays || weekly == nil || !weekly.ResetsAt.Equal(base.Reading.ResetsAt) {
		return nil
	}
	usd, ok := domain.ValuePerPct(base.Reading, domain.Sample{At: base.Latest.At, UsedPct: base.Latest.UsedPct}, base.SpendUSD)
	if !ok {
		return nil
	}
	return &ValuePerPctView{USD: usd, Since: Timestamp(base.Reading.At)}
}
