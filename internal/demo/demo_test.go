package demo_test

import (
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/demo"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/projectmap"
	"github.com/dsj7419/loadline/internal/tracker"
)

// now is a Saturday evening.
var now = time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)

var alertConfig = domain.AlertConfig{WeeklyPct: 90, ContextPct: 85, NeedsYouAfter: 20 * time.Second}

// seeded feeds the scenario as of at through a real tracker, the way
// `serve --demo` does, and returns the view the page would get.
func seeded(t *testing.T, at time.Time) tracker.View {
	t.Helper()
	accounts, events, api := demo.Scenario(at)
	projects, err := projectmap.New(demo.Projects())
	if err != nil {
		t.Fatalf("build the demo project map: %v", err)
	}
	tr := tracker.New(func() time.Time { return at }, tracker.Config{
		Accounts: demo.AccountConfigs(at),
		Projects: projects,
		Alerts:   alertConfig,
		Location: at.Location(),
	}, nil)
	t.Cleanup(tr.Close)
	for _, a := range accounts {
		tr.SetAccount(a)
	}
	for _, e := range events {
		tr.Apply(e)
	}
	for _, r := range api {
		tr.RecordAPI(r)
	}
	return tr.Snapshot()
}

func accountByLabel(t *testing.T, v tracker.View, label string) tracker.AccountView {
	t.Helper()
	for _, a := range v.Accounts {
		if a.Label == label {
			return a
		}
	}
	t.Fatalf("no account labeled %q in %+v", label, v.Accounts)
	return tracker.AccountView{}
}

func sessionInState(t *testing.T, v tracker.View, state domain.State) tracker.SessionView {
	t.Helper()
	for _, s := range v.Sessions {
		if s.State == state {
			return s
		}
	}
	t.Fatalf("no %s session in the view", state)
	return tracker.SessionView{}
}

func modelNames(totals []tracker.ModelTotal) []string {
	names := make([]string, 0, len(totals))
	for _, m := range totals {
		names = append(names, m.Model)
	}
	slices.Sort(names)
	return names
}

func TestScenario_Deterministic(t *testing.T) {
	accounts1, events1, api1 := demo.Scenario(now)
	accounts2, events2, api2 := demo.Scenario(now)

	if len(accounts1) == 0 || len(events1) == 0 || len(api1) == 0 {
		t.Fatalf("Scenario gave %d accounts, %d events and %d requests; want some of each", len(accounts1), len(events1), len(api1))
	}
	if !reflect.DeepEqual(accounts1, accounts2) {
		t.Errorf("accounts differ between calls:\n%+v\n%+v", accounts1, accounts2)
	}
	if !reflect.DeepEqual(events1, events2) {
		t.Errorf("events differ between calls")
	}
	if !reflect.DeepEqual(api1, api2) {
		t.Errorf("requests differ between calls")
	}
	if !reflect.DeepEqual(seeded(t, now), seeded(t, now)) {
		t.Errorf("the seeded views differ")
	}
}

