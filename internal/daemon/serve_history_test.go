package daemon_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

// openHistory opens the server's history database beside the server, as
// another reader of it would.
func (f *serveFixture) openHistory() *store.SQLite {
	f.t.Helper()
	s, err := store.Open(f.t.Context(), f.Paths.DBFile)
	if err != nil {
		f.t.Fatalf("open the history: %v", err)
	}
	f.t.Cleanup(func() { _ = s.Close() })
	return s
}

// usageMinutes returns the minutes of the model calls the history holds.
func (f *serveFixture) usageMinutes(s *store.SQLite) []time.Time {
	f.t.Helper()
	restored, _, err := s.Load(f.t.Context(), time.Time{})
	if err != nil {
		f.t.Fatalf("Load: %v", err)
	}
	minutes := make([]time.Time, 0, len(restored.Usage))
	for _, row := range restored.Usage {
		minutes = append(minutes, row.Minute)
	}
	return minutes
}

func TestServe_PrunesTheHistoryAtStartupAndDaily(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"retentionDays": 1, "idleExitMinutes": 0}`)
	history := f.openHistory()
	for _, age := range []time.Duration{26 * time.Hour, 23 * time.Hour} {
		call := domain.APIRequest{At: t0.Add(-age), Session: "s1", Model: "claude-opus-5-5", CostUSD: 1}
		daemon.Record(t, history, func(r tracker.Recorder) { r.UsageRecorded(f.DefaultDir(), call, nil) })
	}

	f.Start()
	waittest.For(t, "the startup prune", func() bool {
		minutes := f.usageMinutes(history)
		return len(minutes) == 1 && minutes[0].Equal(t0.Add(-23*time.Hour))
	})
	f.WaitArmed(24 * time.Hour)
	f.Clock.Advance(24 * time.Hour)
	waittest.For(t, "the next day's prune", func() bool { return len(f.usageMinutes(history)) == 0 })
}

// 106752 days are more than a time.Duration can count. Wrapping around, they
// would put the cut in the future.
func TestServe_KeepsTheHistoryForARetentionTooLongToCount(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"retentionDays": 106752, "idleExitMinutes": 0}`)
	history := f.openHistory()
	call := domain.APIRequest{At: t0.Add(-25 * time.Hour), Session: "s1", Model: "claude-opus-5-5", CostUSD: 1}
	daemon.Record(t, history, func(r tracker.Recorder) { r.UsageRecorded(f.DefaultDir(), call, nil) })

	f.Start()
	f.WaitArmed(24 * time.Hour)

	if got := f.usageMinutes(history); len(got) != 1 {
		t.Errorf("usage minutes %v after the startup prune, want the one kept", got)
	}
}

// useAccount has a session of dir's account report pct of its weekly limit,
// with no known reset, and end. It returns once the account's probe has said who
// it is.
func (f *serveFixture) useAccount(dir domain.ConfigDir, session string, pct int) {
	f.t.Helper()
	f.Hook(dir, session, "SessionStart")
	f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, dir, f.Clock.Now(),
		fmt.Sprintf(`{"session_id":%q,"rate_limits":{"seven_day":{"used_percentage":%d}}}`, session, pct)))
	f.Hook(dir, session, "SessionEnd")
	waittest.For(f.t, "the account's probe", func() bool {
		a, _ := daemontest.AccountByDir(f.Snapshot(), dir)
		return a.Email != ""
	})
}

