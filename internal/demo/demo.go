// Package demo is the made-up machine that `loadline serve --demo` shows:
// three accounts and six sessions that between them cover every state,
// limit, projection, use of credits and alert the dashboard draws. The
// scenario is made of the observations the real feeds produce, in their
// shape: hooks, polls, status lines that name a model by display name and
// ID, and model calls that name it by ID. The real tracker turns them into
// the view. Every name, address and path in it is invented.
package demo

import (
	"cmp"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/projectmap"
)

const (
	dirMain domain.ConfigDir = home + "/.claude"
	dirWork domain.ConfigDir = home + "/.claude-work"
	dirAPI  domain.ConfigDir = home + "/.claude-api"

	// A model with a 1M context window, which Claude Code compacts at 400K.
	contextSize       = 1_000_000
	autoCompactWindow = 400_000

	projects = home + "/projects/"
)

// model is a Claude model as Claude Code names it: by ID in a model call, and
// by display name, as well as ID, in a status line.
type model struct {
	id, name string
	// The list prices of a million tokens.
	inputUSD, outputUSD, cacheReadUSD, cacheWriteUSD float64
}

var (
	opus   = model{id: "claude-opus-5-5", name: "Opus 5.5", inputUSD: 4, outputUSD: 20, cacheReadUSD: 0.20, cacheWriteUSD: 5}
	sonnet = model{id: "claude-sonnet-5-5", name: "Sonnet 5.5", inputUSD: 2, outputUSD: 10, cacheReadUSD: 0.10, cacheWriteUSD: 2.50}
	haiku  = model{id: "claude-haiku-5-5", name: "Haiku 5.5", inputUSD: 0.10, outputUSD: 0.50, cacheReadUSD: 0.01, cacheWriteUSD: 0.125}
)

// AccountConfigs returns what the scenario's config says of its accounts as of
// now. Main reports the Max 20x tier, and its owner calls it Ultra.
func AccountConfigs(now time.Time) map[domain.ConfigDir]domain.AccountConfig {
	return map[domain.ConfigDir]domain.AccountConfig{
		dirMain: {
			Purpose: "Personal projects",
			Plan:    "Ultra",
			Credits: []domain.CreditGrant{{USD: 20, AddedAt: now.AddDate(0, 0, -2)}},
		},
		dirWork: {Purpose: "Client work"},
		dirAPI:  {Purpose: "Batch jobs", BudgetUSD: 25},
	}
}

// Projects returns the folder-to-account assignments the scenario's config
// makes: the two client projects belong to Work.
func Projects() []projectmap.Entry {
	return []projectmap.Entry{
		projectEntry("quiet-ledger", dirWork),
		projectEntry("tidewater", dirWork),
	}
}

func projectEntry(folder string, dir domain.ConfigDir) projectmap.Entry {
	path := projects + folder
	return projectmap.Entry{Path: path, Pattern: path, Account: dir}
}

// Scenario returns the scenario's accounts, session events and model calls as
// of now, each list in time order. It is deterministic: the same now gives the
// same scenario. Seed a tracker with SetAccount for each account, then Apply
// each event, then RecordAPI each call. AccountConfigs holds what the
// scenario's config says of these accounts.
//
// Main is the subscription its config calls Ultra; it reached its weekly
// limit 18 minutes ago, well before the week resets, and has worked on its
// usage credits since: about $6.20 of its $20. Work is a subscription with a
// 5-hour window as well, both on course to stay under their limits; API is
// billed per token, under its daily budget with spend spread over the past
// fortnight. Between them, the windows show a pace in each of the bands the
// page colors.
//
// The sessions are one waiting on a permission prompt, one working with two
// subagents, one compacting, one idle and two background sessions whose
// processes have gone: one parked, and one that failed too long ago to need
// the user still. One runs on another account than its project's: neither of
// the two is at a limit, and its project's account has no more left, so that
// the demo doesn't seem to advise a change of account.
func Scenario(now time.Time) (accounts []domain.Account, events []domain.Event, api []domain.APIRequest) {
	s := script{now: now, midnight: startOfDay(now)}
	s.copperLantern()
	s.harborAPI()
	s.tidewater()
	s.quietLedger()
	s.dependencyAudit()
	s.releaseNotes()
	return s.accounts(), s.sortedEvents(), s.sortedCalls()
}

