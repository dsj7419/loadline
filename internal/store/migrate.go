package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNewerSchema is the error Open returns for a database that a newer
// Loadline has migrated beyond the schema this one knows.
var ErrNewerSchema = errors.New("the history database was written by a newer loadline")

// migrations build the schema step by step. The database's user_version is
// the number of steps applied, and each step sets it to its own number, as
// its last statement, inside the transaction that applies it. A step, once
// released, never changes: a change to the schema is a new step.
var migrations = []string{
	`CREATE TABLE accounts (
		dir                 TEXT PRIMARY KEY,
		label               TEXT NOT NULL,
		email               TEXT NOT NULL,
		plan                TEXT NOT NULL,
		org                 TEXT NOT NULL,
		auth                TEXT NOT NULL,
		probed_at           INTEGER,
		five_hour_pct       REAL,
		five_hour_resets_at INTEGER,
		seven_day_pct       REAL,
		seven_day_resets_at INTEGER,
		limits_observed_at  INTEGER
	) STRICT;

	CREATE TABLE sessions (
		id             TEXT PRIMARY KEY,
		dir            TEXT NOT NULL,
		kind           TEXT NOT NULL,
		pid            INTEGER NOT NULL,
		name           TEXT NOT NULL,
		project_dir    TEXT NOT NULL,
		state          TEXT NOT NULL,
		wait_reason    TEXT NOT NULL,
		end_reason     TEXT NOT NULL,
		state_at       INTEGER,
		started_at     INTEGER,
		last_seen_at   INTEGER,
		last_status_at INTEGER,
		ended_at       INTEGER,
		lost           INTEGER NOT NULL,
		subagents      INTEGER NOT NULL,
		subagent_ids   TEXT NOT NULL,
		metrics_json   TEXT NOT NULL
	) STRICT;

	CREATE TABLE state_changes (
		id      INTEGER PRIMARY KEY,
		session TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
		at      INTEGER,
		state   TEXT NOT NULL,
		reason  TEXT NOT NULL
	) STRICT;
	CREATE INDEX state_changes_by_session ON state_changes (session, at);

	CREATE TABLE limit_samples (
		dir       TEXT NOT NULL,
		window    TEXT NOT NULL CHECK (window IN ('five_hour', 'seven_day')),
		at        INTEGER NOT NULL,
		used_pct  REAL NOT NULL,
		resets_at INTEGER
	) STRICT;
	CREATE INDEX limit_samples_by_window ON limit_samples (dir, window, at);

	CREATE TABLE usage_minutes (
		minute      INTEGER NOT NULL,
		session     TEXT NOT NULL,
		model       TEXT NOT NULL,
		dir         TEXT NOT NULL,
		input       INTEGER NOT NULL,
		output      INTEGER NOT NULL,
		cache_read  INTEGER NOT NULL,
		cache_write INTEGER NOT NULL,
		cost_usd    REAL NOT NULL,
		requests    INTEGER NOT NULL,
		PRIMARY KEY (minute, session, model)
	) STRICT;

	PRAGMA user_version = 1;`,

	// began_at is when the earliest of the row's calls began. It is NULL
	// when that is not known, as in the rows written before this step.
	`ALTER TABLE usage_minutes ADD COLUMN began_at INTEGER;

	PRAGMA user_version = 2;`,

	// A row is where the count behind an account's value per percent stands:
	// the weekly reading it began at, the latest one it has counted, with when
	// the response behind that came, and what the calls between the two and
	// those since the latest cost. A sum over usage_minutes cannot give those
	// costs back: calls from before and after a reading share its minute, and
	// one made on credits can share a row with one that was not.
	`CREATE TABLE value_bases (
		dir             TEXT PRIMARY KEY,
		resets_at       INTEGER NOT NULL,
		at              INTEGER NOT NULL,
		used_pct        REAL NOT NULL,
		latest_at       INTEGER NOT NULL,
		latest_fresh_as INTEGER NOT NULL,
		latest_used_pct REAL NOT NULL,
		spend_usd       REAL NOT NULL,
		waiting_usd     REAL NOT NULL
	) STRICT;

	PRAGMA user_version = 3;`,

	// A session's name is no longer kept (see upsertSessionSQL). Versions before
	// this step left what they deleted in the file, so the table asks Rebuild to
	// clear it out.
	`ALTER TABLE sessions DROP COLUMN name;
	CREATE TABLE rebuild_pending (pending INTEGER) STRICT;

	PRAGMA user_version = 4;`,

	// Set on a row none of whose calls shows its account to be on credits. The
	// rows already there do not say, and stay taken as before.
	`ALTER TABLE usage_minutes ADD COLUMN no_credit_sign INTEGER NOT NULL DEFAULT 0;

	PRAGMA user_version = 5;`,

	// The account is part of the key, as a session can use two accounts within a
	// minute. SQLite changes a key only by way of a new table. The rows keep their
	// order, in which the tracker sums them.
	`CREATE TABLE usage_minutes_by_account (
		minute         INTEGER NOT NULL,
		session        TEXT NOT NULL,
		model          TEXT NOT NULL,
		dir            TEXT NOT NULL,
		input          INTEGER NOT NULL,
		output         INTEGER NOT NULL,
		cache_read     INTEGER NOT NULL,
		cache_write    INTEGER NOT NULL,
		cost_usd       REAL NOT NULL,
		requests       INTEGER NOT NULL,
		began_at       INTEGER,
		no_credit_sign INTEGER NOT NULL,
		PRIMARY KEY (minute, session, model, dir)
	) STRICT;
	INSERT INTO usage_minutes_by_account SELECT * FROM usage_minutes ORDER BY rowid;
	DROP TABLE usage_minutes;
	ALTER TABLE usage_minutes_by_account RENAME TO usage_minutes;

	PRAGMA user_version = 6;`,

	// spend_at is when a status line last reported the spend limit, and
	// spend_low_since when the reports began to show most of it spent. A window's
	// fresh_as is when the response behind its reading came, at the latest, and its
	// ahead_since when its usage came on pace to reach the limit before it resets.
	// Each is NULL when there is none or it is not known.
	//
	// A row of session_processes is what a process of a session last reported, and
	// when the newest response known of it came. After a restart, a line that says
	// the same again brings no news.
	`ALTER TABLE accounts ADD COLUMN spend_at INTEGER;
	ALTER TABLE accounts ADD COLUMN spend_used_usd REAL;
	ALTER TABLE accounts ADD COLUMN spend_limit_usd REAL;
	ALTER TABLE accounts ADD COLUMN spend_resets_at INTEGER;
	ALTER TABLE accounts ADD COLUMN spend_low_since INTEGER;
	ALTER TABLE accounts ADD COLUMN five_hour_fresh_as INTEGER;
	ALTER TABLE accounts ADD COLUMN seven_day_fresh_as INTEGER;
	ALTER TABLE accounts ADD COLUMN five_hour_ahead_since INTEGER;
	ALTER TABLE accounts ADD COLUMN seven_day_ahead_since INTEGER;

	CREATE TABLE session_processes (
		session             TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
		pid                 INTEGER NOT NULL,
		api_ms              INTEGER NOT NULL,
		responded_at        INTEGER,
		five_hour_pct       REAL,
		five_hour_resets_at INTEGER,
		seven_day_pct       REAL,
		seven_day_resets_at INTEGER,
		PRIMARY KEY (session, pid)
	) STRICT;

	PRAGMA user_version = 7;`,
}

