package domain

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"time"
)

// AlertKind says what an alert is about.
type AlertKind string

const (
	// AlertNeedsYou is a session that has waited on the user too long.
	AlertNeedsYou AlertKind = "needs_you"
	// AlertRunsOut is an account that has reached a limit and isn't on usage
	// credits, or whose usage is on pace to hit one before the window resets.
	AlertRunsOut AlertKind = "runs_out"
	// AlertCreditsActive is an account at a plan limit that keeps working on
	// usage credits.
	AlertCreditsActive AlertKind = "credits_active"
	// AlertCreditsLow is an account that has spent most of its recorded or
	// reported usage credits.
	AlertCreditsLow AlertKind = "credits_low"
	// AlertBudget is an account that has spent its daily budget.
	AlertBudget AlertKind = "budget"
	// AlertWeeklyThreshold is an account whose weekly usage is at or over the
	// configured percentage, with no AlertRunsOut for a weekly limit reached.
	AlertWeeklyThreshold AlertKind = "weekly_threshold"
	// AlertContextHigh is a session whose context window is nearly full.
	AlertContextHigh AlertKind = "context_high"
)

// alertPriority orders alerts by how soon they need attention.
var alertPriority = map[AlertKind]int{
	AlertNeedsYou:        0,
	AlertRunsOut:         1,
	AlertCreditsActive:   2,
	AlertCreditsLow:      3,
	AlertBudget:          4,
	AlertWeeklyThreshold: 5,
	AlertContextHigh:     6,
}

// Alert is something the user should look at. Account alerts leave Session
// empty.
type Alert struct {
	Kind    AlertKind
	Dir     ConfigDir
	Session SessionID
	// Window is the limit that an AlertRunsOut is about.
	Window LimitWindow
	// Since is when the condition began, where Dated says that Evaluate can tell:
	// when what the session waits on was asked, when the account went on credits,
	// reached its limit or came on pace to, or when most of its credits were spent.
	// Otherwise it is the evaluation time, and the tracker gives an alert that
	// persists the date it had.
	Since   time.Time
	Dated   bool
	Message string
	// Hidden says that another alert tells of it already.
	Hidden bool
}

// AlertConfig holds the thresholds that raise alerts.
type AlertConfig struct {
	// WeeklyPct is the seven-day usage, in percent, at which an account alerts.
	WeeklyPct float64
	// ContextPct is the context usage, in percent, at which a session alerts.
	ContextPct float64
	// NeedsYouAfter is how long a session may wait on the user before it alerts.
	NeedsYouAfter time.Duration
}

// AlertInput is everything Evaluate looks at.
type AlertInput struct {
	Accounts []Account
	Sessions []Session
	// Projections holds each account's burn-rate projections, and Samples the
	// usage samples of its windows, which date a limit reached.
	Projections map[ConfigDir]WindowProjections
	Samples     map[ConfigDir]WindowSamples
	// SpendToday and Budgets are in US dollars, by account. A budget of zero
	// or less means no budget.
	SpendToday, Budgets map[ConfigDir]float64
	// Credits holds each account's usage credits.
	Credits map[ConfigDir]CreditEstimate
}

// Evaluate returns the alerts that hold at now, most urgent first: by kind,
// then the longest-standing first, then by account and session, so that the
// order never depends on how the input was listed. Ended and parked sessions,
// and those whose process has exited, raise no alerts.
func Evaluate(in AlertInput, cfg AlertConfig, now time.Time) []Alert {
	return slices.DeleteFunc(Conditions(in, cfg, now), func(a Alert) bool { return a.Hidden })
}

// Conditions returns what Evaluate does, and the hidden alerts too. One of those is
// no news when it comes out, so whoever keeps the dates of alerts keeps its date.
func Conditions(in AlertInput, cfg AlertConfig, now time.Time) []Alert {
	var alerts []Alert
	for _, account := range in.Accounts {
		alerts = appendAccountAlerts(alerts, account, in, cfg, now)
	}
	for _, session := range in.Sessions {
		alerts = appendSessionAlerts(alerts, session, cfg, now)
	}
	slices.SortStableFunc(alerts, compareAlerts)
	return alerts
}

func compareAlerts(a, b Alert) int {
	return cmp.Or(
		cmp.Compare(alertPriority[a.Kind], alertPriority[b.Kind]),
		a.Since.Compare(b.Since),
		cmp.Compare(a.Dir, b.Dir),
		cmp.Compare(a.Session, b.Session),
	)
}