// The demo fills in every field the account work added to the view.
func TestScenario_ShowsEveryNewField(t *testing.T) {
	v := seeded(t, now)

	configs := demo.AccountConfigs(now)
	if len(configs) != len(v.Accounts) {
		t.Fatalf("the demo names %d purposes for %d accounts", len(configs), len(v.Accounts))
	}
	for _, a := range v.Accounts {
		if want := configs[a.Dir].Purpose; a.Purpose != want || want == "" {
			t.Errorf("account %s shows the purpose %q, want %q", a.Label, a.Purpose, want)
		}
	}

	var mismatched, ownAccount, unassigned int
	for _, s := range v.Sessions {
		switch {
		case s.Mismatch:
			mismatched++
			if s.AssignedAccount == "" || s.AssignedAccount == s.Account || s.AssignedBy == "" {
				t.Errorf("session %s is a mismatch but assigned to %q by %q while it runs on %q", s.Name, s.AssignedAccount, s.AssignedBy, s.Account)
			}
		case s.AssignedAccount == s.Account && s.AssignedAccount != "":
			ownAccount++
			if s.AssignedBy == "" {
				t.Errorf("session %s is assigned to its own account %q by no pattern", s.Name, s.AssignedAccount)
			}
		case s.AssignedAccount == "":
			unassigned++
		}
	}
	if mismatched != 1 {
		t.Errorf("the demo has %d mismatched sessions, want exactly one", mismatched)
	}
	if ownAccount == 0 {
		t.Error("no session is assigned to its own account")
	}
	if unassigned == 0 {
		t.Error("no session is left unassigned")
	}

	// The session that needs you carries the short form of what it waits on
	// and since when, which the view now reports.
	waiting := sessionInState(t, v, domain.StateNeedsYou)
	if waiting.WaitTool == "" || time.Time(waiting.WaitSince).IsZero() {
		t.Errorf("the waiting session shows tool %q since %v, want both set", waiting.WaitTool, time.Time(waiting.WaitSince))
	}

	work := accountByLabel(t, v, "Work")
	if work.ValuePerPct == nil || work.ValuePerPct.USD <= 0 || time.Time(work.ValuePerPct.Since).IsZero() {
		t.Errorf("Work shows the value per percent %+v, want a positive estimate with a start time", work.ValuePerPct)
	}

	// Calls made on credits don't count towards the estimate, so Main's needs
	// a reading from before it went on them.
	main := accountByLabel(t, v, "Main")
	if main.ValuePerPct == nil || main.ValuePerPct.USD <= 0 {
		t.Fatalf("Main shows the value per percent %+v, want a positive estimate", main.ValuePerPct)
	}
	if main.Credits == nil {
		t.Fatal("Main has no credits, so there is no credits span to count from before")
	}
	if since, onCredits := time.Time(main.ValuePerPct.Since), time.Time(main.Credits.OnCreditsSince); !since.Before(onCredits) {
		t.Errorf("Main's estimate counts from %v, want a time before it went on credits at %v", since, onCredits)
	}
}

// Loadline proposes no other account for a session, so its demo must not seem
// to: the account that a misplaced session's project belongs to has no more
// left than the one it runs on, whichever of their limits a reader compares.
func TestScenario_NoSessionHasMoreLeftOnItsProjectsAccount(t *testing.T) {
	v := seeded(t, now)

	misplaced := 0
	for _, s := range v.Sessions {
		if !s.Mismatch {
			continue
		}
		misplaced++
		runsOn := limitsUsedPct(t, accountByLabel(t, v, s.Account))
		assigned := limitsUsedPct(t, accountByLabel(t, v, s.AssignedAccount))
		if slices.Max(runsOn) >= 100 || slices.Max(assigned) >= 100 {
			t.Errorf("session %s runs on %s and its project is assigned to %s, whose limits are used to %.0f%% and %.0f%%; want neither to have reached one",
				s.Name, s.Account, s.AssignedAccount, runsOn, assigned)
		}
		if slices.Min(assigned) < slices.Max(runsOn) {
			t.Errorf("session %s runs on %s, whose limits are used to %.0f%%, and its project is assigned to %s at %.0f%%; want no more left there",
				s.Name, s.Account, runsOn, s.AssignedAccount, assigned)
		}
	}
	if misplaced == 0 {
		t.Error("every session runs on its project's account, so nothing is compared")
	}
}

// limitsUsedPct returns how much of each limit on its card the account has
// used: its windows, and its daily budget.
func limitsUsedPct(t *testing.T, a tracker.AccountView) []float64 {
	t.Helper()
	var used []float64
	for _, w := range []*tracker.WindowView{a.FiveHour, a.SevenDay} {
		if w != nil {
			used = append(used, w.UsedPct)
		}
	}
	if a.BudgetUSD > 0 {
		used = append(used, 100*a.SpendTodayUSD/a.BudgetUSD)
	}
	if len(used) == 0 {
		t.Fatalf("account %s shows no limit to compare", a.Label)
	}
	return used
}