const readVersionSQL = `PRAGMA user_version`

// migrate brings db's file and schema up to date: it turns the database to
// write-ahead logging, and applies each step of the schema it lacks in a
// transaction of its own. It refuses a database a newer Loadline migrated
// further before it changes anything, the file's journal mode included.
// Another process may migrate the same database at once: each step reads
// the version again once it holds the write lock, and skips what the other
// applied.
func migrate(ctx context.Context, db *sql.DB) error {
	version, err := schemaVersion(ctx, db)
	if err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("%w: its schema is version %d, and this one knows up to %d", ErrNewerSchema, version, len(migrations))
	}
	if err := useWAL(ctx, db); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		if err := applyStep(ctx, db, i+1); err != nil {
			return err
		}
	}
	return nil
}

func applyStep(ctx context.Context, db *sql.DB, step int) error {
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		version, err := schemaVersion(ctx, tx)
		if err != nil {
			return err
		}
		if version >= step {
			return nil
		}
		if _, err := tx.ExecContext(ctx, migrations[step-1]); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		if version, err = schemaVersion(ctx, tx); err != nil {
			return err
		}
		if version != step {
			return fmt.Errorf("the schema was left at version %d", version)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("migration %d: %w", step, err)
	}
	return nil
}

// queryRower is a database or a transaction.
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func schemaVersion(ctx context.Context, q queryRower) (int, error) {
	var version int
	if err := q.QueryRowContext(ctx, readVersionSQL).Scan(&version); err != nil {
		return 0, fmt.Errorf("read the schema version: %w", err)
	}
	return version, nil
}
