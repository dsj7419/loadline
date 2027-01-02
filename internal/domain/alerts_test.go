package domain_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// The alert tests evaluate at alertNow, with the default thresholds.
var alertNow = at(1000)

var defaultAlertConfig = domain.AlertConfig{WeeklyPct: 90, ContextPct: 85, NeedsYouAfter: 20 * time.Second}

func accountWithWeekly(dir domain.ConfigDir, label string, usedPct float64) domain.Account {
	return domain.Account{
		Dir:    dir,
		Label:  label,
		Limits: domain.Limits{SevenDay: &domain.Window{UsedPct: usedPct, ResetsAt: alertNow.Add(48 * time.Hour)}},
	}
}

func alertSession(id domain.SessionID, dir domain.ConfigDir, state domain.State, sinceSec int) domain.Session {
	s := domain.NewSession(id, dir, t0)
	s.State, s.StateAt = state, at(sinceSec)
	return s
}

func withContext(s domain.Session, pct float64) domain.Session {
	s.Metrics.ContextPct = pct
	return s
}

// alertKey is what the order and tie-break tests compare: an alert without its
// message, with Since as an offset from t0 so the keys compare with ==.
type alertKey struct {
	Kind    domain.AlertKind
	Dir     domain.ConfigDir
	Session domain.SessionID
	Since   time.Duration
}

func keysOf(alerts []domain.Alert) []alertKey {
	keys := make([]alertKey, len(alerts))
	for i, a := range alerts {
		keys[i] = alertKey{a.Kind, a.Dir, a.Session, a.Since.Sub(t0)}
	}
	return keys
}

func offset(sec int) time.Duration { return time.Duration(sec) * time.Second }

func kindsOf(alerts []domain.Alert) []domain.AlertKind {
	kinds := make([]domain.AlertKind, len(alerts))
	for i, a := range alerts {
		kinds[i] = a.Kind
	}
	return kinds
}

// evaluate evaluates in at alertNow, with each limit that is ahead by then ahead
// since then.
func evaluate(in domain.AlertInput) []domain.Alert {
	in.Accounts = slices.Clone(in.Accounts)
	for i, account := range in.Accounts {
		in.Accounts[i].AheadSince, _ = domain.AheadSince(account, in.Projections[account.Dir], domain.WindowTimes{}, alertNow, alertNow)
	}
	return domain.Evaluate(in, defaultAlertConfig, alertNow)
}

func TestEvaluate_NothingToReportIsQuiet(t *testing.T) {
	if got := evaluate(domain.AlertInput{}); len(got) != 0 {
		t.Errorf("Evaluate(zero input) = %v, want no alerts", got)
	}
}

func TestEvaluate_WeeklyThreshold(t *testing.T) {
	fiveHourOnly := domain.Account{
		Dir:    dirA,
		Limits: domain.Limits{FiveHour: &domain.Window{UsedPct: 99}},
	}
	for name, tc := range map[string]struct {
		account domain.Account
		want    bool
	}{
		"just under":                  {accountWithWeekly(dirA, "Main", 89.9), false},
		"at the threshold, inclusive": {accountWithWeekly(dirA, "Main", 90), true},
		"over":                        {accountWithWeekly(dirA, "Main", 99.9), true},
		"no weekly window reported":   {fiveHourOnly, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{Accounts: []domain.Account{tc.account}})

			if !tc.want {
				if len(got) != 0 {
					t.Errorf("Evaluate() = %v, want no alerts", got)
				}
				return
			}
			want := []alertKey{{domain.AlertWeeklyThreshold, dirA, "", alertNow.Sub(t0)}}
			if !reflect.DeepEqual(keysOf(got), want) {
				t.Errorf("Evaluate() = %v, want %v", keysOf(got), want)
			}
		})
	}
}

// What is left of a limit matters most where a rounded 100% would hide it.
func TestEvaluate_NeverSaysFullJustShortOfIt(t *testing.T) {
	session := withContext(alertSession(sid, dirA, domain.StateWorking, 0), 99.9)
	session.Name = "harbor-api"
	got := evaluate(domain.AlertInput{
		Accounts: []domain.Account{accountWithWeekly(dirA, "Main", 99.6)},
		Sessions: []domain.Session{session},
	})

	var said []string
	for _, a := range got {
		said = append(said, a.Message)
	}
	if want := []string{"Main is at >99% of its weekly limit", "harbor-api is at >99% of its context window"}; !slices.Equal(said, want) {
		t.Errorf("Evaluate() says %q, want %q", said, want)
	}
}

func TestEvaluate_WeeklyThresholdFollowsTheConfig(t *testing.T) {
	accounts := []domain.Account{accountWithWeekly(dirA, "Main", 75)}
	cfg := domain.AlertConfig{WeeklyPct: 75, ContextPct: 85, NeedsYouAfter: 20 * time.Second}

	got := domain.Evaluate(domain.AlertInput{Accounts: accounts}, cfg, alertNow)

	if !reflect.DeepEqual(kindsOf(got), []domain.AlertKind{domain.AlertWeeklyThreshold}) {
		t.Errorf("Evaluate() = %v, want a weekly_threshold alert at 75%%", got)
	}
}

func runsOut(eta time.Time) domain.Projection {
	return domain.Projection{Known: true, RatePerHour: 5, AtReset: 100, ETA: eta, RunsOutBeforeReset: true}
}