func TestScenario_ProducesAllStates(t *testing.T) {
	v := seeded(t, now)

	states := make(map[domain.State]bool)
	for _, s := range v.Sessions {
		states[s.State] = true
	}
	for _, want := range []domain.State{
		domain.StateNeedsYou, domain.StateWorking, domain.StateCompacting, domain.StateIdle, domain.StateParked,
		domain.StateError,
	} {
		if !states[want] {
			t.Errorf("no %s session; states %v", want, states)
		}
	}
	if len(v.Sessions) != 6 {
		t.Errorf("view lists %d sessions, want 6", len(v.Sessions))
	}
}

// The page shows only what real accounts and a config can give it: each
// subscription reports the plan claude reads from its tier, and Main shows
// Ultra because its config names that plan.
func TestScenario_PlansAreReportedOrConfigured(t *testing.T) {
	accounts, _, _ := demo.Scenario(now)
	maxTier := claudecli.AuthStatus{SubscriptionType: "max", PlanTier: "max_20x"}.Account("", "", now).Plan

	reported := make(map[string]string, len(accounts))
	dirs := make(map[string]domain.ConfigDir, len(accounts))
	for _, a := range accounts {
		reported[a.Label], dirs[a.Label] = a.Plan, a.Dir
	}
	if want := map[string]string{"Main": maxTier, "Work": maxTier, "API": ""}; !maps.Equal(reported, want) {
		t.Errorf("the scenario's accounts report the plans %v, want %v", reported, want)
	}
	named := make(map[domain.ConfigDir]string)
	for dir, account := range demo.AccountConfigs(now) {
		if account.Plan != "" {
			named[dir] = account.Plan
		}
	}
	if want := map[domain.ConfigDir]string{dirs["Main"]: "Ultra"}; !maps.Equal(named, want) {
		t.Errorf("the demo's config names the plans %v, want %v", named, want)
	}
	if main := accountByLabel(t, seeded(t, now), "Main"); main.Plan != "Ultra" {
		t.Errorf("Main shows the plan %q, want Ultra", main.Plan)
	}
}

func TestScenario_MainReachedItsWeeklyLimitAndWorksOnCredits(t *testing.T) {
	main := accountByLabel(t, seeded(t, now), "Main")

	if main.Auth != domain.AuthSubscription || main.Plan != "Ultra" {
		t.Errorf("Main is %s on plan %q, want a subscription on Ultra", main.Auth, main.Plan)
	}
	if main.FiveHour != nil {
		t.Errorf("Main has a 5-hour window %+v, want none", main.FiveHour)
	}
	week := main.SevenDay
	if week == nil || week.UsedPct != 100 {
		t.Fatalf("Main's weekly window is %+v, want 100%% used", week)
	}
	if week.Projection == nil || !week.Projection.RunsOutBeforeReset || week.Projection.RatePerHour <= 0 {
		t.Errorf("Main's weekly projection is %+v, want a rising rate that ran out before the reset", week.Projection)
	}
	credits := main.Credits
	if credits == nil || !credits.Active || credits.Source != domain.CreditSourceEstimate || credits.BalanceUSD != 20 {
		t.Fatalf("Main's credits are %+v, want an estimate of a $20 balance it is spending now", credits)
	}
	if since := time.Time(credits.OnCreditsSince); !since.Equal(now.Add(-18 * time.Minute)) {
		t.Errorf("Main has been on credits since %v, want since its weekly window filled 18 minutes ago", since)
	}
	// About $6.20 of calls since.
	if credits.SpentUSD < 6 || credits.SpentUSD > 6.5 || credits.RemainingUSD != credits.BalanceUSD-credits.SpentUSD {
		t.Errorf("Main has spent $%v and has $%v left, want about $6.20 of $20 spent", credits.SpentUSD, credits.RemainingUSD)
	}
	for _, a := range []string{"Work", "API"} {
		if c := accountByLabel(t, seeded(t, now), a).Credits; c != nil {
			t.Errorf("%s has credits %+v, want none", a, c)
		}
	}
}

// Just after midnight the scenario dates the calls of the hours before at the
// start of the day, and must not count them as spent on credits.
func TestScenario_CreditsStayCoherentJustAfterMidnight(t *testing.T) {
	tokyo := time.FixedZone("Tokyo", 9*3600)
	at := time.Date(2026, 11, 22, 0, 5, 0, 0, tokyo)

	credits := accountByLabel(t, seeded(t, at), "Main").Credits

	if credits == nil || !credits.Active || credits.SpentUSD <= 0 || credits.SpentUSD > 6.5 {
		t.Errorf("Main's credits at %v are %+v, want on credits with no more than the last minutes' calls spent", at, credits)
	}
}

