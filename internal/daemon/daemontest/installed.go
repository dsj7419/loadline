package daemontest

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/store"
)

// Found is what a server finds as it is to start: the program that is
// installed and the history, each nil where there is none.
type Found struct {
	Installed func(t *testing.T, paths config.Paths)
	History   func(t *testing.T, paths config.Paths)
	// refusal is why a server of version does not start there. Nil means that
	// it starts.
	refusal func(paths config.Paths, version string) string
}

// Starts are the finds that differ in what a server makes of them, by name.
var Starts = map[string]Found{
	"another version, with its history":                     {Installed: InstallAnother, History: PutOldHistory, refusal: anotherIsInstalled},
	"another version, without a history":                    {Installed: InstallAnother, refusal: anotherIsInstalled},
	"another version, with a history it does not matter to": {Installed: InstallAnother, History: PutHistory},
	// The older of the two must not send the user to install, which would put it
	// in the newer one's place.
	"another version, with a history newer than this one": {Installed: InstallAnother, History: putNewerHistory},
	"a program that cannot be read": {
		Installed: InstallUnreadable, History: PutOldHistory,
		refusal: func(paths config.Paths, _ string) string {
			_, err := selfinstall.AnotherInstalled(paths.DataDir)
			return fmt.Sprintf("the installed Loadline cannot be compared with this one, and may not be able to read the history that this one writes: %v; run loadline install, which puts this right or says what keeps you out", err)
		},
	},
	"this version, with an earlier one's history": {Installed: InstallThis, History: PutOldHistory},
	"nothing, with an earlier version's history":  {History: PutOldHistory},
	"nothing, without a history":                  {},
}

// Put puts there what is to be found. It returns why no server of version
// starts, "" when one does, and the history's files.
func (f Found) Put(t *testing.T, paths config.Paths, version string) (refusal string, files [2]string) {
	t.Helper()
	if f.History != nil {
		f.History(t, paths)
	}
	if f.Installed != nil {
		f.Installed(t, paths)
	}
	if f.refusal != nil {
		refusal = f.refusal(paths, version)
	}
	return refusal, HistoryFiles(t, paths)
}

func anotherIsInstalled(_ config.Paths, version string) string { return AnotherInstalled(version) }

// AnotherInstalled is why a server of version does not start while another
// version is installed.
func AnotherInstalled(version string) string {
	return "another version of Loadline is installed, which may not be able to read the history that this one writes; " +
		"run loadline install first, which replaces it with this one, " + version
}

// InstallAnother makes the installed program another than the running one.
func InstallAnother(t *testing.T, paths config.Paths) {
	t.Helper()
	program := filepath.FromSlash(selfinstall.Path(paths.DataDir))
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	// As install leaves it: doctor has another line for one that cannot be run.
	if err := os.WriteFile(program, []byte("an earlier loadline"), 0o700); err != nil { //nolint:gosec // G306: a program is run
		t.Fatal(err)
	}
}

// InstallThis installs the running program.
func InstallThis(t *testing.T, paths config.Paths) {
	t.Helper()
	if _, err := selfinstall.Install(exetest.Path(t), paths.DataDir); err != nil {
		t.Fatal(err)
	}
}

// InstallUnreadable installs a program that cannot be read, and so not told
// from the running one.
func InstallUnreadable(t *testing.T, paths config.Paths) {
	t.Helper()
	InstallThis(t, paths)
	fspermtest.Unreadable(t, filepath.FromSlash(selfinstall.Path(paths.DataDir)))
}

// PutOldHistory gives Loadline the history of a server of 0.1.1 that was ended
// hard: most of it is in the write-ahead log. The package under test lies
// beside package store, whose testdata holds it.
func PutOldHistory(t *testing.T, paths config.Paths) {
	t.Helper()
	from := filepath.Join("..", "store", "testdata", "history-0.1.1", "ended-hard")
	if err := os.CopyFS(filepath.Dir(paths.DBFile), os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

// PutHistory gives Loadline an empty history of this version.
func PutHistory(t *testing.T, paths config.Paths) {
	t.Helper()
	history, err := store.Open(t.Context(), paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}
}

// putNewerHistory gives Loadline a history that a version after this one wrote.
func putNewerHistory(t *testing.T, paths config.Paths) {
	t.Helper()
	PutHistory(t, paths)
	db, err := sql.Open("sqlite", paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
}

// HistoryFiles returns what the history's database and its write-ahead log
// hold. An empty log says no more than none: SQLite leaves one after a look.
func HistoryFiles(t *testing.T, paths config.Paths) [2]string {
	t.Helper()
	var held [2]string
	for i, path := range []string{paths.DBFile, paths.DBFile + "-wal"} {
		data, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test's own
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		held[i] = string(data)
	}
	return held
}
