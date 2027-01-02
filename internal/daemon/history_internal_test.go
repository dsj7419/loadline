package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

var restartT0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// heldLoad holds the history's Load until release is closed, and closes
// loading as Load begins.
type heldLoad struct {
	historyDB
	loading, release chan struct{}
}

func (h heldLoad) Load(ctx context.Context, since time.Time) (restored tracker.Restored, skipped store.Skipped, err error) {
	close(h.loading)
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return h.historyDB.Load(ctx, since)
}

// failingLoad fails the history's Load with err, once it has called stop,
// when there is one, as Ctrl+C at that moment does. With no err, the
// database answers. It counts its prunes and closes.
type failingLoad struct {
	historyDB
	stop           context.CancelFunc
	err            error
	pruned, closed *int
}

func (f failingLoad) Load(ctx context.Context, since time.Time) (restored tracker.Restored, skipped store.Skipped, err error) {
	if f.stop != nil {
		f.stop()
	}
	if f.err != nil {
		return tracker.Restored{}, store.Skipped{}, f.err
	}
	return f.historyDB.Load(ctx, since)
}

// Prune goes through once the server was ready, though the test then stops it
// at once: a server that goes on has the time for it.
func (f failingLoad) Prune(ctx context.Context, before time.Time) error {
	*f.pruned++
	if f.stop == nil {
		ctx = context.WithoutCancel(ctx)
	}
	return f.historyDB.Prune(ctx, before)
}

func (f failingLoad) Close() error {
	*f.closed++
	return f.historyDB.Close()
}

// stoppedClaude is a Runner for a server that is stopped before it runs
// claude. Like the real one, it runs nothing on a context that has ended.
type stoppedClaude struct{ t *testing.T }

func (c stoppedClaude) Run(ctx context.Context, _ domain.ConfigDir, _ ...string) ([]byte, error) {
	if ctx.Err() == nil {
		c.t.Error("ran claude")
	}
	return nil, context.Canceled
}

// listingClaude lists one busy session for every config dir.
type listingClaude struct{ agents string }

func (c listingClaude) Run(_ context.Context, _ domain.ConfigDir, args ...string) ([]byte, error) {
	switch strings.Join(args, " ") {
	case "agents --json --all":
		return []byte(c.agents), nil
	case "auth status --json":
		return []byte(`{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com"}`), nil
	default:
		return nil, fmt.Errorf("unexpected claude %q", args)
	}
}

// storedSession is what an earlier run kept of dir's account, and of s1:
// working, with two subagents told apart by ID, and two state changes.
func storedSession(t *testing.T, path string, dir domain.ConfigDir) {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Rebuild(t.Context()); err != nil {
		t.Fatalf("rebuild the history, as a run does: %v", err)
	}
	account := domain.Account{Dir: dir, Email: "dev@example.com", Plan: "Max 20x", Auth: domain.AuthSubscription, ProbedAt: restartT0.Add(-time.Hour)}
	record(t, db, func(r tracker.Recorder) { r.AccountChanged(account, nil) })
	s := domain.NewSession("s1", dir, restartT0.Add(-time.Hour))
	s.PID = 4242
	record(t, db, func(r tracker.Recorder) { r.SessionChanged(s) })
	s.State, s.StateAt, s.LastSeenAt, s.Subagents = domain.StateWorking, restartT0.Add(-10*time.Minute), restartT0.Add(-time.Minute), 2
	s = s.WithSubagentIDs(domain.SubagentIDs{Running: []domain.SeenSubagent{{ID: "agent-1"}, {ID: "agent-2"}}})
	record(t, db, func(r tracker.Recorder) { r.SessionChanged(s) })
}