func TestScenario_WorkShowsBothWindowsOnPace(t *testing.T) {
	work := accountByLabel(t, seeded(t, now), "Work")

	if work.Auth != domain.AuthSubscription {
		t.Errorf("Work is %s, want a subscription", work.Auth)
	}
	if work.SevenDay == nil || work.SevenDay.UsedPct != 48 {
		t.Errorf("Work's weekly window is %+v, want 48%% used", work.SevenDay)
	}
	if work.FiveHour == nil {
		t.Fatal("Work has no 5-hour window")
	}
	for name, w := range map[string]*tracker.WindowView{"weekly": work.SevenDay, "5-hour": work.FiveHour} {
		if w == nil || w.Projection == nil || w.Projection.RunsOutBeforeReset {
			t.Errorf("Work's %s window is %+v, want a projection that stays under the limit", name, w)
		}
	}
}

// The page colors a pace by band, and the demo shows a window in each,
// whenever in the hour, and whatever the day, it starts.
func TestScenario_ShowsAPaceInEachBand(t *testing.T) {
	tokyo := time.FixedZone("Tokyo", 9*3600)
	for _, at := range []time.Time{now, now.Add(9 * time.Minute), now.Add(59 * time.Minute), time.Date(2026, 11, 22, 0, 5, 0, 0, tokyo)} {
		bands := make(map[string][]float64)
		for _, a := range seeded(t, at).Accounts {
			for _, w := range []*tracker.WindowView{a.FiveHour, a.SevenDay} {
				if w == nil || w.Pace == nil {
					continue
				}
				switch pace := shownPace(*w.Pace); {
				case pace < 0.9:
					bands["below 0.9"] = append(bands["below 0.9"], pace)
				case pace <= 1.2:
					bands["0.9 to 1.2"] = append(bands["0.9 to 1.2"], pace)
				default:
					bands["above 1.2"] = append(bands["above 1.2"], pace)
				}
			}
		}
		for _, band := range []string{"below 0.9", "0.9 to 1.2", "above 1.2"} {
			if len(bands[band]) == 0 {
				t.Errorf("at %v no window shows a pace %s; the shown paces are %v", at, band, bands)
			}
		}
	}
}

// shownPace is a pace as the page shows it, and so colors it: to tenths below
// 10, else to a whole number.
func shownPace(pace float64) float64 {
	if tenths := math.Round(pace*10) / 10; tenths < 10 {
		return tenths
	}
	return math.Round(pace)
}

func TestScenario_APIAccountSpendsAcrossDays(t *testing.T) {
	api := accountByLabel(t, seeded(t, now), "API")

	if api.Auth != domain.AuthAPIKey {
		t.Errorf("API is %s, want an API key", api.Auth)
	}
	if api.BudgetUSD <= 0 {
		t.Errorf("API has no daily budget")
	}
	if !(0 < api.SpendTodayUSD && api.SpendTodayUSD < api.SpendWeekUSD && api.SpendWeekUSD < api.SpendMonthUSD) {
		t.Errorf("API spend today %v, week %v, month %v; want each period to add to the one before",
			api.SpendTodayUSD, api.SpendWeekUSD, api.SpendMonthUSD)
	}
	if api.SpendTodayUSD >= api.BudgetUSD {
		t.Errorf("API spent %v of its %v budget today; want it under budget", api.SpendTodayUSD, api.BudgetUSD)
	}
}