func startOfDay(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, t.Location())
}

// script collects the scenario as it is written, each moment given as how
// long before now it happened.
type script struct {
	now, midnight time.Time
	events        []timedEvent
	calls         []domain.APIRequest
}

type timedEvent struct {
	at    time.Time
	event domain.Event
}

// session is what the scenario says about one session beyond its events.
type session struct {
	id    domain.SessionID
	dir   domain.ConfigDir
	pid   int
	name  string
	email string

	model                    model
	effort                   string
	contextUsed              int64
	linesAdded, linesRemoved int64
	cacheHitRatio            float64
}

func (s *script) ago(d time.Duration) time.Time { return s.now.Add(-d) }

// today is d before now, or the start of today when that is earlier, so that
// the calls of the last hours stay on today however early in the day now is.
func (s *script) today(d time.Duration) time.Time {
	if at := s.ago(d); at.After(s.midnight) {
		return at
	}
	return s.midnight
}

// afterMidnight is d before now, or just after the start of today when that
// is earlier: after every call that today dates at the start of the day.
func (s *script) afterMidnight(d time.Duration) time.Time {
	if at := s.ago(d); at.After(s.midnight) {
		return at
	}
	return s.midnight.Add(time.Nanosecond)
}

func (s *script) add(at time.Time, e domain.Event) {
	s.events = append(s.events, timedEvent{at: at, event: e})
}

func (s *script) hook(x session, d time.Duration, h domain.Hook) {
	h.At, h.Dir, h.Session, h.PID = s.ago(d), x.dir, x.id, x.pid
	s.add(h.At, h)
}

func (s *script) start(x session, d time.Duration) {
	s.hook(x, d, domain.Hook{Name: "SessionStart", Source: "startup"})
}

func (s *script) prompt(x session, d time.Duration) {
	s.hook(x, d, domain.Hook{Name: "UserPromptSubmit"})
}

func (s *script) stop(x session, d time.Duration) {
	s.hook(x, d, domain.Hook{Name: "Stop"})
}

// status adds a status line for x at d before now that reports no rate
// limits. Every line carries the session's final figures: only the newest
// line counts.
func (s *script) status(x session, d time.Duration, costUSD float64) {
	s.statusLine(x, d, costUSD, 0, nil)
}

// statusLine adds the status line status describes, reporting the account's
// rate limits when limits is not nil, and the session's API time as apiMS. A
// line whose API time has grown gives its reading a known age, and only a
// reading of known age begins a value-per-percent estimate (see
// tracker.ValueBase).
func (s *script) statusLine(x session, d time.Duration, costUSD float64, apiMS int64, limits *domain.Limits) {
	st := domain.Status{
		At:         s.ago(d),
		Dir:        x.dir,
		Session:    x.id,
		Name:       x.name,
		ProjectDir: projects + x.name,
		Metrics: domain.Metrics{
			Model:         x.model.name,
			ModelID:       x.model.id,
			Effort:        x.effort,
			ContextPct:    100 * float64(x.contextUsed) / autoCompactWindow,
			ContextSize:   contextSize,
			ContextUsed:   x.contextUsed,
			CostUSD:       costUSD,
			LinesAdded:    x.linesAdded,
			LinesRemoved:  x.linesRemoved,
			CacheHitRatio: x.cacheHitRatio,
		},
		APIDurationMS: apiMS,
	}
	if limits != nil {
		st.Limits = *limits
		st.Limits.ObservedAt = st.At
	}
	s.add(st.At, st)
}

// promptShare is how much of a call's cost its prompt makes up at most.
const promptShare = 0.4

// variation spreads the cost of a run of calls around its typical cost.
var variation = []float64{0.85, 1.1, 0.95, 1.2, 0.9}

