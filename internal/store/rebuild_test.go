package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

const storedName = "opal-ferry-at-dawn"

// namedSessions is the statement with which versions 0.1.x wrote count
// sessions, each named after name.
func namedSessions(count int, name string) string {
	var b strings.Builder
	for i := range count {
		fmt.Fprintf(&b, `INSERT INTO sessions (id, dir, kind, pid, name, project_dir, state, wait_reason, end_reason,
			state_at, started_at, last_seen_at, lost, subagents, subagent_ids, metrics_json)
			VALUES ('s%03d', '/home/dev/.claude', 'interactive', 4242, '%s %03d', '', 'idle', '', '', 1, 1, 1, 0, 0, '{}', '{}')
			ON CONFLICT (id) DO UPDATE SET name = excluded.name;`, i, name, i)
	}
	return b.String()
}

// namedHistory is the path of a history that the second version of the schema
// left after statements, with storedName somewhere in the file.
func namedHistory(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loadline.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range append([]string{migrations[0], migrations[1]}, statements...) {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if len(filesWithName(t, path)) == 0 {
		t.Fatal("the history holds no name to begin with; the test would prove nothing")
	}
	return path
}

// filesWithName returns those of the database's files that hold storedName.
func filesWithName(t *testing.T, path string) []string {
	t.Helper()
	return filesWith(t, path, storedName)
}

// filesWith returns those of the database's files that hold text.
func filesWith(t *testing.T, path, text string) []string {
	t.Helper()
	var found []string
	for _, name := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		data, err := os.ReadFile(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(text)) {
			found = append(found, filepath.Base(name))
		}
	}
	return found
}

func openHistory(t *testing.T, path string) *SQLite {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Versions 0.1.x left a deleted or replaced row in the file until something else
// needed the space. With enough sessions, that is where most old names lie, and
// dropping the column reaches none of them.
func TestRebuild_LeavesNoSessionNameOnDisk(t *testing.T) {
	for name, statements := range map[string][]string{
		"a session still there":      {namedSessions(1, storedName)},
		"many sessions, renamed":     {namedSessions(200, storedName), namedSessions(200, "x")},
		"many sessions, cleaned up":  {namedSessions(200, storedName), `DELETE FROM sessions`},
		"some sessions, one deleted": {namedSessions(2, storedName), namedSessions(1, "x"), `DELETE FROM sessions WHERE id = 's001'`},
	} {
		t.Run(name, func(t *testing.T) {
			path := namedHistory(t, statements...)
			s := openHistory(t, path)

			if err := s.Rebuild(t.Context()); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}

			if found := filesWithName(t, path); len(found) != 0 {
				t.Errorf("with the history open, %v still hold a session name", found)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if found := filesWithName(t, path); len(found) != 0 {
				t.Errorf("with the history closed, %v still hold a session name", found)
			}
		})
	}
}

// rebuildWhileRead has another connection read the database during a Rebuild
// that does not wait long for it.
func rebuildWhileRead(t *testing.T, s *SQLite, path string) error {
	t.Helper()
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	reading, err := reader.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reading.Rollback() }()
	var sessions int
	if err := reading.QueryRowContext(t.Context(), `SELECT count(*) FROM sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `PRAGMA busy_timeout = 50`); err != nil {
		t.Fatal(err)
	}
	return s.Rebuild(t.Context())
}

func rebuildCutShort(t *testing.T, s *SQLite, _ string) error {
	t.Helper()
	stopped, stop := context.WithCancel(t.Context())
	stop()
	return s.Rebuild(stopped)
}

// Of two paths to one folder, the server keeps the account of the one it met
// first.
func TestSQLite_AccountsKeepTheOrderInWhichTheyWereFirstStored(t *testing.T) {
	const account = `INSERT INTO accounts (dir, label, email, plan, org, auth) VALUES ('%s', '', '', '', '', 'subscription');`
	s := openHistory(t, namedHistory(t, namedSessions(1, storedName), fmt.Sprintf(account, "c"), fmt.Sprintf(account, "b")))
	store := func(dir domain.ConfigDir) {
		t.Helper()
		if err := s.UpsertAccount(t.Context(), domain.Account{Dir: dir, Email: "dev@example.com", Auth: domain.AuthSubscription}); err != nil {
			t.Fatal(err)
		}
	}
	assertOrder := func(when string, want ...domain.ConfigDir) {
		t.Helper()
		var got []domain.ConfigDir
		for _, a := range loadAll(t, s).Accounts {
			got = append(got, a.Dir)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: accounts %v, want %v", when, got, want)
		}
	}

	assertOrder("from an earlier version", "c", "b")
	store("a")
	store("c")
	assertOrder("stored again", "c", "b", "a")
	if err := s.Rebuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertOrder("rebuilt", "c", "b", "a")
	if err := s.Prune(t.Context(), crashT0.Add(1000*time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertOrder("pruned", "c", "b", "a")
}

// A rebuild that was cut short, or could not empty the log because another
// program was reading, is not taken for done.
func TestRebuild_TriesAgainAfterAFailure(t *testing.T) {
	for name, fail := range map[string]func(t *testing.T, s *SQLite, path string) error{
		"cut short":             rebuildCutShort,
		"another program reads": rebuildWhileRead,
	} {
		t.Run(name, func(t *testing.T) {
			path := namedHistory(t, namedSessions(200, storedName), namedSessions(200, "x"))
			s := openHistory(t, path)

			if err := fail(t, s, path); err == nil {
				t.Fatal("Rebuild = nil, want the failure")
			}
			if got := len(loadAll(t, s).Sessions); got != 200 {
				t.Errorf("%d sessions after the failure, want all 200", got)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if err := openHistory(t, path).Rebuild(t.Context()); err != nil {
				t.Fatalf("Rebuild at the next start: %v", err)
			}
			if found := filesWithName(t, path); len(found) != 0 {
				t.Errorf("%v still hold a session name", found)
			}
		})
	}
}

// Rebuilding a large history takes a second or more, so it is done once.
// SQLite counts the schema's version up with every VACUUM.
func TestRebuild_IsDoneOnce(t *testing.T) {
	s := openHistory(t, namedHistory(t, namedSessions(1, storedName)))
	schema := func() (version int) {
		if err := s.db.QueryRowContext(t.Context(), `PRAGMA schema_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}

	before := schema()
	if err := s.Rebuild(t.Context()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	first := schema()
	if err := s.Rebuild(t.Context()); err != nil {
		t.Fatalf("Rebuild again: %v", err)
	}
	if again := schema(); first == before || again != first {
		t.Errorf("schema version %d, then %d after a rebuild and %d after another, want only the first to change it", before, first, again)
	}
}