func TestServe_ForgetsAnAccountOnceNothingElseOfItIsKept(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"retentionDays": 2, "idleExitMinutes": 0, "accounts": [{"configDir": "~/.claude"}]}`)
	old, work := f.Dir(".claude-old"), f.Dir(".claude-work")
	f.MakeDirs(old, work)
	r := f.Start()
	f.useAccount(old, "s1", 100)
	f.useAccount(work, "s2", 30)
	r.Stop(t)

	f.Clock.Advance(47 * time.Hour)
	r = f.Start()
	f.assertAccounts("within the retention", f.DefaultDir(), old, work)
	f.useAccount(work, "s3", 40)
	r.Stop(t)

	f.Clock.Advance(3 * time.Hour)
	calls := len(f.Claude.Calls())
	// What is shown of an account now is what the history gave.
	f.Claude.Answer = failing("locate claude: executable file not found")
	r = f.Start()
	f.assertAccounts("after the retention", f.DefaultDir(), work)
	if a, _ := daemontest.AccountByDir(f.Snapshot(), work); a.Email != "dev@example.com" || a.Auth != domain.AuthSubscription || a.SevenDay == nil || a.SevenDay.UsedPct != 40 {
		t.Errorf("the account used since is %+v, want all the history kept of it", a)
	}
	waittest.For(t, "a poll of the account in use", func() bool {
		return slices.Contains(f.Claude.Calls()[calls:], daemontest.Call{Dir: work, Command: daemontest.AgentsCommand})
	})
	r.Stop(t)
	if asked := f.Claude.Calls()[calls:]; slices.ContainsFunc(asked, func(c daemontest.Call) bool { return c.Dir == old }) {
		t.Errorf("claude was asked %v, want nothing of the forgotten account", asked)
	}
	kept, _, err := f.openHistory().Load(t.Context(), time.Time{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if slices.ContainsFunc(kept.Accounts, func(a domain.Account) bool { return a.Dir == old }) {
		t.Errorf("the history keeps %+v, want nothing of %s", kept.Accounts, old)
	}

	f.Start()
	f.Hook(old, "s4", "SessionStart")
	f.assertAccounts("once used again", f.DefaultDir(), old, work)
}

func TestServe_ShowsAnAccountItCannotForget(t *testing.T) {
	f := newServeFixture(t)
	old := f.Dir(".claude-old")
	f.MakeDirs(old)
	history := f.openHistory()
	daemon.Record(t, history, func(r tracker.Recorder) { r.AccountChanged(domain.Account{Dir: old, Email: "old@example.com"}, nil) })
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}
	f.execHistory(`CREATE TRIGGER refuse BEFORE DELETE ON accounts BEGIN SELECT RAISE(ABORT, 'refused'); END`)

	f.Start()

	if a, ok := daemontest.AccountByDir(f.Snapshot(), old); !ok || a.Email != "old@example.com" {
		t.Errorf("the account is listed %t as %+v, want it as the history has it", ok, a)
	}
	if log := f.LogText(); strings.Count(log, `level=WARN msg="forgetting unused accounts failed"`) != 1 || strings.Count(log, "level=WARN") != 1 {
		t.Errorf("the log does not say once, and nothing else, that it could not be forgotten:\n%s", log)
	}
}

// Nothing writes the row of an account anew when it is used as before, so the
// daily prune leaves it alone.
func TestServe_AnAccountUsedAgainAfterTheRetentionKeepsWhoItIs(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"retentionDays": 1, "idleExitMinutes": 0}`)
	work := f.Dir(".claude-work")
	f.MakeDirs(work)
	r := f.Start()
	f.useAccount(work, "s1", 30)
	history := f.openHistory()
	keepsS1 := func() bool {
		kept, _, err := history.Load(t.Context(), time.Time{})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return slices.ContainsFunc(kept.Sessions, func(s domain.Session) bool { return s.ID == "s1" && s.State == domain.StateEnded })
	}
	waittest.For(t, "the history to hold the session", keepsS1)
	for range 2 {
		f.WaitArmed(24 * time.Hour)
		f.Clock.Advance(24 * time.Hour)
	}
	f.WaitArmed(24 * time.Hour)
	if keepsS1() {
		t.Fatal("the history holds the session from before the retention, want it pruned")
	}
	f.Hook(work, "s2", "SessionStart")
	r.Stop(t)

	f.Claude.Answer = failing("locate claude: executable file not found")
	f.Start()

	if a, _ := daemontest.AccountByDir(f.Snapshot(), work); a.Email != "dev@example.com" || a.Auth != domain.AuthSubscription {
		t.Errorf("the account is %+v, want it signed in as before", a)
	}
}

