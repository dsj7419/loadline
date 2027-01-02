package store_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

const (
	dirA domain.ConfigDir = "/home/dev/.claude"
	dirB domain.ConfigDir = "/home/dev/.claude-b"

	s1 domain.SessionID = "s1"
	s2 domain.SessionID = "s2"
	s3 domain.SessionID = "s3"
	s4 domain.SessionID = "s4"
	s5 domain.SessionID = "s5"

	opus   = "claude-opus-5-5"
	sonnet = "claude-sonnet-5-5"
)

// t0 is a whole minute, so that at(0) through at(59) share one.
var t0 = time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)

// at is sec seconds after t0.
func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

// openStore opens a new database in a temporary directory and closes it when
// the test ends.
func openStore(t *testing.T) (*store.SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loadline.db")
	return reopen(t, path), path
}

// reopen opens the database at path and closes it when the test ends.
func reopen(t *testing.T, path string) *store.SQLite {
	t.Helper()
	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, s *store.SQLite, since time.Time) tracker.Restored {
	t.Helper()
	restored, skipped, err := s.Load(t.Context(), since)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if skipped != (store.Skipped{}) {
		t.Fatalf("Load skipped %+v, want none", skipped)
	}
	return restored
}

// rawDB opens the database at path without the store, to look at or tamper
// with what is on disk.
func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&v); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	return v
}

// fullAccount is an account with every field set.
func fullAccount(dir domain.ConfigDir) domain.Account {
	return domain.Account{
		Dir: dir, Label: "Main", Email: "dev@example.com", Plan: "max", Org: "Example Org",
		Auth: domain.AuthSubscription,
		Limits: domain.Limits{
			FiveHour:   &domain.Window{UsedPct: 12.5, ResetsAt: at(3 * 3600)},
			SevenDay:   &domain.Window{UsedPct: 61.25, ResetsAt: at(4 * 86400)},
			ObservedAt: at(-30),
		},
		FreshAs:    domain.WindowTimes{FiveHour: at(-32), SevenDay: at(-90)},
		AheadSince: domain.WindowTimes{FiveHour: at(-300), SevenDay: at(-1200)},
		Spend: domain.SpendReport{
			SpendLimit: domain.SpendLimit{UsedUSD: 41.5, LimitUSD: 50, ResetsAt: at(2 * 86400)},
			At:         at(-45),
			LowSince:   at(-300),
		},
		ProbedAt: at(-600),
	}
}

// notKept are the fields of a session that the history leaves out: its name
// (see upsertSessionSQL), its last activity and its exit, which the tracker
// works out from the others, and what it waits on, which stays unknown until it
// asks again.
var notKept = []string{"Session.Name", "Session.LastActivityAt", "Session.Exited", "Session.Wait"}

// fullSession is a session with every exported field set but those notKept
// names, and subagent IDs of each kind.
func fullSession(id domain.SessionID) domain.Session {
	s := domain.Session{
		ID: id, Dir: dirA, Kind: domain.KindBackground, PID: 4242,
		ProjectDir: "/work/copper-lantern",
		State:      domain.StateNeedsYou, WaitReason: "permission prompt", EndReason: "resume",
		StateAt: at(-60), StartedAt: at(-7200), LastSeenAt: at(-5), LastStatusAt: at(-10), EndedAt: at(-3600),
		Lost: true, Subagents: 3,
		Metrics: domain.Metrics{
			Model: "Opus 5.5", ModelID: opus, Effort: "xhigh",
			ContextPct: 31.5, ContextSize: 1_000_000, ContextUsed: 315_000, CostUSD: 4.125,
			LinesAdded: 120, LinesRemoved: 7, CacheHitRatio: 0.875,
		},
	}
	return s.WithSubagentIDs(domain.SubagentIDs{
		Running: []domain.SeenSubagent{{ID: "agent-1", At: at(-50)}, {ID: "agent-2", At: at(-40).Add(time.Nanosecond)}},
		Stopped: []domain.SeenSubagent{{ID: "agent-9", At: at(-45)}},
		Carried: []domain.SeenSubagent{{ID: "agent-5", At: at(-55)}},
	})
}

// assertEveryFieldSet fails the test when a field of v, or of a struct
// field of v, is its zero value, so that a field added to the domain later
// cannot slip past the round trip unstored. The fields that except names are
// known not to be stored.
func assertEveryFieldSet(t *testing.T, v any, except ...string) {
	t.Helper()
	var walk func(rv reflect.Value, path string)
	walk = func(rv reflect.Value, path string) {
		if rv.Kind() == reflect.Pointer {
			rv = rv.Elem()
		}
		for i := range rv.NumField() {
			field, value := rv.Type().Field(i), rv.Field(i)
			if !field.IsExported() {
				continue
			}
			name := path + "." + field.Name
			if slices.Contains(except, name) {
				continue
			}
			if value.IsZero() {
				t.Fatalf("the fixture leaves %s unset", name)
			}
			if inner := reflect.Indirect(value); inner.Kind() == reflect.Struct && inner.Type() != reflect.TypeFor[time.Time]() {
				walk(value, name)
			}
		}
	}
	walk(reflect.ValueOf(v), reflect.TypeOf(v).Name())
}

// A history written by 0.1.1 has the IDs without their times. A stop ends such a
// subagent and a start counts for one that stopped, whenever they were.
func TestSQLite_ReadsSubagentIDsWithoutTimes(t *testing.T) {
	s, path := openStore(t)
	must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateWorking, -100)))
	execDB(t, rawDB(t, path), `UPDATE sessions SET subagents = 1, subagent_ids = '{"running":["agent-1"],"stopped":["agent-9"]}' WHERE id = 's1'`)

	got := load(t, s, at(-3600)).Sessions

	want := domain.SubagentIDs{Running: []domain.SeenSubagent{{ID: "agent-1"}}, Stopped: []domain.SeenSubagent{{ID: "agent-9"}}, Carried: []domain.SeenSubagent{}}
	if len(got) != 1 || got[0].Subagents != 1 || !reflect.DeepEqual(got[0].SubagentIDs(), want) {
		t.Fatalf("sessions %+v, want one with %+v", got, want)
	}
	hook := func(name, agent string) domain.Hook {
		return domain.Hook{At: at(0), Dir: got[0].Dir, Session: s1, Name: name, AgentID: agent}
	}
	after := domain.Apply(domain.Apply(got[0], hook("SubagentStop", "agent-1")), hook("SubagentStart", "agent-9")).SubagentIDs()
	if want := []domain.SeenSubagent{{ID: "agent-9", At: at(0)}}; !reflect.DeepEqual(after.Running, want) {
		t.Errorf("running %+v, want %+v", after.Running, want)
	}
}