// callsAt adds a call from x to m at each of times, of typical cost costUSD,
// and returns what they cost together. As much of each prompt comes from the
// cache as x shows, and none is longer than its context.
func (s *script) callsAt(x session, m model, costUSD float64, times []time.Time) float64 {
	read, write := x.cacheHitRatio, 0.9*(1-x.cacheHitRatio)
	input := 1 - read - write
	promptUSD := (input*m.inputUSD + read*m.cacheReadUSD + write*m.cacheWriteUSD) / 1e6
	var total float64
	for i, at := range times {
		cost := costUSD * variation[i%len(variation)]
		prompt := min(float64(x.contextUsed), cost*promptShare/promptUSD)
		s.calls = append(s.calls, domain.APIRequest{
			At:         at,
			Session:    x.id,
			Email:      x.email,
			Model:      m.id,
			Input:      int64(prompt * input),
			Output:     int64((cost - prompt*promptUSD) / m.outputUSD * 1e6),
			CacheRead:  int64(prompt * read),
			CacheWrite: int64(prompt * write),
			CostUSD:    cost,
		})
		total += cost
	}
	return total
}

// callsToday adds calls from x to m every interval between from and to
// before now.
func (s *script) callsToday(x session, m model, costUSD float64, from, to, every time.Duration) float64 {
	var times []time.Time
	for d := from; d >= to; d -= every {
		times = append(times, s.today(d))
	}
	return s.callsAt(x, m, costUSD, times)
}

// callsOnDay adds count calls from x to m, every interval from the given
// time of day, days before today.
func (s *script) callsOnDay(x session, m model, costUSD float64, days int, from, every time.Duration, count int) float64 {
	start := s.midnight.AddDate(0, 0, -days).Add(from)
	times := make([]time.Time, count)
	for i := range times {
		times[i] = start.Add(time.Duration(i) * every)
	}
	return s.callsAt(x, m, costUSD, times)
}

func (s *script) accounts() []domain.Account {
	probed := s.ago(time.Hour)
	return []domain.Account{
		{Dir: dirMain, Label: "Main", Email: "dev@example.com", Plan: "Max 20x", Auth: domain.AuthSubscription, ProbedAt: probed},
		{Dir: dirWork, Label: "Work", Email: "dev.work@example.com", Plan: "Max 20x", Auth: domain.AuthSubscription, ProbedAt: probed},
		{Dir: dirAPI, Label: "API", Auth: domain.AuthAPIKey, ProbedAt: probed},
	}
}

// copperLantern has waited on a permission prompt for over a minute, after
// an earlier one was approved.
func (s *script) copperLantern() {
	x := session{
		id: "6d1f0c2a-41b7-4e5d-9a83-2f7c1e0b9d41", dir: dirMain, pid: 18244, name: "copper-lantern", email: "dev@example.com",
		model: opus, effort: "xhigh", contextUsed: 124_000, linesAdded: 148, linesRemoved: 37, cacheHitRatio: 0.94,
	}
	cost := s.callsToday(x, opus, 0.62, 44*time.Minute, 2*time.Minute, 3*time.Minute)

	s.start(x, 46*time.Minute)
	s.status(x, 46*time.Minute-5*time.Second, cost)
	s.prompt(x, 45*time.Minute)
	s.hook(x, 21*time.Minute, domain.Hook{Name: "PermissionRequest", ToolName: "Bash"})
	s.hook(x, 20*time.Minute, domain.Hook{Name: "PostToolUse", ToolName: "Bash"})
	s.status(x, 80*time.Second, cost)
	s.hook(x, 72*time.Second, domain.Hook{Name: "PermissionRequest", ToolName: "Edit", ToolTarget: "…/copper-lantern/README.md"})
}

