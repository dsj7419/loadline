package store_test

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/outputtest"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

// queueSize is how many records an AsyncRecorder holds while it writes, and
// batchSize how many it writes at a time.
const (
	queueSize = 4096
	batchSize = 100
)

func newRecorder(t *testing.T, s *store.SQLite) (*store.AsyncRecorder, *outputtest.Buffer) {
	t.Helper()
	logs := &outputtest.Buffer{}
	rec := store.NewAsyncRecorder(s, slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = rec.Close(ctx)
	})
	return rec, logs
}

func closeRecorder(t *testing.T, rec *store.AsyncRecorder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// holdWriteLock takes the database's write lock from another connection, as
// a second process writing to it would, until the returned function is
// called.
func holdWriteLock(t *testing.T, path string) (release func()) {
	t.Helper()
	db := rawDB(t, path)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			_ = conn.Close()
		})
	}
	t.Cleanup(release)
	return release
}

func modelCall(sec int) domain.APIRequest {
	return domain.APIRequest{At: at(sec), Session: s1, Model: opus, Input: 10, CostUSD: 0.5}
}

// requestsKept returns how many model calls the database holds.
func requestsKept(t *testing.T, s *store.SQLite) int {
	t.Helper()
	n := 0
	for _, row := range load(t, s, at(-3600)).Usage {
		n += row.Requests
	}
	return n
}

// The tracker calls the recorder with its lock held, so a database that is
// slow or locked must never hold it up: what does not fit is dropped and
// counted. The database stays locked throughout and Close gives up what is
// queued, so that nothing here waits on how fast the database writes; each
// call is then kept, dropped or counted as lost, exactly once.
func TestAsyncRecorder_NeverBlocksWhenFull(t *testing.T) {
	s, path := openStore(t)
	release := holdWriteLock(t, path)
	rec, _ := newRecorder(t, s)
	const total = queueSize + 1000

	recorded := make(chan struct{})
	go func() {
		defer close(recorded)
		for range total {
			rec.UsageRecorded(dirA, modelCall(0), nil)
		}
	}()
	select {
	case <-recorded:
	case <-time.After(3 * time.Second):
		t.Fatal("recording blocked while the database was locked")
	}

	// The writer holds at most one batch beside a full queue.
	if dropped := rec.Dropped(); dropped < total-queueSize-batchSize || dropped > total-queueSize {
		t.Errorf("dropped %d of %d, want between %d and %d", dropped, total, total-queueSize-batchSize, total-queueSize)
	}
	givenUp, giveUp := context.WithCancel(t.Context())
	giveUp()
	if err := rec.Close(givenUp); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close = %v, want it to give up what is queued", err)
	}
	// A second Close waits, with no deadline, for the writer to count what
	// it gave up.
	if err := rec.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	release()
	if kept := requestsKept(t, s); int64(kept)+rec.Dropped()+rec.Errors() != total {
		t.Errorf("kept %d, dropped %d and lost %d of %d, want every call counted once",
			kept, rec.Dropped(), rec.Errors(), total)
	}
}

func TestAsyncRecorder_CloseFlushes(t *testing.T) {
	s, _ := openStore(t)
	rec, logs := newRecorder(t, s)
	account, session := fullAccount(dirA), fullSession(s1)
	call := modelCall(5)

	rec.AccountChanged(account, nil)
	rec.SessionChanged(session)
	rec.LimitSampled(dirA, account.Limits)
	rec.UsageRecorded(dirA, call, nil)
	closeRecorder(t, rec)

	got := load(t, s, at(-3600))
	if len(got.Accounts) != 1 || !reflect.DeepEqual(got.Accounts[0], account) {
		t.Errorf("accounts %+v, want [%+v]", got.Accounts, account)
	}
	if len(got.Sessions) != 1 || got.Sessions[0] != session {
		t.Errorf("sessions %+v, want [%+v]", got.Sessions, session)
	}
	if samples := got.Samples[dirA]; len(samples.FiveHour) != 1 || len(samples.SevenDay) != 1 {
		t.Errorf("samples %+v, want one of each window", samples)
	}
	if len(got.Usage) != 1 || got.Usage[0].Requests != 1 || got.Usage[0].CostUSD != call.CostUSD {
		t.Errorf("usage %+v, want the call", got.Usage)
	}
	if logs.String() != "" {
		t.Errorf("logged %q, want nothing", logs.String())
	}
}