func TestSQLite_RoundTripRestored(t *testing.T) {
	s, path := openStore(t)
	ctx := t.Context()
	account, session := fullAccount(dirA), fullSession(s1)
	assertEveryFieldSet(t, account)
	assertEveryFieldSet(t, session, notKept...)
	request := domain.APIRequest{
		At: at(17), Session: s1, Model: opus, Input: 1200, Output: 340, CacheRead: 56_000, CacheWrite: 7800, CostUSD: 0.4275,
		DurationMS: 42_500,
	}

	must(t, s.UpsertAccount(ctx, account))
	must(t, s.UpsertSession(ctx, session))
	must(t, s.AddLimitSample(ctx, dirA, account.Limits))
	must(t, s.AddLimitSample(ctx, dirA, domain.Limits{SevenDay: &domain.Window{UsedPct: 62, ResetsAt: at(4 * 86400)}, ObservedAt: at(30)}))
	must(t, s.AddUsage(ctx, dirA, request))
	process := tracker.ProcessReport{
		Session: s1, PID: 4242, APIDurationMS: 42_500, RespondedAt: at(-32),
		FiveHour: account.Limits.FiveHour, SevenDay: account.Limits.SevenDay,
	}
	assertEveryFieldSet(t, process)
	silent := tracker.ProcessReport{Session: s1, PID: 4343}
	earlier := process
	earlier.APIDurationMS, earlier.RespondedAt, earlier.FiveHour, earlier.SevenDay = 1, at(-90), nil, &domain.Window{UsedPct: 1}
	for _, r := range []tracker.ProcessReport{earlier, silent, process} {
		must(t, s.SetProcess(ctx, r))
	}
	must(t, s.Close())

	s = reopen(t, path)
	got := load(t, s, at(-3600))

	if want := []tracker.ProcessReport{process, silent}; !reflect.DeepEqual(got.Processes, want) {
		t.Errorf("processes\n got %+v\nwant %+v", got.Processes, want)
	}
	if len(got.Accounts) != 1 || !reflect.DeepEqual(got.Accounts[0], account) {
		t.Errorf("accounts\n got %+v\nwant [%+v]", got.Accounts, account)
	}
	if len(got.Sessions) != 1 || got.Sessions[0] != session {
		t.Errorf("sessions\n got %+v\nwant [%+v]", got.Sessions, session)
	}
	if ids := got.Sessions[0].SubagentIDs(); !reflect.DeepEqual(ids, session.SubagentIDs()) {
		t.Errorf("subagent IDs %+v, want %+v", ids, session.SubagentIDs())
	}
	wantSamples := map[domain.ConfigDir]domain.WindowSamples{dirA: {
		FiveHour: []domain.Sample{{At: at(-30), UsedPct: 12.5, ResetsAt: at(3 * 3600)}},
		SevenDay: []domain.Sample{
			{At: at(-30), UsedPct: 61.25, ResetsAt: at(4 * 86400)},
			{At: at(30), UsedPct: 62, ResetsAt: at(4 * 86400)},
		},
	}}
	if !reflect.DeepEqual(got.Samples, wantSamples) {
		t.Errorf("samples\n got %+v\nwant %+v", got.Samples, wantSamples)
	}
	wantUsage := []tracker.UsageRow{{
		Minute: at(0), BeganAt: at(-26).Add(500 * time.Millisecond), Dir: dirA, Session: s1, Model: opus,
		Input: 1200, Output: 340, CacheRead: 56_000, CacheWrite: 7800, CostUSD: 0.4275, Requests: 1,
	}}
	if !reflect.DeepEqual(got.Usage, wantUsage) {
		t.Errorf("usage\n got %+v\nwant %+v", got.Usage, wantUsage)
	}
	wantTimelines := map[domain.SessionID][]domain.Transition{
		s1: {{At: session.StateAt, State: domain.StateNeedsYou, Reason: "permission prompt"}},
	}
	if !reflect.DeepEqual(got.Timelines, wantTimelines) {
		t.Errorf("timelines\n got %+v\nwant %+v", got.Timelines, wantTimelines)
	}

	session.State = domain.StateEnded
	must(t, s.UpsertSession(ctx, session))
	must(t, s.Prune(ctx, at(60)))
	if got := load(t, s, at(-3600)).Processes; len(got) != 0 {
		t.Errorf("processes %+v once their session is pruned, want none", got)
	}
}

// The store never keeps what a prompt waits on, its target least of all: the
// target reaches no column, and none of the bytes the database writes to disk.
func TestSQLite_NeverHoldsAToolTarget(t *testing.T) {
	s, path := openStore(t)
	const target = "…/harbor-api/memory/secret-plan.md"
	session := fullSession(s1)
	session.WaitTool, session.WaitTarget = "Edit", target
	must(t, s.UpsertSession(t.Context(), session))
	must(t, s.Close())

	matches, err := filepath.Glob(path + "*") // the database and any WAL beside it
	if err != nil {
		t.Fatalf("glob the database files: %v", err)
	}
	for _, file := range matches {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if strings.Contains(string(raw), target) || strings.Contains(string(raw), "secret-plan") {
			t.Errorf("%s holds the target", file)
		}
	}

	got := load(t, reopen(t, path), at(-3600))
	if len(got.Sessions) != 1 {
		t.Fatalf("restored %d sessions, want 1", len(got.Sessions))
	}
	if restored := got.Sessions[0]; restored.WaitTarget != "" || restored.WaitTool != "" {
		t.Errorf("restored waitTool %q, target %q; want neither kept", restored.WaitTool, restored.WaitTarget)
	}
}

func TestSQLite_TimesComeBackNoLaterThanTheyWere(t *testing.T) {
	s, _ := openStore(t)
	session := domain.NewSession(s1, dirA, at(0).Add(999_999_999*time.Nanosecond))
	must(t, s.UpsertSession(t.Context(), session))

	got := load(t, s, at(-60)).Sessions
	if len(got) != 1 {
		t.Fatalf("sessions %+v, want s1", got)
	}
	if want := at(0).Add(999 * time.Millisecond); !got[0].StateAt.Equal(want) || !got[0].StartedAt.Equal(want) {
		t.Errorf("state at %s and started at %s, want both %s", got[0].StateAt, got[0].StartedAt, want)
	}
}

func TestSQLite_AccountWithoutWindowsKeepsNone(t *testing.T) {
	s, _ := openStore(t)
	bare := domain.Account{Dir: dirB}
	must(t, s.UpsertAccount(t.Context(), fullAccount(dirB)))
	must(t, s.UpsertAccount(t.Context(), bare))

	got := load(t, s, at(-60)).Accounts
	if len(got) != 1 || !reflect.DeepEqual(got[0], bare) {
		t.Errorf("accounts %+v, want the bare %+v that replaced the full one", got, bare)
	}
}

