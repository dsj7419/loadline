package tracker

import (
	"slices"
	"sort"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// reportedFor is how long a reported spend limit stands without a newer
// status line reporting it again.
const reportedFor = time.Hour

// creditHistory is how far back the tracker holds what credit estimates read.
func (t *Tracker) creditHistory() time.Duration {
	return time.Duration(t.cfg.CreditDays) * 24 * time.Hour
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
	// reported is the spend limit of the newest status line that reported
	// one, at reportedAt.
	reported   *domain.SpendLimit
	reportedAt time.Time
}

// recordCall adds a call that began at began in its place in time order.
// Calls come in as they end, which is nearly the order they began in, so the
// place is almost always at or near the end.
func (c *accountCredits) recordCall(began time.Time, costUSD float64) {
	i := sort.Search(len(c.calls), func(i int) bool { return c.calls[i].BeganAt.After(began) })
	c.calls = slices.Insert(c.calls, i, domain.CreditCall{BeganAt: began, CostUSD: costUSD})
}

// observe takes the spend limit a status line at at reported. A line that
// reports none is no news of it, and one older than the last is stale.
func (c *accountCredits) observe(l *domain.SpendLimit, at time.Time) {
	if l == nil || !at.After(c.reportedAt) {
		return
	}
	reported := *l
	c.reported, c.reportedAt = &reported, at
}

// reportedAsOf returns the reported spend limit while it still stands at now.
func (c *accountCredits) reportedAsOf(now time.Time) (domain.SpendLimit, bool) {
	if c.reported == nil || !now.Before(c.reportedAt.Add(reportedFor)) {
		return domain.SpendLimit{}, false
	}
	return *c.reported, true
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

// shift moves the times of the calls and the report by d.
func (c *accountCredits) shift(d time.Duration) {
	for i := range c.calls {
		c.calls[i].BeganAt = c.calls[i].BeganAt.Add(d)
	}
	c.reportedAt = shifted(c.reportedAt, d)
}

// creditEstimate returns the account's credits as of now, and whether the
// view shows them: when the owner recorded grants, when a status line reported
// a spend limit that still stands, or, with neither to take figures from,
// while the account is on credits. Only a subscription has usage credits, so
// the caller asks for no other's.
func (a *accountEntry) creditEstimate(grants []domain.CreditGrant, now time.Time) (domain.CreditEstimate, bool) {
	spans := domain.OnCreditsSpans(a.samples, now)
	estimate := domain.EstimateCredits(grants, spans, a.credits.callsIn(spans), now)
	if reported, standing := a.credits.reportedAsOf(now); standing {
		return estimate.WithReported(reported), true
	}
	if len(grants) > 0 {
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

// cloneGrants copies the grants, so the tracker never shares a slice its
// caller can change.
func cloneGrants(grants map[domain.ConfigDir][]domain.CreditGrant) map[domain.ConfigDir][]domain.CreditGrant {
	cloned := make(map[domain.ConfigDir][]domain.CreditGrant, len(grants))
	for dir, g := range grants {
		cloned[dir] = slices.Clone(g)
	}
	return cloned
}