func appendAccountAlerts(alerts []Alert, account Account, in AlertInput, cfg AlertConfig, now time.Time) []Alert {
	label := accountLabel(account)
	alert := func(kind AlertKind, message string) Alert {
		return Alert{Kind: kind, Dir: account.Dir, Since: now, Message: message}
	}

	if runsOut, ok := runOut(account, label, in, now); ok {
		alerts = append(alerts, runsOut)
	}
	alerts = appendCreditAlerts(alerts, account.Dir, label, in.Credits[account.Dir])
	if budget := in.Budgets[account.Dir]; budget > 0 && in.SpendToday[account.Dir] >= budget {
		alerts = append(alerts, alert(AlertBudget,
			fmt.Sprintf("%s has spent $%.2f today, reaching its $%.2f daily budget", label, in.SpendToday[account.Dir], budget)))
	}
	if weekly := account.Limits.SevenDay; weekly != nil && weekly.UsedPct >= cfg.WeeklyPct {
		threshold := alert(AlertWeeklyThreshold, fmt.Sprintf("%s is at %s of its weekly limit", label, Percent(weekly.UsedPct)))
		// Of a limit reached, runs_out tells already, except on credits.
		threshold.Hidden = weekly.AtLimit() && !in.Credits[account.Dir].Active
		alerts = append(alerts, threshold)
	}
	return alerts
}

// runOut is the runs_out alert of the account, if there is one.
// A limit the account has reached is said as a fact, unless credits_active
// says it already, while the account works on its usage credits. Otherwise it
// names the limit the account is on pace to reach before it resets. A limit
// reached comes before one ahead, and of two reached, the weekly one, which
// holds longer.
func runOut(account Account, label string, in AlertInput, now time.Time) (Alert, bool) {
	alert := func(window LimitWindow, since time.Time, message string) (Alert, bool) {
		a := Alert{Kind: AlertRunsOut, Dir: account.Dir, Window: window, Since: since, Dated: true, Message: message}
		if since.IsZero() {
			a.Since, a.Dated = now, false
		}
		return a, true
	}
	limits, samples := account.Limits, in.Samples[account.Dir]
	onCredits := in.Credits[account.Dir].Active
	for _, w := range []struct {
		name    LimitWindow
		window  *Window
		samples []Sample
	}{
		{SevenDayWindow, limits.SevenDay, samples.SevenDay},
		{FiveHourWindow, limits.FiveHour, samples.FiveHour},
	} {
		if w.window.AtLimit() && !onCredits {
			return alert(w.name, atLimitSince(w.samples),
				fmt.Sprintf("%s has reached its %s limit%s", label, limitNames[w.name], resetClause(w.window.ResetsAt, now)))
		}
	}
	if window, since, ok := earliestRunOut(account, in.Projections[account.Dir]); ok {
		return alert(window, since, fmt.Sprintf("%s is on pace to run out of its %s limit before it resets", label, limitNames[window]))
	}
	return Alert{}, false
}

var limitNames = map[LimitWindow]string{FiveHourWindow: "5-hour", SevenDayWindow: "weekly"}

// AtLimit reports whether the window, if there is one, is used up.
func (w *Window) AtLimit() bool {
	return w != nil && w.UsedPct >= limitPct
}

// resetClause says when a window that resets at resetsAt does, by the clock
// of now's location: ", resets 14:00" later the same day, ", resets Mon
// 09:00" within the week and ", resets Nov 28 09:00" further out. It is
// empty when the reset is unknown or past.
func resetClause(resetsAt, now time.Time) string {
	if !resetsAt.After(now) {
		return ""
	}
	at := resetsAt.In(now.Location())
	switch {
	case at.YearDay() == now.YearDay() && at.Year() == now.Year():
		return ", resets " + at.Format("15:04")
	case at.Sub(now) < 7*24*time.Hour:
		return ", resets " + at.Format("Mon 15:04")
	default:
		return ", resets " + at.Format("Jan 2 15:04")
	}
}

func appendCreditAlerts(alerts []Alert, dir ConfigDir, label string, credits CreditEstimate) []Alert {
	if credits.Active {
		alerts = append(alerts, Alert{
			Kind: AlertCreditsActive, Dir: dir, Since: credits.OnCreditsSince, Dated: true,
			Message: fmt.Sprintf("%s is using usage credits", label),
		})
	}
	if mostlySpent(credits.SpentUSD, credits.BalanceUSD) {
		low := Alert{
			Kind: AlertCreditsLow, Dir: dir, Since: credits.LowSince, Dated: true,
			Message: fmt.Sprintf("%s has used about $%.2f of its $%.2f in usage credits", label, credits.SpentUSD, credits.BalanceUSD),
		}
		if credits.Source == CreditSourceReported {
			low.Message = fmt.Sprintf("%s has used $%.2f of its $%.2f spend limit", label, credits.SpentUSD, credits.BalanceUSD)
		}
		alerts = append(alerts, low)
	}
	return alerts
}

