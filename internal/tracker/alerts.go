package tracker

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// alertKey tells alerts apart. A limit ahead is another alert than one reached,
// which Evaluate dates.
type alertKey struct {
	kind    domain.AlertKind
	dir     domain.ConfigDir
	session domain.SessionID
	dated   bool
}

// alertDates remembers the date of each alert that is firing. One that
// domain.Evaluate cannot date (see domain.Alert) has the evaluation time, which
// would make a standing alert look new on every view.
type alertDates map[alertKey]time.Time

// date gives each alert without a date the time it was first seen, forgets those
// that no longer fire, and keeps alerts of a kind longest-standing first. alerts
// must be in Evaluate's order, which groups them by kind. A wait that began
// after waitedSince is not yet one to alert of.
func (d alertDates) date(alerts []domain.Alert, waitedSince time.Time) []domain.Alert {
	seen := make(map[alertKey]time.Time, len(alerts))
	for i, a := range alerts {
		key := alertKey{a.Kind, a.Dir, a.Session, a.Dated}
		// While a session's newest wait is too short to alert, its alert is
		// still about the one before.
		tooShort := a.Kind == domain.AlertNeedsYou && a.Since.After(waitedSince)
		if since, ok := d[key]; ok && (tooShort || !a.Dated) {
			alerts[i].Since = since
		}
		seen[key] = alerts[i].Since
	}
	clear(d)
	maps.Copy(d, seen)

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