// A database the server cannot use costs the history, never the dashboard.
func TestServe_RunsWithoutHistoryWhenTheDatabaseIsNewer(t *testing.T) {
	f := newServeFixture(t)
	if err := os.MkdirAll(f.Paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	newer, err := sql.Open("sqlite", f.Paths.DBFile)
	if err != nil {
		t.Fatalf("open the database: %v", err)
	}
	t.Cleanup(func() { _ = newer.Close() })
	if _, err := newer.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatalf("set user_version: %v", err)
	}

	r := f.Start()
	f.Hook(f.DefaultDir(), "s1", "SessionStart")
	view := f.Snapshot()
	if _, ok := daemontest.SessionByID(view, "s1"); !ok {
		t.Error("the dashboard does not show the session")
	}
	if !view.HistoryOff {
		t.Error("the dashboard does not say that the history is off")
	}
	r.Stop(t)

	if log := f.LogText(); !strings.Contains(log, "history is off") || !strings.Contains(log, "newer loadline") {
		t.Errorf("the log does not say the history is off for a newer database:\n%s", log)
	}
	var version, objects int
	if err := newer.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := newer.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		t.Fatal(err)
	}
	if version != 99 || objects != 0 {
		t.Errorf("the database is at version %d with %d schema objects, want it left at 99 with none", version, objects)
	}
}

// stopBeforeHistory returns a context for one Serve call with o that ends once
// the server has the history's lock and its log, and is about to open the
// history: removing the binaries earlier upgrades moved aside comes between.
func stopBeforeHistory(t *testing.T, o *daemon.Options) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	o.AfterRemovingAside(func() error {
		cancel()
		return nil
	})
	return ctx
}

// Nothing is wrong with the history, and a warning would send the user looking
// for a fault.
func TestServe_StoppedBeforeItOpensTheHistoryWarnsOfNothing(t *testing.T) {
	f := newServeFixture(t)
	o := f.Options()
	ctx := stopBeforeHistory(t, &o)
	err := daemon.Serve(ctx, o)
	if err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	log := f.LogText()
	if strings.Contains(log, "level=WARN") || strings.Contains(log, "level=ERROR") {
		t.Errorf("the stopped server logged a problem:\n%s", log)
	}
	if !strings.Contains(log, `msg="loadline stopped"`) {
		t.Errorf("the log does not show the server stopping as it always does:\n%s", log)
	}
}

// A database that cannot be opened for a reason of its own is a fault to
// look into, even when the server is stopped at the same moment.
func TestServe_StoppedAsItsDatabaseCannotBeOpenedStillWarns(t *testing.T) {
	f := newServeFixture(t)
	f.Paths.DBFile += "?"
	o := f.Options()
	ctx := stopBeforeHistory(t, &o)
	err := daemon.Serve(ctx, o)
	if err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if log := f.LogText(); !strings.Contains(log, "history is off") || !strings.Contains(log, "the path holds a '?'") {
		t.Errorf("the log does not say the history is off for a path it cannot use:\n%s", log)
	}
}

// The demo's made-up machine is never kept.
func TestServe_DemoKeepsNoHistory(t *testing.T) {
	f := newServeFixture(t)
	r := f.Start(func(o *daemon.Options) { o.Demo = true })
	if f.Snapshot().HistoryOff {
		t.Error("the demo says that its history is off, though it has none to keep")
	}
	r.Stop(t)

	if _, err := os.Stat(f.Paths.DBFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the demo left a history database (%v), want none", err)
	}
}

// A configured account that claude cannot be asked about, its dir being
// missing, shows what an earlier run kept of it.
func TestServe_RestoresAConfiguredAccount(t *testing.T) {
	f := newServeFixture(t)
	b := f.Dir(".claude-b")
	f.WriteConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B"}]}`)
	kept := domain.Account{Dir: b, Email: "b@example.com", Plan: "Max 20x", Auth: domain.AuthSubscription}
	daemon.Record(t, f.openHistory(), func(r tracker.Recorder) {
		r.AccountChanged(kept, nil)
		r.SessionChanged(domain.NewSession("s1", b, t0.Add(-time.Hour)))
	})
	f.Start()

	a, ok := daemontest.AccountByDir(f.Snapshot(), b)
	if !ok || a.Label != "B" || a.Email != kept.Email || a.Plan != kept.Plan || a.Auth != kept.Auth {
		t.Errorf("account %s listed %t as %+v, want B with what the history kept", b, ok, a)
	}
}