func appendSessionAlerts(alerts []Alert, session Session, cfg AlertConfig, now time.Time) []Alert {
	if session.State == StateEnded || session.State == StateParked || session.Exited {
		return alerts
	}
	label := sessionLabel(session)

	// A subagent's prompt can be older than the state that a poll gave for it.
	longEnough := now.Add(-cfg.NeedsYouAfter)
	if session.State == StateNeedsYou && (!session.StateAt.After(longEnough) || !session.WaitingSince().After(longEnough)) {
		alerts = append(alerts, Alert{
			Kind: AlertNeedsYou, Dir: session.Dir, Session: session.ID, Since: session.WaitingSince(), Dated: true,
			Message: needsYouMessage(label, session.WaitReason),
		})
	}
	if session.Metrics.ContextPct >= cfg.ContextPct {
		alerts = append(alerts, Alert{
			Kind: AlertContextHigh, Dir: session.Dir, Session: session.ID, Since: now,
			Message: fmt.Sprintf("%s is at %s of its context window", label, Percent(session.Metrics.ContextPct)),
		})
	}
	return alerts
}

// earliestRunOut names the window of account that is on pace to run out soonest,
// and since when it has been. A tie goes to the seven-day window. One without a
// time in account.AheadSince came on pace by time alone, since the last event.
// It is left out until the next one: without a date it would look new each time.
func earliestRunOut(account Account, p WindowProjections) (window LimitWindow, since time.Time, ok bool) {
	sevenDay := onPaceToRunOut(p.SevenDay, account.Limits.SevenDay) && !account.AheadSince.SevenDay.IsZero()
	fiveHour := onPaceToRunOut(p.FiveHour, account.Limits.FiveHour) && !account.AheadSince.FiveHour.IsZero()
	switch {
	case fiveHour && (!sevenDay || p.FiveHour.ETA.Before(p.SevenDay.ETA)):
		return FiveHourWindow, account.AheadSince.FiveHour, true
	case sevenDay:
		return SevenDayWindow, account.AheadSince.SevenDay, true
	default:
		return "", time.Time{}, false
	}
}

// maxAheadGap is how long a limit keeps its date after it was ahead for the last
// time. At the edge, one reading brings it ahead and the next takes it away.
const maxAheadGap = 30 * time.Minute

// AheadSince returns since when each limit of account has been ahead, as of now,
// with its usage going as p has it, whatever other alert hides it. One that was
// found not ahead keeps its time until maxAheadGap after it was for the last time.
// lastAhead is when that was, or zero while it is ahead, and stillLast what that
// is now. settled is when this was last worked out.
func AheadSince(account Account, p WindowProjections, lastAhead WindowTimes, settled, now time.Time) (since, stillLast WindowTimes) {
	next := func(was, last time.Time, p Projection, w *Window) (since, stillLast time.Time) {
		if onPaceToRunOut(p, w) {
			if !last.IsZero() && now.Sub(last) > maxAheadGap {
				was = time.Time{}
			}
			return cmp.Or(was, now), time.Time{}
		}
		last = cmp.Or(last, settled)
		if w.AtLimit() || now.Sub(last) > maxAheadGap {
			return time.Time{}, time.Time{}
		}
		return was, last
	}
	since.FiveHour, stillLast.FiveHour = next(account.AheadSince.FiveHour, lastAhead.FiveHour, p.FiveHour, account.Limits.FiveHour)
	since.SevenDay, stillLast.SevenDay = next(account.AheadSince.SevenDay, lastAhead.SevenDay, p.SevenDay, account.Limits.SevenDay)
	return since, stillLast
}

// onPaceToRunOut reports whether a window is projected to reach its limit
// before it resets. One already at its limit has reached it, which is said
// as a fact or by another alert; one that w does not report is judged by its
// projection alone.
func onPaceToRunOut(p Projection, w *Window) bool {
	return p.Known && p.RunsOutBeforeReset && !w.AtLimit()
}

func needsYouMessage(label, waitReason string) string {
	if waitReason == "" {
		return fmt.Sprintf("%s needs you", label)
	}
	return fmt.Sprintf("%s needs you: %s", label, waitReason)
}

func accountLabel(a Account) string {
	if a.Label != "" {
		return a.Label
	}
	return filepath.Base(string(a.Dir))
}

const shortIDLength = 8

// ShortSessionID is the start of id, which names a session that has no name.
func ShortSessionID(id SessionID) string {
	runes := []rune(string(id))
	return string(runes[:min(len(runes), shortIDLength)])
}

func sessionLabel(s Session) string {
	if s.Name != "" {
		return s.Name
	}
	return ShortSessionID(s.ID)
}