func TestSQLite_UsageMinuteUpsertAccumulates(t *testing.T) {
	s, _ := openStore(t)
	ctx := t.Context()
	call := func(sec int, model string, input int64, cost float64) domain.APIRequest {
		return domain.APIRequest{At: at(sec), Session: s1, Model: model, Input: input, Output: 2 * input, CacheRead: 3 * input, CacheWrite: 4 * input, CostUSD: cost}
	}
	must(t, s.AddUsage(ctx, dirA, call(5, opus, 100, 0.25)))
	must(t, s.AddUsage(ctx, dirA, call(65, opus, 1, 0.125)))
	must(t, s.AddUsage(ctx, dirA, call(50, opus, 10, 0.5)))
	must(t, s.AddUsage(ctx, dirA, call(59, sonnet, 1000, 1)))
	must(t, s.AddUsage(ctx, dirB, call(30, opus, 10000, 2)))
	another := call(40, opus, 100000, 4)
	another.Session = s2
	must(t, s.AddUsage(ctx, dirA, another))

	want := []tracker.UsageRow{
		{Minute: at(0), BeganAt: at(5), Dir: dirA, Session: s1, Model: opus, Input: 110, Output: 220, CacheRead: 330, CacheWrite: 440, CostUSD: 0.75, Requests: 2},
		{Minute: at(60), BeganAt: at(65), Dir: dirA, Session: s1, Model: opus, Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, CostUSD: 0.125, Requests: 1},
		{Minute: at(0), BeganAt: at(59), Dir: dirA, Session: s1, Model: sonnet, Input: 1000, Output: 2000, CacheRead: 3000, CacheWrite: 4000, CostUSD: 1, Requests: 1},
		{Minute: at(0), BeganAt: at(30), Dir: dirB, Session: s1, Model: opus, Input: 10000, Output: 20000, CacheRead: 30000, CacheWrite: 40000, CostUSD: 2, Requests: 1},
		{Minute: at(0), BeganAt: at(40), Dir: dirA, Session: s2, Model: opus, Input: 100000, Output: 200000, CacheRead: 300000, CacheWrite: 400000, CostUSD: 4, Requests: 1},
	}
	if got := load(t, s, at(-60)).Usage; !reflect.DeepEqual(got, want) {
		t.Errorf("usage, in the order each minute was first written\n got %+v\nwant %+v", got, want)
	}
}

// A check adds what it used but no request, and a minute is a sign of credits
// as soon as one of its calls is, in whatever order they came.
func TestSQLite_UsageMinuteKeepsWhetherACallIsASignOfCredits(t *testing.T) {
	call := domain.APIRequest{At: at(5), Session: s1, Model: opus, Input: 1, CostUSD: 0.5}
	check, failed := call, call
	check.Check, failed.Failed = true, true
	for name, tc := range map[string]struct {
		calls        []domain.APIRequest
		wantRequests int
		wantNoSign   bool
	}{
		"a call":                {[]domain.APIRequest{call}, 1, false},
		"a check":               {[]domain.APIRequest{check}, 0, true},
		"a reply that failed":   {[]domain.APIRequest{failed}, 1, true},
		"a check, then a call":  {[]domain.APIRequest{check, call}, 1, false},
		"a call, then a check":  {[]domain.APIRequest{call, check}, 1, false},
		"a check and a failure": {[]domain.APIRequest{check, failed}, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			for _, c := range tc.calls {
				must(t, s.AddUsage(t.Context(), dirA, c))
			}

			got := load(t, s, at(-60)).Usage

			n := len(tc.calls)
			want := []tracker.UsageRow{{
				Minute: at(0), BeganAt: at(5), Dir: dirA, Session: s1, Model: opus,
				Input: int64(n), CostUSD: 0.5 * float64(n), Requests: tc.wantRequests, NoCreditSign: tc.wantNoSign,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("usage\n got %+v\nwant %+v", got, want)
			}
		})
	}
}

// A minute's usage keeps the earliest start of its calls, whatever order they
// ended in, and a duration that cannot be one dates its call by its end.
func TestSQLite_UsageMinuteKeepsItsEarliestStart(t *testing.T) {
	call := func(sec int, durationMS int64) domain.APIRequest {
		return domain.APIRequest{At: at(sec), Session: s1, Model: opus, DurationMS: durationMS}
	}
	for name, tc := range map[string]struct {
		calls []domain.APIRequest
		want  time.Time
	}{
		"the earliest ends first":  {[]domain.APIRequest{call(20, 90_000), call(50, 10_000)}, at(-70)},
		"the earliest ends last":   {[]domain.APIRequest{call(20, 10_000), call(50, 300_000)}, at(-250)},
		"no duration known":        {[]domain.APIRequest{call(50, 0), call(20, 0)}, at(20)},
		"one of negative duration": {[]domain.APIRequest{call(20, -60_000), call(50, 10_000)}, at(20)},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			for _, r := range tc.calls {
				must(t, s.AddUsage(t.Context(), dirA, r))
			}

			got := load(t, s, at(-60)).Usage

			if len(got) != 1 || !got[0].BeganAt.Equal(tc.want) || !got[0].Minute.Equal(at(0)) || got[0].Requests != len(tc.calls) {
				t.Errorf("usage %+v, want one row of minute %v begun at %v", got, at(0), tc.want)
			}
		})
	}
}

// sessionAt is s in state as of sec, last seen then.
func sessionAt(id domain.SessionID, state domain.State, sec int) domain.Session {
	s := domain.NewSession(id, dirA, at(-7200))
	s.State, s.StateAt, s.LastSeenAt = state, at(sec), at(sec)
	if state == domain.StateEnded {
		s.EndedAt, s.EndReason = at(sec), "prompt_input_exit"
	}
	return s
}

func TestSQLite_RecordsAStateChangeOnlyWhenTheStateChanges(t *testing.T) {
	s, _ := openStore(t)
	ctx := t.Context()
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateStarting, 0)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateStarting, 5)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, 10)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, 15)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateEnded, 20)))

	want := []domain.Transition{
		{At: at(0), State: domain.StateStarting},
		{At: at(10), State: domain.StateWorking},
		{At: at(20), State: domain.StateEnded, Reason: "prompt_input_exit"},
	}
	if got := load(t, s, at(-60)).Timelines[s1]; !reflect.DeepEqual(got, want) {
		t.Errorf("timeline\n got %+v\nwant %+v", got, want)
	}
}

func TestSQLite_TimelineKeepsTheLast50Changes(t *testing.T) {
	s, _ := openStore(t)
	for i := range 60 {
		state := domain.StateWorking
		if i%2 == 1 {
			state = domain.StateIdle
		}
		must(t, s.UpsertSession(t.Context(), sessionAt(s1, state, i)))
	}

	got := load(t, s, at(-60)).Timelines[s1]
	if len(got) != 50 || !got[0].At.Equal(at(10)) || !got[49].At.Equal(at(59)) {
		t.Errorf("timeline of %d changes from %v to %v, want the 50 from +10s to +59s, oldest first", len(got), first(got), last(got))
	}
}

// A clock set back dates the changes after it before those ahead of it.
func TestSQLite_TimelineFollowsTheOrderOfTheChanges(t *testing.T) {
	s, _ := openStore(t)
	for i := range 60 {
		state := domain.StateWorking
		if i%2 == 1 {
			state = domain.StateIdle
		}
		must(t, s.UpsertSession(t.Context(), sessionAt(s1, state, 100-i)))
	}

	got := load(t, s, at(-60)).Timelines[s1]
	if len(got) != 50 || !got[0].At.Equal(at(90)) || !got[49].At.Equal(at(41)) {
		t.Errorf("timeline of %d changes from %v to %v, want the last 50 written, from +90s to +41s", len(got), first(got), last(got))
	}
}