func TestAsyncRecorder_WritesWithoutWaitingForAFullBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := openStore(t)
		rec, _ := newRecorder(t, s)

		rec.UsageRecorded(dirA, modelCall(0), nil)
		waitForTheWriter()

		if kept := requestsKept(t, s); kept != 1 {
			t.Errorf("kept %d calls, want the one recorded", kept)
		}
	})
}

func TestAsyncRecorder_DropsWhatComesAfterClose(t *testing.T) {
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	closeRecorder(t, rec)

	rec.UsageRecorded(dirA, modelCall(0), nil)

	if rec.Dropped() != 1 || requestsKept(t, s) != 0 {
		t.Errorf("dropped %d and kept %d, want the late call dropped", rec.Dropped(), requestsKept(t, s))
	}
	closeRecorder(t, rec)
}

// A shutdown must not wait on a database that never frees up. Close gives up
// at its deadline and abandons the writes, which then end because Close ended
// them: a Close that waited on the database would leave them to wait out the
// database's own 5 s for the lock, and fail as the database fails them. Once
// Close returns, every change is counted, as the server logs the count next.
func TestAsyncRecorder_CloseGivesUpAtItsDeadline(t *testing.T) {
	s, path := openStore(t)
	release := holdWriteLock(t, path)
	rec, logs := newRecorder(t, s)
	const changes = 3*batchSize + 7
	for range changes {
		rec.UsageRecorded(dirA, modelCall(0), nil)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := rec.Close(ctx)
	lost := rec.Errors()

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Close = %v, want the deadline's error", err)
	}
	if lost != changes {
		t.Errorf("%d changes counted as lost once Close returned, want all %d", lost, changes)
	}
	if text := logs.String(); !strings.Contains(text, context.Canceled.Error()) {
		t.Errorf("the writes failed as %q, want them ended by Close abandoning them", text)
	}
	release()
}

// checkGivesUp closes rec with left to go until the deadline, and checks that
// Close returns the deadline's error after want.
func checkGivesUp(t *testing.T, rec *store.AsyncRecorder, left, want time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), left)
	defer cancel()
	began := time.Now()

	if err := rec.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Close with %v left = %v, want the deadline's error", left, err)
	}
	if waited := time.Since(began); waited != want {
		t.Errorf("Close with %v left took %v, want %v", left, waited, want)
	}
}

// Once the writes that Close abandoned have ended, nothing is left to wait for.
// A transaction holds them up here, not a lock: while SQLite waits for a lock,
// the clock of a bubble stands still on Linux.
func TestAsyncRecorder_CloseTakesNoLongerThanItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := openStore(t)
		release := s.HoldConnection(t.Context())
		rec, _ := newRecorder(t, s)
		const changes = 3*batchSize + 7
		for range changes {
			rec.UsageRecorded(dirA, modelCall(0), nil)
		}

		checkGivesUp(t, rec, 300*time.Millisecond, 300*time.Millisecond)

		if lost := rec.Errors(); lost != changes {
			t.Errorf("%d changes counted as lost, want all %d", lost, changes)
		}
		release()
	})
}

// The rest of a server's shutdown can use up the time Close has. When nothing
// is left to write by then, nothing more is lost.
func TestAsyncRecorder_ClosePastItsDeadlineWithNothingLeftToWrite(t *testing.T) {
	for name, before := range map[string]func(s *store.SQLite, rec *store.AsyncRecorder) error{
		"nothing was recorded": func(*store.SQLite, *store.AsyncRecorder) error { return nil },
		"all was written": func(_ *store.SQLite, rec *store.AsyncRecorder) error {
			rec.UsageRecorded(dirA, modelCall(0), nil)
			return nil
		},
		"a write failed earlier": func(s *store.SQLite, rec *store.AsyncRecorder) error {
			err := s.Close()
			rec.UsageRecorded(dirA, modelCall(0), nil)
			return err
		},
		"the writer has ended": func(_ *store.SQLite, rec *store.AsyncRecorder) error {
			return rec.Close(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, _ := openStore(t)
				rec, logs := newRecorder(t, s)
				must(t, before(s, rec))
				waitForTheWriter()
				logged := logs.String()
				ended, end := context.WithCancel(t.Context())
				end()
				began := time.Now()

				if err := rec.Close(ended); err != nil {
					t.Errorf("Close = %v, want no error", err)
				}
				if waited := time.Since(began); waited != 0 {
					t.Errorf("Close waited %v with nothing to wait for", waited)
				}
				if text := strings.TrimPrefix(logs.String(), logged); text != "" {
					t.Errorf("Close logged %q, want nothing", text)
				}
			})
		})
	}
}