func TestEvaluate_RunsOut(t *testing.T) {
	onPace := domain.Projection{Known: true, RatePerHour: 1, AtReset: 60, ETA: alertNow.Add(72 * time.Hour)}
	unknownButFlagged := domain.Projection{RunsOutBeforeReset: true}
	for name, tc := range map[string]struct {
		projections map[domain.ConfigDir]domain.WindowProjections
		want        bool
	}{
		"seven-day runs out": {
			map[domain.ConfigDir]domain.WindowProjections{dirA: {SevenDay: runsOut(alertNow.Add(time.Hour))}},
			true,
		},
		"five-hour runs out": {
			map[domain.ConfigDir]domain.WindowProjections{dirA: {FiveHour: runsOut(alertNow.Add(time.Hour))}},
			true,
		},
		"on pace": {
			map[domain.ConfigDir]domain.WindowProjections{dirA: {SevenDay: onPace, FiveHour: onPace}},
			false,
		},
		"an unknown projection counts for nothing": {
			map[domain.ConfigDir]domain.WindowProjections{dirA: {SevenDay: unknownButFlagged}},
			false,
		},
		"no projection for the account": {
			map[domain.ConfigDir]domain.WindowProjections{dirB: {SevenDay: runsOut(alertNow.Add(time.Hour))}},
			false,
		},
		"no projections at all": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts:    []domain.Account{{Dir: dirA, Label: "Main"}},
				Projections: tc.projections,
			})

			if !tc.want {
				if len(got) != 0 {
					t.Errorf("Evaluate() = %v, want no alerts", got)
				}
				return
			}
			want := []alertKey{{domain.AlertRunsOut, dirA, "", alertNow.Sub(t0)}}
			if !reflect.DeepEqual(keysOf(got), want) {
				t.Errorf("Evaluate() = %v, want %v", keysOf(got), want)
			}
		})
	}
}

func TestEvaluate_RunsOutFiresOncePerAccountForTheEarliestWindow(t *testing.T) {
	early, late := alertNow.Add(time.Hour), alertNow.Add(5*time.Hour)
	for name, tc := range map[string]struct {
		projection  domain.WindowProjections
		want        domain.LimitWindow
		wantInAlert string
	}{
		"five-hour first":         {domain.WindowProjections{FiveHour: runsOut(early), SevenDay: runsOut(late)}, domain.FiveHourWindow, "5-hour"},
		"seven-day first":         {domain.WindowProjections{FiveHour: runsOut(late), SevenDay: runsOut(early)}, domain.SevenDayWindow, "weekly"},
		"a tie goes to seven-day": {domain.WindowProjections{FiveHour: runsOut(early), SevenDay: runsOut(early)}, domain.SevenDayWindow, "weekly"},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts:    []domain.Account{{Dir: dirA, Label: "Main"}},
				Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: tc.projection},
			})

			if len(got) != 1 {
				t.Fatalf("Evaluate() = %v, want exactly one runs_out alert", got)
			}
			if !strings.Contains(got[0].Message, tc.wantInAlert) || got[0].Window != tc.want {
				t.Errorf("Evaluate() = %+v, want it to name the %s limit, and %q", got[0], tc.wantInAlert, tc.want)
			}
		})
	}
}

func TestEvaluate_RunsOutIgnoresAWindowThatIsSafe(t *testing.T) {
	onPace := domain.Projection{Known: true, RatePerHour: 1, AtReset: 60, ETA: alertNow.Add(72 * time.Hour)}
	got := evaluate(domain.AlertInput{
		Accounts: []domain.Account{{Dir: dirA, Label: "Main"}},
		Projections: map[domain.ConfigDir]domain.WindowProjections{
			// The five-hour window is on pace; only the seven-day one is at risk.
			dirA: {FiveHour: onPace, SevenDay: runsOut(alertNow.Add(6 * time.Hour))},
		},
	})

	if len(got) != 1 || !strings.Contains(got[0].Message, "weekly") {
		t.Errorf("Evaluate() = %v, want one alert naming the weekly limit", got)
	}
}

