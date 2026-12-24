package cli

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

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
	Load(ctx context.Context, since time.Time) (restored tracker.Restored, skipped int, err error)
	Prune(ctx context.Context, before time.Time) error
	Close() error
}

// history keeps what the tracker learns across restarts, for the configured
// number of days. A nil history keeps nothing: the server runs without one
// when its database cannot be opened.
type history struct {
	path      string
	db        historyDB
	rec       *store.AsyncRecorder
	retention time.Duration
	clock     func() time.Time
	after     timer.AfterFunc
	log       *slog.Logger
	failures  *failureLog
}

// openHistory opens the history database. One that cannot be opened is
// logged and left out: the dashboard works as well without it, and only
// forgets what it saw when the server restarts. One left unopened because
// the server was stopped is not logged.
func (s *instance) openHistory(ctx context.Context, retentionDays int) *history {
	path := s.opts.Paths.DBFile
	db, err := store.Open(ctx, path)
	if causedByStop(ctx, err) {
		return nil
	}
	if err != nil {
		s.log.Warn("history is off: the dashboard forgets what it saw when the server restarts", "err", err)
		return nil
	}
	return &history{
		path:      path,
		db:        db,
		rec:       store.NewAsyncRecorder(db, s.log), //nolint:contextcheck // its writer outlives ctx: it writes what is queued after the server stops
		retention: retentionOf(retentionDays),
		clock:     s.clock,
		after:     s.after,
		log:       s.log,
		failures:  s.failures,
	}
}

// causedByStop reports whether err says only that ctx, the server's, has
// ended: the server was stopped while it started, and nothing is wrong with
// the history.
func causedByStop(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && ctx.Err() != nil
}

// retentionOf is the span of days, or the longest time.Duration for a span
// longer than one counts: some 292 years, which keeps everything as well.
func retentionOf(days int) time.Duration {
	if int64(days) > math.MaxInt64/int64(day) {
		return math.MaxInt64
	}
	return time.Duration(days) * day
}

// recorder is what the tracker reports its changes to.
func (h *history) recorder() tracker.Recorder {
	if h == nil {
		return tracker.NopRecorder{}
	}
	return h.rec
}

// restore gives the tracker what the history kept from earlier runs, as far
// back as the retention reaches, which covers every total the view shows. It
// gives all of that or, when the history cannot be read or the server is
// stopped meanwhile, nothing.
func (h *history) restore(ctx context.Context, t *tracker.Tracker) {
	if h == nil {
		return
	}
	restored, skipped, err := h.db.Load(ctx, h.clock().Add(-h.retention))
	if causedByStop(ctx, err) {
		return
	}
	if err != nil {
		h.log.Warn("history not restored", "err", err)
		return
	}
	if skipped > 0 {
		h.log.Warn("history rows skipped: they could not be read", "rows", skipped)
	}
	t.Restore(restored)
	h.log.Info("history restored", "accounts", len(restored.Accounts), "sessions", len(restored.Sessions))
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
	if err := h.db.Close(); err != nil {
		h.log.Warn("history close failed", "err", err)
	}
}
