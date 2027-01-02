package store

import (
	"context"
	"database/sql"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// HoldConnection has a transaction hold the store's one connection until release
// is called, so that whoever needs it next waits on a Go channel.
func (s *SQLite) HoldConnection(ctx context.Context) (release func()) {
	began, end, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = inTx(ctx, s.db, func(*sql.Tx) error {
			close(began)
			<-end
			return nil
		})
	}()
	<-began
	return func() {
		close(end)
		<-done
	}
}

// SetValueBase stores the value base of dir's account by itself, for tests
// that need no recorder.
func (s *SQLite) SetValueBase(ctx context.Context, dir domain.ConfigDir, base tracker.ValueBase) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return setValueBase(ctx, tx, dir, base) })
}

// UpsertSession, UpsertAccount, AddLimitSample and AddUsage each write one
// change in its own transaction, for tests that need no recorder; the product
// writes through AsyncRecorder alone.
func (s *SQLite) UpsertSession(ctx context.Context, session domain.Session) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return upsertSession(ctx, tx, session) })
}

// SetProcess stores what a process last reported, as UpsertSession does a session.
func (s *SQLite) SetProcess(ctx context.Context, r tracker.ProcessReport) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return setProcess(ctx, tx, r) })
}

func (s *SQLite) UpsertAccount(ctx context.Context, a domain.Account) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return upsertAccount(ctx, tx, a) })
}

func (s *SQLite) AddLimitSample(ctx context.Context, dir domain.ConfigDir, limits domain.Limits) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return addLimitSample(ctx, tx, dir, limits) })
}

func (s *SQLite) AddUsage(ctx context.Context, dir domain.ConfigDir, r domain.APIRequest) error {
	return inTx(ctx, s.db, func(tx *sql.Tx) error { return addUsage(ctx, tx, dir, r) })
}
