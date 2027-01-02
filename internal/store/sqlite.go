package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	// The pure-Go SQLite driver, registered as "sqlite": the binary stays
	// free of cgo.
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/tracker"
)

// maxCount is the largest token count an INTEGER column holds.
const maxCount int64 = math.MaxInt64

// connOptions configure every connection. It waits up to busyTimeout for
// another's lock. It syncs as often as write-ahead logging needs to stay whole
// through a power cut, though one may undo the last commits. It enforces
// foreign keys. A write transaction takes the write lock as it begins, so that
// none fails partway for want of it. What is deleted is overwritten, as it
// would stay readable in the file otherwise; FAST, the cheaper form of that,
// leaves the pages that a prune empties as they were.
const connOptions = "?_txlock=immediate&_busy_timeout=5000&_foreign_keys=1&_synchronous=NORMAL&_pragma=secure_delete(ON)"

const (
	// busyTimeout is connOptions' _busy_timeout.
	busyTimeout = 5 * time.Second
	// busyRetryEvery spaces the tries of what SQLite will not wait for.
	busyRetryEvery = 10 * time.Millisecond
	// closeWait bounds how long closing the database waits for a
	// transaction at work. One whose context ended is over long before.
	closeWait = 2 * time.Second
)

const useWALSQL = `PRAGMA journal_mode = WAL`

// useWAL turns the database to write-ahead logging, so that a reader never
// waits on the writer. The switch needs the database to itself and, unlike
// SQLite's other locks, does not wait for it under the busy timeout, so it is
// tried again until busyTimeout has passed. A file system that cannot hold the
// log leaves the database in the mode it had, which works as well, only with
// more waiting.
func useWAL(ctx context.Context, db *sql.DB) error {
	deadline := time.Now().Add(busyTimeout)
	for {
		var mode string
		err := db.QueryRowContext(ctx, useWALSQL).Scan(&mode)
		if err == nil {
			return nil
		}
		if !isBusy(err) || !time.Now().Before(deadline) {
			return fmt.Errorf("switch to write-ahead logging: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("switch to write-ahead logging: %w", ctx.Err())
		case <-time.After(busyRetryEvery):
		}
	}
}

// isBusy reports whether err is SQLite's SQLITE_BUSY, in any of its forms.
func isBusy(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_BUSY
}

// SQLite is the history database. It is safe for concurrent use: it holds
// one connection, which its calls take turns on.
type SQLite struct {
	db *sql.DB
}

// Open opens the database at path, creating it and its directory as
// needed, both private to the user, and migrates its schema. A database
// that a newer Loadline migrated further is refused with ErrNewerSchema,
// its schema left as it is.
func Open(ctx context.Context, path string) (*SQLite, error) {
	s, err := open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("open history %s: %w", path, err)
	}
	return s, nil
}

func open(ctx context.Context, path string) (*SQLite, error) {
	// The driver reads everything after a '?' as its options.
	if strings.ContainsRune(path, '?') {
		return nil, errors.New("the path holds a '?'")
	}
	if err := createPrivate(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+connOptions)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	// One connection serializes the writes of this process, which then
	// never contend with each other for SQLite's single write lock.
	db.SetMaxOpenConns(1)
	if err := migrate(ctx, db); err != nil {
		_ = closeDB(ctx, db)
		return nil, err
	}
	return &SQLite{db: db}, nil
}

