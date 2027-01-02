package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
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

// writeHistory makes the database at path with statements alone.
func writeHistory(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	for _, s := range statements {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

// openFirstSchema opens a database that the first version of the schema
// left, holding firstSchemaRows.
func openFirstSchema(t *testing.T) *SQLite {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loadline.db")
	writeHistory(t, path, migrations[0], firstSchemaRows)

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

// fifthSchemaUsage is a minute of usage as the fifth version of the schema held
// it, one row for each model, and one with a start not known.
const fifthSchemaUsage = `
	INSERT INTO usage_minutes (
		minute, session, model, dir, input, output, cache_read, cache_write, cost_usd, requests, began_at, no_credit_sign
	) VALUES
		(1795284000000, 's1', 'claude-opus-5-5', '/home/dev/.claude-b', 1, 2, 3, 4, 0.5, 6, 1795283990000, 0),
		(1795284000000, 's1', 'claude-haiku-5-5', '/home/dev/.claude', 7, 8, 9, 10, 0.25, 0, NULL, 1);`

func TestOpen_KeepsTheUsageOfAnEarlierVersion(t *testing.T) {
	stored := func(name string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			t.Helper()
			if err := os.CopyFS(filepath.Dir(path), os.DirFS(filepath.Join("testdata", "history-0.1.1", name))); err != nil {
				t.Fatal(err)
			}
		}
	}
	first := []tracker.UsageRow{{
		Minute: time.UnixMilli(1798531140000).UTC(), Dir: `z:\work\.claude`, Session: "s1", Model: "claude-opus-5-5",
		Input: 5000, Output: 900, CacheRead: 50000, CacheWrite: 450, CostUSD: 1.5, Requests: 1,
	}}
	for name, tt := range map[string]struct {
		put  func(t *testing.T, path string)
		want []tracker.UsageRow
	}{
		"0.1.1's, its server stopped":    {put: stored("stopped"), want: first},
		"0.1.1's, its server ended hard": {put: stored("ended-hard"), want: first},
		"the fifth schema's": {
			put: func(t *testing.T, path string) {
				t.Helper()
				writeHistory(t, path, append(migrations[:5:5], fifthSchemaUsage)...)
			},
			want: []tracker.UsageRow{
				{
					Minute: crashT0, BeganAt: crashT0.Add(-10 * time.Second), Dir: "/home/dev/.claude-b", Session: "s1", Model: "claude-opus-5-5",
					Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, CostUSD: 0.5, Requests: 6,
				},
				{
					Minute: crashT0, Dir: "/home/dev/.claude", Session: "s1", Model: "claude-haiku-5-5",
					Input: 7, Output: 8, CacheRead: 9, CacheWrite: 10, CostUSD: 0.25, NoCreditSign: true,
				},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "loadline.db")
			tt.put(t, path)

			s, err := Open(t.Context(), path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Cleanup(func() { _ = s.Close() })

			if got := loadAll(t, s).Usage; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("usage\n got %+v\nwant %+v", got, tt.want)
			}
		})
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

// That its context ended is what the caller has to know (see whyDone).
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

// secondSchemaRows are rows in every table as the second version of the
// schema held them: two accounts, one with its windows, a session that waits
// and one that ended, samples of both windows, and usage with a start and
// without.
const secondSchemaRows = `
	INSERT INTO accounts VALUES
		('/home/dev/.claude', 'Main', 'dev@example.com', 'max', 'Example Org', 'subscription', 1795283400000,
			12.5, 1795294800000, 61.25, 1795629600000, 1795283970000),
		('/home/dev/.claude-b', 'B', '', '', '', 'unknown', NULL, NULL, NULL, NULL, NULL, NULL);
	INSERT INTO sessions VALUES
		('s1', '/home/dev/.claude', 'interactive', 4242, 'copper-lantern', '/srv/acme/harbor-api', 'needs_you', 'permission prompt', '',
			1795283940000, 1795276800000, 1795283995000, 1795283990000, NULL, 0, 1, '{"running":["agent-1"],"stopped":[]}', '{"model":"Opus 5.5","costUSD":4.125}'),
		('s2', '/home/dev/.claude-b', 'background', 0, '', '', 'ended', '', 'lost',
			1795283000000, 1795280000000, 1795283000000, NULL, 1795283000000, 1, 0, '{"running":[],"stopped":[]}', '{}');
	INSERT INTO state_changes (session, at, state, reason) VALUES
		('s1', 1795276800000, 'starting', ''), ('s1', 1795283940000, 'needs_you', 'permission prompt'), ('s2', 1795283000000, 'ended', 'lost');
	INSERT INTO limit_samples VALUES
		('/home/dev/.claude', 'five_hour', 1795283970000, 12.5, 1795294800000),
		('/home/dev/.claude', 'seven_day', 1795283910000, 61, 1795629600000),
		('/home/dev/.claude', 'seven_day', 1795283970000, 61.25, NULL);
	INSERT INTO usage_minutes (
		minute, session, model, dir, input, output, cache_read, cache_write, cost_usd, requests, began_at
	) VALUES
		(1795283940000, 's1', 'claude-opus-5-5', '/home/dev/.claude', 1200, 340, 56000, 7800, 0.4275, 2, 1795283915000),
		(1795283940000, 's1', 'claude-haiku-5-5', '/home/dev/.claude', 1, 2, 3, 4, 0.5, 6, NULL);`

// secondSchemaTables are the tables of the second version of the schema, and
// changedColumns those of their columns that a later one dropped or added.
var (
	secondSchemaTables = []string{"accounts", "sessions", "state_changes", "limit_samples", "usage_minutes"}
	changedColumns     = []string{
		"name", "no_credit_sign", "spend_at", "spend_used_usd", "spend_limit_usd", "spend_resets_at", "spend_low_since",
		"five_hour_fresh_as", "seven_day_fresh_as", "five_hour_ahead_since", "seven_day_ahead_since",
	}
)

// rowsOf returns every row of each of tables, in the order they were written,
// with every column in its text form but the changedColumns.
func rowsOf(t *testing.T, db *sql.DB, tables []string) map[string][]string {
	t.Helper()
	kept := make(map[string][]string)
	for _, table := range tables {
		rows, err := db.QueryContext(t.Context(), `SELECT * FROM `+table+` ORDER BY rowid`) //nolint:gosec // G202: the names are this file's own
		if err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatalf("read the columns of %s: %v", table, err)
		}
		for rows.Next() {
			values, into := make([]any, len(columns)), make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				t.Fatalf("read a row of %s: %v", table, err)
			}
			var row []string
			for i, column := range columns {
				if !slices.Contains(changedColumns, column) {
					row = append(row, fmt.Sprintf("%s=%v", column, values[i]))
				}
			}
			kept[table] = append(kept[table], strings.Join(row, " "))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
	}
	return kept
}

// secondSchemaHistory is the path of a history that the second version of the
// schema left, holding secondSchemaRows, and its rows.
func secondSchemaHistory(t *testing.T) (path string, rows map[string][]string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "loadline.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	for _, statements := range []string{migrations[0], migrations[1], secondSchemaRows} {
		if _, err := db.ExecContext(t.Context(), statements); err != nil {
			t.Fatalf("write the second schema: %v", err)
		}
	}
	rows = rowsOf(t, db, secondSchemaTables)
	for _, table := range secondSchemaTables {
		if len(rows[table]) < 2 {
			t.Fatalf("%s holds %d rows before the migration, want some to lose", table, len(rows[table]))
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	return path, rows
}

// A program that stops partway through a step leaves the version before it as it
// was. Several that then open it at once bring it up to date between them, and
// lose no row.
func TestOpen_ManyAtOnceAfterAMigrationWasCutShort(t *testing.T) {
	for step := 3; step <= len(migrations); step++ {
		t.Run(fmt.Sprintf("the step to version %d", step), func(t *testing.T) {
			path, before := secondSchemaHistory(t)
			db, err := sql.Open("sqlite", path+connOptions)
			if err != nil {
				t.Fatalf("open %s: %v", path, err)
			}
			defer func() { _ = db.Close() }()
			for done := 3; done < step; done++ {
				if err := applyStep(t.Context(), db, done); err != nil {
					t.Fatal(err)
				}
			}
			stopped := errors.New("stopped")
			if err := inTx(t.Context(), db, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(t.Context(), migrations[step-1]); err != nil {
					return err
				}
				return stopped
			}); !errors.Is(err, stopped) {
				t.Fatalf("the step ended with %v, want it cut short", err)
			}
			if version, err := schemaVersion(t.Context(), db); err != nil || version != step-1 {
				t.Errorf("version %d, %v after the step was cut short, want %d", version, err, step-1)
			}

			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					s, err := Open(t.Context(), path)
					if err != nil {
						t.Errorf("Open: %v", err)
						return
					}
					_ = s.Close()
				})
			}
			wg.Wait()

			if version, err := schemaVersion(t.Context(), db); err != nil || version != len(migrations) {
				t.Errorf("version %d, %v, want %d", version, err, len(migrations))
			}
			if after := rowsOf(t, db, secondSchemaTables); !reflect.DeepEqual(after, before) {
				t.Errorf("rows after the migration\n got %v\nwant %v", after, before)
			}
		})
	}
}

