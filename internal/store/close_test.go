package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// endingContext ends itself the nth time anything asks when it ends, which
// sweeps the points at which a call can be cut short.
type endingContext struct {
	context.Context
	end  context.CancelFunc
	left atomic.Int64
}

func newEndingContext(t *testing.T, n int64) *endingContext {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c := &endingContext{Context: ctx, end: cancel}
	c.left.Store(n)
	return c
}

func (c *endingContext) Done() <-chan struct{} {
	if c.left.Add(-1) == 0 {
		c.end()
	}
	return c.Context.Done()
}

// checkLetGoOf fails the test when a connection still has the database at
// path open: only then is it refused to one that wants it for itself.
func checkLetGoOf(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)&_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var objects int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		t.Errorf("the database is still open: %v", err)
	}
}

// When a transaction's context ends, the call that began it may return
// before the transaction is rolled back. The server lets go of the lock on
// its history once Close has returned, so by then the file has to be closed.
func TestClose_WaitsForATransactionAtWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closed := make(chan error, 1)

	err = inTx(t.Context(), s.db, func(*sql.Tx) error {
		go func() { closed <- s.Close() }()
		for s.db.Stats().WaitCount == 0 {
			select {
			case err := <-closed:
				return errors.Join(errors.New("Close returned with a transaction at work"), err)
			case <-time.After(time.Millisecond):
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Errorf("Close = %v", err)
	}
	checkLetGoOf(t, path)
}

// A transaction that does not end cannot keep the server from exiting.
func TestClose_GivesUpOnATransactionThatDoesNotEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		began, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			_ = inTx(t.Context(), s.db, func(*sql.Tx) error {
				close(began)
				<-release
				return nil
			})
		}()
		<-began
		start := time.Now()

		if err := s.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}

		if waited := time.Since(start); waited != closeWait {
			t.Errorf("Close gave up after %v, want %v", waited, closeWait)
		}
		close(release)
		<-done
	})
}

// refusingConnector refuses every connection, and counts them.
type refusingConnector struct {
	driver.Connector
	asked atomic.Int64
}

func (c *refusingConnector) Connect(context.Context) (driver.Conn, error) {
	c.asked.Add(1)
	return nil, errors.New("the database is locked")
}

// An open fails for want of a connection when another program keeps the
// database to itself, once SQLite has waited for it as long as it does. To
// connect again only to close would take that long again.
func TestClose_DoesNotConnectAgainAfterAFailedOpen(t *testing.T) {
	connector := &refusingConnector{}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	if _, err := migrate(t.Context(), db); err == nil {
		t.Fatal("migrate succeeded without a connection")
	}

	if err := closeDB(t.Context(), db); err != nil {
		t.Errorf("closeDB = %v", err)
	}

	if n := connector.asked.Load(); n != 1 {
		t.Errorf("%d connections asked for, want only the one the open failed on", n)
	}
}

func TestClose_LetsGoOfTheFileAfterALoadCutShort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	cut := 0
	for n := int64(1); n <= 60; n++ {
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		ctx := newEndingContext(t, n)
		if _, _, err := s.Load(ctx, time.Time{}); err != nil {
			cut++
		}
		if err := s.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
		checkLetGoOf(t, path)
		ctx.end()
	}
	if cut == 0 {
		t.Error("no load was cut short")
	}
}

// A read cut short must not pass for one that found all there is, nor the row
// it was at for one that cannot be read: a write would then be left out and
// nothing would say so.
func TestLoader_ReportsAReadCutShort(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "loadline.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	err = inTx(t.Context(), s.db, func(tx *sql.Tx) error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		l := &loader{tx: tx}
		return l.each(ctx, &l.skipped.Others, "numbers", "SELECT 1 UNION SELECT 2", func(rows *sql.Rows) error {
			cancel()
			for rows.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			var n int
			return rows.Scan(&n)
		})
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("each = %v, want %v", err, context.Canceled)
	}
}

func TestOpen_CutShortLetsGoOfTheFile(t *testing.T) {
	dir := t.TempDir()
	cut := 0
	for n := int64(1); n <= 60; n++ {
		path := filepath.Join(dir, fmt.Sprintf("%d.db", n))
		ctx := newEndingContext(t, n)
		s, err := Open(ctx, path)
		switch {
		case errors.Is(err, context.Canceled):
			cut++
			checkLetGoOf(t, path)
		case err != nil:
			t.Errorf("Open = %v", err)
		default:
			_ = s.Close()
		}
		ctx.end()
	}
	if cut == 0 {
		t.Error("no open was cut short")
	}
}
