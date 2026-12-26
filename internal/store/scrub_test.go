package store

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const scrubMarker = "opal-ferry-at-dawn"

// fileHoldsMarker reports whether the file at path exists and holds marker.
func fileHoldsMarker(t *testing.T, path, marker string) bool {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return bytes.Contains(data, []byte(marker))
}

// sessionRow upserts a session with name, as a status line or poll would have
// an earlier version do. Replacing a name this way is what leaves the old one
// in a page the row no longer uses.
func sessionRow(id, name string) string {
	return fmt.Sprintf(`INSERT INTO sessions (id, dir, kind, pid, name, project_dir, state, wait_reason, end_reason,
		state_at, started_at, last_seen_at, lost, subagents, subagent_ids, metrics_json)
		VALUES (%q, '/home/dev/.claude', 'interactive', 4242, %q, '', 'idle', '', '', 1, 1, 1, 0, 0, '{}', '{}')
		ON CONFLICT (id) DO UPDATE SET name = excluded.name;`, id, name)
}

// manySessionRows upserts sessions named after name, enough that the B-tree
// splits and moves rows rather than keeping them in one page.
func manySessionRows(name string) string {
	const count = 200
	var s string
	for i := range count {
		s += sessionRow(fmt.Sprintf("s%03d", i), fmt.Sprintf("%s %03d", name, i))
	}
	return s
}

// remnantHistory leaves a session name in a page no current row uses: the
// session that held it is cleaned up, as retention does, and another remains.
// A name a single small row keeps is overwritten in place when the row
// changes, so only one the row stops using lingers on disk.
func remnantHistory() []string {
	return []string{sessionRow("s1", scrubMarker), sessionRow("s2", "x"), `DELETE FROM sessions WHERE id = 's1'`}
}

// churnedHistory leaves names in pages no current row uses at the scale a busy
// machine reaches: many sessions whose titles are later replaced, so the B-tree
// has split and moved rows and the old names lie in pages a dropped column does
// not reclaim. Only a rebuild of the file clears them, so this history still
// holds the name once the column is gone.
func churnedHistory() []string {
	return []string{manySessionRows(scrubMarker), manySessionRows("x")}
}

// secondSchemaFile writes a database as the version-2 schema left it, holding
// nothing but what history adds, and returns its path. The version-2 schema
// still has the name column, and these writes go to a rollback journal with no
// secure_delete, as an earlier Loadline's did, so a replaced or deleted name
// stays in the file.
func secondSchemaFile(t *testing.T, history ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loadline.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	for _, statement := range append([]string{migrations[0], migrations[1]}, history...) {
		if _, err := raw.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("write the second schema: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	return path
}

func assertNoMarkerInAnyFile(t *testing.T, path, marker string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if fileHoldsMarker(t, path+suffix, marker) {
			t.Errorf("loadline.db%s still holds a session name after the upgrade", suffix)
		}
	}
}

// Whatever an earlier version did with a session's name — kept the live row,
// cleaned the session up, or the same at the scale a busy machine reaches —
// the upgrade leaves no byte of it in the file or its write-ahead log. The
// name of a live row lies in the pages a dropped column frees; one of a
// session since cleaned up, or replaced at scale as a B-tree splits pages,
// lies in pages no current row uses, which only a rebuild of the file clears.
func TestOpen_LeavesNoSessionNameInAnyFile(t *testing.T) {
	for name, history := range map[string][]string{
		"the live row holds it":          {sessionRow("s1", scrubMarker)},
		"the session was cleaned up":     remnantHistory(),
		"many sessions, all cleaned up":  {manySessionRows(scrubMarker), `DELETE FROM sessions`},
		"many sessions, titles replaced": {manySessionRows(scrubMarker), manySessionRows("x")},
	} {
		t.Run(name, func(t *testing.T) {
			path := secondSchemaFile(t, history...)
			if !fileHoldsMarker(t, path, scrubMarker) {
				t.Fatal("the session name is not on disk before the upgrade")
			}

			s, err := Open(t.Context(), path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			assertNoMarkerInAnyFile(t, path, scrubMarker)
		})
	}
}

// An interruption between dropping the column and rebuilding the file leaves
// the version at the column-dropped mark, with the old names still on disk;
// the next Open sees that mark and finishes the rebuild.
func TestOpen_FinishesARebuildLeftUndone(t *testing.T) {
	path := secondSchemaFile(t, churnedHistory()...)
	raw, err := sql.Open("sqlite", path+connOptions)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	raw.SetMaxOpenConns(1)
	if err := useWAL(t.Context(), raw); err != nil {
		t.Fatalf("useWAL: %v", err)
	}
	for _, step := range []int{3, columnDropped} {
		if err := applyStep(t.Context(), raw, step); err != nil {
			t.Fatalf("apply step %d: %v", step, err)
		}
	}
	if version, err := schemaVersion(t.Context(), raw); err != nil || version != columnDropped {
		t.Fatalf("version %d (%v) with the column dropped, want %d", version, err, columnDropped)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	if !fileHoldsMarker(t, path, scrubMarker) {
		t.Fatal("the session name is not on disk before the rebuild")
	}

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if version, err := schemaVersion(t.Context(), s.db); err != nil || version != rewritten {
		t.Errorf("version %d (%v) after the rebuild, want %d", version, err, rewritten)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	assertNoMarkerInAnyFile(t, path, scrubMarker)
}

// When the rebuild cannot finish, as on a full disk, the database still opens,
// at the column-dropped version, and reports why: the dashboard works, and the
// next start rebuilds the file and clears the name.
func TestOpen_KeepsHistoryWhenTheRebuildFails(t *testing.T) {
	path := secondSchemaFile(t, churnedHistory()...)
	full := errors.New("no space left on device")
	testHookRewrite = func() error { return full }
	t.Cleanup(func() { testHookRewrite = nil })

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !errors.Is(s.RewriteFailed(), full) {
		t.Errorf("RewriteFailed = %v, want %v", s.RewriteFailed(), full)
	}
	if version, err := schemaVersion(t.Context(), s.db); err != nil || version != columnDropped {
		t.Errorf("version %d (%v) after a failed rebuild, want %d", version, err, columnDropped)
	}
	if !fileHoldsMarker(t, path, scrubMarker) {
		t.Error("the session name is gone though the rebuild failed")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// With room again, the next start rebuilds and clears the name.
	testHookRewrite = nil
	s2, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if s2.RewriteFailed() != nil {
		t.Errorf("RewriteFailed = %v on the retry, want nil", s2.RewriteFailed())
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	assertNoMarkerInAnyFile(t, path, scrubMarker)
}

// The rebuild runs once, on the first open of an upgraded database, over the
// whole file; this keeps it quick enough not to hold up a server hand-over on
// a history a busy machine fills. It opens such a file and logs how long the
// open, the rebuild included, took.
func TestOpen_RebuildsALargeHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	raw.SetMaxOpenConns(1)
	for _, statement := range []string{migrations[0], migrations[1]} {
		if _, err := raw.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("write the second schema: %v", err)
		}
	}
	if _, err := raw.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200000)
		INSERT INTO limit_samples (dir, window, at, used_pct, resets_at) SELECT '/home/dev/.claude', 'five_hour', i, i / 3.0, i FROM n`); err != nil {
		t.Fatalf("fill the history: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}

	start := time.Now()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Logf("%d MB, 200k rows: opened, rebuild included, in %v", info.Size()>>20, time.Since(start).Round(10*time.Millisecond))
	if version, err := schemaVersion(t.Context(), s.db); err != nil || version != rewritten {
		t.Errorf("version %d (%v), want %d", version, err, rewritten)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
