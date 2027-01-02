package tracker

import (
	"slices"
	"sort"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// creditHistory is how far back the tracker holds what credit estimates read.
func (t *Tracker) creditHistory() time.Duration {
	return time.Duration(t.cfg.HistoryDays) * 24 * time.Hour
}

// accountCredits is what an account's credit estimate reads beyond its
// samples.
type accountCredits struct {
	// calls are the account's model calls, in the order they began: every
	// recent one, since a status line that arrives late can still show it was
	// made at a limit, and older ones only while a span on credits holds them.
	calls []domain.CreditCall
	// held is where callsIn collects the calls a view's spans hold. It is
	// kept from one view to the next, so that a view does not allocate a
	// fresh copy of every call it counts.
	held []domain.CreditCall
}

// recordCall adds call in its place in time order. Calls come in as they end,
// which is nearly the order they began in, so the place is almost always at or
// near the end.
func (c *accountCredits) recordCall(call domain.CreditCall) {
	i := sort.Search(len(c.calls), func(i int) bool { return c.calls[i].BeganAt.After(call.BeganAt) })
	c.calls = slices.Insert(c.calls, i, call)
}

// observeSpend takes the spend limit a status line at at reported, and returns
// whether it was news. A line that reports none is no news of it, and one older
// than the last is stale.
func (a *accountEntry) observeSpend(l *domain.SpendLimit, at time.Time) bool {
	if l == nil || !at.After(a.account.Spend.At) {
		return false
	}
	a.account.Spend = a.account.Spend.Then(*l, at)
	return true
}

// datedSpend returns r with its times as date gives them. The limit's reset time
// is the service's, and stays as those of an account's windows do.
func datedSpend(r domain.SpendReport, date func(time.Time) time.Time) domain.SpendReport {
	r.At, r.LowSince = date(r.At), date(r.LowSince)
	return r
}

// prune forgets the calls that began before oldest, and those that began
// before horizon and that no span holds.
func (c *accountCredits) prune(spans []domain.OnCreditsSpan, horizon, oldest time.Time) {
	holding := domain.NewSpanCursor(spans)
	kept := c.calls[:0]
	for _, call := range c.calls {
		_, held := holding.Find(call.BeganAt)
		if call.BeganAt.Before(oldest) || (call.BeganAt.Before(horizon) && !held) {
			continue
		}
		kept = append(kept, call)
	}
	clear(c.calls[len(kept):])
	c.calls = kept
}

// shift moves the times of the calls by d.
func (c *accountCredits) shift(d time.Duration) {
	for i := range c.calls {
		c.calls[i].BeganAt = c.calls[i].BeganAt.Add(d)
	}
}

// creditEstimate returns the account's credits as of now, and whether the
// view shows them. A spend limit that a status line reported and that still
// stands is shown, whatever the account signs in with. The rest is a
// subscription's, as no other account has usage credits: an estimate when the
// owner recorded grants, and with none, that the account is on credits.
func (a *accountEntry) creditEstimate(grants []domain.CreditGrant, now time.Time) (domain.CreditEstimate, bool) {
	var estimate domain.CreditEstimate
	subscription := a.account.Auth == domain.AuthSubscription
	if subscription {
		spans := domain.OnCreditsSpans(a.samples, now)
		estimate = domain.EstimateCredits(grants, spans, a.credits.callsIn(spans), now)
	}
	if spend := a.account.Spend; spend.StandsAt(now) {
		return estimate.WithReported(spend), true
	}
	if subscription && len(grants) > 0 {
		return estimate, true
	}
	estimate.Source = domain.CreditSourceUnrecorded
	return estimate, estimate.Active
}

// callsIn returns the calls that spans hold, which are all a credit estimate
// counts, in time order. The slice is the account's own, and the next call to
// callsIn overwrites it.
func (c *accountCredits) callsIn(spans []domain.OnCreditsSpan) []domain.CreditCall {
	holding := domain.NewSpanCursor(spans)
	c.held = c.held[:0]
	for _, call := range c.calls {
		if _, held := holding.Find(call.BeganAt); held {
			c.held = append(c.held, call)
		}
	}
	return c.held
}