func TestEvaluate_ALimitAheadHasTheDateOfItsOwnWindow(t *testing.T) {
	soon, later := alertNow.Add(time.Hour), alertNow.Add(5*time.Hour)
	both := domain.WindowProjections{FiveHour: runsOut(soon), SevenDay: runsOut(later)}
	for name, tc := range map[string]struct {
		projections domain.WindowProjections
		ahead       domain.WindowTimes
		want        []domain.Alert
	}{
		"the 5-hour one":               {both, domain.WindowTimes{FiveHour: at(300), SevenDay: at(700)}, []domain.Alert{{Window: domain.FiveHourWindow, Since: at(300)}}},
		"the weekly one":               {domain.WindowProjections{SevenDay: runsOut(later)}, domain.WindowTimes{FiveHour: at(300), SevenDay: at(700)}, []domain.Alert{{Window: domain.SevenDayWindow, Since: at(700)}}},
		"the 5-hour one has none yet":  {both, domain.WindowTimes{SevenDay: at(700)}, []domain.Alert{{Window: domain.SevenDayWindow, Since: at(700)}}},
		"the weekly one has none yet":  {domain.WindowProjections{SevenDay: runsOut(later)}, domain.WindowTimes{}, nil},
		"the 5-hour one is alone, too": {domain.WindowProjections{FiveHour: runsOut(soon)}, domain.WindowTimes{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Evaluate(domain.AlertInput{
				Accounts:    []domain.Account{{Dir: dirA, AheadSince: tc.ahead}},
				Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: tc.projections},
			}, defaultAlertConfig, alertNow)

			for i := range tc.want {
				tc.want[i].Kind, tc.want[i].Dir, tc.want[i].Dated = domain.AlertRunsOut, dirA, true
			}
			for i := range got {
				got[i].Message = ""
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Evaluate() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAheadSince_OutlastsAShortGap(t *testing.T) {
	ahead, safe := runsOut(alertNow.Add(time.Hour)), domain.Projection{Known: true}
	justNow, halfAnHourAgo := alertNow.Add(-time.Minute), alertNow.Add(-30*time.Minute)
	longer := halfAnHourAgo.Add(-1)
	below, reached := limitWindow(60, alertNow.Add(2*time.Hour)), limitWindow(100, alertNow.Add(2*time.Hour))
	for name, tc := range map[string]struct {
		was, last       time.Time
		settled         time.Time
		projection      domain.Projection
		window          *domain.Window
		want, stillLast time.Time
	}{
		"it begins":                         {settled: justNow, projection: ahead, window: below, want: alertNow},
		"it goes on":                        {was: at(300), settled: justNow, projection: ahead, window: below, want: at(300)},
		"it goes on after a long break":     {was: at(300), settled: longer, projection: ahead, window: below, want: at(300)},
		"it goes":                           {was: at(300), settled: justNow, projection: safe, window: below, want: at(300), stillLast: justNow},
		"it goes in a break":                {was: at(300), settled: halfAnHourAgo, projection: safe, window: below, want: at(300), stillLast: halfAnHourAgo},
		"it goes in a long break":           {was: at(300), settled: longer, projection: safe, window: below},
		"it is gone a while":                {was: at(300), last: halfAnHourAgo, settled: justNow, projection: safe, window: below, want: at(300), stillLast: halfAnHourAgo},
		"it is gone for longer":             {was: at(300), last: longer, settled: justNow, projection: safe, window: below},
		"it comes back":                     {was: at(300), last: halfAnHourAgo, settled: justNow, projection: ahead, window: below, want: at(300)},
		"it comes back later":               {was: at(300), last: longer, settled: justNow, projection: ahead, window: below, want: alertNow},
		"it is reached":                     {was: at(300), settled: justNow, projection: ahead, window: reached},
		"nothing is known":                  {was: at(300), settled: justNow, projection: domain.Projection{}, window: nil, want: at(300), stillLast: justNow},
		"nor when this was last worked out": {was: at(300), projection: domain.Projection{}, window: nil},
	} {
		t.Run(name, func(t *testing.T) {
			other := at(700)
			for _, fiveHour := range []bool{true, false} {
				account := domain.Account{Limits: domain.Limits{FiveHour: below, SevenDay: tc.window}, AheadSince: domain.WindowTimes{FiveHour: other, SevenDay: tc.was}}
				p, last := domain.WindowProjections{FiveHour: ahead, SevenDay: tc.projection}, domain.WindowTimes{SevenDay: tc.last}
				want, wantLast := domain.WindowTimes{FiveHour: other, SevenDay: tc.want}, domain.WindowTimes{SevenDay: tc.stillLast}
				if fiveHour {
					account.Limits = domain.Limits{FiveHour: tc.window, SevenDay: below}
					account.AheadSince = domain.WindowTimes{FiveHour: tc.was, SevenDay: other}
					p, last = domain.WindowProjections{FiveHour: tc.projection, SevenDay: ahead}, domain.WindowTimes{FiveHour: tc.last}
					want, wantLast = domain.WindowTimes{FiveHour: tc.want, SevenDay: other}, domain.WindowTimes{FiveHour: tc.stillLast}
				}

				got, gotLast := domain.AheadSince(account, p, last, tc.settled, alertNow)

				if got != want || gotLast != wantLast {
					t.Errorf("the 5-hour window: %t. AheadSince() = %v, last %v; want %v, last %v", fiveHour, got, gotLast, want, wantLast)
				}
			}
		})
	}
}

// What comes out from behind another alert is no news.
func TestConditions_HasTheAlertsThatAnotherOneHides(t *testing.T) {
	in := domain.AlertInput{Accounts: []domain.Account{accountWithWeekly(dirA, "Main", 100)}}

	var kinds []domain.AlertKind
	for _, a := range domain.Conditions(in, defaultAlertConfig, alertNow) {
		if a.Hidden {
			kinds = append(kinds, a.Kind)
		}
	}
	if want := []domain.AlertKind{domain.AlertWeeklyThreshold}; !slices.Equal(kinds, want) {
		t.Errorf("hidden alerts %v, want %v", kinds, want)
	}
	if got := kindsOf(evaluate(in)); !slices.Equal(got, []domain.AlertKind{domain.AlertRunsOut}) {
		t.Errorf("Evaluate() = %v, want the limit reached alone", got)
	}
}

func limitWindow(pct float64, resets time.Time) *domain.Window {
	return &domain.Window{UsedPct: pct, ResetsAt: resets}
}

// projectionsFor gives each window in l a projection that runs out, the
// 5-hour one first, as the samples that brought a window to its limit say.
func projectionsFor(l domain.Limits) domain.WindowProjections {
	var p domain.WindowProjections
	if l.FiveHour != nil {
		p.FiveHour = runsOut(alertNow)
	}
	if l.SevenDay != nil {
		p.SevenDay = runsOut(alertNow.Add(time.Hour))
	}
	return p
}

func TestEvaluate_AWindowAtItsLimitIsSaidToHaveReachedIt(t *testing.T) {
	// alertNow is Saturday 09:16:40 UTC.
	resets := alertNow.Add(48 * time.Hour)
	const (
		fiveHourReached = "Main has reached its 5-hour limit, resets Mon 09:16"
		weeklyReached   = "Main has reached its weekly limit, resets Mon 09:16"
	)
	for _, used := range []float64{100, 120} {
		for name, tc := range map[string]struct {
			limits  domain.Limits
			want    []domain.AlertKind
			message string
		}{
			"the weekly window": {
				limits:  domain.Limits{SevenDay: limitWindow(used, resets)},
				want:    []domain.AlertKind{domain.AlertRunsOut},
				message: weeklyReached,
			},
			"the 5-hour window": {
				limits:  domain.Limits{FiveHour: limitWindow(used, resets)},
				want:    []domain.AlertKind{domain.AlertRunsOut},
				message: fiveHourReached,
			},
			"both windows": {
				limits:  domain.Limits{FiveHour: limitWindow(used, resets), SevenDay: limitWindow(used, resets)},
				want:    []domain.AlertKind{domain.AlertRunsOut},
				message: weeklyReached,
			},
			"the 5-hour window, with the weekly one still short of it": {
				limits:  domain.Limits{FiveHour: limitWindow(used, resets), SevenDay: limitWindow(95, resets)},
				want:    []domain.AlertKind{domain.AlertRunsOut, domain.AlertWeeklyThreshold},
				message: fiveHourReached,
			},
		} {
			t.Run(fmt.Sprintf("%s at %v%%", name, used), func(t *testing.T) {
				got := evaluate(domain.AlertInput{
					Accounts:    []domain.Account{{Dir: dirA, Label: "Main", Limits: tc.limits}},
					Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: projectionsFor(tc.limits)},
				})

				if !slices.Equal(kindsOf(got), tc.want) {
					t.Fatalf("Evaluate() = %v, want %v", got, tc.want)
				}
				if got[0].Message != tc.message {
					t.Errorf("Message = %q, want %q", got[0].Message, tc.message)
				}
			})
		}
	}
}

// No call got through at the limit, so credits_active says nothing of it, and
// weekly_threshold covers the week alone.
func TestEvaluate_AnAccountAtItsFiveHourLimitStillAlerts(t *testing.T) {
	got := evaluate(domain.AlertInput{
		Accounts: []domain.Account{{Dir: dirA, Label: "B", Auth: domain.AuthSubscription, Limits: domain.Limits{
			FiveHour: limitWindow(100, alertNow.Add(2*time.Hour)),
			SevenDay: limitWindow(40, alertNow.Add(72*time.Hour)),
		}}},
		Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: {FiveHour: runsOut(alertNow)}},
		Credits:     map[domain.ConfigDir]domain.CreditEstimate{dirA: {Source: domain.CreditSourceEstimate}},
	})

	want := []alertKey{{domain.AlertRunsOut, dirA, "", alertNow.Sub(t0)}}
	if !reflect.DeepEqual(keysOf(got), want) || got[0].Message != "B has reached its 5-hour limit, resets 11:16" {
		t.Errorf("Evaluate() = %v, want one runs_out alert saying B has reached its 5-hour limit", got)
	}
}

func TestEvaluate_NoReachedLimitAlertWhileOnCredits(t *testing.T) {
	resets := alertNow.Add(2 * time.Hour)
	for name, tc := range map[string]struct {
		limits      domain.Limits
		projections domain.WindowProjections
		want        []domain.AlertKind
	}{
		"the 5-hour window": {
			limits: domain.Limits{FiveHour: limitWindow(100, resets), SevenDay: limitWindow(40, resets)},
			// Only the window at its limit runs out.
			projections: domain.WindowProjections{FiveHour: runsOut(alertNow)},
			want:        []domain.AlertKind{domain.AlertCreditsActive},
		},
		"the weekly window": {
			limits:      domain.Limits{SevenDay: limitWindow(100, resets)},
			projections: domain.WindowProjections{SevenDay: runsOut(alertNow)},
			want:        []domain.AlertKind{domain.AlertCreditsActive, domain.AlertWeeklyThreshold},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts:    []domain.Account{{Dir: dirA, Label: "Main", Limits: tc.limits}},
				Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: tc.projections},
				Credits: map[domain.ConfigDir]domain.CreditEstimate{dirA: {
					BalanceUSD: 20, SpentUSD: 1, OnCreditsSince: at(900), Active: true,
				}},
			})

			if !slices.Equal(kindsOf(got), tc.want) {
				t.Errorf("Evaluate() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEvaluate_SaysTheWeeklyLimitIsReachedWhateverTheThreshold(t *testing.T) {
	limits := domain.Limits{
		FiveHour: limitWindow(100, alertNow.Add(2*time.Hour)),
		SevenDay: limitWindow(100, alertNow.Add(48*time.Hour)),
	}
	for _, threshold := range []float64{0, 90, 100, 101} {
		cfg := domain.AlertConfig{WeeklyPct: threshold, ContextPct: 85, NeedsYouAfter: 20 * time.Second}

		got := domain.Evaluate(domain.AlertInput{
			Accounts:    []domain.Account{{Dir: dirA, Label: "B", Limits: limits}},
			Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: projectionsFor(limits)},
		}, cfg, alertNow)

		if !slices.Equal(kindsOf(got), []domain.AlertKind{domain.AlertRunsOut}) ||
			got[0].Message != "B has reached its weekly limit, resets Mon 09:16" {
			t.Errorf("at %v%%: Evaluate() = %v, want one runs_out alert saying B has reached its weekly limit", threshold, got)
		}
	}
}

func TestEvaluate_ALimitReachedIsDatedByItsOwnWindowsSamples(t *testing.T) {
	resets := alertNow.Add(2 * time.Hour)
	samples := func(reachedSec int) []domain.Sample {
		return []domain.Sample{
			{At: at(reachedSec - 60), UsedPct: 99, ResetsAt: resets},
			{At: at(reachedSec), UsedPct: 100, ResetsAt: resets},
			{At: at(reachedSec + 60), UsedPct: 100, ResetsAt: resets},
		}
	}
	atFiveHours := domain.Limits{FiveHour: limitWindow(100, resets), SevenDay: limitWindow(40, resets)}
	atBoth := domain.Limits{FiveHour: limitWindow(100, resets), SevenDay: limitWindow(100, resets)}
	for name, tc := range map[string]struct {
		limits  domain.Limits
		samples domain.WindowSamples
		want    time.Time
		dated   bool
	}{
		"the 5-hour window":                     {atFiveHours, domain.WindowSamples{FiveHour: samples(300)}, at(300), true},
		"the weekly one, said of the two":       {atBoth, domain.WindowSamples{FiveHour: samples(300), SevenDay: samples(700)}, at(700), true},
		"only samples of an earlier time at it": {atFiveHours, domain.WindowSamples{FiveHour: append(samples(300), domain.Sample{At: at(700), UsedPct: 40, ResetsAt: resets})}, alertNow, false},
		"no samples of it":                      {atFiveHours, domain.WindowSamples{SevenDay: samples(700)}, alertNow, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts: []domain.Account{{Dir: dirA, Limits: tc.limits}},
				Samples:  map[domain.ConfigDir]domain.WindowSamples{dirA: tc.samples},
			})

			if len(got) == 0 || got[0].Kind != domain.AlertRunsOut || !got[0].Since.Equal(tc.want) || got[0].Dated != tc.dated {
				t.Errorf("Evaluate() = %+v, want a runs_out alert since %s, dated %t", got, tc.want, tc.dated)
			}
		})
	}
}