// harborAPI is working with two subagents, and its status lines carry Main's
// weekly usage as it climbed to its limit over the last hour and a half. The
// account's value per percent is estimated from that climb, which its plan
// covered.
func (s *script) harborAPI() {
	x := session{
		id: "a3e94b70-0c5d-4f18-b6a2-8d0e7f3c5b12", dir: dirMain, pid: 20412, name: "harbor-api", email: "dev@example.com",
		model: opus, effort: "high", contextUsed: 248_000, linesAdded: 512, linesRemoved: 96, cacheHitRatio: 0.91,
	}
	cost := s.callsToday(x, opus, 0.50, 109*time.Minute, time.Minute, 4*time.Minute) +
		s.callsToday(x, haiku, 0.004, 7*time.Minute, time.Minute, time.Minute)

	s.start(x, 112*time.Minute)
	s.status(x, 112*time.Minute-5*time.Second, cost)
	s.prompt(x, 110*time.Minute)
	resetsAt := s.now.Add(50 * time.Hour).Truncate(time.Hour)
	for i, sample := range []struct {
		at   time.Time
		used float64
	}{
		{s.ago(100 * time.Minute), 92},
		{s.ago(80 * time.Minute), 94.5},
		{s.ago(60 * time.Minute), 97},
		{s.ago(40 * time.Minute), 99},
		// Every call since the window filled was paid for with credits,
		// and none of those dated at the start of the day were.
		{s.afterMidnight(18 * time.Minute), 100},
		{s.afterMidnight(2 * time.Minute), 100},
	} {
		apiMS := int64(i+1) * time.Second.Milliseconds()
		s.statusLine(x, s.now.Sub(sample.at), cost, apiMS, &domain.Limits{SevenDay: &domain.Window{UsedPct: sample.used, ResetsAt: resetsAt}})
	}
	s.stop(x, 41*time.Minute)
	s.prompt(x, 39*time.Minute)
	s.hook(x, 7*time.Minute, domain.Hook{Name: "SubagentStart", AgentID: "agent-explore-1"})
	s.hook(x, 5*time.Minute, domain.Hook{Name: "SubagentStart", AgentID: "agent-review-2"})
}

// tidewater is compacting a nearly full context, and its status lines carry
// both of Work's windows. The 5-hour window has burned at about the pace that
// would use it up by its reset, which the page shows as about ×1.0, though
// its last hour heads for some 77%. Work's weekly window resets within hours,
// so the few points it rose this session are a climb steep enough to estimate
// a value per percent from without the projection reaching the limit.
func (s *script) tidewater() {
	x := session{
		id: "c7b2d915-6e3a-4a0f-8c47-1b9e5d2f6a83", dir: dirWork, pid: 9120, name: "tidewater", email: "dev.work@example.com",
		model: sonnet, effort: "medium", contextUsed: 348_000, linesAdded: 233, linesRemoved: 180, cacheHitRatio: 0.88,
	}
	cost := s.callsToday(x, sonnet, 0.16, 69*time.Minute, time.Minute, 5*time.Minute)

	s.start(x, 71*time.Minute)
	s.status(x, 71*time.Minute-5*time.Second, cost)
	s.prompt(x, 70*time.Minute)
	weekResets := s.now.Add(5 * time.Hour).Truncate(time.Hour)
	fiveHourResets := s.now.Add(130 * time.Minute).Truncate(10 * time.Minute)
	for i, sample := range []struct {
		ago            time.Duration
		week, fiveHour float64
	}{
		{65 * time.Minute, 42, 52},
		{50 * time.Minute, 43.5, 54},
		{35 * time.Minute, 45, 56},
		{20 * time.Minute, 46.5, 58},
		{5 * time.Minute, 48, 60},
	} {
		apiMS := int64(i+1) * time.Second.Milliseconds()
		s.statusLine(x, sample.ago, cost, apiMS, &domain.Limits{
			SevenDay: &domain.Window{UsedPct: sample.week, ResetsAt: weekResets},
			FiveHour: &domain.Window{UsedPct: sample.fiveHour, ResetsAt: fiveHourResets},
		})
	}
	s.stop(x, 30*time.Minute)
	s.prompt(x, 28*time.Minute)
	s.hook(x, 40*time.Second, domain.Hook{Name: "PreCompact"})
}