// waitForTheWriter returns once a recorder in the same synctest bubble has
// written what it was given, or can go no further with it. The bubble's clock
// stands still while the writer works, and a second is several of its ticks.
func waitForTheWriter() { time.Sleep(time.Second) }

// heldLog holds up whoever writes to it until the channel is closed.
type heldLog <-chan struct{}

func (l heldLog) Write(p []byte) (int, error) {
	<-l
	return len(p), nil
}

// A writer that does not end may still hold changes that nothing has counted.
// Its log holds it up here, as a disk that no longer answers would. Close waits
// for it until its deadline, and half a second more once it abandoned the writes.
func TestAsyncRecorder_CloseReportsAWriterThatDoesNotEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := openStore(t)
		release := make(chan struct{})
		rec := store.NewAsyncRecorder(s, slog.New(slog.NewTextHandler(heldLog(release), nil)))
		must(t, s.Close())
		rec.UsageRecorded(dirA, modelCall(0), nil)
		waitForTheWriter()
		rec.UsageRecorded(dirA, modelCall(1), nil)

		checkGivesUp(t, rec, 0, 500*time.Millisecond)
		checkGivesUp(t, rec, 300*time.Millisecond, 800*time.Millisecond)

		if lost := rec.Errors(); lost != 1 {
			t.Errorf("%d changes counted as lost, want the first alone while the writer is held up", lost)
		}
		close(release)
		closeRecorder(t, rec)
	})
}

// A database that keeps failing is logged once a minute, not once a write.
func TestAsyncRecorder_CountsWriteErrorsAndLogsThemOncePerMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := openStore(t)
		rec, logs := newRecorder(t, s)
		must(t, s.Close())

		rec.UsageRecorded(dirA, modelCall(0), nil)
		waitForTheWriter()
		rec.SessionChanged(fullSession(s1))
		waitForTheWriter()
		closeRecorder(t, rec)

		text := logs.String()
		if n := strings.Count(text, "level=WARN"); rec.Errors() != 2 || n != 1 || !strings.Contains(text, "database is closed") {
			t.Errorf("counted %d writes as failed in %d warnings, want 2 in one that names the failure:\n%s", rec.Errors(), n, text)
		}
	})
}

// The recorder keeps its own copy of the windows it is handed, so that what
// it writes is what was reported, whatever becomes of the caller's.
func TestAsyncRecorder_KeepsItsOwnCopyOfTheWindows(t *testing.T) {
	s, path := openStore(t)
	release := holdWriteLock(t, path)
	rec, _ := newRecorder(t, s)
	account := fullAccount(dirA)
	limits := domain.Limits{FiveHour: &domain.Window{UsedPct: 10}, SevenDay: &domain.Window{UsedPct: 20}, ObservedAt: at(0)}

	rec.AccountChanged(account, nil)
	rec.LimitSampled(dirA, limits)
	account.Limits.FiveHour.UsedPct, account.Limits.SevenDay.UsedPct = 99, 99
	limits.FiveHour.UsedPct, limits.SevenDay.UsedPct = 99, 99
	release()
	closeRecorder(t, rec)

	got := load(t, s, at(-3600))
	if a := got.Accounts[0].Limits; a.FiveHour.UsedPct != 12.5 || a.SevenDay.UsedPct != 61.25 {
		t.Errorf("the account's windows were stored at %v%% and %v%%, want 12.5%% and 61.25%% as reported",
			a.FiveHour.UsedPct, a.SevenDay.UsedPct)
	}
	samples := got.Samples[dirA]
	if len(samples.FiveHour) != 1 || samples.FiveHour[0].UsedPct != 10 || len(samples.SevenDay) != 1 || samples.SevenDay[0].UsedPct != 20 {
		t.Errorf("samples %+v, want 10%% and 20%% as reported", samples)
	}
}