// Builds from before 0.1.0 also kept a session's total duration, cache warmth
// and fast mode. Decoding passes over a field that it does not know, so
// dropping one needs no migration.
func TestSQLite_LoadsMetricsAnEarlierVersionWrote(t *testing.T) {
	s, path := openStore(t)
	ctx := t.Context()
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, 0)))
	earlier := `{"model":"Opus 5.5","modelId":"` + opus + `","effort":"xhigh","contextPct":31.5,` +
		`"contextSize":1000000,"contextUsed":315000,"costUSD":4.125,"durationMS":845000,"linesAdded":120,` +
		`"linesRemoved":7,"cacheWarm":true,"cacheHitRatio":0.875,"fastMode":true}`
	if _, err := rawDB(t, path).ExecContext(ctx, `UPDATE sessions SET metrics_json = ? WHERE id = ?`, earlier, s1); err != nil {
		t.Fatalf("write an earlier version's metrics: %v", err)
	}

	got := load(t, s, at(-60)).Sessions

	want := domain.Metrics{
		Model: "Opus 5.5", ModelID: opus, Effort: "xhigh",
		ContextPct: 31.5, ContextSize: 1_000_000, ContextUsed: 315_000, CostUSD: 4.125,
		LinesAdded: 120, LinesRemoved: 7, CacheHitRatio: 0.875,
	}
	if len(got) != 1 || got[0].Metrics != want {
		t.Errorf("sessions %+v, want one with the metrics %+v", got, want)
	}
}

func TestSQLite_LoadSkipsTheRowsItCannotRead(t *testing.T) {
	s, path := openStore(t)
	ctx := t.Context()
	for _, id := range []domain.SessionID{s1, s2, s3} {
		must(t, s.UpsertSession(ctx, sessionAt(id, domain.StateWorking, 0)))
	}
	must(t, s.UpsertAccount(ctx, domain.Account{Dir: dirA}))
	must(t, s.UpsertAccount(ctx, domain.Account{Dir: dirB}))
	db := rawDB(t, path)
	for _, damage := range []string{
		`UPDATE sessions SET state = 'asleep' WHERE id = 's2'`,
		`UPDATE sessions SET metrics_json = '{' WHERE id = 's3'`,
		`UPDATE accounts SET auth = 'magic' WHERE dir = '/home/dev/.claude-b'`,
		`UPDATE state_changes SET state = 'asleep' WHERE session = 's1'`,
	} {
		if _, err := db.ExecContext(ctx, damage); err != nil {
			t.Fatalf("%s: %v", damage, err)
		}
	}

	got, skipped, err := s.Load(ctx, at(-60))
	if err != nil {
		t.Fatalf("Load = %v, want the readable rows", err)
	}
	if want := (store.Skipped{Accounts: 1, Sessions: 2, Others: 1}); skipped != want {
		t.Errorf("skipped %+v, want the damaged %+v", skipped, want)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].ID != s1 || len(got.Accounts) != 1 || got.Accounts[0].Dir != dirA {
		t.Errorf("sessions %+v and accounts %+v, want s1 and %s", got.Sessions, got.Accounts, dirA)
	}
	if len(got.Timelines[s1]) != 0 {
		t.Errorf("s1's timeline %+v, want its damaged change left out", got.Timelines[s1])
	}
}

// execDB runs a statement on a database opened without the store.
func execDB(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// rowOf returns the one row query finds, as the database holds it.
func rowOf(t *testing.T, db *sql.DB, query string) []any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	must(t, err)
	row, into := make([]any, len(columns)), make([]any, len(columns))
	for i := range row {
		into[i] = &row[i]
	}
	if !rows.Next() {
		t.Fatalf("%s: no row (%v)", query, rows.Err())
	}
	must(t, rows.Scan(into...))
	return row
}

// What a write would put in place of a row this version cannot read is only
// what one run learned. The row stays for a version that can read it.
func TestSQLite_LeavesASessionItCannotReadAsItIs(t *testing.T) {
	for column, tt := range map[string]struct{ damage, repair string }{
		"kind":         {`UPDATE sessions SET kind = 'remote' WHERE id = 's1'`, `UPDATE sessions SET kind = 'interactive' WHERE id = 's1'`},
		"state":        {`UPDATE sessions SET state = 'asleep' WHERE id = 's1'`, `UPDATE sessions SET state = 'working' WHERE id = 's1'`},
		"subagent_ids": {`UPDATE sessions SET subagent_ids = '[' WHERE id = 's1'`, `UPDATE sessions SET subagent_ids = '{}' WHERE id = 's1'`},
		"metrics_json": {`UPDATE sessions SET metrics_json = '{' WHERE id = 's1'`, `UPDATE sessions SET metrics_json = '{}' WHERE id = 's1'`},
		"state_at":     {`UPDATE sessions SET state_at = NULL WHERE id = 's1'`, `UPDATE sessions SET state_at = 1795283900000 WHERE id = 's1'`},
		"started_at":   {`UPDATE sessions SET started_at = NULL WHERE id = 's1'`, `UPDATE sessions SET started_at = 1795276800000 WHERE id = 's1'`},
		"last_seen_at": {`UPDATE sessions SET last_seen_at = NULL WHERE id = 's1'`, `UPDATE sessions SET last_seen_at = 1795283900000 WHERE id = 's1'`},
	} {
		t.Run(column, func(t *testing.T) {
			s, path := openStore(t)
			ctx := t.Context()
			must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, -100)))
			must(t, s.UpsertSession(ctx, sessionAt(s2, domain.StateWorking, -100)))
			db := rawDB(t, path)
			execDB(t, db, tt.damage)
			const query = `SELECT * FROM sessions WHERE id = 's1'`
			before := rowOf(t, db, query)
			if _, skipped, err := s.Load(ctx, at(-3600)); err != nil || skipped != (store.Skipped{Sessions: 1}) {
				t.Errorf("Load skipped %+v (%v), want the one session", skipped, err)
			}

			for _, id := range []domain.SessionID{s1, s2} {
				must(t, s.UpsertSession(ctx, sessionAt(id, domain.StateIdle, 0)))
				must(t, s.UpsertSession(ctx, sessionAt(id, domain.StateIdle, 5)))
				must(t, s.UpsertSession(ctx, sessionAt(id, domain.StateWorking, 10)))
			}

			if after := rowOf(t, db, query); !reflect.DeepEqual(after, before) {
				t.Errorf("the row holds\n%v\nwant it as it was\n%v", after, before)
			}
			execDB(t, db, tt.repair)
			got := load(t, s, at(-3600))
			if len(got.Sessions) != 2 || !got.Sessions[0].LastSeenAt.Equal(at(-100)) || !got.Sessions[1].LastSeenAt.Equal(at(10)) {
				t.Errorf("sessions %+v, want s1 as it was and s2 as it stands", got.Sessions)
			}
			want := []domain.Transition{
				{At: at(-100), State: domain.StateWorking}, {At: at(0), State: domain.StateIdle}, {At: at(10), State: domain.StateWorking},
			}
			if !reflect.DeepEqual(got.Timelines[s1], want[:1]) || !reflect.DeepEqual(got.Timelines[s2], want) {
				t.Errorf("timelines %+v, want s1's to end where its row does, and s2's to be\n%+v", got.Timelines, want)
			}
		})
	}
}