// A row the server cannot read costs that row, and the log says how many.
func TestServe_RestoresAroundARowItCannotRead(t *testing.T) {
	f := newServeFixture(t)
	history := f.openHistory()
	for _, id := range []domain.SessionID{"kept", "damaged"} {
		s := domain.NewSession(id, f.DefaultDir(), t0.Add(-time.Minute))
		daemon.Record(t, history, func(r tracker.Recorder) { r.SessionChanged(s) })
	}
	raw, err := sql.Open("sqlite", f.Paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(t.Context(), `UPDATE sessions SET kind = 'robot' WHERE id = 'damaged'`); err != nil {
		t.Fatal(err)
	}

	r := f.Start()
	v := f.Snapshot()
	if _, ok := daemontest.SessionByID(v, "kept"); !ok || len(v.Sessions) != 1 {
		t.Errorf("sessions %v, want the readable one restored", v.Sessions)
	}
	r.Stop(t)
	if log := f.LogText(); strings.Count(log, "history rows skipped") != 1 || !strings.Contains(log, "accounts=0 sessions=1 others=0") {
		t.Errorf("the log does not say once that one session was skipped:\n%s", log)
	}
}

// execHistory runs statements on the server's history, as another program
// would.
func (f *serveFixture) execHistory(statements string) {
	f.t.Helper()
	db, err := sql.Open("sqlite", f.Paths.DBFile)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(f.t.Context(), statements); err != nil {
		f.t.Fatalf("%s: %v", statements, err)
	}
}

// A session left open keeps its account in the history, and so the server asks
// what became of it, whatever the config says. Both are gone once it has ended.
func TestServe_ASessionLeftOpenInAFolderThatIsGoneEndsAndGoes(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"retentionDays": 1, "idleExitMinutes": 0, "accounts": [{"configDir": "~/.claude"}]}`)
	old := f.Dir(".claude-old")
	history := f.openHistory()
	session := domain.NewSession("s1", old, t0.Add(-72*time.Hour))
	session.State = domain.StateWorking
	daemon.Record(t, history, func(r tracker.Recorder) {
		r.AccountChanged(domain.Account{Dir: old, Email: "old@example.com"}, nil)
		r.SessionChanged(session)
	})
	kept := func() tracker.Restored {
		restored, _, err := history.Load(t.Context(), time.Time{})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return restored
	}

	r := f.Start()
	waittest.For(t, "the session recorded as lost", func() bool {
		sessions := kept().Sessions
		return len(sessions) == 1 && sessions[0].Lost
	})
	for range 2 {
		f.WaitArmed(24 * time.Hour)
		f.Clock.Advance(24 * time.Hour)
	}
	waittest.For(t, "the session pruned", func() bool { return len(kept().Sessions) == 0 })
	r.Stop(t)

	f.Start()
	f.assertAccounts("after the retention", f.DefaultDir())
}

// keepAccountAndSession leaves in the history what an earlier run kept: the
// default dir's account, its session s1 with two subagents, and a sample of
// the account's limits and a call of s1, each from an hour ago and from
// before the retention, and what its value per percent is counted from.
func (f *serveFixture) keepAccountAndSession() {
	f.t.Helper()
	dir := f.DefaultDir()
	history := f.openHistory()
	if err := history.Rebuild(f.t.Context()); err != nil {
		f.t.Fatalf("rebuild the history, as a run does: %v", err)
	}
	session := domain.NewSession("s1", dir, t0.Add(-2*time.Hour))
	session.State, session.StateAt, session.LastSeenAt, session.Subagents = domain.StateWorking, t0.Add(-time.Hour), t0.Add(-time.Hour), 2
	session = session.WithSubagentIDs(domain.SubagentIDs{Running: []domain.SeenSubagent{{ID: "agent-1"}, {ID: "agent-2"}}})
	daemon.Record(f.t, history, func(r tracker.Recorder) {
		r.AccountChanged(domain.Account{Dir: dir, Email: "kept@example.com", Plan: "Max 20x", Auth: domain.AuthSubscription}, nil)
		r.SessionChanged(session)
		r.ProcessReported(tracker.ProcessReport{Session: "s1", PID: 4242, APIDurationMS: 900})
		for _, age := range []time.Duration{40 * 24 * time.Hour, time.Hour} {
			at := t0.Add(-age)
			r.LimitSampled(dir, domain.Limits{SevenDay: &domain.Window{UsedPct: 40}, ObservedAt: at})
			r.UsageRecorded(dir, domain.APIRequest{At: at, Session: "s1", Model: "claude-opus-5-5", CostUSD: 0.25}, nil)
		}
	})
	reading := domain.Sample{At: t0.Add(-time.Hour), UsedPct: 40, ResetsAt: t0.Add(48 * time.Hour)}
	base := tracker.ValueBase{Reading: reading, SpendUSD: 0.25, Latest: tracker.CountedReading{At: reading.At, FreshAs: reading.At, UsedPct: 40}}
	daemon.KeepValueBase(f.t, history, dir, base)
	if err := history.Close(); err != nil {
		f.t.Fatalf("keep a history: %v", err)
	}
}

// A newer Loadline may leave a word in a row that this one does not know. The
// server learns the account and the session anew, and what it learns goes
// anywhere but over their rows, so that a Loadline that can read them finds
// all they held. What s1 did meanwhile is no part of its timeline, which
// would no longer fit its row.
func TestServe_KeepsTheRowsItCannotRead(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"idleExitMinutes": 0, "accounts": [{"configDir": "~/.claude", "label": "Main"}]}`)
	dir := f.DefaultDir()
	f.keepAccountAndSession()
	f.execHistory(`UPDATE accounts SET auth = 'passkey'; UPDATE sessions SET kind = 'remote'`)
	before := daemon.EveryRow(t, f.Paths.DBFile)
	f.Claude.SetAgents(dir, `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/work"}]`)

	r := f.Start()
	f.WaitArmed(24 * time.Hour)
	f.Hook(dir, "s1", "Stop")
	f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, dir, t0, `{"session_id":"s1","model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"},"rate_limits":{"seven_day":{"used_percentage":50}}}`))
	daemon.SendCall(t, f.Client(), "s1", t0)
	var account tracker.AccountView
	waittest.For(t, "the account's probe", func() bool {
		account, _ = daemontest.AccountByDir(f.Snapshot(), dir)
		return account.Email == "dev@example.com"
	})
	session, ok := daemontest.SessionByID(f.Snapshot(), "s1")
	if !ok || session.Model != "Opus 5.5" || session.Subagents != 0 || account.Label != "Main" || account.Plan == "Max 20x" || account.SevenDay == nil {
		t.Errorf("the dashboard shows %+v and %+v, want the account and s1 as this run knows them", account, session)
	}
	f.Clock.Advance(24 * time.Hour)
	f.WaitArmed(24 * time.Hour)
	r.Stop(t)

	after := daemon.EveryRow(t, f.Paths.DBFile)
	for _, table := range []string{"accounts", "sessions", "state_changes"} {
		if !reflect.DeepEqual(after[table], before[table]) {
			t.Errorf("%s hold\n%v\nafter the run, want them as they were:\n%v", table, after[table], before[table])
		}
	}
	// The other tables go on: they lose the row from before the retention,
	// and gain what the run saw.
	for table, kept := range map[string][][]any{
		"limit_samples": before["limit_samples"][1:], "usage_minutes": before["usage_minutes"][1:],
	} {
		if n := len(kept); len(after[table]) <= n || !reflect.DeepEqual(after[table][:n], kept) {
			t.Errorf("%s hold\n%v\nafter the run, want more after\n%v", table, after[table], kept)
		}
	}
	// The value base goes on from its reading, with this run's call counted.
	wasBase, isBase := before["value_bases"][0], after["value_bases"][0]
	if n := len(wasBase) - 1; !reflect.DeepEqual(isBase[:n], wasBase[:n]) || reflect.DeepEqual(isBase[n], wasBase[n]) {
		t.Errorf("the value base is\n%v\nafter the run, want the reading of\n%v\nwith more to count", isBase, wasBase)
	}
	log := f.LogText()
	if strings.Count(log, "level=WARN") != 1 || strings.Contains(log, "level=ERROR") ||
		!strings.Contains(log, `msg="history rows skipped: this version cannot read them; it leaves those of accounts and sessions as they are, and a newer loadline may be able to read them" accounts=1 sessions=1 others=0`) {
		t.Errorf("the log does not say, as its one problem, that an account and a session were left out and are kept:\n%s", log)
	}

	// claude answers nothing now, so what the next server shows is what the
	// history gave it.
	f.Claude.Answer = failing("locate claude: executable file not found")
	f.execHistory(`UPDATE accounts SET auth = 'subscription'; UPDATE sessions SET kind = 'interactive'`)
	f.Start()

	account, _ = daemontest.AccountByDir(f.Snapshot(), dir)
	if account.Email != "kept@example.com" || account.Plan != "Max 20x" || account.Auth != domain.AuthSubscription {
		t.Errorf("a server that can read the account shows %+v, want what its row held", account)
	}
	session, ok = daemontest.SessionByID(f.Snapshot(), "s1")
	timeline := []tracker.TransitionView{{At: t0.Add(-time.Hour), State: domain.StateWorking}}
	if !ok || session.Subagents != 2 || !session.StartedAt.Equal(t0.Add(-2*time.Hour)) || !session.StateAt.Equal(t0.Add(-time.Hour)) ||
		session.State != domain.StateWorking || !reflect.DeepEqual(session.Timeline, timeline) {
		t.Errorf("a server that can read s1 shows %+v, want what its row held and the timeline %+v", session, timeline)
	}
}