func TestEvaluate_SaysWhenAReachedLimitResets(t *testing.T) {
	tokyo := time.FixedZone("Tokyo", 9*3600)
	for name, tc := range map[string]struct {
		resetsAt time.Time
		now      time.Time
		want     string
	}{
		"later the same day":    {alertNow.Add(2 * time.Hour), alertNow, "B has reached its 5-hour limit, resets 11:16"},
		"in another time zone":  {alertNow.Add(2 * time.Hour), alertNow.In(tokyo), "B has reached its 5-hour limit, resets 20:16"},
		"the next day":          {alertNow.Add(16 * time.Hour), alertNow, "B has reached its 5-hour limit, resets Sun 01:16"},
		"over a week out":       {alertNow.Add(8 * 24 * time.Hour), alertNow, "B has reached its 5-hour limit, resets Nov 29 09:16"},
		"with no reset time":    {time.Time{}, alertNow, "B has reached its 5-hour limit"},
		"with a reset now past": {alertNow, alertNow, "B has reached its 5-hour limit"},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Evaluate(domain.AlertInput{
				Accounts: []domain.Account{{Dir: dirA, Label: "B", Limits: domain.Limits{FiveHour: limitWindow(100, tc.resetsAt)}}},
			}, defaultAlertConfig, tc.now)

			if len(got) != 1 || got[0].Message != tc.want {
				t.Errorf("Evaluate() = %v, want one alert saying %q", got, tc.want)
			}
		})
	}
}