func TestSQLite_LeavesAnAccountItCannotReadAsItIs(t *testing.T) {
	s, path := openStore(t)
	ctx := t.Context()
	must(t, s.UpsertAccount(ctx, fullAccount(dirA)))
	must(t, s.UpsertAccount(ctx, fullAccount(dirB)))
	db := rawDB(t, path)
	execDB(t, db, `UPDATE accounts SET auth = 'passkey' WHERE dir = '/home/dev/.claude'`)
	const query = `SELECT * FROM accounts WHERE auth = 'passkey'`
	before := rowOf(t, db, query)

	for _, dir := range []domain.ConfigDir{dirA, dirB} {
		must(t, s.UpsertAccount(ctx, domain.Account{Dir: dir, Email: "new@example.com"}))
		must(t, s.AddLimitSample(ctx, dir, domain.Limits{SevenDay: &domain.Window{UsedPct: 50}, ObservedAt: at(0)}))
		must(t, s.AddUsage(ctx, dir, domain.APIRequest{At: at(0), Session: domain.SessionID(dir), Model: opus, CostUSD: 1}))
	}

	if after := rowOf(t, db, query); !reflect.DeepEqual(after, before) {
		t.Errorf("the row holds\n%v\nwant it as it was\n%v", after, before)
	}
	execDB(t, db, `UPDATE accounts SET auth = 'subscription' WHERE auth = 'passkey'`)
	got := load(t, s, at(-3600))
	if len(got.Accounts) != 2 || !reflect.DeepEqual(got.Accounts[0], fullAccount(dirA)) || got.Accounts[1].Email != "new@example.com" {
		t.Errorf("accounts %+v, want %s as it was and %s as it stands", got.Accounts, dirA, dirB)
	}
	if len(got.Samples[dirA].SevenDay) != 1 || len(got.Usage) != 2 {
		t.Errorf("samples %+v and usage %+v, want those of both accounts", got.Samples, got.Usage)
	}
}

// Its times can be read, and the retention holds for it as for any other. A
// session that goes on after that is recorded like a new one.
func TestSQLite_PrunesASessionItCannotRead(t *testing.T) {
	s, path := openStore(t)
	ctx := t.Context()
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, -100)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, -50)))
	db := rawDB(t, path)
	execDB(t, db, `UPDATE sessions SET kind = 'remote'`)
	const query = `SELECT * FROM sessions`
	before := rowOf(t, db, query)

	// It was last seen no earlier than that, so this leaves it.
	must(t, s.Prune(ctx, at(-50)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateIdle, 0)))

	if after := rowOf(t, db, query); !reflect.DeepEqual(after, before) {
		t.Errorf("a prune of what is older left\n%v\nwant it as it was\n%v", after, before)
	}

	must(t, s.Prune(ctx, at(-49)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, 10)))

	got := load(t, s, at(-3600))
	if len(got.Sessions) != 1 || !got.Sessions[0].LastSeenAt.Equal(at(10)) || len(got.Timelines[s1]) != 1 {
		t.Errorf("sessions %+v with timeline %+v, want s1 recorded anew once its row was pruned", got.Sessions, got.Timelines[s1])
	}
}