// keepOldFailure leaves in the history a background session that failed two
// days ago in the default dir, its context nearly full.
func (f *serveFixture) keepOldFailure() domain.Session {
	f.t.Helper()
	s := domain.NewSession("old", f.DefaultDir(), t0.Add(-49*time.Hour))
	s.Kind, s.PID, s.State, s.StateAt, s.LastSeenAt = domain.KindBackground, 4242, domain.StateError, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour)
	s.Metrics = domain.Metrics{ContextPct: 90, CostUSD: 3}
	history := f.openHistory()
	daemon.Record(f.t, history, func(r tracker.Recorder) { r.SessionChanged(s) })
	if err := history.Close(); err != nil {
		f.t.Fatalf("keep a failed session: %v", err)
	}
	return s
}

// The server takes an old failure to be over, but only a poll can tell. It
// makes that poll at once, though no session it knows of is live.
func TestServe_ShowsAnOldFailureOnceItsProcessIsListed(t *testing.T) {
	f := newServeFixture(t)
	old := f.keepOldFailure()
	f.Claude.SetAgents(f.DefaultDir(), fmt.Sprintf(
		`[{"sessionId":"old","kind":"background","pid":4242,"state":"failed","status":"idle","cwd":"/x","startedAt":%d}]`, old.StartedAt.UnixMilli()))
	f.Start()

	waittest.For(t, "the old failure shown", func() bool {
		_, ok := daemontest.SessionByID(f.Snapshot(), old.ID)
		return ok
	})
	if got, _ := daemontest.SessionByID(f.Snapshot(), old.ID); !got.StateAt.Equal(old.StateAt) || got.ContextPct != 90 || got.CostUSD != 3 || got.PID != 4242 {
		t.Errorf("shown as %+v, want it failed since %s in process 4242, at 90%% and $3", got, old.StateAt)
	}
}