// storedFigures is what an earlier run kept of the limits of dir's account
// and of what s1 used: ten minutes ago, and long enough ago to be pruned. The
// account's value per percent is counted from the later of the two.
func storedFigures(t *testing.T, path string, dir domain.ConfigDir) {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	defer func() { _ = db.Close() }()
	for _, age := range []time.Duration{60 * day, 10 * time.Minute} {
		at := restartT0.Add(-age)
		limits := domain.Limits{
			FiveHour:   &domain.Window{UsedPct: 12.5, ResetsAt: at.Add(time.Hour)},
			SevenDay:   &domain.Window{UsedPct: 40, ResetsAt: at.Add(2 * day)},
			ObservedAt: at,
		}
		record(t, db, func(r tracker.Recorder) { r.LimitSampled(dir, limits) })
		call := domain.APIRequest{At: at, Session: "s1", Model: "claude-opus-5-5", Input: 10, Output: 20, CostUSD: 0.25, DurationMS: 900}
		record(t, db, func(r tracker.Recorder) { r.UsageRecorded(dir, call, nil) })
	}
	at := restartT0.Add(-10 * time.Minute)
	reading := domain.Sample{At: at, UsedPct: 40, ResetsAt: at.Add(2 * day)}
	base := tracker.ValueBase{Reading: reading, SpendUSD: 0.25, Latest: tracker.CountedReading{At: reading.At, FreshAs: at, UsedPct: 40}}
	keepValueBase(t, db, dir, base)
}