func TestEvaluate_RunOutAlertJustShortOfTheLimit(t *testing.T) {
	got := evaluate(domain.AlertInput{
		Accounts: []domain.Account{{Dir: dirA, Label: "Main", Limits: domain.Limits{
			FiveHour: &domain.Window{UsedPct: 99.9, ResetsAt: alertNow.Add(time.Hour)},
		}}},
		Projections: map[domain.ConfigDir]domain.WindowProjections{dirA: {FiveHour: runsOut(alertNow.Add(time.Minute))}},
	})

	if !slices.Equal(kindsOf(got), []domain.AlertKind{domain.AlertRunsOut}) || !strings.Contains(got[0].Message, "5-hour") {
		t.Errorf("Evaluate() = %v, want a runs_out alert naming the 5-hour limit", got)
	}
}

func TestEvaluate_NeedsYouAfter20s(t *testing.T) {
	for name, tc := range map[string]struct {
		session domain.Session
		want    bool
	}{
		"19 seconds":                  {alertSession(sid, dirA, domain.StateNeedsYou, 1000-19), false},
		"20 seconds":                  {alertSession(sid, dirA, domain.StateNeedsYou, 1000-20), true},
		"minutes":                     {alertSession(sid, dirA, domain.StateNeedsYou, 1000-600), true},
		"just entered":                {alertSession(sid, dirA, domain.StateNeedsYou, 1000), false},
		"a clock ahead of the events": {alertSession(sid, dirA, domain.StateNeedsYou, 1000+5), false},
		"working":                     {alertSession(sid, dirA, domain.StateWorking, 1000-600), false},
		"idle":                        {alertSession(sid, dirA, domain.StateIdle, 1000-600), false},
		"error is not a request":      {alertSession(sid, dirA, domain.StateError, 1000-600), false},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{Sessions: []domain.Session{tc.session}})

			if !tc.want {
				if len(got) != 0 {
					t.Errorf("Evaluate() = %v, want no alerts", got)
				}
				return
			}
			want := []alertKey{{domain.AlertNeedsYou, dirA, sid, offset(int(tc.session.StateAt.Sub(t0).Seconds()))}}
			if !reflect.DeepEqual(keysOf(got), want) {
				t.Errorf("Evaluate() = %v, want %v: Since is when the session started waiting", keysOf(got), want)
			}
		})
	}
}