// Only damage leaves a session without the time it was last seen. The
// retention then goes by the next best time the row holds, so that a row the
// log says is kept is not deleted a moment later.
func TestSQLite_AgesASessionWithoutItsLastSeenTimeByAnother(t *testing.T) {
	for name, damage := range map[string]string{
		"the time of its state": `UPDATE sessions SET last_seen_at = NULL, ended_at = NULL`,
		"its start":             `UPDATE sessions SET last_seen_at = NULL, ended_at = NULL, started_at = state_at, state_at = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			s, path := openStore(t)
			ctx := t.Context()
			must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateEnded, -100)))
			db := rawDB(t, path)
			execDB(t, db, damage)
			sessions := func() int {
				n, ok := rowOf(t, db, `SELECT count(*) FROM sessions`)[0].(int64)
				if !ok {
					t.Fatal("the count is no number")
				}
				return int(n)
			}

			for sec, want := range map[int]int{-100: 1, -99: 0} {
				if _, skipped, err := s.Load(ctx, at(sec)); err != nil || skipped != (store.Skipped{Sessions: want}) {
					t.Errorf("Load from %d s on skipped %+v (%v), want %d sessions", sec, skipped, err, want)
				}
			}
			must(t, s.Prune(ctx, at(-100)))
			if n := sessions(); n != 1 {
				t.Errorf("%d sessions after a prune of what is older, want it kept", n)
			}
			must(t, s.Prune(ctx, at(-99)))
			if n := sessions(); n != 0 {
				t.Errorf("%d sessions after a prune of what is newer too, want none", n)
			}
		})
	}
}

func first(ts []domain.Transition) domain.Transition {
	if len(ts) == 0 {
		return domain.Transition{}
	}
	return ts[0]
}

func last(ts []domain.Transition) domain.Transition {
	if len(ts) == 0 {
		return domain.Transition{}
	}
	return ts[len(ts)-1]
}

func TestSQLite_LoadReturnsWhatTheViewNeedsSince(t *testing.T) {
	s, _ := openStore(t)
	ctx := t.Context()
	since := at(0)
	must(t, s.UpsertAccount(ctx, domain.Account{Dir: dirA}))
	must(t, s.UpsertAccount(ctx, domain.Account{Dir: dirB}))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, -100)))
	must(t, s.UpsertSession(ctx, sessionAt(s2, domain.StateEnded, -100)))
	// A status line can come in after the end, and a poll finds a session ended
	// that was last seen before.
	seen, lost := sessionAt(s3, domain.StateEnded, -1), sessionAt(s5, domain.StateEnded, 0)
	seen.LastSeenAt, lost.LastSeenAt = at(0), at(-1)
	must(t, s.UpsertSession(ctx, seen))
	must(t, s.UpsertSession(ctx, sessionAt(s4, domain.StateParked, -100)))
	must(t, s.UpsertSession(ctx, lost))
	for _, sec := range []int{-1, 0} {
		must(t, s.AddLimitSample(ctx, dirA, domain.Limits{SevenDay: &domain.Window{UsedPct: float64(50 + sec)}, ObservedAt: at(sec)}))
	}
	for _, sec := range []int{-60, 0} {
		must(t, s.AddUsage(ctx, dirA, domain.APIRequest{At: at(sec), Session: s1, Model: opus, CostUSD: 1}))
	}

	got := load(t, s, since)

	if len(got.Accounts) != 2 {
		t.Errorf("accounts %+v, want both: accounts are kept whatever their age", got.Accounts)
	}
	var ids []domain.SessionID
	for _, session := range got.Sessions {
		ids = append(ids, session.ID)
	}
	if want := []domain.SessionID{s1, s3, s4, s5}; !reflect.DeepEqual(ids, want) {
		t.Errorf("sessions %v, want %v: the live and parked ones, and those seen or ended since", ids, want)
	}
	if _, ok := got.Timelines[s2]; ok || len(got.Timelines) != 4 {
		t.Errorf("timelines for %d sessions, s2's included %v; want the four loaded", len(got.Timelines), ok)
	}
	if want := []domain.Sample{{At: at(0), UsedPct: 50}}; !reflect.DeepEqual(got.Samples[dirA].SevenDay, want) {
		t.Errorf("samples %+v, want only %+v", got.Samples[dirA].SevenDay, want)
	}
	if len(got.Usage) != 1 || !got.Usage[0].Minute.Equal(at(0)) {
		t.Errorf("usage %+v, want only the minute at %s", got.Usage, at(0))
	}
}

func TestSQLite_PruneRemovesOld(t *testing.T) {
	s, _ := openStore(t)
	ctx := t.Context()
	before := at(0)
	must(t, s.UpsertAccount(ctx, fullAccount(dirB)))
	// s1 ended, and s2 was parked, before the cut; s3 changed state either side
	// of it.
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, -200)))
	must(t, s.UpsertSession(ctx, sessionAt(s1, domain.StateEnded, -100)))
	must(t, s.UpsertSession(ctx, sessionAt(s2, domain.StateParked, -1)))
	must(t, s.UpsertSession(ctx, sessionAt(s3, domain.StateWorking, -100)))
	must(t, s.UpsertSession(ctx, sessionAt(s3, domain.StateIdle, 10)))
	// s4's state change is undated, so only its session's removal takes it.
	undated := sessionAt(s4, domain.StateIdle, -100)
	undated.StateAt = time.Time{}
	must(t, s.UpsertSession(ctx, undated))
	// s5 was last seen before the cut, but a poll that missed it ended it
	// after: it ended since, so it stays.
	lost := sessionAt(s5, domain.StateEnded, 10)
	lost.LastSeenAt, lost.Lost, lost.EndReason = at(-40), true, "lost"
	must(t, s.UpsertSession(ctx, lost))
	// s6 is in its state since before the cut, and was seen after it.
	idle := sessionAt("s6", domain.StateIdle, -100)
	idle.LastSeenAt = at(20)
	must(t, s.UpsertSession(ctx, idle))
	for _, sec := range []int{-1, 0} {
		must(t, s.AddLimitSample(ctx, dirA, domain.Limits{FiveHour: &domain.Window{UsedPct: 10}, ObservedAt: at(sec)}))
	}
	for _, sec := range []int{-60, 0} {
		must(t, s.AddUsage(ctx, dirA, domain.APIRequest{At: at(sec), Session: s3, Model: opus, CostUSD: 1}))
	}

	must(t, s.Prune(ctx, before))

	got := load(t, s, at(-86400))
	if len(got.Accounts) != 1 || got.Accounts[0].Dir != dirB {
		t.Errorf("accounts %+v, want %s kept", got.Accounts, dirB)
	}
	if len(got.Sessions) != 3 || got.Sessions[0].ID != s3 || got.Sessions[1].ID != s5 || got.Sessions[2].ID != "s6" {
		t.Errorf("sessions %+v, want s3, s5 and s6", got.Sessions)
	}
	wantTimelines := map[domain.SessionID][]domain.Transition{
		s3:   {{At: at(10), State: domain.StateIdle}},
		s5:   {{At: at(10), State: domain.StateEnded, Reason: "lost"}},
		"s6": {{At: at(-100), State: domain.StateIdle}},
	}
	if !reflect.DeepEqual(got.Timelines, wantTimelines) {
		t.Errorf("timelines %+v, want %+v", got.Timelines, wantTimelines)
	}
	if want := []domain.Sample{{At: at(0), UsedPct: 10}}; !reflect.DeepEqual(got.Samples[dirA].FiveHour, want) {
		t.Errorf("samples %+v, want only %+v", got.Samples[dirA].FiveHour, want)
	}
	if len(got.Usage) != 1 || !got.Usage[0].Minute.Equal(at(0)) {
		t.Errorf("usage %+v, want only the minute at %s", got.Usage, at(0))
	}
	if since := load(t, s, before); !reflect.DeepEqual(since, got) {
		t.Errorf("from the cut on, the history gives\n%+v\nwant all that the prune kept\n%+v", since, got)
	}
}

// Nothing else tells what became of a session left open, so the history keeps it
// for the next list of its account, with its last change of state. The exit of a
// failed background session is never recorded, so it would stay for good.
func TestSQLite_PruneKeepsASessionLeftOpen(t *testing.T) {
	s, _ := openStore(t)
	want := make(map[domain.SessionID][]domain.Transition)
	for _, tc := range []struct {
		state                   domain.State
		interactive, background bool
	}{
		{domain.StateStarting, true, true},
		{domain.StateWorking, true, true},
		{domain.StateNeedsYou, true, true},
		{domain.StateIdle, true, true},
		{domain.StateCompacting, true, true},
		{domain.StateError, true, false},
		{domain.StateParked, false, false},
		{domain.StateEnded, false, false},
	} {
		for kind, stays := range map[domain.Kind]bool{domain.KindInteractive: tc.interactive, domain.KindBackground: tc.background} {
			session := sessionAt(domain.SessionID(tc.state.String()+" "+kind.String()), tc.state, -100)
			session.Kind = kind
			before := session
			before.State, before.StateAt = domain.StateWorking, at(-200)
			if tc.state == domain.StateWorking {
				before.State = domain.StateIdle
			}
			must(t, s.UpsertSession(t.Context(), before))
			must(t, s.UpsertSession(t.Context(), session))
			if stays {
				want[session.ID] = []domain.Transition{{At: at(-100), State: tc.state}}
			}
		}
	}

	must(t, s.Prune(t.Context(), at(0)))

	got := load(t, s, at(-86400))
	if len(got.Sessions) != len(want) || !reflect.DeepEqual(got.Timelines, want) {
		t.Errorf("%d sessions with the timelines\n%+v\nwant %d with\n%+v", len(got.Sessions), got.Timelines, len(want), want)
	}
}

// historyAcrossACut stores samples either side of at(0). dirA's 5-hour
// window reaches its limit at -300 and is still there at the cut, its reset
// moved on at -100; its 7-day window comes off its limit before the cut.
// dirB's 7-day window is at its limit with no known reset, and its 5-hour
// window's span ended at its reset before the cut.
func historyAcrossACut(t *testing.T, s *store.SQLite) {
	t.Helper()
	type line struct {
		dir                domain.ConfigDir
		sec                int
		fiveHour, sevenDay *domain.Window
	}
	w := func(pct float64, resetsSec int) *domain.Window {
		if resetsSec == 0 {
			return &domain.Window{UsedPct: pct}
		}
		return &domain.Window{UsedPct: pct, ResetsAt: at(resetsSec)}
	}
	for _, l := range []line{
		{dirA, -400, w(90, 2000), w(100, 100_000)},
		{dirA, -300, w(100, 2000), w(100, 100_000)},
		{dirA, -200, w(103, 2000), w(60, 100_000)},
		{dirA, -100, w(100, 3000), w(61, 100_000)},
		{dirA, 10, w(30, 3000), w(62, 100_000)},
		{dirB, -600, w(100, -10), nil},
		{dirB, -500, nil, w(100, 0)},
		{dirB, -50, nil, w(100, 0)},
	} {
		must(t, s.AddLimitSample(t.Context(), l.dir, domain.Limits{FiveHour: l.fiveHour, SevenDay: l.sevenDay, ObservedAt: at(l.sec)}))
	}
}

func TestSQLite_KeepsTheStartOfASpanOnCreditsOpenAtTheCut(t *testing.T) {
	want := map[domain.ConfigDir]domain.WindowSamples{
		dirA: {
			FiveHour: []domain.Sample{{At: at(-300), UsedPct: 100, ResetsAt: at(3000)}, {At: at(10), UsedPct: 30, ResetsAt: at(3000)}},
			SevenDay: []domain.Sample{{At: at(10), UsedPct: 62, ResetsAt: at(100_000)}},
		},
		dirB: {SevenDay: []domain.Sample{{At: at(-500), UsedPct: 100}}},
	}
	for name, read := range map[string]func(t *testing.T, s *store.SQLite) tracker.Restored{
		"loaded from the cut on": func(t *testing.T, s *store.SQLite) tracker.Restored {
			t.Helper()
			return load(t, s, at(0))
		},
		"pruned at the cut": func(t *testing.T, s *store.SQLite) tracker.Restored {
			t.Helper()
			must(t, s.Prune(t.Context(), at(0)))
			return load(t, s, at(-86400))
		},
		"pruned at the cut twice": func(t *testing.T, s *store.SQLite) tracker.Restored {
			t.Helper()
			must(t, s.Prune(t.Context(), at(0)))
			must(t, s.Prune(t.Context(), at(0)))
			return load(t, s, at(-86400))
		},
		"pruned earlier, then loaded from the cut on": func(t *testing.T, s *store.SQLite) tracker.Restored {
			t.Helper()
			must(t, s.Prune(t.Context(), at(-250)))
			return load(t, s, at(0))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t)
			historyAcrossACut(t, s)

			if got := read(t, s).Samples; !reflect.DeepEqual(got, want) {
				t.Errorf("samples\n got %+v\nwant %+v", got, want)
			}
		})
	}
}

func TestSQLite_PruneForgetsASpanOnCreditsThatClosedBeforeTheCut(t *testing.T) {
	s, _ := openStore(t)
	historyAcrossACut(t, s)
	must(t, s.Prune(t.Context(), at(0)))

	must(t, s.Prune(t.Context(), at(5000)))

	want := map[domain.ConfigDir]domain.WindowSamples{dirB: {SevenDay: []domain.Sample{{At: at(-500), UsedPct: 100}}}}
	if got := load(t, s, at(-86400)).Samples; !reflect.DeepEqual(got, want) {
		t.Errorf("samples\n got %+v\nwant %+v: only the span still open at the cut", got, want)
	}
}

// baseUntil is a value base of a window that resets at resetsAt, with another
// figure in each of its fields.
func baseUntil(resetsAt time.Time, spendUSD float64) tracker.ValueBase {
	return tracker.ValueBase{
		Reading:    domain.Sample{At: at(-3 * days), UsedPct: 30.5, ResetsAt: resetsAt},
		SpendUSD:   spendUSD,
		Latest:     tracker.CountedReading{At: at(-2 * days), FreshAs: at(-2*days - 7), UsedPct: 41.25},
		WaitingUSD: 0.75,
	}
}

// A value base is kept as it was last reported, and goes once its window reset
// before the cut, however old its reading is.
func TestSQLite_ValueBasesRoundTripAndPrune(t *testing.T) {
	s, _ := openStore(t)
	first := domain.Sample{At: at(-9 * days), UsedPct: 12, ResetsAt: at(-60)}
	must(t, s.SetValueBase(t.Context(), dirA, tracker.ValueBase{Reading: first, Latest: tracker.CountedReading{At: first.At, FreshAs: at(-9*days - 7), UsedPct: 12}}))
	must(t, s.SetValueBase(t.Context(), dirA, baseUntil(at(0), 2.5)))
	must(t, s.SetValueBase(t.Context(), dirB, baseUntil(at(-1), 4)))

	want := map[domain.ConfigDir]tracker.ValueBase{dirA: baseUntil(at(0), 2.5), dirB: baseUntil(at(-1), 4)}
	if got := load(t, s, at(0)).ValueBases; !reflect.DeepEqual(got, want) {
		t.Errorf("value bases\n got %+v\nwant %+v", got, want)
	}

	must(t, s.Prune(t.Context(), at(0)))

	delete(want, dirB)
	if got := load(t, s, at(0)).ValueBases; !reflect.DeepEqual(got, want) {
		t.Errorf("value bases after the prune\n got %+v\nwant %+v", got, want)
	}
}

// SQLite holds an infinite amount as readily as any other.
func TestSQLite_LeavesOutAValueBaseThatIsNotFinite(t *testing.T) {
	for _, column := range []string{"used_pct", "latest_used_pct", "spend_usd", "waiting_usd"} {
		for _, amount := range []string{"9e999", "-9e999"} {
			t.Run(column+" "+amount, func(t *testing.T) {
				s, path := openStore(t)
				kept := baseUntil(at(5*days), 2.5)
				must(t, s.SetValueBase(t.Context(), dirA, baseUntil(at(5*days), 1.25)))
				must(t, s.SetValueBase(t.Context(), dirB, kept))
				execDB(t, rawDB(t, path), `UPDATE value_bases SET `+column+` = `+amount+` WHERE dir = '`+string(dirA)+`'`)

				got, skipped, err := s.Load(t.Context(), at(0))
				must(t, err)

				if want := map[domain.ConfigDir]tracker.ValueBase{dirB: kept}; !reflect.DeepEqual(got.ValueBases, want) || skipped != (store.Skipped{Others: 1}) {
					t.Errorf("value bases %+v, skipped %+v, want %+v and the other one skipped", got.ValueBases, skipped, want)
				}
			})
		}
	}
}

func TestSQLite_LeavesOutAnAccountWithAnAmountThatIsNotFinite(t *testing.T) {
	for _, column := range []string{"five_hour_pct", "seven_day_pct", "spend_used_usd", "spend_limit_usd"} {
		t.Run(column, func(t *testing.T) {
			s, path := openStore(t)
			must(t, s.UpsertAccount(t.Context(), fullAccount(dirA)))
			must(t, s.UpsertAccount(t.Context(), fullAccount(dirB)))
			execDB(t, rawDB(t, path), `UPDATE accounts SET `+column+` = 9e999 WHERE dir = '`+string(dirA)+`'`)

			got, skipped, err := s.Load(t.Context(), at(0))
			must(t, err)

			if want := []domain.Account{fullAccount(dirB)}; !reflect.DeepEqual(got.Accounts, want) || skipped != (store.Skipped{Accounts: 1}) {
				t.Errorf("accounts %+v, skipped %+v, want %+v and the other one skipped", got.Accounts, skipped, want)
			}
		})
	}
}

func TestSQLite_MigrationsIdempotent(t *testing.T) {
	s, path := openStore(t)
	must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateWorking, 0)))
	must(t, s.AddUsage(t.Context(), dirA, domain.APIRequest{At: at(5), Session: s1, Model: opus, CostUSD: 1, DurationMS: 30_000}))
	base := baseUntil(at(5*days), 1)
	must(t, s.SetValueBase(t.Context(), dirA, base))
	must(t, s.Close())
	first := userVersion(t, rawDB(t, path))

	again := reopen(t, path)
	must(t, again.Close())

	if second := userVersion(t, rawDB(t, path)); first < 1 || second != first {
		t.Errorf("user_version %d after the first open and %d after the second, want the same version, at least 1", first, second)
	}
	got := load(t, reopen(t, path), at(-60))
	if len(got.Sessions) != 1 {
		t.Errorf("sessions %+v after reopening, want s1", got.Sessions)
	}
	if len(got.Usage) != 1 || !got.Usage[0].BeganAt.Equal(at(-25)) {
		t.Errorf("usage %+v after reopening, want the call begun at %v", got.Usage, at(-25))
	}
	if got.ValueBases[dirA] != base {
		t.Errorf("value base %+v after reopening, want %+v", got.ValueBases[dirA], base)
	}
}

// A database a newer Loadline wrote is left alone: its schema might mean
// something this version would get wrong.
func TestOpen_RefusesANewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	db := rawDB(t, path)
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatalf("set user_version: %v", err)
	}

	s, err := store.Open(t.Context(), path)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open succeeded on a database from a newer version")
	}
	if !errors.Is(err, store.ErrNewerSchema) || !strings.Contains(err.Error(), "99") {
		t.Errorf("Open = %v, want ErrNewerSchema naming version 99", err)
	}
	if v := userVersion(t, db); v != 99 {
		t.Errorf("user_version %d after the refused open, want 99", v)
	}
	var tables int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("the refused open created %d schema objects, want none", tables)
	}
}

// Not a byte of it changes, its journal mode included: the newer Loadline
// may rely on the mode it chose.
func TestOpen_LeavesANewerDatabaseAsItIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	db := rawDB(t, path)
	if _, err := db.ExecContext(t.Context(), "PRAGMA journal_mode = DELETE; CREATE TABLE future (x); PRAGMA user_version = 8"); err != nil {
		t.Fatal(err)
	}
	must(t, db.Close())
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if s, err := store.Open(t.Context(), path); !errors.Is(err, store.ErrNewerSchema) {
		if err == nil {
			_ = s.Close()
		}
		t.Fatalf("Open = %v, want ErrNewerSchema", err)
	}

	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("the refused open changed the database file (%v)", err)
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused open left a write-ahead log beside the database (%v)", err)
	}
}

// Two servers on different ports, or a server and a doctor, may open one new
// database at the same moment.
func TestOpen_ManyAtOnceOnANewDatabase(t *testing.T) {
	for round := range 20 {
		path := filepath.Join(t.TempDir(), "loadline.db")
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Go(func() {
				s, err := store.Open(context.Background(), path)
				if err == nil {
					err = s.Close()
				}
				errs[i] = err
			})
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("round %d: open %d: %v", round, i, err)
			}
		}
	}
}

func TestSQLite_UsageSumsStopAtTheLargestCount(t *testing.T) {
	s, _ := openStore(t)
	huge := domain.APIRequest{
		At: at(5), Session: s1, Model: opus,
		Input: math.MaxInt64, Output: math.MaxInt64, CacheRead: math.MaxInt64, CacheWrite: math.MaxInt64, CostUSD: 1,
	}
	must(t, s.AddUsage(t.Context(), dirA, huge))
	must(t, s.AddUsage(t.Context(), dirA, huge))

	want := []tracker.UsageRow{{
		Minute: at(0), BeganAt: at(5), Dir: dirA, Session: s1, Model: opus,
		Input: math.MaxInt64, Output: math.MaxInt64, CacheRead: math.MaxInt64, CacheWrite: math.MaxInt64, CostUSD: 2, Requests: 2,
	}}
	if got := load(t, s, at(-60)).Usage; !reflect.DeepEqual(got, want) {
		t.Errorf("usage\n got %+v\nwant %+v", got, want)
	}
}

func TestOpen_RefusesAFileThatIsNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	junk := []byte(strings.Repeat("not a database; ", 64))
	if err := os.WriteFile(path, junk, 0o600); err != nil {
		t.Fatal(err)
	}

	if s, err := store.Open(t.Context(), path); err == nil {
		_ = s.Close()
		t.Fatal("Open succeeded on a file that is not a database")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(junk) {
		t.Errorf("the file changed under the refused open: %v", err)
	}
}

func TestOpen_KeepsTheDatabasePrivate(t *testing.T) {
	skiptest.NotOn(t, "windows", "file modes do not govern access there")
	dir := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(dir, "loadline.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A file another program left readable is made private.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	s := reopen(t, path)
	must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateWorking, 0)))

	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s has mode %v, want 0600", filepath.Base(name), mode)
		}
	}
}

func TestOpen_CreatesAPrivateDirectory(t *testing.T) {
	skiptest.NotOn(t, "windows", "file modes do not govern access there")
	dir := filepath.Join(t.TempDir(), "data")
	reopen(t, filepath.Join(dir, "loadline.db"))

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("the data directory has mode %v, want 0700", mode)
	}
}

func TestOpen_RefusesAPathTheDriverWouldMisread(t *testing.T) {
	skiptest.NotOn(t, "windows", "a path there cannot hold a '?'")
	path := filepath.Join(t.TempDir(), "odd?_pragma=journal_mode(OFF)", "loadline.db")
	if s, err := store.Open(t.Context(), path); err == nil {
		_ = s.Close()
		t.Fatal("Open succeeded on a path holding a '?'")
	}
}

func TestSQLite_CallsEndWithTheirContext(t *testing.T) {
	s, _ := openStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := s.UpsertSession(ctx, sessionAt(s1, domain.StateWorking, 0)); !errors.Is(err, context.Canceled) {
		t.Errorf("UpsertSession on an ended context = %v, want context.Canceled", err)
	}
	if _, _, err := s.Load(ctx, at(0)); !errors.Is(err, context.Canceled) {
		t.Errorf("Load on an ended context = %v, want context.Canceled", err)
	}
}