// One write that fails costs that write alone, not the batch it was queued
// in.
func TestAsyncRecorder_LosesOnlyTheWriteThatFails(t *testing.T) {
	s, path := openStore(t)
	release := holdWriteLock(t, path)
	rec, logs := newRecorder(t, s)
	unwritable := fullSession(s2)
	unwritable.State = domain.State(99)

	rec.SessionChanged(fullSession(s1))
	rec.SessionChanged(unwritable)
	rec.AccountChanged(fullAccount(dirA), nil)
	rec.UsageRecorded(dirA, modelCall(0), nil)
	release()
	closeRecorder(t, rec)

	got := load(t, s, at(-3600))
	if len(got.Sessions) != 1 || got.Sessions[0].ID != s1 || len(got.Accounts) != 1 || len(got.Usage) != 1 {
		t.Errorf("kept sessions %+v, %d accounts and %d usage rows; want s1, the account and the call", got.Sessions, len(got.Accounts), len(got.Usage))
	}
	if rec.Errors() != 1 || strings.Count(logs.String(), "level=WARN") != 1 {
		t.Errorf("counted %d lost and logged %q, want the one write lost and logged once", rec.Errors(), logs.String())
	}
}

// A call and the value base that counts it are kept together or not at all: in
// the history as in the tracker, none is counted twice or never. So are a
// window and the value base that a reading of it left.
func TestAsyncRecorder_KeepsAChangeAndItsCountTogether(t *testing.T) {
	for name, change := range map[string]func(rec *store.AsyncRecorder, counted *tracker.ValueBase){
		"a call": func(rec *store.AsyncRecorder, counted *tracker.ValueBase) {
			rec.UsageRecorded(dirA, modelCall(0), counted)
		},
		"a window": func(rec *store.AsyncRecorder, counted *tracker.ValueBase) {
			rec.AccountChanged(fullAccount(dirA), counted)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := openStore(t)
			rec, _ := newRecorder(t, s)
			base := baseUntil(at(5*days), 0)
			changed := baseUntil(at(5*days), 0.5)
			execDB(t, rawDB(t, path), `CREATE TRIGGER refuse BEFORE UPDATE ON value_bases BEGIN SELECT RAISE(ABORT, 'refused'); END`)

			rec.ValueBaseSet(dirA, base)
			change(rec, &changed)
			closeRecorder(t, rec)

			if got := load(t, s, at(-3600)); len(got.Usage) != 0 || len(got.Accounts) != 0 || got.ValueBases[dirA] != base {
				t.Errorf("kept the usage %+v, the accounts %+v and the base %+v, want neither the change nor its count", got.Usage, got.Accounts, got.ValueBases[dirA])
			}
			if rec.Errors() != 1 {
				t.Errorf("counted %d lost, want the change alone", rec.Errors())
			}
		})
	}
}

// A recorder writes later, on another goroutine, so it keeps its own copy.
func TestAsyncRecorder_KeepsItsOwnCopyOfTheValueBase(t *testing.T) {
	s, path := openStore(t)
	release := holdWriteLock(t, path)
	rec, _ := newRecorder(t, s)
	counted := baseUntil(at(5*days), 0.5)
	want := counted

	rec.UsageRecorded(dirA, modelCall(0), &counted)
	counted.SpendUSD = 99
	release()
	closeRecorder(t, rec)

	if got := load(t, s, at(-3600)); len(got.Usage) != 1 || got.ValueBases[dirA] != want {
		t.Errorf("kept the usage %+v and the base %+v, want the call and %+v", got.Usage, got.ValueBases[dirA], want)
	}
}

// A model call with a token count at the largest a count can be costs the
// changes queued beside it nothing.
func TestAsyncRecorder_AHugeModelCallCostsNothingElse(t *testing.T) {
	s, _ := openStore(t)
	rec, _ := newRecorder(t, s)
	huge := domain.APIRequest{At: at(5), Session: s1, Model: opus, Input: math.MaxInt64, CostUSD: 0.5}

	rec.UsageRecorded(dirA, huge, nil)
	rec.UsageRecorded(dirA, huge, nil)
	rec.SessionChanged(fullSession("unrelated"))
	rec.AccountChanged(fullAccount(dirA), nil)
	closeRecorder(t, rec)

	got := load(t, s, at(-3600))
	if len(got.Sessions) != 1 || len(got.Accounts) != 1 || len(got.Usage) != 1 || rec.Errors() != 0 {
		t.Errorf("kept %d sessions, %d accounts and %d usage rows with %d lost; want all of them",
			len(got.Sessions), len(got.Accounts), len(got.Usage), rec.Errors())
	}
}