func TestScenario_SessionsShowWhatThePageDraws(t *testing.T) {
	v := seeded(t, now)

	waiting := sessionInState(t, v, domain.StateNeedsYou)
	if waiting.WaitReason != "permission prompt" {
		t.Errorf("the waiting session waits for %q, want a permission prompt", waiting.WaitReason)
	}
	if waiting.WaitTool != "Edit" || waiting.WaitTarget != "…/copper-lantern/README.md" {
		t.Errorf("the waiting session waits on %q for %q, want Edit for a short target", waiting.WaitTool, waiting.WaitTarget)
	}
	if wait := now.Sub(waiting.StateAt); wait <= alertConfig.NeedsYouAfter {
		t.Errorf("the waiting session has waited %v, want longer than the %v alert threshold", wait, alertConfig.NeedsYouAfter)
	}
	working := sessionInState(t, v, domain.StateWorking)
	if working.Subagents != 2 {
		t.Errorf("the working session runs %d subagents, want 2", working.Subagents)
	}
	if working.Share <= 0 || working.Share >= 1 {
		t.Errorf("the working session's share is %v, want part of its account's spend", working.Share)
	}
	if parked := sessionInState(t, v, domain.StateParked); parked.Kind != domain.KindBackground {
		t.Errorf("the parked session is %s, want background", parked.Kind)
	}
	failed := sessionInState(t, v, domain.StateError)
	if failed.Kind != domain.KindBackground || !failed.Exited {
		t.Errorf("the failed session is %s, exited %v; want a background session without a process", failed.Kind, failed.Exited)
	}
	if ago := now.Sub(failed.StateAt); ago != 90*time.Minute {
		t.Errorf("the failed session failed %v ago, want 1h30m0s, past the hour it needs you", ago)
	}

	for _, s := range v.Sessions {
		if s.Name == "" || s.Model == "" || s.ContextLeft <= 0 || s.CostUSD <= 0 || len(s.Models) == 0 {
			t.Errorf("session %s lacks a figure the row shows: %+v", s.ID, s)
		}
		if len(s.Timeline) < 2 {
			t.Errorf("session %s has %d state changes, want a few", s.Name, len(s.Timeline))
		}
		if !strings.Contains(s.Project, "/example/projects/") {
			t.Errorf("session %s is in %q, want a made-up project", s.Name, s.Project)
		}
		if !filepath.IsAbs(s.Project) {
			t.Errorf("session %s is in %q, which is no full path on %s, so no assignment can match it", s.Name, s.Project, runtime.GOOS)
		}
	}
	for _, a := range v.Accounts {
		if a.Email != "" && !strings.HasSuffix(a.Email, "@example.com") {
			t.Errorf("account %s has the address %q, want a made-up one", a.Label, a.Email)
		}
	}
}

// The demo raises the alerts that notify which its story holds: a session
// waiting on you, and Main on its credits. Main has used its week up, which
// its credits and weekly alerts say, so no alert says it is on pace to; Work
// stays under its limits.
func TestScenario_RaisesTheAlertsThatNotify(t *testing.T) {
	v := seeded(t, now)

	kinds := make(map[domain.AlertKind]bool)
	for _, a := range v.Alerts {
		kinds[a.Kind] = true
	}
	for _, want := range []domain.AlertKind{domain.AlertNeedsYou, domain.AlertCreditsActive, domain.AlertWeeklyThreshold} {
		if !kinds[want] {
			t.Errorf("no %s alert in %+v", want, v.Alerts)
		}
	}
	if kinds[domain.AlertRunsOut] {
		t.Errorf("a %s alert in %+v, want none: Main has already run out", domain.AlertRunsOut, v.Alerts)
	}
}

func TestScenario_ModelsDifferBetweenTodayAndTheWeek(t *testing.T) {
	// Just after midnight in Tokyo, most of the scenario's recent hours fall
	// on the day before; today must still have its own usage.
	tokyo := time.FixedZone("Tokyo", 9*3600)
	for _, at := range []time.Time{now, time.Date(2026, 11, 22, 0, 5, 0, 0, tokyo)} {
		v := seeded(t, at)

		want := []string{"claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5"}
		if got := modelNames(v.Models); !slices.Equal(got, want) {
			t.Errorf("at %v today's models are %v, want %v", at, got, want)
		}
		if got := modelNames(v.ModelsWeek); !slices.Equal(got, want) {
			t.Errorf("at %v the week's models are %v, want %v", at, got, want)
		}
		if reflect.DeepEqual(v.Models, v.ModelsWeek) {
			t.Errorf("at %v today's usage is the week's; want earlier days too", at)
		}
	}
}

