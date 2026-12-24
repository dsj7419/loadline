package store

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// firstSchemaRows are rows as the first version of the schema held them: an
// account at its weekly limit, a session of it and a minute of its usage.
const firstSchemaRows = `
	INSERT INTO accounts (dir, label, email, plan, org, auth) VALUES ('/home/dev/.claude', 'Main', '', '', '', 'subscription');
	INSERT INTO sessions (
		id, dir, kind, pid, name, project_dir, state, wait_reason, end_reason,
		state_at, started_at, last_seen_at, lost, subagents, subagent_ids, metrics_json
	) VALUES (
		's1', '/home/dev/.claude', 'interactive', 4242, '', '', 'working', '', '',
		1795284000000, 1795284000000, 1795284000000, 0, 0, '{}', '{}'
	);
	INSERT INTO state_changes (session, at, state, reason) VALUES ('s1', 1795284000000, 'working', '');
	INSERT INTO limit_samples (dir, window, at, used_pct, resets_at) VALUES ('/home/dev/.claude', 'seven_day', 1795284000000, 100, NULL);
	INSERT INTO usage_minutes (
		minute, session, model, dir, input, output, cache_read, cache_write, cost_usd, requests
	) VALUES (1795284000000, 's1', 'claude-opus-5-5', '/home/dev/.claude', 1, 2, 3, 4, 0.5, 6);`

// openFirstSchema opens a database that the first version of the schema
// left, holding firstSchemaRows.
func openFirstSchema(t *testing.T) *SQLite {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loadline.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	for _, statements := range []string{migrations[0], firstSchemaRows} {
		if _, err := db.ExecContext(t.Context(), statements); err != nil {
			t.Fatalf("write the first schema: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func loadAll(t *testing.T, s *SQLite) tracker.Restored {
	t.Helper()
	got, skipped, err := s.Load(t.Context(), crashT0.Add(-time.Hour))
	if err != nil || skipped != 0 {
		t.Fatalf("Load skipped %d rows and returned %v, want every row", skipped, err)
	}
	return got
}

func TestOpen_BringsAnEarlierVersionsHistoryUpToDate(t *testing.T) {
	s := openFirstSchema(t)

	version, err := schemaVersion(t.Context(), s.db)
	if err != nil || version != len(migrations) {
		t.Errorf("schema version %d (%v), want %d", version, err, len(migrations))
	}
	got := loadAll(t, s)
	if len(got.Accounts) != 1 || len(got.Sessions) != 1 || len(got.Timelines["s1"]) != 1 || len(got.Samples["/home/dev/.claude"].SevenDay) != 1 {
		t.Errorf("restored %+v, want the account, the session, its state change and the sample", got)
	}
	want := []tracker.UsageRow{{
		Minute: crashT0, Dir: "/home/dev/.claude", Session: "s1", Model: "claude-opus-5-5",
		Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, CostUSD: 0.5, Requests: 6,
	}}
	if !reflect.DeepEqual(got.Usage, want) {
		t.Errorf("usage\n got %+v\nwant %+v, with no start", got.Usage, want)
	}
}

// The start of a call added to a minute from before starts were kept is not
// the earliest of the minute's, which nothing knows.
func TestSQLite_AMinuteWithAnUnknownStartKeepsNone(t *testing.T) {
	s := openFirstSchema(t)
	call := domain.APIRequest{At: crashT0.Add(30 * time.Second), Session: "s1", Model: "claude-opus-5-5", CostUSD: 1, DurationMS: 10_000}
	if err := s.AddUsage(t.Context(), "/home/dev/.claude", call); err != nil {
		t.Fatalf("AddUsage: %v", err)
	}

	got := loadAll(t, s).Usage

	if len(got) != 1 || !got[0].BeganAt.IsZero() || got[0].Requests != 7 || got[0].CostUSD != 1.5 {
		t.Errorf("usage %+v, want the row's seven calls with no start", got)
	}
}
