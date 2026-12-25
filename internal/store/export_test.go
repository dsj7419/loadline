package store

import (
	"context"
	"database/sql"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// SetValueBase stores the value base of dir's account by itself, for tests
// that need no recorder.
func (s *SQLite) SetValueBase(ctx context.Context, dir domain.ConfigDir, base tracker.ValueBase) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return setValueBase(ctx, tx, dir, base) })
}