// createPrivate creates the file at path, and its directory, readable by
// the user alone, and makes an existing file so. SQLite gives its
// write-ahead log the database file's mode.
func createPrivate(path string) error {
	if err := fsperm.MkdirAll(filepath.Dir(path)); err != nil {
		return fmt.Errorf("create the directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("create the file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("create the file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("make the file private: %w", err)
	}
	return nil
}

// Close closes the database. The file is closed once it returns, unless a
// transaction goes on for longer than closeWait.
func (s *SQLite) Close() error {
	if err := closeDB(context.Background(), s.db); err != nil {
		return fmt.Errorf("close history: %w", err)
	}
	return nil
}

// closeDB closes db once its one connection is free, whether ctx has ended or
// not. When a transaction's context ends, database/sql rolls it back on a
// goroutine of its own, which can outlast the call that began it. sql.DB.Close
// does not wait for that: it leaves the connection to be closed later.
func closeDB(ctx context.Context, db *sql.DB) error {
	// Without a connection there is nothing to wait for, and asking for one
	// would make it. On a locked database that takes all of busyTimeout: the
	// driver does not heed the context while it connects.
	if db.Stats().OpenConnections == 0 {
		return db.Close()
	}
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer cancel()
	if conn, err := db.Conn(wait); err == nil {
		_ = conn.Close()
	}
	return db.Close()
}

// inTx runs write in a transaction, which it commits when write succeeds.
func inTx(ctx context.Context, db *sql.DB, write func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := write(tx); err != nil {
		_ = tx.Rollback()
		return whyDone(ctx, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", whyDone(ctx, err))
	}
	return nil
}

// whyDone returns err, the error of a transaction begun on ctx, or ctx's own
// when that is the reason for it. Once ctx ends, database/sql rolls the
// transaction back, and all that a statement or the commit may then learn is
// that the transaction is over.
func whyDone(ctx context.Context, err error) error {
	if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

const (
	// The session's name is left out: when the user gave none, it is a title
	// Claude Code writes from their first prompt, and no prompt goes to disk.
	upsertSessionSQL = `INSERT INTO sessions (
		id, dir, kind, pid, project_dir, state, wait_reason, end_reason,
		state_at, started_at, last_seen_at, last_status_at, ended_at,
		lost, subagents, subagent_ids, metrics_json
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (id) DO UPDATE SET
		dir = excluded.dir, kind = excluded.kind, pid = excluded.pid,
		project_dir = excluded.project_dir, state = excluded.state, wait_reason = excluded.wait_reason,
		end_reason = excluded.end_reason, state_at = excluded.state_at, started_at = excluded.started_at,
		last_seen_at = excluded.last_seen_at, last_status_at = excluded.last_status_at,
		ended_at = excluded.ended_at, lost = excluded.lost, subagents = excluded.subagents,
		subagent_ids = excluded.subagent_ids, metrics_json = excluded.metrics_json`

	insertStateChangeSQL = `INSERT INTO state_changes (session, at, state, reason) VALUES (?, ?, ?, ?)`

	deleteLastStateChangeSQL = `DELETE FROM state_changes WHERE id = (SELECT MAX(id) FROM state_changes WHERE session = ?)`

	upsertAccountSQL = `INSERT INTO accounts (
		dir, label, email, plan, org, auth, probed_at,
		five_hour_pct, five_hour_resets_at, seven_day_pct, seven_day_resets_at, limits_observed_at,
		five_hour_fresh_as, seven_day_fresh_as, five_hour_ahead_since, seven_day_ahead_since,
		spend_at, spend_used_usd, spend_limit_usd, spend_resets_at, spend_low_since
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (dir) DO UPDATE SET
		label = excluded.label, email = excluded.email, plan = excluded.plan, org = excluded.org,
		auth = excluded.auth, probed_at = excluded.probed_at,
		five_hour_pct = excluded.five_hour_pct, five_hour_resets_at = excluded.five_hour_resets_at,
		seven_day_pct = excluded.seven_day_pct, seven_day_resets_at = excluded.seven_day_resets_at,
		limits_observed_at = excluded.limits_observed_at,
		five_hour_fresh_as = excluded.five_hour_fresh_as, seven_day_fresh_as = excluded.seven_day_fresh_as,
		five_hour_ahead_since = excluded.five_hour_ahead_since, seven_day_ahead_since = excluded.seven_day_ahead_since,
		spend_at = excluded.spend_at, spend_used_usd = excluded.spend_used_usd, spend_limit_usd = excluded.spend_limit_usd,
		spend_resets_at = excluded.spend_resets_at, spend_low_since = excluded.spend_low_since`

	insertSampleSQL = `INSERT INTO limit_samples (dir, window, at, used_pct, resets_at) VALUES (?, ?, ?, ?, ?)`

	// A sum of counts too large for its column stops at maxCount, the
	// eleventh parameter: SQLite turns a sum that overflows into a float,
	// which an INTEGER column refuses. A row whose start is not known keeps
	// none, as min of a NULL is NULL: the new call may not be its earliest.
	addUsageSQL = `INSERT INTO usage_minutes (
		minute, session, model, dir, input, output, cache_read, cache_write, cost_usd, began_at, requests, no_credit_sign
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?12, ?13)
	ON CONFLICT (minute, session, model, dir) DO UPDATE SET
		input = min(input + excluded.input, ?11), output = min(output + excluded.output, ?11),
		cache_read = min(cache_read + excluded.cache_read, ?11), cache_write = min(cache_write + excluded.cache_write, ?11),
		cost_usd = cost_usd + excluded.cost_usd, began_at = min(began_at, excluded.began_at), requests = requests + excluded.requests,
		no_credit_sign = min(no_credit_sign, excluded.no_credit_sign)`

	setValueBaseSQL = `INSERT INTO value_bases (
		dir, resets_at, at, used_pct, latest_at, latest_fresh_as, latest_used_pct, spend_usd, waiting_usd
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (dir) DO UPDATE SET
		resets_at = excluded.resets_at, at = excluded.at, used_pct = excluded.used_pct,
		latest_at = excluded.latest_at, latest_fresh_as = excluded.latest_fresh_as, latest_used_pct = excluded.latest_used_pct,
		spend_usd = excluded.spend_usd, waiting_usd = excluded.waiting_usd`

	setProcessSQL = `INSERT INTO session_processes (
		session, pid, api_ms, responded_at, five_hour_pct, five_hour_resets_at, seven_day_pct, seven_day_resets_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (session, pid) DO UPDATE SET
		api_ms = excluded.api_ms, responded_at = excluded.responded_at,
		five_hour_pct = excluded.five_hour_pct, five_hour_resets_at = excluded.five_hour_resets_at,
		seven_day_pct = excluded.seven_day_pct, seven_day_resets_at = excluded.seven_day_resets_at`
)

// upsertSession stores the session as it now stands, and a state change when
// its state differs from the stored one or the session is new. It stores
// neither when the history holds a row of the session that this version cannot
// read: that row is kept for a version that can, and a state change beside it
// would no longer fit it.
func upsertSession(ctx context.Context, tx *sql.Tx, s domain.Session) error {
	state, err := textOf(s.State)
	if err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}
	kind, err := textOf(s.Kind)
	if err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}
	subagentIDs, err := encodeSubagentIDs(s.SubagentIDs())
	if err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}
	metrics, err := encodeMetrics(s.Metrics)
	if err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}

	l := &loader{tx: tx}
	stored, err := l.sessions(ctx, sessionSQL, s.ID)
	if err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}
	if l.skipped.Sessions > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, upsertSessionSQL,
		s.ID, s.Dir, kind, s.PID, s.ProjectDir, state, s.WaitReason, s.EndReason,
		millis(stateSince(s)), millis(s.StartedAt), millis(s.LastSeenAt), millis(s.LastStatusAt), millis(s.EndedAt),
		s.Lost, s.Subagents, subagentIDs, metrics,
	); err != nil {
		return fmt.Errorf("store session %s: %w", s.ID, err)
	}
	if len(stored) > 0 && stored[0].State == s.State {
		if !stored[0].Lost {
			return nil
		}
		// An end that comes in after the loss takes its place.
		if _, err := tx.ExecContext(ctx, deleteLastStateChangeSQL, s.ID); err != nil {
			return fmt.Errorf("store the end of session %s: %w", s.ID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, insertStateChangeSQL, s.ID, millis(s.StateAt), state, cmp.Or(s.WaitReason, s.EndReason)); err != nil {
		return fmt.Errorf("store a state change of session %s: %w", s.ID, err)
	}
	return nil
}

// stateSince is the time kept as that of the state of s. For a session that needs
// its user it is that of the newest wait, by which a page knows the alert.
func stateSince(s domain.Session) time.Time {
	if s.State == domain.StateNeedsYou {
		return s.WaitingSince()
	}
	return s.StateAt
}

// upsertAccount stores the account as it now stands, unless the history holds
// a row of it that this version cannot read: that one is kept, for a version
// that can.
func upsertAccount(ctx context.Context, tx *sql.Tx, a domain.Account) error {
	auth, err := textOf(a.Auth)
	if err != nil {
		return fmt.Errorf("store account %s: %w", a.Dir, err)
	}
	l := &loader{tx: tx}
	if _, err := l.accounts(ctx, accountSQL, a.Dir); err != nil {
		return fmt.Errorf("store account %s: %w", a.Dir, err)
	}
	if l.skipped.Accounts > 0 {
		return nil
	}
	fiveHourPct, fiveHourResets := windowColumns(a.Limits.FiveHour)
	sevenDayPct, sevenDayResets := windowColumns(a.Limits.SevenDay)
	if _, err := tx.ExecContext(ctx, upsertAccountSQL,
		a.Dir, a.Label, a.Email, a.Plan, a.Org, auth, millis(a.ProbedAt),
		fiveHourPct, fiveHourResets, sevenDayPct, sevenDayResets, millis(a.Limits.ObservedAt),
		millis(a.FreshAs.FiveHour), millis(a.FreshAs.SevenDay), millis(a.AheadSince.FiveHour), millis(a.AheadSince.SevenDay),
		millis(a.Spend.At), a.Spend.UsedUSD, a.Spend.LimitUSD, millis(a.Spend.ResetsAt), millis(a.Spend.LowSince),
	); err != nil {
		return fmt.Errorf("store account %s: %w", a.Dir, err)
	}
	return nil
}

// windowColumns are a window's usage and reset time; both are NULL for a
// window that was not reported.
func windowColumns(w *domain.Window) (sql.NullFloat64, sql.NullInt64) {
	if w == nil {
		return sql.NullFloat64{}, sql.NullInt64{}
	}
	return sql.NullFloat64{Float64: w.UsedPct, Valid: true}, millis(w.ResetsAt)
}

func addLimitSample(ctx context.Context, tx *sql.Tx, dir domain.ConfigDir, l domain.Limits) error {
	for _, sample := range []struct {
		window string
		w      *domain.Window
	}{{fiveHourWindow, l.FiveHour}, {sevenDayWindow, l.SevenDay}} {
		if sample.w == nil {
			continue
		}
		if err := insertSample(ctx, tx, dir, sample.window, domain.Sample{At: l.ObservedAt, UsedPct: sample.w.UsedPct, ResetsAt: sample.w.ResetsAt}); err != nil {
			return err
		}
	}
	return nil
}

func insertSample(ctx context.Context, tx *sql.Tx, dir domain.ConfigDir, window string, s domain.Sample) error {
	if _, err := tx.ExecContext(ctx, insertSampleSQL, dir, window, s.At.UnixMilli(), s.UsedPct, millis(s.ResetsAt)); err != nil {
		return fmt.Errorf("store a %s sample of %s: %w", window, dir, err)
	}
	return nil
}

func setValueBase(ctx context.Context, tx *sql.Tx, dir domain.ConfigDir, base tracker.ValueBase) error {
	if _, err := tx.ExecContext(ctx, setValueBaseSQL,
		dir, base.Reading.ResetsAt.UnixMilli(), base.Reading.At.UnixMilli(), base.Reading.UsedPct,
		base.Latest.At.UnixMilli(), base.Latest.FreshAs.UnixMilli(), base.Latest.UsedPct, base.SpendUSD, base.WaitingUSD,
	); err != nil {
		return fmt.Errorf("store the value base of %s: %w", dir, err)
	}
	return nil
}

func setProcess(ctx context.Context, tx *sql.Tx, r tracker.ProcessReport) error {
	fiveHourPct, fiveHourResets := windowColumns(r.FiveHour)
	sevenDayPct, sevenDayResets := windowColumns(r.SevenDay)
	if _, err := tx.ExecContext(ctx, setProcessSQL, r.Session, r.PID, r.APIDurationMS, millis(r.RespondedAt),
		fiveHourPct, fiveHourResets, sevenDayPct, sevenDayResets); err != nil {
		return fmt.Errorf("store a process of session %s: %w", r.Session, err)
	}
	return nil
}

func addUsage(ctx context.Context, tx *sql.Tx, dir domain.ConfigDir, r domain.APIRequest) error {
	if _, err := tx.ExecContext(ctx, addUsageSQL,
		minuteOf(r.At), r.Session, r.Model, dir, r.Input, r.Output, r.CacheRead, r.CacheWrite, r.CostUSD,
		millis(domain.StartOf(r.At, r.DurationMS)), maxCount, r.Requests(), !r.SignOfCredits(),
	); err != nil {
		return fmt.Errorf("store usage of session %s: %w", r.Session, err)
	}
	return nil
}

const (
	selectAccountsSQL = `SELECT
		dir, label, email, plan, org, auth, probed_at,
		five_hour_pct, five_hour_resets_at, seven_day_pct, seven_day_resets_at, limits_observed_at,
		five_hour_fresh_as, seven_day_fresh_as, five_hour_ahead_since, seven_day_ahead_since,
		spend_at, spend_used_usd, spend_limit_usd, spend_resets_at, spend_low_since
	FROM accounts `
	accountSQL = selectAccountsSQL + `WHERE dir = ?`
	// The order in which the accounts were first stored. A folder that several
	// of them lead to belongs to the one that was met first, not to the first
	// in the alphabet.
	loadAccountsSQL = selectAccountsSQL + `ORDER BY rowid`

	selectSessionsSQL = `SELECT
		id, dir, kind, pid, project_dir, state, wait_reason, end_reason,
		state_at, started_at, last_seen_at, last_status_at, ended_at,
		lost, subagents, subagent_ids, metrics_json
	FROM sessions `
	sessionSQL = selectSessionsSQL + `WHERE id = ?`
	// A session is loaded when it has not ended, or was seen or ended since
	// the cut, and so are its state changes. The first parameter is the ended
	// state. One without a last-seen time cannot be read, but is to be counted.
	loadSessionsSQL = selectSessionsSQL + `WHERE state != ? OR ` + sessionUsedAtSQL + ` >= ? ORDER BY id`

	// A timeline runs in the order its changes were written, which a clock
	// set back puts out of the order of their times.
	loadTimelinesSQL = `SELECT session, at, state, reason FROM (
		SELECT c.id, c.session, c.at, c.state, c.reason,
			row_number() OVER (PARTITION BY c.session ORDER BY c.id DESC) AS newness
		FROM state_changes AS c JOIN sessions AS s ON s.id = c.session
		WHERE s.state != ? OR ` + sessionUsedAtSQL + ` >= ?
	) WHERE newness <= ? ORDER BY session, id`

	// Each window's samples come in the order they were taken, and those
	// taken at the same millisecond in the order they were written.
	loadSamplesSQL       = `SELECT dir, window, at, used_pct, resets_at FROM limit_samples WHERE at >= ? ORDER BY dir, at, rowid`
	loadSamplesBeforeSQL = `SELECT dir, window, at, used_pct, resets_at FROM limit_samples WHERE at < ? ORDER BY dir, at, rowid`

	loadUsageSQL = `SELECT minute, dir, session, model, input, output, cache_read, cache_write, cost_usd, began_at, requests, no_credit_sign
	FROM usage_minutes WHERE minute >= ? ORDER BY rowid`

	loadValueBasesSQL = `SELECT dir, resets_at, at, used_pct, latest_at, latest_fresh_as, latest_used_pct, spend_usd, waiting_usd FROM value_bases`

	loadProcessesSQL = `SELECT
		session, pid, api_ms, responded_at, five_hour_pct, five_hour_resets_at, seven_day_pct, seven_day_resets_at
	FROM session_processes`
)

// Skipped counts the rows Load left out because this version cannot read
// them: a damaged file or another program left them, or a later version wrote
// a word in them that this one does not know.
type Skipped struct {
	Accounts, Sessions int
	// Others are rows of the other tables, such as a session's state changes.
	Others int
}

// Load returns what a new run of the tracker needs: every account and value
// base, the sessions that have not ended, or were seen or ended at or after
// since, with their last 50 state changes, what the processes of each session last
// reported, and the samples and usage from since on. Each window's samples begin with the one that Prune keeps for a span on
// credits open at since, so the spans come back the same whether or not a prune
// came first. Usage comes in the order its minutes were first written, in which
// the tracker sums it.
//
// A row that cannot be read is left out and counted in skipped: it costs that
// row alone. An account's or a session's is never written over; a value base's
// is, once its account's count changes again.
func (s *SQLite) Load(ctx context.Context, since time.Time) (restored tracker.Restored, skipped Skipped, err error) {
	ended, err := textOf(domain.StateEnded)
	if err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	l := &loader{tx: tx}
	cut := since.UnixMilli()
	var r tracker.Restored
	if r.Accounts, err = l.accounts(ctx, loadAccountsSQL); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.Sessions, err = l.sessions(ctx, loadSessionsSQL, ended, cut); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.Timelines, err = l.timelines(ctx, ended, cut); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.Samples, err = l.samplesFrom(ctx, cut); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.Usage, err = l.usage(ctx, cut); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.ValueBases, err = l.valueBases(ctx); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	if r.Processes, err = l.processes(ctx); err != nil {
		return tracker.Restored{}, Skipped{}, fmt.Errorf("load history: %w", err)
	}
	return r, l.skipped, nil
}

// loader reads rows within one transaction, and counts those it cannot read.
type loader struct {
	tx      *sql.Tx
	skipped Skipped
}

// each runs query and reads each row it returns with read, skipping a row
// that read fails on and counting it in skipped.
func (l *loader) each(ctx context.Context, skipped *int, what, query string, read func(*sql.Rows) error, args ...any) error {
	rows, err := l.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("read %s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if read(rows) != nil {
			*skipped++
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read %s: %w", what, err)
	}
	return nil
}

func (l *loader) accounts(ctx context.Context, query string, args ...any) ([]domain.Account, error) {
	var accounts []domain.Account
	err := l.each(ctx, &l.skipped.Accounts, "accounts", query, func(rows *sql.Rows) error {
		var a domain.Account
		var auth string
		var probedAt, fiveHourResets, sevenDayResets, observedAt, fiveHourFresh, sevenDayFresh sql.NullInt64
		var fiveHourAhead, sevenDayAhead, spendAt, spendResets, spendLowSince sql.NullInt64
		var fiveHourPct, sevenDayPct, spendUsed, spendLimit sql.NullFloat64
		if err := rows.Scan(&a.Dir, &a.Label, &a.Email, &a.Plan, &a.Org, &auth, &probedAt,
			&fiveHourPct, &fiveHourResets, &sevenDayPct, &sevenDayResets, &observedAt,
			&fiveHourFresh, &sevenDayFresh, &fiveHourAhead, &sevenDayAhead, &spendAt, &spendUsed, &spendLimit, &spendResets, &spendLowSince); err != nil {
			return err
		}
		if err := a.Auth.UnmarshalText([]byte(auth)); err != nil {
			return err
		}
		a.ProbedAt = fromMillis(probedAt)
		a.Limits = domain.Limits{
			FiveHour:   windowOf(fiveHourPct, fiveHourResets),
			SevenDay:   windowOf(sevenDayPct, sevenDayResets),
			ObservedAt: fromMillis(observedAt),
		}
		if err := finite(fiveHourPct.Float64, sevenDayPct.Float64, spendUsed.Float64, spendLimit.Float64); err != nil {
			return err
		}
		a.FreshAs = domain.WindowTimes{FiveHour: fromMillis(fiveHourFresh), SevenDay: fromMillis(sevenDayFresh)}
		a.AheadSince = domain.WindowTimes{FiveHour: fromMillis(fiveHourAhead), SevenDay: fromMillis(sevenDayAhead)}
		a.Spend = domain.SpendReport{
			SpendLimit: domain.SpendLimit{UsedUSD: spendUsed.Float64, LimitUSD: spendLimit.Float64, ResetsAt: fromMillis(spendResets)},
			At:         fromMillis(spendAt),
			LowSince:   fromMillis(spendLowSince),
		}
		accounts = append(accounts, a)
		return nil
	}, args...)
	return accounts, err
}

// finite refuses an infinite amount, which SQLite can hold and a view cannot. Out
// of a sum it would come as the largest number there is, and be shown as one.
func finite(amounts ...float64) error {
	if slices.ContainsFunc(amounts, func(amount float64) bool { return math.IsInf(amount, 0) }) {
		return errors.New("an amount is not finite")
	}
	return nil
}

func windowOf(pct sql.NullFloat64, resetsAt sql.NullInt64) *domain.Window {
	if !pct.Valid {
		return nil
	}
	return &domain.Window{UsedPct: pct.Float64, ResetsAt: fromMillis(resetsAt)}
}

func (l *loader) sessions(ctx context.Context, query string, args ...any) ([]domain.Session, error) {
	var sessions []domain.Session
	err := l.each(ctx, &l.skipped.Sessions, "sessions", query, func(rows *sql.Rows) error {
		var s domain.Session
		var kind, state, subagentIDs, metrics string
		var stateAt, startedAt, lastSeenAt, lastStatusAt, endedAt sql.NullInt64
		if err := rows.Scan(&s.ID, &s.Dir, &kind, &s.PID, &s.ProjectDir, &state, &s.WaitReason, &s.EndReason,
			&stateAt, &startedAt, &lastSeenAt, &lastStatusAt, &endedAt,
			&s.Lost, &s.Subagents, &subagentIDs, &metrics); err != nil {
			return err
		}
		if err := s.Kind.UnmarshalText([]byte(kind)); err != nil {
			return err
		}
		if err := s.State.UnmarshalText([]byte(state)); err != nil {
			return err
		}
		var err error
		if s.Metrics, err = decodeMetrics(metrics); err != nil {
			return err
		}
		ids, err := decodeSubagentIDs(subagentIDs)
		if err != nil {
			return err
		}
		// The tracker dates every session it records, and does not restore
		// one without these times.
		if !stateAt.Valid || !startedAt.Valid || !lastSeenAt.Valid {
			return errors.New("a time is missing")
		}
		s.StateAt, s.StartedAt, s.LastSeenAt = fromMillis(stateAt), fromMillis(startedAt), fromMillis(lastSeenAt)
		s.LastStatusAt, s.EndedAt = fromMillis(lastStatusAt), fromMillis(endedAt)
		sessions = append(sessions, s.WithSubagentIDs(ids))
		return nil
	}, args...)
	return sessions, err
}

func (l *loader) timelines(ctx context.Context, ended string, cut int64) (map[domain.SessionID][]domain.Transition, error) {
	timelines := make(map[domain.SessionID][]domain.Transition)
	err := l.each(ctx, &l.skipped.Others, "state changes", loadTimelinesSQL, func(rows *sql.Rows) error {
		var session domain.SessionID
		var at sql.NullInt64
		var state string
		var tr domain.Transition
		if err := rows.Scan(&session, &at, &state, &tr.Reason); err != nil {
			return err
		}
		if err := tr.State.UnmarshalText([]byte(state)); err != nil {
			return err
		}
		tr.At = fromMillis(at)
		timelines[session] = append(timelines[session], tr)
		return nil
	}, ended, cut, tracker.MaxTimeline)
	return timelines, err
}

// samplesFrom returns each account's samples from cut on, after the one that
// stands for a span on credits the earlier samples leave open at cut.
func (l *loader) samplesFrom(ctx context.Context, cut int64) (map[domain.ConfigDir]domain.WindowSamples, error) {
	samples, err := l.carried(ctx, cut)
	if err != nil {
		return nil, err
	}
	later, err := l.samples(ctx, loadSamplesSQL, cut)
	if err != nil {
		return nil, err
	}
	for dir, w := range later {
		c := samples[dir]
		samples[dir] = domain.WindowSamples{FiveHour: slices.Concat(c.FiveHour, w.FiveHour), SevenDay: slices.Concat(c.SevenDay, w.SevenDay)}
	}
	return samples, nil
}

// carried returns what the tracker keeps of each window's samples before
// cut: at most one, which stands for the span on credits they leave open
// there, dated at the span's start (see domain.ForgetOnCreditsBefore).
func (l *loader) carried(ctx context.Context, cut int64) (map[domain.ConfigDir]domain.WindowSamples, error) {
	earlier, err := l.samples(ctx, loadSamplesBeforeSQL, cut)
	if err != nil {
		return nil, err
	}
	carried := make(map[domain.ConfigDir]domain.WindowSamples)
	for dir, w := range earlier {
		var kept domain.WindowSamples
		kept.FiveHour = append(kept.FiveHour, domain.ForgetOnCreditsBefore(w.FiveHour, instant(cut))...)
		kept.SevenDay = append(kept.SevenDay, domain.ForgetOnCreditsBefore(w.SevenDay, instant(cut))...)
		if len(kept.FiveHour) > 0 || len(kept.SevenDay) > 0 {
			carried[dir] = kept
		}
	}
	return carried, nil
}

// samples returns the limit samples query reads, each window's in time order.
func (l *loader) samples(ctx context.Context, query string, cut int64) (map[domain.ConfigDir]domain.WindowSamples, error) {
	samples := make(map[domain.ConfigDir]domain.WindowSamples)
	err := l.each(ctx, &l.skipped.Others, "limit samples", query, func(rows *sql.Rows) error {
		var dir domain.ConfigDir
		var window string
		var at int64
		var usedPct float64
		var resetsAt sql.NullInt64
		if err := rows.Scan(&dir, &window, &at, &usedPct, &resetsAt); err != nil {
			return err
		}
		sample := domain.Sample{At: instant(at), UsedPct: usedPct, ResetsAt: fromMillis(resetsAt)}
		windows := samples[dir]
		switch window {
		case fiveHourWindow:
			windows.FiveHour = append(windows.FiveHour, sample)
		case sevenDayWindow:
			windows.SevenDay = append(windows.SevenDay, sample)
		default:
			return fmt.Errorf("unknown window %q", window)
		}
		samples[dir] = windows
		return nil
	}, cut)
	return samples, err
}

func (l *loader) usage(ctx context.Context, cut int64) ([]tracker.UsageRow, error) {
	var usage []tracker.UsageRow
	err := l.each(ctx, &l.skipped.Others, "usage", loadUsageSQL, func(rows *sql.Rows) error {
		var r tracker.UsageRow
		var minute int64
		var beganAt sql.NullInt64
		if err := rows.Scan(&minute, &r.Dir, &r.Session, &r.Model,
			&r.Input, &r.Output, &r.CacheRead, &r.CacheWrite, &r.CostUSD, &beganAt, &r.Requests, &r.NoCreditSign); err != nil {
			return err
		}
		r.Minute, r.BeganAt = instant(minute), fromMillis(beganAt)
		usage = append(usage, r)
		return nil
	}, cut)
	return usage, err
}

func (l *loader) valueBases(ctx context.Context) (map[domain.ConfigDir]tracker.ValueBase, error) {
	bases := make(map[domain.ConfigDir]tracker.ValueBase)
	err := l.each(ctx, &l.skipped.Others, "value bases", loadValueBasesSQL, func(rows *sql.Rows) error {
		var dir domain.ConfigDir
		var resetsAt, at, latestAt, latestFreshAs int64
		var base tracker.ValueBase
		if err := rows.Scan(&dir, &resetsAt, &at, &base.Reading.UsedPct,
			&latestAt, &latestFreshAs, &base.Latest.UsedPct, &base.SpendUSD, &base.WaitingUSD); err != nil {
			return err
		}
		if err := finite(base.Reading.UsedPct, base.Latest.UsedPct, base.SpendUSD, base.WaitingUSD); err != nil {
			return err
		}
		base.Reading.At, base.Reading.ResetsAt = instant(at), instant(resetsAt)
		base.Latest.At, base.Latest.FreshAs = instant(latestAt), instant(latestFreshAs)
		bases[dir] = base
		return nil
	})
	return bases, err
}

func (l *loader) processes(ctx context.Context) ([]tracker.ProcessReport, error) {
	var processes []tracker.ProcessReport
	err := l.each(ctx, &l.skipped.Others, "processes", loadProcessesSQL, func(rows *sql.Rows) error {
		var r tracker.ProcessReport
		var respondedAt, fiveHourResets, sevenDayResets sql.NullInt64
		var fiveHourPct, sevenDayPct sql.NullFloat64
		if err := rows.Scan(&r.Session, &r.PID, &r.APIDurationMS, &respondedAt,
			&fiveHourPct, &fiveHourResets, &sevenDayPct, &sevenDayResets); err != nil {
			return err
		}
		r.RespondedAt = fromMillis(respondedAt)
		r.FiveHour, r.SevenDay = windowOf(fiveHourPct, fiveHourResets), windowOf(sevenDayPct, sevenDayResets)
		processes = append(processes, r)
		return nil
	})
	return processes, err
}

const (
	pruneSamplesSQL    = `DELETE FROM limit_samples WHERE at < ?`
	pruneUsageSQL      = `DELETE FROM usage_minutes WHERE minute < ?`
	pruneValueBasesSQL = `DELETE FROM value_bases WHERE resets_at < ?`
	// The newest change says what put the session in the state it is in, and
	// stays as long as the session does.
	pruneStateChangesSQL = `DELETE FROM state_changes WHERE at < ? AND id NOT IN (SELECT max(id) FROM state_changes GROUP BY session)`
	// The state changes of a session go with it. One that cannot be read goes by
	// its age alone, as nothing would ever tell what became of it. The second
	// parameter is a JSON array of the sessions to keep.
	pruneSessionsSQL = `DELETE FROM sessions WHERE ` + sessionUsedAtSQL + ` < ?
		AND NOT EXISTS (SELECT 1 FROM json_each(?) WHERE value = sessions.id)`
	unusedSessionsSQL = selectSessionsSQL + `WHERE ` + sessionUsedAtSQL + ` < ?`

	// sessionUsedAtSQL is when a session was last seen or ended. For one that
	// lacks its last-seen time it goes by the next best one.
	sessionUsedAtSQL = `max(coalesce(last_seen_at, state_at, started_at, 0), coalesce(ended_at, 0))`

	// The first parameter is the cut and the second the ended state. A session
	// that has not ended counts however old it is, as Load returns it. A limit
	// sample from before the cut does not, though Prune may keep it: at a limit
	// with no known reset it would keep its account for good. A weekly limit
	// counts by its reset, as with a retention shorter than a week its last
	// reading can still stand.
	unusedAccountsSQL = selectAccountsSQL + `WHERE dir NOT IN (
		SELECT dir FROM accounts WHERE seven_day_resets_at >= ?1
		UNION ALL SELECT dir FROM sessions WHERE state != ?2 OR ` + sessionUsedAtSQL + ` >= ?1
		UNION ALL SELECT dir FROM usage_minutes WHERE minute >= ?1
		UNION ALL SELECT dir FROM limit_samples WHERE at >= ?1
		UNION ALL SELECT dir FROM value_bases WHERE resets_at >= ?1
	)`
)

// Prune deletes what is older than before: samples, usage, state changes, the
// sessions neither seen nor ended since, unless they were left open, and the
// value bases whose window had reset by then. Each session that stays keeps its
// last state change. Accounts are left to ForgetAccounts. Of each window's samples
// it keeps one that stands for a span on credits still open at before, dated at
// the span's start: after a restart, the span still holds the calls made in it
// and dates the account going on credits.
func (s *SQLite) Prune(ctx context.Context, before time.Time) error {
	cut := before.UnixMilli()
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		// A row that cannot be read is pruned all the same, and stands for
		// nothing.
		carried, err := (&loader{tx: tx}).carried(ctx, cut)
		if err != nil {
			return fmt.Errorf("prune limit samples: %w", err)
		}
		for _, prune := range []struct{ what, query string }{
			{"limit samples", pruneSamplesSQL},
			{"usage", pruneUsageSQL},
			{"state changes", pruneStateChangesSQL},
			{"value bases", pruneValueBasesSQL},
		} {
			if _, err := tx.ExecContext(ctx, prune.query, cut); err != nil {
				return fmt.Errorf("prune %s: %w", prune.what, err)
			}
		}
		if err := pruneSessions(ctx, tx, cut); err != nil {
			return fmt.Errorf("prune sessions: %w", err)
		}
		return keepCarried(ctx, tx, carried)
	})
}