func TestEvaluate_ContextHigh(t *testing.T) {
	for name, tc := range map[string]struct {
		session domain.Session
		want    bool
	}{
		"just under":                  {withContext(alertSession(sid, dirA, domain.StateWorking, 0), 84.9), false},
		"at the threshold, inclusive": {withContext(alertSession(sid, dirA, domain.StateWorking, 0), 85), true},
		"over, while idle":            {withContext(alertSession(sid, dirA, domain.StateIdle, 0), 97), true},
		"over, while compacting":      {withContext(alertSession(sid, dirA, domain.StateCompacting, 0), 97), true},
		"over, with an error":         {withContext(alertSession(sid, dirA, domain.StateError, 0), 97), true},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{Sessions: []domain.Session{tc.session}})

			if !tc.want {
				if len(got) != 0 {
					t.Errorf("Evaluate() = %v, want no alerts", got)
				}
				return
			}
			want := []alertKey{{domain.AlertContextHigh, dirA, sid, alertNow.Sub(t0)}}
			if !reflect.DeepEqual(keysOf(got), want) {
				t.Errorf("Evaluate() = %v, want %v", keysOf(got), want)
			}
		})
	}
}

func TestEvaluate_Budget(t *testing.T) {
	for name, tc := range map[string]struct {
		spendToday, budget map[domain.ConfigDir]float64
		want               bool
	}{
		"under":              {map[domain.ConfigDir]float64{dirA: 9.99}, map[domain.ConfigDir]float64{dirA: 10}, false},
		"exactly the budget": {map[domain.ConfigDir]float64{dirA: 10}, map[domain.ConfigDir]float64{dirA: 10}, true},
		"over":               {map[domain.ConfigDir]float64{dirA: 25}, map[domain.ConfigDir]float64{dirA: 10}, true},
		"no budget set":      {map[domain.ConfigDir]float64{dirA: 25}, map[domain.ConfigDir]float64{dirA: 0}, false},
		"no budget entry":    {map[domain.ConfigDir]float64{dirA: 25}, nil, false},
		"a negative budget":  {map[domain.ConfigDir]float64{dirA: 25}, map[domain.ConfigDir]float64{dirA: -1}, false},
		"no spend recorded":  {nil, map[domain.ConfigDir]float64{dirA: 10}, false},
		"another account's":  {map[domain.ConfigDir]float64{dirB: 25}, map[domain.ConfigDir]float64{dirA: 10}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts:   []domain.Account{{Dir: dirA, Label: "API"}},
				SpendToday: tc.spendToday,
				Budgets:    tc.budget,
			})

			if !tc.want {
				if len(got) != 0 {
					t.Errorf("Evaluate() = %v, want no alerts", got)
				}
				return
			}
			want := []alertKey{{domain.AlertBudget, dirA, "", alertNow.Sub(t0)}}
			if !reflect.DeepEqual(keysOf(got), want) {
				t.Errorf("Evaluate() = %v, want %v", keysOf(got), want)
			}
		})
	}
}

func TestEvaluate_CreditsActiveAndLow(t *testing.T) {
	onSince := at(300)
	for name, tc := range map[string]struct {
		credits domain.CreditEstimate
		want    []alertKey
	}{
		"no credits": {},
		"on credits": {
			credits: domain.CreditEstimate{BalanceUSD: 20, SpentUSD: 6.4, RemainingUSD: 13.6, OnCreditsSince: onSince, Active: true},
			want:    []alertKey{{domain.AlertCreditsActive, dirA, "", onSince.Sub(t0)}},
		},
		"just under 80% spent": {
			credits: domain.CreditEstimate{BalanceUSD: 20, SpentUSD: 15.99, RemainingUSD: 4.01},
		},
		"80% spent, inclusive": {
			credits: domain.CreditEstimate{BalanceUSD: 20, SpentUSD: 16, RemainingUSD: 4, LowSince: at(500)},
			want:    []alertKey{{domain.AlertCreditsLow, dirA, "", 500 * time.Second}},
		},
		"80% spent of a reported limit": {
			credits: domain.CreditEstimate{BalanceUSD: 20, SpentUSD: 16, RemainingUSD: 4, Source: domain.CreditSourceReported, LowSince: at(300)},
			want:    []alertKey{{domain.AlertCreditsLow, dirA, "", 300 * time.Second}},
		},
		"spent past the balance, while on credits": {
			credits: domain.CreditEstimate{BalanceUSD: 20, SpentUSD: 23, OnCreditsSince: onSince, Active: true, LowSince: at(500)},
			want: []alertKey{
				{domain.AlertCreditsActive, dirA, "", onSince.Sub(t0)},
				{domain.AlertCreditsLow, dirA, "", 500 * time.Second},
			},
		},
		"spend with no balance recorded": {
			credits: domain.CreditEstimate{SpentUSD: 3},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts: []domain.Account{{Dir: dirA, Label: "Main"}},
				Credits:  map[domain.ConfigDir]domain.CreditEstimate{dirA: tc.credits},
			})

			if len(got) != 0 || len(tc.want) != 0 {
				if !reflect.DeepEqual(keysOf(got), tc.want) {
					t.Errorf("Evaluate() = %v, want %v", keysOf(got), tc.want)
				}
			}
		})
	}
}