// A history the second version of the schema holds keeps every row as it is,
// and can keep a value base from then on.
func TestOpen_KeepsEveryRowOfTheSecondSchema(t *testing.T) {
	path, before := secondSchemaHistory(t)

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if after := rowsOf(t, s.db, secondSchemaTables); !reflect.DeepEqual(after, before) {
		t.Errorf("rows after the migration\n got %v\nwant %v", after, before)
	}
	if got := loadAll(t, s); len(got.Accounts) != 2 || len(got.Sessions) != 2 || len(got.Usage) != 2 || len(got.ValueBases) != 0 {
		t.Errorf("restored %+v, want both accounts, both sessions, both usage rows and no value base", got)
	}
	for _, a := range loadAll(t, s).Accounts {
		if a.Spend != (domain.SpendReport{}) {
			t.Errorf("account %s has the spend limit %+v, want none", a.Dir, a.Spend)
		}
	}
	for _, row := range loadAll(t, s).Usage {
		if row.NoCreditSign {
			t.Errorf("usage %+v is no sign of credits, want it taken as one, as before", row)
		}
	}
	resetsAt := crashT0.Add(96 * time.Hour)
	base := tracker.ValueBase{
		Reading:    domain.Sample{At: crashT0, UsedPct: 61.25, ResetsAt: resetsAt},
		SpendUSD:   1.5,
		Latest:     tracker.CountedReading{At: crashT0.Add(time.Hour), FreshAs: crashT0.Add(time.Minute), UsedPct: 70},
		WaitingUSD: 0.25,
	}
	if err := s.SetValueBase(t.Context(), "/home/dev/.claude", base); err != nil {
		t.Fatalf("SetValueBase: %v", err)
	}
	if got := loadAll(t, s).ValueBases["/home/dev/.claude"]; got != base {
		t.Errorf("value base %+v, want %+v", got, base)
	}
}