// The prices are the list prices of a million tokens. Haiku's go up for a
// prompt of over 100,000 tokens; the others' prompts end where Claude Code
// compacts.
func TestScenario_CallsCostWhatTheirTokensDo(t *testing.T) {
	type price struct {
		input, output, cacheRead, cacheWrite float64
		maxPrompt                            int64
	}
	prices := map[string]price{
		"claude-opus-5-5":   {4, 20, 0.20, 5, 400_000},
		"claude-sonnet-5-5": {2, 10, 0.10, 2.50, 400_000},
		"claude-haiku-5-5":  {0.10, 0.50, 0.01, 0.125, 100_000},
	}
	_, _, calls := demo.Scenario(now)

	for _, call := range calls {
		p, ok := prices[call.Model]
		if !ok {
			t.Fatalf("a call to %q, which has no price here", call.Model)
		}
		cost := (float64(call.Input)*p.input + float64(call.Output)*p.output +
			float64(call.CacheRead)*p.cacheRead + float64(call.CacheWrite)*p.cacheWrite) / 1e6
		if math.Abs(cost-call.CostUSD) > 0.0001 {
			t.Errorf("a call to %s costs $%.4f, and its tokens $%.4f", call.Model, call.CostUSD, cost)
		}
		if prompt := call.Input + call.CacheRead + call.CacheWrite; prompt > p.maxPrompt {
			t.Errorf("a call to %s has a prompt of %d tokens; want at most %d", call.Model, prompt, p.maxPrompt)
		}
	}
}

// statusline.md: the hit ratio is the cache reads' share of all input tokens.
func TestScenario_CallsReadFromTheCacheWhatTheirSessionShows(t *testing.T) {
	_, events, calls := demo.Scenario(now)
	shown := make(map[domain.SessionID]domain.Metrics)
	for _, e := range events {
		if st, ok := e.(domain.Status); ok {
			shown[st.Session] = st.Metrics
		}
	}
	type tokens struct{ read, input int64 }
	sent := make(map[domain.SessionID]tokens)
	for _, call := range calls {
		prompt := call.Input + call.CacheRead + call.CacheWrite
		if used := shown[call.Session].ContextUsed; prompt > used {
			t.Errorf("a call to %s has a prompt of %d tokens, in a session whose context holds %d", call.Model, prompt, used)
		}
		sum := sent[call.Session]
		sent[call.Session] = tokens{sum.read + call.CacheRead, sum.input + prompt}
	}
	if len(sent) != len(shown) {
		t.Errorf("%d sessions made calls and %d show a hit ratio, want the same", len(sent), len(shown))
	}
	for id, sum := range sent {
		if got, want := float64(sum.read)/float64(sum.input), shown[id].CacheHitRatio; math.Abs(got-want) > 0.001 {
			t.Errorf("the calls of %s read %.1f%% of their prompts from the cache, and it shows %.1f%%", id, 100*got, 100*want)
		}
	}
}

// Claude Code names a model by its ID in model calls and by its display name
// in the status line, and the scenario must look the same.
func TestScenario_NamesModelsAsClaudeCodeDoes(t *testing.T) {
	_, events, api := demo.Scenario(now)

	for _, r := range api {
		if !strings.HasPrefix(r.Model, "claude-") {
			t.Fatalf("a model call names its model %q, want an ID", r.Model)
		}
	}
	lines := 0
	for _, e := range events {
		st, ok := e.(domain.Status)
		if !ok {
			continue
		}
		lines++
		if !strings.HasPrefix(st.Metrics.ModelID, "claude-") || strings.HasPrefix(st.Metrics.Model, "claude-") || st.Metrics.Model == "" {
			t.Fatalf("a status line names its model %q with ID %q, want a display name and an ID", st.Metrics.Model, st.Metrics.ModelID)
		}
	}
	if lines == 0 {
		t.Fatal("the scenario has no status lines")
	}
	for _, s := range seeded(t, now).Sessions {
		if strings.HasPrefix(s.Model, "claude-") {
			t.Errorf("session %s shows the model %q, want its display name", s.Name, s.Model)
		}
	}
}