func TestEvaluate_CreditMessagesNameTheAccountAndTheAmounts(t *testing.T) {
	for name, tc := range map[string]struct {
		credits domain.CreditEstimate
		want    map[domain.AlertKind]string
	}{
		"estimated": {
			credits: domain.CreditEstimate{
				BalanceUSD: 20, SpentUSD: 16.4, OnCreditsSince: at(300), Active: true, Source: domain.CreditSourceEstimate,
			},
			want: map[domain.AlertKind]string{
				domain.AlertCreditsActive: "Main is using usage credits",
				domain.AlertCreditsLow:    "Main has used about $16.40 of its $20.00 in usage credits",
			},
		},
		"reported": {
			credits: domain.CreditEstimate{BalanceUSD: 500, SpentUSD: 450, Source: domain.CreditSourceReported},
			want: map[domain.AlertKind]string{
				domain.AlertCreditsLow: "Main has used $450.00 of its $500.00 spend limit",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := evaluate(domain.AlertInput{
				Accounts: []domain.Account{{Dir: dirA, Label: "Main"}},
				Credits:  map[domain.ConfigDir]domain.CreditEstimate{dirA: tc.credits},
			})

			messages := make(map[domain.AlertKind]string, len(got))
			for _, a := range got {
				messages[a.Kind] = a.Message
			}
			if !reflect.DeepEqual(messages, tc.want) {
				t.Errorf("messages %q, want %q", messages, tc.want)
			}
		})
	}
}

func TestEvaluate_EndedSessionsIgnored(t *testing.T) {
	ended := withContext(alertSession("ended", dirA, domain.StateEnded, 0), 99)
	lost := withContext(alertSession("lost", dirA, domain.StateEnded, 0), 99)
	lost.Lost = true
	parked := withContext(alertSession("parked", dirA, domain.StateParked, 0), 99)

	got := evaluate(domain.AlertInput{Sessions: []domain.Session{ended, lost, parked}})

	if len(got) != 0 {
		t.Errorf("Evaluate() = %v, want no alerts for ended, lost or parked sessions", got)
	}
}

// A failed session stays in view for a day. While its process lives, a full
// context is worth a look; once it has exited, nothing is.
func TestAlerts_AnExitedSessionRaisesNone(t *testing.T) {
	inProcess := withContext(applyAll(fresh(), liveBackground(20, "failed", "idle")), 90)
	if got := kindsOf(evaluate(domain.AlertInput{Sessions: []domain.Session{inProcess}})); !slices.Equal(got, []domain.AlertKind{domain.AlertContextHigh}) {
		t.Errorf("failed with its process still there: alerts %v, want context_high", got)
	}

	gone := applyAll(inProcess, background(25, "failed"))
	if got := evaluate(domain.AlertInput{Sessions: []domain.Session{gone}}); gone.State != domain.StateError || len(got) != 0 {
		t.Errorf("%v with its process gone: alerts %v, want it failed and none", gone.State, got)
	}
}

// The dashboard lets the user dismiss a session that has exited, and relies on
// it that no alert is lost with it.
func TestAlerts_ASessionThatHasExitedHasNone(t *testing.T) {
	waiting := withContext(applyAll(fresh(), liveBackground(20, "working", "waiting")), 100)
	if got := kindsOf(evaluate(domain.AlertInput{Sessions: []domain.Session{waiting}})); !slices.Equal(got, []domain.AlertKind{domain.AlertNeedsYou, domain.AlertContextHigh}) {
		t.Fatalf("waiting in its process: alerts %v, want needs_you and context_high", got)
	}
	for bgState, state := range map[string]domain.State{
		"failed": domain.StateError, "done": domain.StateParked, "stopped": domain.StateEnded,
	} {
		gone := applyAll(waiting, background(25, bgState))
		got := evaluate(domain.AlertInput{Sessions: []domain.Session{gone}})
		if gone.State != state || !gone.Exited || len(got) != 0 {
			t.Errorf("listed as %s without a process: %v, exited %t, alerts %v; want %v, exited and no alert", bgState, gone.State, gone.Exited, got, state)
		}
	}
}

func TestAlerts_ABlockedBackgroundSessionNeedsYou(t *testing.T) {
	for name, tc := range map[string]struct {
		listed domain.Poll
		want   string
	}{
		"in no process":               {background(20, "blocked"), "3f1c7a52 needs you"},
		"in an idle process":          {liveBackground(20, "blocked", "idle"), "3f1c7a52 needs you"},
		"in a busy process":           {liveBackground(20, "blocked", "busy"), "3f1c7a52 needs you"},
		"with a prompt that is named": {blockedOn(20, "worker request"), "3f1c7a52 needs you: worker request"},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(fresh(), tc.listed)
			got := evaluate(domain.AlertInput{Sessions: []domain.Session{s}})
			if len(got) != 1 || got[0].Kind != domain.AlertNeedsYou || got[0].Message != tc.want || !got[0].Since.Equal(at(20)) {
				t.Errorf("alerts %+v, want one since 20s: %q", got, tc.want)
			}
		})
	}
}

