package store_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

// unusedAccount is signed in, and the last week of its limit that it saw reset
// before at(0).
func unusedAccount(dir domain.ConfigDir) domain.Account {
	a := fullAccount(dir)
	a.Limits = domain.Limits{SevenDay: &domain.Window{UsedPct: 61.25, ResetsAt: at(-1)}, ObservedAt: at(-3 * days)}
	return a
}

// addSample stores a reading of dirA's weekly limit taken at sec, with no known
// reset time.
func addSample(t *testing.T, s *store.SQLite, sec int, usedPct float64) {
	t.Helper()
	must(t, s.AddLimitSample(t.Context(), dirA, domain.Limits{SevenDay: &domain.Window{UsedPct: usedPct}, ObservedAt: at(sec)}))
}

func addCall(t *testing.T, s *store.SQLite, sec int) {
	t.Helper()
	must(t, s.AddUsage(t.Context(), dirA, domain.APIRequest{At: at(sec), Session: s1, Model: opus, CostUSD: 1}))
}

// storedIn returns how many rows of dir's account table holds, whether or not
// this version can read them.
func storedIn(t *testing.T, path, table string, dir domain.ConfigDir) any {
	t.Helper()
	return rowOf(t, rawDB(t, path), `SELECT count(*) FROM `+table+` WHERE dir = '`+string(dir)+`'`)[0]
}

func TestSQLite_ForgetAccountsKeepsAnAccountWhileAnythingOfItIsKept(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, s *store.SQLite, path string){
		"a session seen since": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateEnded, 0)))
		},
		"a session found ended since": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			lost := sessionAt(s1, domain.StateEnded, 0)
			lost.LastSeenAt = at(-40)
			must(t, s.UpsertSession(t.Context(), lost))
		},
		"an old session that has not ended": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateIdle, -40*days)))
		},
		"an old session that is parked": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateParked, -40*days)))
		},
		"a session this version cannot read": func(t *testing.T, s *store.SQLite, path string) {
			t.Helper()
			must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateEnded, 0)))
			execDB(t, rawDB(t, path), `UPDATE sessions SET kind = 'remote'`)
		},
		"a call": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			addCall(t, s, 0)
		},
		"a sample of its weekly limit": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			addSample(t, s, 0, 40)
		},
		"a sample of its 5-hour limit": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			must(t, s.AddLimitSample(t.Context(), dirA, domain.Limits{FiveHour: &domain.Window{UsedPct: 40}, ObservedAt: at(0)}))
		},
		"a span on credits that began before": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			addSample(t, s, -40*days, 100)
			addSample(t, s, 0, 100)
		},
		"a value base whose week reset since": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			must(t, s.SetValueBase(t.Context(), dirA, baseUntil(at(0), 2.5)))
		},
		// With a retention shorter than a week, its last reading can still stand.
		"a weekly limit that reset since": func(t *testing.T, s *store.SQLite, _ string) {
			t.Helper()
			a := unusedAccount(dirA)
			a.Limits.SevenDay.ResetsAt = at(0)
			must(t, s.UpsertAccount(t.Context(), a))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := openStore(t)
			must(t, s.UpsertAccount(t.Context(), unusedAccount(dirA)))
			use(t, s, path)
			before, skippedBefore, err := s.Load(t.Context(), at(0))
			must(t, err)

			must(t, s.ForgetAccounts(t.Context(), at(0)))

			after, skipped, err := s.Load(t.Context(), at(0))
			must(t, err)
			if len(after.Accounts) != 1 || !reflect.DeepEqual(after, before) || skipped != skippedBefore {
				t.Errorf("the history gives\n%+v, skipped %+v\nwant all it gave before\n%+v, skipped %+v", after, skipped, before, skippedBefore)
			}
		})
	}
}

func TestSQLite_ForgetAccountsLeavesNothingOfAnAccountNoLongerUsed(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, s *store.SQLite){
		"nothing but its row": func(*testing.T, *store.SQLite) {},
		"all it had is from before": func(t *testing.T, s *store.SQLite) {
			t.Helper()
			must(t, s.UpsertSession(t.Context(), sessionAt(s1, domain.StateEnded, -1)))
			addCall(t, s, -60)
			addSample(t, s, -1, 40)
			must(t, s.SetValueBase(t.Context(), dirA, baseUntil(at(-1), 2.5)))
		},
		// No reading comes that would end the span, and each prune keeps the
		// sample that stands for it.
		"its limit never seen to reset": func(t *testing.T, s *store.SQLite) {
			t.Helper()
			addSample(t, s, -40*days, 100)
			must(t, s.Prune(t.Context(), at(-days)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := openStore(t)
			must(t, s.UpsertAccount(t.Context(), unusedAccount(dirA)))
			use(t, s)
			must(t, s.UpsertAccount(t.Context(), unusedAccount(dirB)))
			must(t, s.AddLimitSample(t.Context(), dirB, domain.Limits{SevenDay: &domain.Window{UsedPct: 40}, ObservedAt: at(0)}))
			must(t, s.SetValueBase(t.Context(), dirB, baseUntil(at(5*days), 1.25)))

			must(t, s.ForgetAccounts(t.Context(), at(0)))

			want := tracker.Restored{
				Accounts:   []domain.Account{unusedAccount(dirB)},
				Samples:    map[domain.ConfigDir]domain.WindowSamples{dirB: {SevenDay: []domain.Sample{{At: at(0), UsedPct: 40}}}},
				ValueBases: map[domain.ConfigDir]tracker.ValueBase{dirB: baseUntil(at(5*days), 1.25)},
				Timelines:  map[domain.SessionID][]domain.Transition{},
			}
			if got := load(t, s, at(0)); !reflect.DeepEqual(got, want) {
				t.Errorf("the history gives\n%+v\nwant only the account in use\n%+v", got, want)
			}
			if n := storedIn(t, path, "accounts", dirA); n != int64(0) {
				t.Errorf("%v rows of the account are on disk, want none", n)
			}
		})
	}
}

// Load counts the row as skipped, and the log says that it is left as it is for
// a version that can read it.
func TestSQLite_ForgetAccountsLeavesAnAccountItCannotRead(t *testing.T) {
	s, path := openStore(t)
	must(t, s.UpsertAccount(t.Context(), unusedAccount(dirA)))
	db := rawDB(t, path)
	execDB(t, db, `UPDATE accounts SET auth = 'passkey'`)
	before := rowOf(t, db, `SELECT * FROM accounts`)

	must(t, s.ForgetAccounts(t.Context(), at(0)))

	if after := rowOf(t, db, `SELECT * FROM accounts`); !slices.Equal(after, before) {
		t.Errorf("the row holds\n%v\nwant it as it was\n%v", after, before)
	}
}
