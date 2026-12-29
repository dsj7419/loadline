package store_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/store"
)

// copyHistory puts the files of a history that 0.1.1 wrote, in the folder of
// that name in testdata, beside path.
func copyHistory(t *testing.T, name, path string) {
	t.Helper()
	must(t, os.CopyFS(filepath.Dir(path), os.DirFS(filepath.Join("testdata", "history-0.1.1", name))))
}

// databaseAndLog returns what the database at path and its write-ahead log
// hold. An empty log says no more than none: SQLite leaves one after a look.
func databaseAndLog(t *testing.T, path string) [2]string {
	t.Helper()
	var held [2]string
	for i, file := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		held[i] = string(data)
	}
	return held
}

// A server that was ended hard leaves nearly all of its history in the
// write-ahead log, which any connection that may write moves into the database
// as it closes.
func TestSchemaStays_TellsWithoutChangingAHistory(t *testing.T) {
	written := func(name string) func(*testing.T, string) {
		return func(t *testing.T, path string) { t.Helper(); copyHistory(t, name, path) }
	}
	holding := func(content string) func(*testing.T, string) {
		return func(t *testing.T, path string) { t.Helper(); filetest.Write(t, path, []byte(content)) }
	}
	for name, tt := range map[string]struct {
		put  func(t *testing.T, path string)
		want bool
	}{
		"0.1.1's, its server stopped":    {put: written("stopped")},
		"0.1.1's, its server ended hard": {put: written("ended-hard")},
		"this version's": {want: true, put: func(t *testing.T, path string) {
			t.Helper()
			must(t, reopen(t, path).Close())
		}},
		"0.1.1's, opened by this version since": {want: true, put: func(t *testing.T, path string) {
			t.Helper()
			copyHistory(t, "ended-hard", path)
			must(t, reopen(t, path).Close())
		}},
		"a newer version's": {want: true, put: func(t *testing.T, path string) {
			t.Helper()
			db := rawDB(t, path)
			if _, err := db.ExecContext(t.Context(), `CREATE TABLE future (x); PRAGMA user_version = 99`); err != nil {
				t.Fatal(err)
			}
			must(t, db.Close())
		}},
		"an empty file":   {put: holding("")},
		"some other file": {put: holding(strings.Repeat("not a database; ", 64))},
	} {
		t.Run(name, func(t *testing.T) {
			// A folder with characters that mean something in a URI.
			path := filepath.Join(t.TempDir(), "50%41 #1 & more", "loadline.db")
			must(t, os.Mkdir(filepath.Dir(path), 0o700))
			tt.put(t, path)
			before := databaseAndLog(t, path)

			got := store.SchemaStays(t.Context(), path)

			if got != tt.want {
				t.Errorf("SchemaStays = %t, want %t", got, tt.want)
			}
			if databaseAndLog(t, path) != before {
				t.Error("the look changed the database or its log")
			}
		})
	}
}

func TestSchemaStays_MakesNoHistoryWhereThereIsNone(t *testing.T) {
	dir := t.TempDir()

	if store.SchemaStays(t.Context(), filepath.Join(dir, "loadline.db")) {
		t.Error("SchemaStays = true without a history")
	}
	if names := filetest.Names(t, dir); len(names) != 0 {
		t.Errorf("the look left %q", names)
	}
}

// While a server has the history open, what it wrote last is in the log alone.
func TestSchemaStays_ReadsAHistoryInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loadline.db")
	reopen(t, path)

	if !store.SchemaStays(t.Context(), path) {
		t.Error("SchemaStays = false for a history that this version has open")
	}
}
