package store

import (
	"context"
	"errors"
	"fmt"
)

const (
	rebuildPendingSQL = `SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name = 'rebuild_pending')`
	rebuildDoneSQL    = `DROP TABLE IF EXISTS rebuild_pending`
)

// Rebuild writes the database file anew when a step of the schema asks for it,
// to clear out what earlier versions deleted without overwriting it, and does
// nothing otherwise. After an error the database works as before, and the next
// Rebuild tries again. It is apart from the migration because VACUUM runs in no
// transaction.
func (s *SQLite) Rebuild(ctx context.Context) error {
	var pending bool
	if err := s.db.QueryRowContext(ctx, rebuildPendingSQL).Scan(&pending); err != nil {
		return fmt.Errorf("look for a pending rebuild: %w", err)
	}
	if !pending {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("rebuild the database: %w", err)
	}
	// The old pages stay in the file until the log with the new ones is
	// written into it. SQLite waits for readers up to the busy timeout, and
	// then says so in the row, not with an error.
	var held, logged, moved int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&held, &logged, &moved); err != nil {
		return fmt.Errorf("empty the write-ahead log: %w", err)
	}
	if held != 0 {
		return errors.New("empty the write-ahead log: another program is reading the database")
	}
	if _, err := s.db.ExecContext(ctx, rebuildDoneSQL); err != nil {
		return fmt.Errorf("note that the database is rebuilt: %w", err)
	}
	return nil
}