// quietLedger finished its turn a few minutes ago. Somebody started it on API
// by mistake: its project is Work's.
func (s *script) quietLedger() {
	x := session{
		id: "e0f5a8c3-9b21-4d76-a5e8-3c4b7f1d2e94", dir: dirAPI, pid: 15532, name: "quiet-ledger",
		model: sonnet, contextUsed: 32_000, linesAdded: 12, linesRemoved: 2, cacheHitRatio: 0.97,
	}
	cost := s.callsToday(x, sonnet, 0.09, 29*time.Minute, 5*time.Minute, 4*time.Minute) +
		s.callsToday(x, haiku, 0.003, 28*time.Minute, 20*time.Minute, 4*time.Minute)

	s.start(x, 31*time.Minute)
	s.status(x, 31*time.Minute-5*time.Second, cost)
	s.prompt(x, 30*time.Minute)
	s.status(x, 4*time.Minute+10*time.Second, cost)
	s.stop(x, 4*time.Minute)
}

// dependencyAudit is a background session that runs in the small hours on
// most days, billed to the API key; today's run finished twenty minutes ago.
func (s *script) dependencyAudit() {
	x := session{
		id: "f19c3e6b-2a84-4b0d-97f5-6e8a1c3d5b27", dir: dirAPI, pid: 7311, name: "dependency-audit",
		model: haiku, contextUsed: 44_000, linesAdded: 64, linesRemoved: 58, cacheHitRatio: 0.83,
	}
	var cost float64
	for _, days := range []int{12, 9, 6, 5, 3, 2, 1} {
		cost += s.callsOnDay(x, haiku, 0.005, days, 2*time.Hour, 2*time.Minute, 20) +
			s.callsOnDay(x, sonnet, 0.62, days, 2*time.Hour+time.Minute, 4*time.Minute, 10)
	}
	cost += s.callsToday(x, haiku, 0.005, 51*time.Minute, 22*time.Minute, time.Minute) +
		s.callsToday(x, sonnet, 0.62, 51*time.Minute, 22*time.Minute, 3*time.Minute)

	startedAt := s.midnight.AddDate(0, 0, -12).Add(2 * time.Hour)
	poll := domain.Poll{
		Dir: x.dir, Session: x.id, Kind: domain.KindBackground, Name: x.name, Cwd: projects + x.name, StartedAt: startedAt,
	}
	working, parked := poll, poll
	working.At, working.PID, working.Status, working.BgState = s.ago(52*time.Minute), x.pid, "busy", "working"
	parked.At, parked.BgState = s.ago(21*time.Minute), "done"
	s.add(working.At, working)
	s.status(x, 50*time.Minute, cost)
	s.add(parked.At, parked)
}

// releaseNotes is a background session that failed an hour and a half ago,
// after half an hour's work, and whose process went with it.
func (s *script) releaseNotes() {
	x := session{
		id: "2b8e6d47-5f3c-4c19-8a70-9d4e1b6f3a58", dir: dirAPI, pid: 6204, name: "release-notes",
		model: sonnet, contextUsed: 76_000, linesAdded: 27, linesRemoved: 4, cacheHitRatio: 0.86,
	}
	cost := s.callsToday(x, sonnet, 0.12, 118*time.Minute, 92*time.Minute, 4*time.Minute)

	poll := domain.Poll{
		Dir: x.dir, Session: x.id, Kind: domain.KindBackground, Name: x.name, Cwd: projects + x.name, StartedAt: s.ago(2 * time.Hour),
	}
	working, failed := poll, poll
	working.At, working.PID, working.Status, working.BgState = s.ago(119*time.Minute), x.pid, "busy", "working"
	failed.At, failed.BgState = s.ago(90*time.Minute), "failed"
	s.add(working.At, working)
	s.status(x, 91*time.Minute, cost)
	s.add(failed.At, failed)
}

// sortedEvents returns the events oldest first; those at the same moment
// keep the order they were written in.
func (s *script) sortedEvents() []domain.Event {
	slices.SortStableFunc(s.events, func(a, b timedEvent) int { return a.at.Compare(b.at) })
	events := make([]domain.Event, len(s.events))
	for i, e := range s.events {
		events[i] = e.event
	}
	return events
}

// sortedCalls returns the model calls oldest first, then by session.
func (s *script) sortedCalls() []domain.APIRequest {
	slices.SortStableFunc(s.calls, func(a, b domain.APIRequest) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Session, b.Session))
	})
	return s.calls
}