func TestServe_AnOldFailureNoPollSettlesKeepsNoServerUp(t *testing.T) {
	f := newServeFixture(t)
	f.WriteConfig(`{"idleExitMinutes":1}`)
	old := f.keepOldFailure()
	f.Claude.Answer = failing("claude does not answer")
	r := f.Start()
	waittest.For(t, "a poll", func() bool { return f.callsFor(f.DefaultDir(), daemontest.AgentsCommand) > 0 })
	if got := f.Snapshot().Sessions; len(got) != 0 {
		t.Errorf("sessions %+v, want none", got)
	}

	advanceUntilExit(t, f.Clock, r, 5*time.Minute)

	restored, _, err := f.openHistory().Load(t.Context(), time.Time{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(restored.Sessions) != 1 || restored.Sessions[0].ID != old.ID || !restored.Sessions[0].StateAt.Equal(old.StateAt) {
		t.Errorf("the history keeps %+v, want the old failure as it was", restored.Sessions)
	}
}

// Old names that could not be removed are no reason to go without a history,
// or a dashboard. A view under the name of the table that asks for the rebuild
// makes its last step fail.
func TestServe_KeepsTheHistoryWhenItCannotBeRebuilt(t *testing.T) {
	f := newServeFixture(t)
	f.Start().Stop(t)
	f.execHistory(`CREATE VIEW rebuild_pending AS SELECT 1`)

	r := f.Start()
	f.Hook(f.DefaultDir(), "s1", "SessionStart")
	r.Stop(t)

	if got := strings.Count(f.LogText(), "may still be on disk"); got != 1 {
		t.Errorf("the log says %d times that names may still be on disk, want once:\n%s", got, f.LogText())
	}
	if history, err := os.ReadFile(f.Paths.DBFile); err != nil || !bytes.Contains(history, []byte("s1")) {
		t.Errorf("the history did not go on recording (%v)", err)
	}
}
