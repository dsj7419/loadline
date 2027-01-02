package tracker

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// alertKey tells alerts apart. A limit reached at a time that Evaluate cannot tell
// is another alert than a limit ahead, which it dates.
type alertKey struct {
	kind    domain.AlertKind
	dir     domain.ConfigDir
	session domain.SessionID
	dated   bool
}

func keyOf(a domain.Alert) alertKey { return alertKey{a.Kind, a.Dir, a.Session, a.Dated} }

// alertDates holds the date of each alert that there was after the last event,
// which alone changes it. So what a view says does not depend on who asked for one
// before, or when.
type alertDates map[alertKey]time.Time

// dateOf returns the date of a. An alert that Evaluate cannot date (see
// domain.Alert) has the one that it is held with. A wait that began after
// waitedSince is not yet one to alert of.
func (d alertDates) dateOf(a domain.Alert, waitedSince time.Time) time.Time {
	// While a session's newest wait is too short to alert, its alert is
	// still about the one before.
	tooShort := a.Kind == domain.AlertNeedsYou && a.Since.After(waitedSince)
	if held, ok := d[keyOf(a)]; ok && (tooShort || !a.Dated) {
		return held
	}
	return a.Since
}

// hold keeps the dates of alerts.
func (d alertDates) hold(alerts []domain.Alert, waitedSince time.Time) {
	for _, a := range alerts {
		d[keyOf(a)] = d.dateOf(a, waitedSince)
	}
}

// settle holds alerts, which are all that there are after an event, and forgets
// the others.
func (d alertDates) settle(alerts []domain.Alert, waitedSince time.Time) {
	d.hold(alerts, waitedSince)
	there := make(map[alertKey]bool, len(alerts))
	for _, a := range alerts {
		there[keyOf(a)] = true
	}
	maps.DeleteFunc(d, func(key alertKey, _ time.Time) bool { return !there[key] })
}

// date gives each alert its date, and keeps alerts of a kind longest-standing
// first. alerts must be in Evaluate's order, which groups them by kind.
func (d alertDates) date(alerts []domain.Alert, waitedSince time.Time) []domain.Alert {
	for i, a := range alerts {
		alerts[i].Since = d.dateOf(a, waitedSince)
	}
	for start := 0; start < len(alerts); {
		end := start + 1
		for end < len(alerts) && alerts[end].Kind == alerts[start].Kind {
			end++
		}
		slices.SortStableFunc(alerts[start:end], func(a, b domain.Alert) int {
			return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.Dir, b.Dir), cmp.Compare(a.Session, b.Session))
		})
		start = end
	}
	return alerts
}

// alertInput is what the alerts at now go by, when the view shows the sessions
// shown, but for the credits. Each account has its label and the limits it then
// has.
func (t *Tracker) alertInput(now time.Time, shown []*sessionEntry) domain.AlertInput {
	dirs := slices.Sorted(maps.Keys(t.accounts))
	in := domain.AlertInput{
		Accounts:    make([]domain.Account, 0, len(dirs)),
		Sessions:    make([]domain.Session, 0, len(shown)),
		Projections: make(map[domain.ConfigDir]domain.WindowProjections, len(dirs)),
		Samples:     make(map[domain.ConfigDir]domain.WindowSamples, len(dirs)),
		SpendToday:  t.usage.spendToday(dayOf(now, t.cfg.Location)),
		Budgets:     make(map[domain.ConfigDir]float64, len(dirs)),
		Credits:     make(map[domain.ConfigDir]domain.CreditEstimate, len(dirs)),
	}
	for _, dir := range dirs {
		entry := t.accounts[dir]
		account := entry.account
		account.Label = t.label(account)
		account.Limits = entry.currentLimits(now)
		in.Accounts = append(in.Accounts, account)
		in.Projections[dir], in.Samples[dir] = entry.projections(account.Limits, now), entry.samples
		in.Budgets[dir] = t.cfg.Accounts[dir].BudgetUSD
	}
	for _, e := range shown {
		in.Sessions = append(in.Sessions, e.session)
	}
	return in
}

// settle dates the alerts that an event left, and the limits that it left ahead.
// It alone does, once for each event. What time changes until the next one is no
// reason to take an alert for a new one.
//
// It leaves out the credits, as working those out takes a walk over a month's
// calls. The alerts of them have dates of their own, and those that they hide or
// bring out are among the conditions either way.
func (t *Tracker) settle() {
	now := t.now()
	in := t.alertInput(now, t.shownSessions(now))
	for _, account := range in.Accounts {
		entry := t.accounts[account.Dir]
		ahead, last := domain.AheadSince(account, in.Projections[account.Dir], entry.lastAhead, entry.settledAt, now)
		entry.lastAhead, entry.settledAt = last, now
		if ahead != account.AheadSince {
			entry.account.AheadSince = ahead
			t.rec.AccountChanged(entry.account, nil)
		}
	}
	t.alerts.settle(domain.Conditions(in, t.cfg.Alerts, now), t.waitedSince(now))
}

// holdWait dates the alert of a session that an event is about to change. A wait
// gets long enough by time alone, and the event can put another one in its place,
// which is not yet to alert of.
func (t *Tracker) holdWait(s domain.Session) {
	t.alerts.hold(domain.Evaluate(domain.AlertInput{Sessions: []domain.Session{s}}, t.cfg.Alerts, t.newest), t.waitedSince(t.newest))
}

// waitedSince is the latest that a wait can have begun which is to alert at now.
func (t *Tracker) waitedSince(now time.Time) time.Time {
	return now.Add(-t.cfg.Alerts.NeedsYouAfter)
}