// pruneSessions deletes the sessions neither seen nor ended since cut but those
// left open.
func pruneSessions(ctx context.Context, tx *sql.Tx, cut int64) error {
	unused, err := (&loader{tx: tx}).sessions(ctx, unusedSessionsSQL, cut)
	if err != nil {
		return err
	}
	var leftOpen []domain.SessionID
	for _, s := range unused {
		if tracker.LeftOpen(s) {
			leftOpen = append(leftOpen, s.ID)
		}
	}
	ids, err := json.Marshal(leftOpen)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, pruneSessionsSQL, cut, string(ids))
	return err
}

// ForgetAccounts deletes each account of which nothing is kept from before on,
// with its older samples and value base, out of which a restart would make it
// again. A row that cannot be read stays, for a version that can. It is to run
// before Load: a tracker records an account it holds only when that changes, so
// one deleted meanwhile and then used again would lack its row.
func (s *SQLite) ForgetAccounts(ctx context.Context, before time.Time) error {
	ended, err := textOf(domain.StateEnded)
	if err != nil {
		return fmt.Errorf("forget accounts: %w", err)
	}
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		unused, err := (&loader{tx: tx}).accounts(ctx, unusedAccountsSQL, before.UnixMilli(), ended)
		if err != nil {
			return fmt.Errorf("forget accounts: %w", err)
		}
		for _, a := range unused {
			for _, query := range []string{
				`DELETE FROM accounts WHERE dir = ?`,
				`DELETE FROM limit_samples WHERE dir = ?`,
				`DELETE FROM value_bases WHERE dir = ?`,
			} {
				if _, err := tx.ExecContext(ctx, query, a.Dir); err != nil {
					return fmt.Errorf("forget account %s: %w", a.Dir, err)
				}
			}
		}
		return nil
	})
}

// keepCarried stores the samples that stand for the spans on credits a prune
// cut across.
func keepCarried(ctx context.Context, tx *sql.Tx, carried map[domain.ConfigDir]domain.WindowSamples) error {
	for _, dir := range slices.Sorted(maps.Keys(carried)) {
		for _, window := range []struct {
			name    string
			samples []domain.Sample
		}{{fiveHourWindow, carried[dir].FiveHour}, {sevenDayWindow, carried[dir].SevenDay}} {
			for _, sample := range window.samples {
				if err := insertSample(ctx, tx, dir, window.name, sample); err != nil {
					return fmt.Errorf("prune limit samples: %w", err)
				}
			}
		}
	}
	return nil
}
