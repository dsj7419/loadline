package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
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
	if err != nil || skipped != (Skipped{}) {
		t.Fatalf("Load skipped %+v and returned %v, want every row", skipped, err)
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

// newDB returns a new database, migrated, with its one connection.
func newDB(t *testing.T) *sql.DB {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.db
}

// finds is how a caller of inTx finds that its transaction is over.
var finds = map[string]func(context.Context, *sql.Tx) error{
	"by a statement": func(ctx context.Context, tx *sql.Tx) error {
		_, err := schemaVersion(ctx, tx)
		return err
	},
	"by the commit": func(context.Context, *sql.Tx) error { return nil },
}

// A context that ends within a transaction has it rolled back, and a
// statement or the commit then learns only that it is over. That its context
// ended is what the caller has to know.
func TestInTx_SaysThatItsContextEnded(t *testing.T) {
	for name, find := range finds {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			db := newDB(t)

			err := inTx(ctx, db, func(tx *sql.Tx) error {
				cancel()
				// The database's one connection is free again once the
				// rollback is done.
				if err := db.PingContext(t.Context()); err != nil {
					t.Fatalf("wait for the rollback: %v", err)
				}
				return find(t.Context(), tx)
			})

			if !errors.Is(err, context.Canceled) {
				t.Errorf("inTx = %v, want context.Canceled", err)
			}
		})
	}
}

// A transaction that was over for another reason is a mistake to report as
// it is.
func TestInTx_OfAFinishedTransactionSaysSo(t *testing.T) {
	for name, find := range finds {
		t.Run(name, func(t *testing.T) {
			err := inTx(t.Context(), newDB(t), func(tx *sql.Tx) error {
				if err := tx.Rollback(); err != nil {
					t.Fatalf("Rollback: %v", err)
				}
				return find(t.Context(), tx)
			})

			if !errors.Is(err, sql.ErrTxDone) {
				t.Errorf("inTx = %v, want sql.ErrTxDone", err)
			}
		})
	}
}

// A commit that fails for a reason of its own keeps that reason.
func TestInTx_KeepsTheReasonItsCommitFailedFor(t *testing.T) {
	err := inTx(t.Context(), newDB(t), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `
			PRAGMA defer_foreign_keys = ON;
			INSERT INTO state_changes (session, state, reason) VALUES ('no such session', '', '');`)
		if err != nil {
			t.Fatalf("break a foreign key: %v", err)
		}
		return nil
	})

	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Errorf("inTx over a broken foreign key = %v, want that reason", err)
	}
}

// So does a write that fails, even when the context has ended by then.
func TestInTx_KeepsTheReasonItsWriteFailedFor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	broken := errors.New("disk I/O error")

	err := inTx(ctx, newDB(t), func(*sql.Tx) error {
		cancel()
		return broken
	})

	if !errors.Is(err, broken) || errors.Is(err, context.Canceled) {
		t.Errorf("inTx = %v, want %v", err, broken)
	}
}
