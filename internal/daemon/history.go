package daemon

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/tracker"
)

const (
	day = 24 * time.Hour
	// pruneEvery spaces the prunes of the history after the one at startup.
	pruneEvery = day
)

// historyDB is what the server asks of the history database beside the
// recorder's writes. *store.SQLite is one.
type historyDB interface {
	Load(ctx context.Context, since time.Time) (restored tracker.Restored, skipped store.Skipped, err error)
	Prune(ctx context.Context, before time.Time) error
	ForgetAccounts(ctx context.Context, before time.Time) error
	Close() error
}

// history keeps what the tracker learns across restarts, for the configured
// number of days. A nil history keeps nothing: the server runs without one
// when its database cannot be opened or read.
type history struct {
	path string
	db   historyDB
	// record starts the recorder that writes to db. rec is that recorder,
	// from restore on.
	record    func() *store.AsyncRecorder
	rec       *store.AsyncRecorder
	retention time.Duration
	clock     func() time.Time
	after     timer.AfterFunc
	log       *slog.Logger
	failures  *failureLog
}

// openHistory opens the history database. One that cannot be opened is left
// out, and the dashboard and the log say so: the dashboard works without it,
// and only forgets what it saw when the server restarts. Nothing is said of one
// left unopened because the server was stopped.
func (s *instance) openHistory(ctx context.Context, retentionDays int) *history {
	path := s.opts.Paths.DBFile
	db, err := store.Open(ctx, path)
	if causedByStop(ctx, err) {
		return nil
	}
	if err != nil {
		historyOff(s.log, s.tracker, err)
		return nil
	}
	if err := db.Rebuild(ctx); err != nil && !causedByStop(ctx, err) {
		s.log.Warn("session names that an earlier version stored may still be on disk; the next start tries again to remove them", "err", err)
	}
	return &history{
		path:      path,
		db:        db,
		record:    func() *store.AsyncRecorder { return store.NewAsyncRecorder(db, s.log) }, //nolint:contextcheck // its writer outlives ctx: it writes what is queued after the server stops
		retention: retentionOf(retentionDays),
		clock:     s.clock,
		after:     s.after,
		log:       s.log,
		failures:  s.failures,
	}
}

// historyOff has the dashboard say that the history is off, and the log say why.
func historyOff(log *slog.Logger, t *tracker.Tracker, err error) {
	log.Warn("history is off: the dashboard forgets what it saw when the server restarts", "err", err)
	t.HistoryOff()
}

// causedByStop reports whether err says only that ctx, the server's, has
// ended: the server was stopped while it started, and nothing is wrong with
// the history.
func causedByStop(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && ctx.Err() != nil
}

// retentionOf is the span of days, with an hour for clocks that go back in one of
// them, or the longest time.Duration for a span longer than one counts: some 292
// years, which keeps everything as well.
func retentionOf(days int) time.Duration {
	if int64(days) > math.MaxInt64/int64(day) {
		return math.MaxInt64
	}
	return time.Duration(days)*day + time.Hour
}

// restore gives the tracker what the history kept from earlier runs, as far
// back as the retention reaches, which covers every total the view shows, and
// has the tracker record to the history from then on. An account unused for
// longer is deleted first, so that the tracker never learns of it. accountKey
// returns the key of an account's path.
//
// It returns the history the server goes on with: nil when the history cannot
// be read, or the server is stopped meanwhile. The tracker then takes each
// account and session it meets for new, and would record it over what an
// earlier run kept. So only here does a history get a recorder, and one left
// unread is closed.
func (h *history) restore(ctx context.Context, t *tracker.Tracker, accountKey func(domain.ConfigDir) domain.ConfigDir) *history {
	if h == nil {
		return nil
	}
	since := h.clock().Add(-h.retention)
	if err := h.db.ForgetAccounts(ctx, since); err != nil && ctx.Err() == nil {
		h.failures.note("forgetting unused accounts failed", h.path, err)
	}
	restored, skipped, err := h.db.Load(ctx, since)
	if err != nil {
		if !causedByStop(ctx, err) {
			historyOff(h.log, t, err)
		}
		h.closeDB()
		return nil
	}
	if skipped != (store.Skipped{}) {
		h.log.Warn("history rows skipped: this version cannot read them; it leaves those of accounts and sessions as they are, and a newer loadline may be able to read them",
			"accounts", skipped.Accounts, "sessions", skipped.Sessions, "others", skipped.Others)
	}
	// An account kept under another path than its key had what that path led to
	// at the time, which can have been another account's folder. So what it used
	// isn't the key's.
	restored.KeyBy(accountKey)
	// Recording begins before the restore, which records nothing itself, so
	// that no change to what it restores goes unrecorded.
	h.rec = h.record()
	t.RecordTo(h.rec)
	t.Restore(restored)
	h.log.Info("history restored", "accounts", len(restored.Accounts), "sessions", len(restored.Sessions))
	return h
}

// pruneEvery forgets what is older than the retention, now and then every
// pruneEvery, until ctx ends.
func (h *history) pruneEvery(ctx context.Context) {
	if h == nil {
		return
	}
	for {
		if err := h.db.Prune(ctx, h.clock().Add(-h.retention)); err != nil && ctx.Err() == nil {
			h.failures.note("history prune failed", h.path, err)
		}
		if !h.after.Sleep(ctx, pruneEvery) {
			return
		}
	}
}

// close writes what the recorder still holds, until ctx ends, and closes
// the database. It logs what the history missed.
func (h *history) close(ctx context.Context) {
	if h == nil {
		return
	}
	if err := h.rec.Close(ctx); err != nil {
		h.log.Warn("history not all written at shutdown", "err", err)
	}
	if dropped, failed := h.rec.Dropped(), h.rec.Errors(); dropped > 0 || failed > 0 {
		h.log.Warn("history missed changes", "dropped", dropped, "failed", failed)
	}
	h.closeDB()
}

func (h *history) closeDB() {
	if err := h.db.Close(); err != nil {
		h.log.Warn("history close failed", "err", err)
	}
}