// storedProcess is what the process of s1 last reported. It is written with SQL,
// as no Recorder writes one.
func storedProcess(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session_processes (session, pid, api_ms) VALUES ('s1', 4242, 900)`); err != nil {
		t.Fatalf("store a process: %v", err)
	}
}

// record writes each change to db through a real AsyncRecorder and waits for
// the batch, as a server does.
func record(t *testing.T, db *store.SQLite, change func(tracker.Recorder)) {
	t.Helper()
	rec := store.NewAsyncRecorder(db, slog.New(slog.DiscardHandler))
	change(rec)
	if err := rec.Close(t.Context()); err != nil || rec.Errors() > 0 {
		t.Fatalf("record through the history: %v, %d writes failed", err, rec.Errors())
	}
}

// keepValueBase stores base for dir's account as a server does, through a
// recorder.
func keepValueBase(t *testing.T, db *store.SQLite, dir domain.ConfigDir, base tracker.ValueBase) {
	t.Helper()
	record(t, db, func(r tracker.Recorder) { r.ValueBaseSet(dir, base) })
}

// An event applied before the restore would lose its session the subagents and
// the timeline that the history kept, and then have them overwritten. The health
// check does not wait for the restore.
func TestServe_TakesNoEventUntilTheHistoryIsRestored(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	data := filepath.Join(dir, "data")
	paths := config.Paths{
		DataDir: data, ConfigFile: filepath.Join(dir, "config.json"), TokenFile: filepath.Join(data, "token"),
		SpoolDir: filepath.Join(data, "spool"), DBFile: filepath.Join(data, "loadline.db"),
	}
	account := config.ResolveConfigDir("", home)
	if err := os.MkdirAll(string(account), 0o700); err != nil {
		t.Fatal(err)
	}
	storedSession(t, paths.DBFile, account)
	token, err := token.Ensure(paths.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", listener.Addr())
	}
	port := addr.Port
	clock := clocktest.New(restartT0)
	runner := listingClaude{agents: `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/work"}]`}
	s := newInstance(t.Context(), Options{Paths: paths, Home: home, NoOpen: true, Runner: runner, Clock: clock.Now, Ticker: clock},
		config.Defaults(), nil, port, token, slog.New(slog.DiscardHandler))
	if s.history == nil {
		t.Fatal("the history did not open")
	}
	held := heldLoad{historyDB: s.history.db, loading: make(chan struct{}), release: make(chan struct{})}
	s.history.db = held

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, listener) }()
	<-held.loading

	client := serverclient.Client{BaseURL: wire.BaseURL(port), Token: token}
	if !client.Healthy(t.Context()) {
		t.Error("the server is not healthy while it restores")
	}
	statusLine := protocol.Envelope{
		V: protocol.SchemaVersion, ID: "0000000000000001", Kind: protocol.KindStatus, At: restartT0, ConfigDir: string(account),
		PID: 4242, Payload: json.RawMessage(`{"session_id":"s1","model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"}}`),
	}
	if err := client.Send(t.Context(), wire.StatusPath, statusLine); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("a status line during the restore: %v, want it refused with 503", err)
	}

	close(held.release)
	deadline := time.Now().Add(5 * time.Second)
	statusLine.ID = "0000000000000002"
	for client.Send(t.Context(), wire.StatusPath, statusLine) != nil {
		if time.Now().After(deadline) {
			t.Fatal("ingest did not open once the history was restored")
		}
		time.Sleep(5 * time.Millisecond)
	}

	var seen tracker.SessionView
	for _, v := range s.tracker.Snapshot().Sessions {
		if v.ID == "s1" {
			seen = v
		}
	}
	wantTimeline := []tracker.TransitionView{
		{At: restartT0.Add(-time.Hour), State: domain.StateStarting},
		{At: restartT0.Add(-10 * time.Minute), State: domain.StateWorking},
	}
	if seen.Subagents != 2 || seen.Model != "Opus 5.5" || !reflect.DeepEqual(seen.Timeline, wantTimeline) {
		t.Errorf("s1 in the view %+v, want its 2 subagents, the status line's model and the restored timeline %v", seen, wantTimeline)
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("run: %v, want nil", err)
	}
	db, err := store.Open(t.Context(), paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	kept, _, err := db.Load(t.Context(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(kept.Sessions) != 1 {
		t.Fatalf("the history holds sessions %+v, want s1", kept.Sessions)
	}
	ids := kept.Sessions[0].SubagentIDs()
	if kept.Sessions[0].Subagents != 2 || !slices.Equal(ids.Running, []domain.SeenSubagent{{ID: "agent-1"}, {ID: "agent-2"}}) || len(kept.Timelines["s1"]) != 2 {
		t.Errorf("the history keeps s1 with %d subagents, IDs %+v and timeline %+v; want 2, agent-1 and agent-2, and the two changes",
			kept.Sessions[0].Subagents, ids, kept.Timelines["s1"])
	}
}

// restoreRun is a server with one configured account, run over the history an
// earlier run kept, and stopped as it restores it or right after.
type restoreRun struct {
	paths   config.Paths
	home    string
	account domain.ConfigDir
	token   []byte
}

func newRestoreRun(t *testing.T) restoreRun {
	t.Helper()
	dir := t.TempDir()
	r := restoreRun{
		paths: config.Paths{DataDir: dir, SpoolDir: filepath.Join(dir, "spool"), DBFile: filepath.Join(dir, "loadline.db")},
		home:  filepath.Join(dir, "home"),
		token: []byte(strings.Repeat("ab", 32)),
	}
	r.account = config.ResolveConfigDir("", r.home)
	if err := os.MkdirAll(string(r.account), 0o700); err != nil {
		t.Fatal(err)
	}
	storedSession(t, r.paths.DBFile, r.account)
	storedFigures(t, r.paths.DBFile, r.account)
	storedProcess(t, r.paths.DBFile)
	return r
}

// everyRow returns each table of the history with all its rows, every column
// of them as the database holds it. Each table has to hold a row: comparing
// an empty one shows nothing.
func (r restoreRun) everyRow(t *testing.T) map[string][][]any {
	t.Helper()
	return everyRow(t, r.paths.DBFile)
}

func everyRow(t *testing.T, path string) map[string][][]any {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	tables := make(map[string][][]any)
	for _, name := range rowsOf(t, db, `SELECT name FROM sqlite_schema WHERE type = 'table'`) {
		table := fmt.Sprint(name...)
		tables[table] = rowsOf(t, db, `SELECT * FROM `+table)
		if len(tables[table]) == 0 {
			t.Fatalf("the history holds no row in %s", table)
		}
	}
	if len(tables) == 0 {
		t.Fatal("the history holds no table")
	}
	return tables
}

func rowsOf(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	var all [][]any
	for rows.Next() {
		row, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range row {
			into[i] = &row[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		all = append(all, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return all
}

// kept returns what the history gives a new run back.
func (r restoreRun) kept(t *testing.T) tracker.Restored {
	t.Helper()
	db, err := store.Open(t.Context(), r.paths.DBFile)
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	defer func() { _ = db.Close() }()
	kept, skipped, err := db.Load(t.Context(), time.Time{})
	if err != nil || skipped != (store.Skipped{}) {
		t.Fatalf("Load = %+v rows skipped, %v", skipped, err)
	}
	return kept
}

// use sends the server what a machine at work does: a status line of s1, which
// the history knows, and the start of a new session s2 and a call it made. It
// returns what the dashboard then shows.
func (r restoreRun) use(t *testing.T, client serverclient.Client, s *instance) tracker.View {
	t.Helper()
	statusLine := protocol.Envelope{
		V: protocol.SchemaVersion, ID: "0000000000000001", Kind: protocol.KindStatus, At: restartT0, ConfigDir: string(r.account), PID: 4242,
		Payload: fmt.Appendf(nil, `{"session_id":"s1","model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"},`+
			`"rate_limits":{"five_hour":{"used_percentage":31,"resets_at":%d}}}`, restartT0.Add(time.Hour).Unix()),
	}
	if err := client.Send(t.Context(), wire.StatusPath, statusLine); err != nil {
		t.Errorf("a status line: %v", err)
	}
	start := protocol.Envelope{
		V: protocol.SchemaVersion, ID: "0000000000000002", Kind: protocol.KindHook, At: restartT0, ConfigDir: string(r.account), PID: 4343,
		Payload: json.RawMessage(`{"session_id":"s2","hook_event_name":"SessionStart"}`),
	}
	if err := client.Send(t.Context(), wire.HookPath, start); err != nil {
		t.Errorf("a hook's event: %v", err)
	}
	sendCall(t, client, "s2", restartT0)
	return s.tracker.Snapshot()
}

// sendCall sends the server the usage record of a call session made, which
// ended at the time at and cost 1.5 dollars.
func sendCall(t *testing.T, client serverclient.Client, session string, at time.Time) {
	t.Helper()
	call := fmt.Sprintf(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","attributes":[`+
		`{"key":"event.name","value":{"stringValue":"api_request"}},{"key":"session.id","value":{"stringValue":%q}},`+
		`{"key":"model","value":{"stringValue":"claude-opus-5-5"}},{"key":"cost_usd","value":{"doubleValue":1.5}}]}]}]}]}`, at.UnixNano(), session)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, client.BaseURL+"/v1/logs", strings.NewReader(call))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Loadline-Token", string(client.Token))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("a usage record: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("a usage record: %s", res.Status)
	}
}

// restoreOutcome is what a run left: its log, and how often it pruned and
// closed its history.
type restoreOutcome struct {
	log            string
	pruned, closed int
}

// run runs the server until it is stopped: as Load begins when stopped is
// set, and otherwise once it is ready. Load fails with loadErr, when there is
// one. ready, when set, is called with a client of the server, and the server,
// once it is ready.
func (r restoreRun) run(t *testing.T, stopped bool, loadErr error, ready func(serverclient.Client, *instance)) restoreOutcome {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", listener.Addr())
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	clock := clocktest.New(restartT0)
	var s *instance
	o := Options{
		Paths: r.paths, Home: r.home, NoOpen: true, Runner: stoppedClaude{t}, Clock: clock.Now, Ticker: clock,
		Ready: func(string) {
			if ready != nil {
				ready(serverclient.Client{BaseURL: wire.BaseURL(addr.Port), Token: r.token}, s)
			}
			stop()
		},
	}
	cfg := config.Defaults()
	cfg.Accounts = []config.AccountSetting{{ConfigDir: string(r.account)}}
	var logged bytes.Buffer
	s = newInstance(ctx, o, cfg, nil, addr.Port, r.token, slog.New(slog.NewTextHandler(&logged, nil)))
	if s.history == nil {
		t.Fatalf("the history did not open:\n%s", logged.String())
	}
	var outcome restoreOutcome
	load := failingLoad{historyDB: s.history.db, err: loadErr, pruned: &outcome.pruned, closed: &outcome.closed}
	if stopped {
		load.stop = stop
	}
	s.history.db = load

	if err := s.run(ctx, listener); err != nil {
		t.Errorf("run: %v, want nil", err)
	}
	outcome.log = logged.String()
	return outcome
}

// A server stopped as it restores the history is only leaving, and warns of
// nothing. What it takes for new, not having restored it, would replace what an
// earlier run kept. The hooks spool what it refuses, for the next server.
func TestServe_StoppedWhileItRestoresLeavesTheHistoryAsItWas(t *testing.T) {
	r := newRestoreRun(t)
	before := r.everyRow(t)
	event := protocol.Envelope{
		V: protocol.SchemaVersion, ID: "0000000000000001", Kind: protocol.KindHook, At: restartT0, ConfigDir: string(r.account),
		PID: 4242, Payload: json.RawMessage(`{"session_id":"s1","hook_event_name":"SessionStart"}`),
	}

	log := r.run(t, true, nil, func(client serverclient.Client, _ *instance) {
		if err := client.Send(t.Context(), wire.HookPath, event); err == nil || !strings.Contains(err.Error(), "503") {
			t.Errorf("an event sent to the stopped server: %v, want it refused with 503", err)
		}
	}).log

	if strings.Contains(log, "level=WARN") || strings.Contains(log, "level=ERROR") {
		t.Errorf("the stopped server logged a problem:\n%s", log)
	}
	if strings.Contains(log, "history restored") || !strings.Contains(log, `msg="loadline stopped"`) {
		t.Errorf("the log does not show a server that stopped without restoring its history:\n%s", log)
	}
	if after := r.everyRow(t); !reflect.DeepEqual(after, before) {
		t.Errorf("the history holds\n%v\nonce the server has stopped, want it as it was:\n%v", after, before)
	}
}

// The server can be stopped before it has asked anything of its history.
func TestHistory_RestoreWarnsOfNothingOnceTheServerIsStopped(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	h := &history{db: db, clock: time.Now, log: log, failures: newFailureLog(log, time.Now)}
	stopped, stop := context.WithCancel(t.Context())
	stop()

	if got := h.restore(stopped, tracker.New(time.Now, tracker.Config{}, nil), nil); got != nil {
		t.Error("the server goes on with a history that it has not read")
	}

	if logged.Len() != 0 {
		t.Errorf("logged %q, want nothing", logged.String())
	}
}

// What a server counts, the next one counts too. In New York, 1 November 2026 has
// 25 hours, as the clocks go back.
func TestHistory_RestoresEachDayOfTheTotals(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	type totals struct{ today, week, month, modelsWeek, session float64 }
	for _, tt := range []struct {
		days int
		want totals
	}{
		{1, totals{1, 1, 1, 1, 1}},
		{7, totals{1, 7, 7, 7, 7}},
		{29, totals{1, 7, 29, 7, 29}},
		{30, totals{1, 7, 30, 7, 30}},
		{45, totals{1, 7, 30, 7, 30}},
	} {
		t.Run(fmt.Sprintf("%d kept", tt.days), func(t *testing.T) {
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
			if err != nil {
				t.Fatalf("open the history: %v", err)
			}
			clock := clocktest.New(time.Time{})
			cfg := tracker.Config{HistoryDays: tt.days, Location: newYork}
			ranOn := tracker.New(clock.Now, cfg, nil)
			defer ranOn.Close()
			record(t, db, func(rec tracker.Recorder) {
				ranOn.RecordTo(rec)
				for date := -32; date <= 1; date++ {
					at := time.Date(2026, time.November, date, 0, 0, 0, 0, newYork)
					clock.Set(at)
					ranOn.Apply(domain.Status{At: at, Session: "s1", Dir: "/home/dev/.claude"})
					ranOn.RecordAPI(domain.APIRequest{At: at, Session: "s1", Model: "claude-opus-5-5", CostUSD: 1})
				}
			})
			clock.Set(time.Date(2026, time.November, 1, 23, 59, 0, 0, newYork))
			log := slog.New(slog.DiscardHandler)
			h := &history{
				db: db, record: func() *store.AsyncRecorder { return store.NewAsyncRecorder(db, log) },
				retention: retentionOf(tt.days), clock: clock.Now, log: log, failures: newFailureLog(log, clock.Now),
			}
			restarted := tracker.New(clock.Now, cfg, nil)
			defer restarted.Close()
			h = h.restore(t.Context(), restarted, func(dir domain.ConfigDir) domain.ConfigDir { return dir })
			defer h.close(t.Context())

			for when, v := range map[string]tracker.View{"before the restart": ranOn.Snapshot(), "after it": restarted.Snapshot()} {
				a := v.Accounts[0]
				got := totals{today: a.SpendTodayUSD, week: a.SpendWeekUSD, month: a.SpendMonthUSD}
				for _, m := range v.ModelsWeek {
					got.modelsWeek += m.CostUSD
				}
				for _, m := range v.Sessions[0].Models {
					got.session += m.CostUSD
				}
				if got != tt.want {
					t.Errorf("%s: %+v, want %+v", when, got, tt.want)
				}
			}
		})
	}
}

// A request that does not end can use up the whole shutdown before the server
// closes its history.
func TestHistory_CloseWarnsOfNothingWhenAllIsWritten(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	h := &history{db: db, rec: store.NewAsyncRecorder(db, log), log: log}
	ranOut, cancel := context.WithCancel(t.Context())
	cancel()

	h.close(ranOut)

	if logged.Len() != 0 {
		t.Errorf("logged %q, want nothing", logged.String())
	}
}

// What the server takes for new, it would record over what an earlier run kept.
// It works without a history instead.
func TestServe_LeavesAHistoryItCannotReadAsItWas(t *testing.T) {
	r := newRestoreRun(t)
	before := r.everyRow(t)

	var view tracker.View
	got := r.run(t, false, errors.New("disk I/O error"), func(client serverclient.Client, s *instance) { view = r.use(t, client, s) })

	if len(view.Accounts) != 1 || view.Accounts[0].Email != "" || view.Accounts[0].SpendWeekUSD != 1.5 || view.Accounts[0].FiveHour == nil || len(view.Sessions) != 2 {
		t.Errorf("the dashboard shows %+v, want the account as this run knows it, and both sessions", view)
	}
	if !view.HistoryOff {
		t.Error("the dashboard does not say that the history is off")
	}
	if strings.Count(got.log, `msg="history is off: `) != 1 || strings.Count(got.log, "level=WARN") != 1 || strings.Contains(got.log, "level=ERROR") {
		t.Errorf("the log does not say once, and as its one problem, that the history is off:\n%s", got.log)
	}
	if got.pruned != 0 || got.closed != 1 {
		t.Errorf("the history was pruned %d times and closed %d times, want 0 and 1", got.pruned, got.closed)
	}
	if after := r.everyRow(t); !reflect.DeepEqual(after, before) {
		t.Errorf("the history holds\n%v\nonce the server has stopped, want it as it was:\n%v", after, before)
	}

	r.run(t, false, nil, func(_ serverclient.Client, s *instance) { view = s.tracker.Snapshot() })

	if len(view.Accounts) != 1 || view.Accounts[0].Email != "dev@example.com" || view.Accounts[0].Plan != "Max 20x" || view.Accounts[0].SpendWeekUSD != 0.25 {
		t.Errorf("the next server shows accounts %+v, want the one kept, with its owner and its spend", view.Accounts)
	}
	if view.HistoryOff {
		t.Error("the next server says that the history is off, though it has read it")
	}
	if len(view.Sessions) != 1 || view.Sessions[0].ID != "s1" || view.Sessions[0].Subagents != 2 || len(view.Sessions[0].Timeline) != 2 {
		t.Errorf("the next server shows sessions %+v, want s1 with its subagents and its timeline", view.Sessions)
	}
}

// A server that has read its history adds to it.
func TestServe_AddsToAHistoryItHasRead(t *testing.T) {
	r := newRestoreRun(t)

	got := r.run(t, false, nil, func(client serverclient.Client, s *instance) { r.use(t, client, s) })

	if strings.Contains(got.log, "level=WARN") || got.closed != 1 {
		t.Errorf("the history was closed %d times, want once; the log, which should hold no warning:\n%s", got.closed, got.log)
	}
	kept := r.kept(t)
	if len(kept.Accounts) != 1 || kept.Accounts[0].Email != "dev@example.com" || kept.Accounts[0].Plan != "Max 20x" || kept.Accounts[0].Limits.FiveHour == nil {
		t.Errorf("the history keeps accounts %+v, want the one it kept, with the limits just reported", kept.Accounts)
	}
	if len(kept.Sessions) != 2 || kept.Sessions[0].Subagents != 2 || kept.Sessions[0].Metrics.Model != "Opus 5.5" || kept.Sessions[1].ID != "s2" {
		t.Errorf("the history keeps sessions %+v, want s1 with its subagents and its model, and s2", kept.Sessions)
	}
	if n := len(kept.Usage); n == 0 || kept.Usage[n-1].Session != "s2" || kept.Usage[n-1].CostUSD != 1.5 {
		t.Errorf("the history keeps usage %+v, want the call of s2 last", kept.Usage)
	}
	if n := len(kept.Samples[r.account].FiveHour); n == 0 || kept.Samples[r.account].FiveHour[n-1].UsedPct != 31 {
		t.Errorf("the history keeps samples %+v, want the one of 31%% last", kept.Samples)
	}
}

// A history that cannot be read is a fault to look into, even when the
// server is stopped at the same moment. The log says so once, as it does of
// one that cannot be opened.
func TestServe_WarnsOfAHistoryItCannotRestore(t *testing.T) {
	for name, tt := range map[string]struct {
		stopped bool
		err     error
	}{
		"in a server that goes on":                      {err: errors.New("disk I/O error")},
		"in a server stopped meanwhile":                 {stopped: true, err: errors.New("disk I/O error")},
		"canceled, though the server was never stopped": {err: fmt.Errorf("load history: %w", context.Canceled)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRestoreRun(t)
			before := r.everyRow(t)

			log := r.run(t, tt.stopped, tt.err, nil).log

			warning := fmt.Sprintf(`level=WARN msg="history is off: the dashboard forgets what it saw when the server restarts" err=%q`, tt.err)
			if strings.Count(log, warning) != 1 || strings.Count(log, "level=WARN") != 1 || strings.Contains(log, "level=ERROR") {
				t.Errorf("the log does not hold, as its one problem,\n%s\nbut:\n%s", warning, log)
			}
			if after := r.everyRow(t); !reflect.DeepEqual(after, before) {
				t.Errorf("the history holds\n%v\nonce the server has stopped, want it as it was:\n%v", after, before)
			}
		})
	}
}
