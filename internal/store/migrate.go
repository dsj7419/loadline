package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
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

	// A session's name is never kept: it may be a title Claude Code writes from
	// the user's first prompt, and the history holds no trace of a prompt. Later
	// versions neither read nor write the column; the names an earlier version
	// wrote still lie in freed pages, which the next step clears.
	`ALTER TABLE sessions DROP COLUMN name;

	PRAGMA user_version = 4;`,
}

const (
	// columnDropped is the version at which the name column is gone.
	columnDropped = 4
	// rewritten is the version at which the file has been rebuilt, so no page
	// of a dropped name survives in the space an old row left behind.
	rewritten = 5
)

const readVersionSQL = `PRAGMA user_version`

// migrate brings db's file and schema up to date: it turns the database to
// write-ahead logging, applies each schema step it lacks in a transaction of
// its own, and then, outside a transaction, rebuilds the file to clear any
// dropped name. It refuses a database a newer Loadline migrated further before
// it changes anything, the file's journal mode included. Another process may
// migrate the same database at once: each step reads the version again once it
// holds the write lock, and skips what the other applied. rewriteFailed is set
// when the schema is current but the rebuild could not finish, so the caller
// can report it and the next start redoes it.
func migrate(ctx context.Context, db *sql.DB) (rewriteFailed error, err error) {
	version, err := schemaVersion(ctx, db)
	if err != nil {
		return nil, err
	}
	if version > rewritten {
		return nil, fmt.Errorf("%w: its schema is version %d, and this one knows up to %d", ErrNewerSchema, version, rewritten)
	}
	if err := useWAL(ctx, db); err != nil {
		return nil, err
	}
	for i := version; i < len(migrations); i++ {
		if err := applyStep(ctx, db, i+1); err != nil {
			return nil, err
		}
	}
	if version >= rewritten {
		return nil, nil
	}
	return rewrite(ctx, db)
}

const (
	vacuumSQL     = `VACUUM`
	checkpointSQL = `PRAGMA wal_checkpoint(TRUNCATE)`
)

// rewrite rebuilds the file with VACUUM, so no dropped name survives in the
// space an old row left, then empties the log; only once both are done does it
// mark the file rewritten. A reader holding either off, an interruption, or a
// failure such as a full disk leaves the mark unset, so the next start redoes
// it. It returns the failure, if any, for the caller to report; a reader that
// held it off is no failure, only a retry.
func rewrite(ctx context.Context, db *sql.DB) (rewriteFailed error, err error) {
	if testHookRewrite != nil {
		if failed := testHookRewrite(); failed != nil {
			return failed, nil
		}
	}
	if _, err := db.ExecContext(ctx, vacuumSQL); err != nil {
		if isBusy(err) {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("rebuild the database: %w", err)
		}
		return fmt.Errorf("rebuild the database: %w", err), nil
	}
	busy, err := checkpoint(ctx, db)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, nil
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, rewritten)); err != nil {
		return nil, err
	}
	return nil, nil
}

// testHookRewrite, when a test sets it and it returns non-nil, is the failure
// rewrite reports in place of rebuilding the file.
var testHookRewrite func() error

// checkpoint empties the write-ahead log into the database file, so no page it
// holds is left outside the file. A connection reading the log holds the
// truncation off; that is waited out, as the switch to write-ahead logging is,
// and reported as busy rather than failed, since the data is safe without it.
func checkpoint(ctx context.Context, db *sql.DB) (busy bool, err error) {
	deadline := time.Now().Add(busyTimeout)
	for {
		var held, logPages, checkpointed int
		if err := db.QueryRowContext(ctx, checkpointSQL).Scan(&held, &logPages, &checkpointed); err != nil {
			return false, fmt.Errorf("checkpoint the write-ahead log: %w", err)
		}
		if held == 0 {
			return false, nil
		}
		if !time.Now().Before(deadline) {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, fmt.Errorf("checkpoint the write-ahead log: %w", ctx.Err())
		case <-time.After(busyRetryEvery):
		}
	}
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