func TestEvaluate_Order(t *testing.T) {
	accounts := []domain.Account{
		accountWithWeekly(dirB, "B", 95),
		accountWithWeekly(dirA, "Main", 91),
	}
	sessions := []domain.Session{
		withContext(alertSession("c2", dirB, domain.StateWorking, 0), 90),
		alertSession("zzz", dirB, domain.StateNeedsYou, 900),
		alertSession("old", dirB, domain.StateNeedsYou, 100),
		withContext(alertSession("c1", dirA, domain.StateIdle, 0), 90),
		alertSession("bbb", dirA, domain.StateNeedsYou, 900),
		alertSession("aaa", dirA, domain.StateNeedsYou, 900),
	}
	in := domain.AlertInput{
		Accounts: accounts,
		Sessions: sessions,
		Projections: map[domain.ConfigDir]domain.WindowProjections{
			dirA: {SevenDay: runsOut(alertNow.Add(time.Hour))},
			dirB: {FiveHour: runsOut(alertNow.Add(time.Hour))},
		},
		SpendToday: map[domain.ConfigDir]float64{dirA: 12, dirB: 12},
		Budgets:    map[domain.ConfigDir]float64{dirA: 10, dirB: 10},
		Credits: map[domain.ConfigDir]domain.CreditEstimate{
			dirA: {BalanceUSD: 20, SpentUSD: 19, OnCreditsSince: at(700), Active: true, LowSince: at(800)},
			dirB: {BalanceUSD: 20, SpentUSD: 17, OnCreditsSince: at(200), Active: true, LowSince: at(800)},
		},
	}
	now := int(alertNow.Sub(t0).Seconds())

	want := []alertKey{
		// needs_you first, the longest wait first whatever the account...
		{domain.AlertNeedsYou, dirB, "old", offset(100)},
		// ...and alerts with the same Since by account, then session.
		{domain.AlertNeedsYou, dirA, "aaa", offset(900)},
		{domain.AlertNeedsYou, dirA, "bbb", offset(900)},
		{domain.AlertNeedsYou, dirB, "zzz", offset(900)},
		{domain.AlertRunsOut, dirA, "", offset(now)},
		{domain.AlertRunsOut, dirB, "", offset(now)},
		// On credits since its span began: the longest-standing first.
		{domain.AlertCreditsActive, dirB, "", offset(200)},
		{domain.AlertCreditsActive, dirA, "", offset(700)},
		{domain.AlertCreditsLow, dirA, "", offset(800)},
		{domain.AlertCreditsLow, dirB, "", offset(800)},
		{domain.AlertBudget, dirA, "", offset(now)},
		{domain.AlertBudget, dirB, "", offset(now)},
		{domain.AlertWeeklyThreshold, dirA, "", offset(now)},
		{domain.AlertWeeklyThreshold, dirB, "", offset(now)},
		{domain.AlertContextHigh, dirA, "c1", offset(now)},
		{domain.AlertContextHigh, dirB, "c2", offset(now)},
	}

	got := keysOf(evaluate(in))

	if !reflect.DeepEqual(got, want) {
		t.Errorf("Evaluate() order:\n got %v\nwant %v", got, want)
	}

	// The order does not depend on how the caller happened to list things.
	reversed := in
	reversed.Accounts = []domain.Account{accounts[1], accounts[0]}
	reversed.Sessions = make([]domain.Session, len(sessions))
	for i, s := range sessions {
		reversed.Sessions[len(sessions)-1-i] = s
	}
	if again := keysOf(evaluate(reversed)); !reflect.DeepEqual(again, want) {
		t.Errorf("Evaluate(reversed input) order:\n got %v\nwant %v", again, want)
	}
}

func TestEvaluate_MessagesNameTheirSubject(t *testing.T) {
	const longID domain.SessionID = "3f1c7a52-0d4e-4b8e-9a51-6c2f0e7d9b10"
	named := alertSession(longID, dirA, domain.StateNeedsYou, 0)
	named.Name = "refactor billing"
	unnamed := withContext(alertSession(longID+"2", dirA, domain.StateWorking, 0), 90)

	got := evaluate(domain.AlertInput{
		Accounts: []domain.Account{
			accountWithWeekly(dirA, "Main", 95),
			accountWithWeekly("/home/dev/.claude-work", "", 95),
		},
		Sessions: []domain.Session{named, unnamed},
	})

	messages := make(map[domain.AlertKind][]string)
	for _, a := range got {
		messages[a.Kind] = append(messages[a.Kind], a.Message)
	}
	for kind, wants := range map[domain.AlertKind][]string{
		domain.AlertWeeklyThreshold: {"Main", ".claude-work", "95%"},
		domain.AlertNeedsYou:        {"refactor billing"},
		domain.AlertContextHigh:     {"3f1c7a52", "90%"},
	} {
		text := strings.Join(messages[kind], "\n")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s messages %q do not contain %q", kind, messages[kind], want)
			}
		}
	}
	if text := strings.Join(messages[domain.AlertContextHigh], "\n"); strings.Contains(text, "3f1c7a52-") {
		t.Errorf("context_high message %q shows more of the session ID than its first 8 characters", text)
	}
}

func TestEvaluate_NeedsYouMessageSaysWhy(t *testing.T) {
	s := alertSession(sid, dirA, domain.StateNeedsYou, 0)
	s.WaitReason = "permission prompt"

	got := evaluate(domain.AlertInput{Sessions: []domain.Session{s}})

	if len(got) != 1 || !strings.Contains(got[0].Message, "permission prompt") {
		t.Errorf("Evaluate() = %v, want one alert that says it is a permission prompt", got)
	}
}

func TestEvaluate_DoesNotChangeItsInput(t *testing.T) {
	accounts := []domain.Account{accountWithWeekly(dirB, "B", 95), accountWithWeekly(dirA, "Main", 95)}
	sessions := []domain.Session{alertSession("b", dirB, domain.StateNeedsYou, 0), alertSession("a", dirA, domain.StateNeedsYou, 0)}
	wantAccounts, wantSessions := append([]domain.Account(nil), accounts...), append([]domain.Session(nil), sessions...)

	evaluate(domain.AlertInput{Accounts: accounts, Sessions: sessions})

	if !reflect.DeepEqual(accounts, wantAccounts) || !reflect.DeepEqual(sessions, wantSessions) {
		t.Error("Evaluate reordered or changed the caller's slices")
	}
}
