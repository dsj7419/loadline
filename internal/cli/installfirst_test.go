package cli_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/cli/daemontest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/store"
)

// anotherInstalled is why a server does not start while another version is
// installed.
var anotherInstalled = "another version of Loadline is installed, which may not be able to read the history that this one writes; " +
	"run loadline install first, which replaces it with this one, " + cli.Version

// installAnother makes the installed program another than the running one.
func installAnother(t *testing.T, paths config.Paths) {
	t.Helper()
	program := filepath.FromSlash(selfinstall.Path(paths.DataDir))
	writeAllFiles(t, map[string]string{program: "an earlier loadline"})
	// As install leaves it: doctor has another line for one that cannot be run.
	if err := os.Chmod(program, 0o700); err != nil {
		t.Fatal(err)
	}
}

// installThis installs the running program.
func installThis(t *testing.T, paths config.Paths) {
	t.Helper()
	if _, err := selfinstall.Install(exetest.Path(t), paths.DataDir); err != nil {
		t.Fatal(err)
	}
}

// installUnreadable installs a program that cannot be read, and so not told
// from the running one.
func installUnreadable(t *testing.T, paths config.Paths) {
	t.Helper()
	installThis(t, paths)
	fspermtest.Unreadable(t, filepath.FromSlash(selfinstall.Path(paths.DataDir)))
}

// putOldHistory gives Loadline the history of a server of 0.1.1 that was ended
// hard: most of it is in the write-ahead log.
func putOldHistory(t *testing.T, paths config.Paths) {
	t.Helper()
	from := filepath.Join("..", "store", "testdata", "history-0.1.1", "ended-hard")
	if err := os.CopyFS(filepath.Dir(paths.DBFile), os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

// putHistory gives Loadline an empty history of this version.
func putHistory(t *testing.T, paths config.Paths) {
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
	putHistory(t, paths)
	db, err := sql.Open("sqlite", paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
}

// historyFiles returns what the history's database and its write-ahead log
// hold. An empty log says no more than none: SQLite leaves one after a look.
func historyFiles(t *testing.T, paths config.Paths) [2]string {
	t.Helper()
	var held [2]string
	for i, path := range []string{paths.DBFile, paths.DBFile + "-wal"} {
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		held[i] = string(data)
	}
	return held
}

// installFirstRows are what may be installed and in the history as a server is
// to start. says is why it does not, or "" when it does.
var installFirstRows = map[string]struct {
	installed func(t *testing.T, paths config.Paths)
	history   func(t *testing.T, paths config.Paths)
	says      func(paths config.Paths) string
}{
	"another version, with its history":                     {installed: installAnother, history: putOldHistory, says: anotherIsInstalled},
	"another version, without a history":                    {installed: installAnother, says: anotherIsInstalled},
	"another version, with a history it does not matter to": {installed: installAnother, history: putHistory},
	// The older of the two must not send the user to install, which would put it
	// in the newer one's place.
	"another version, with a history newer than this one": {installed: installAnother, history: putNewerHistory},
	"a program that cannot be read": {
		installed: installUnreadable, history: putOldHistory,
		says: func(paths config.Paths) string {
			_, err := selfinstall.AnotherInstalled(paths.DataDir)
			return fmt.Sprintf("the installed Loadline cannot be compared with this one, and may not be able to read the history that this one writes: %v", err)
		},
	},
	"this version, with an earlier one's history": {installed: installThis, history: putOldHistory},
	"nothing, with an earlier version's history":  {history: putOldHistory},
	"nothing, without a history":                  {},
}

func anotherIsInstalled(config.Paths) string { return anotherInstalled }

func TestServe_WaitsForTheInstallWhereTheInstalledVersionMayNotReadItsHistory(t *testing.T) {
	for name, tt := range installFirstRows {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			want, before := prepare(t, f.Paths, tt.installed, tt.history, tt.says)

			serves, err := serveUntilListening(t.Context(), f.Options())

			if want != "" {
				if serves || !says(err, want) {
					t.Errorf("Serve listened: %t, and returned %v; want no server and %q", serves, err, want)
				}
				if historyFiles(t, f.Paths) != before {
					t.Error("the server that did not start changed the history")
				}
				if _, err := os.Lstat(f.Paths.TokenFile); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the server that did not start left a token (%v)", err)
				}
				return
			}
			if !serves || err != nil {
				t.Errorf("Serve listened: %t, and returned %v; want a server", serves, err)
			}
			if !store.SchemaStays(t.Context(), f.Paths.DBFile) {
				t.Error("the server left a history of an earlier version, or none")
			}
		})
	}
}

// serveUntilListening runs Serve with o until it listens, and has its history
// open, or returns. It reports whether it listened.
func serveUntilListening(ctx context.Context, o cli.ServeOptions) (listened bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, serveOnceBound)
	defer cancel()
	o.Ready = func(string) {
		listened = true
		cancel()
	}
	err = cli.Serve(ctx, o)
	return listened, err
}

// prepare installs a program and makes a history, each where there is one to
// make. It returns why no server starts, "" when one does, and the history's
// files.
func prepare(t *testing.T, paths config.Paths, installed, history func(*testing.T, config.Paths), says func(config.Paths) string) (reason string, files [2]string) {
	t.Helper()
	if history != nil {
		history(t, paths)
	}
	if installed != nil {
		installed(t, paths)
	}
	if says != nil {
		reason = says(paths)
	}
	return reason, historyFiles(t, paths)
}

// open starts the server detached, where nobody reads what it says, so it says
// itself why none starts.
func TestOpen_SaysThatTheServerWaitsForTheInstall(t *testing.T) {
	for name, tt := range installFirstRows {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			want, before := prepare(t, f.Paths, tt.installed, tt.history, tt.says)

			got := runOpen(t.Context(), f.options(func(string, ...string) error {
				f.Start()
				return nil
			}))

			if want == "" {
				if got != (openResult{}) || len(f.spawns.started()) != 1 {
					t.Errorf("open = %+v and started %q, want 0 without a word and one server", got, f.spawns.started())
				}
				return
			}
			if got != (openResult{code: 1, stderr: "loadline: " + want + "\n"}) {
				t.Errorf("open = %+v, want 1 and %q", got, want)
			}
			if urls, _ := f.opens.opened(); len(f.spawns.started()) != 0 || len(urls) != 0 {
				t.Errorf("open started %q and opened %q, want neither", f.spawns.started(), urls)
			}
			if historyFiles(t, f.Paths) != before {
				t.Error("open changed the history")
			}
		})
	}
}

// A server puts right what keeps the user out of the data directory, and can
// compare the programs only then. So open leaves the question to it there, and
// to loadline serve to say why none started.
func TestOpen_LeavesALockedDataDirectoryToTheServer(t *testing.T) {
	for name, tt := range map[string]struct {
		installed, history func(t *testing.T, paths config.Paths)
		refused            bool
	}{
		"this version, with its history": {installed: installThis, history: putHistory},
		"nothing":                        {},
		"another version, with an earlier one's history": {installed: installAnother, history: putOldHistory, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			f.Paths = daemontest.New(t, cli.SealedPlatform, cli.Version).Paths // whose config is apart from the data directory
			f.configureBrowser(f.browser, "")
			if err := os.MkdirAll(filepath.Join(f.Paths.DataDir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			_, before := prepare(t, f.Paths, tt.installed, tt.history, nil)
			lockOutOfAll(t, f.Paths)
			o := f.options(func(string, ...string) error {
				if tt.refused {
					if err := serveOnce(t, f.Options()); !says(err, anotherInstalled) {
						t.Errorf("Serve: %v, want %q", err, anotherInstalled)
					}
					return nil
				}
				f.Start()
				return nil
			})

			got := runOpen(t.Context(), o)

			want := openResult{}
			if tt.refused {
				want = openResult{code: 1, stderr: fmt.Sprintf(
					"loadline: the server started on port %d did not answer within %v; run loadline serve to see why\n", f.Port, serverStartWait)}
			}
			if got != want {
				t.Errorf("open = %+v, want %+v", got, want)
			}
			if tt.refused {
				if err := serveOnce(t, f.Options()); !says(err, anotherInstalled) {
					t.Errorf("loadline serve then says %v, want %q", err, anotherInstalled)
				}
				if historyFiles(t, f.Paths) != before {
					t.Error("the server that open started changed the history")
				}
			}
		})
	}
}

// A server that runs already is as good as it was.
func TestOpen_OpensARunningServersDashboardThoughAnotherVersionIsInstalled(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()
	installAnother(t, f.Paths)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got != (openResult{}) {
		t.Errorf("open = %+v, want 0 without a word", got)
	}
	f.assertOpenedSignedIn(t, f.inOwnProfile())
}

func TestServe_NeitherOfTwoServersChangesTheHistoryOfAnotherVersion(t *testing.T) {
	f := newServeFixture(t)
	putOldHistory(t, f.Paths)
	installAnother(t, f.Paths)
	before := historyFiles(t, f.Paths)
	second := f.Options()
	second.Port = porttest.Free(t)

	returned := make(chan error, 2)
	for _, o := range []cli.ServeOptions{f.Options(), second} {
		// On the real clock, as one of the two waits for the other's lock.
		o.Clock, o.Ticker = nil, nil
		go func() { returned <- serveOnce(t, o) }()
	}

	for range 2 {
		if err := <-returned; !says(err, anotherInstalled) {
			t.Errorf("Serve: %v, want %q", err, anotherInstalled)
		}
	}
	if historyFiles(t, f.Paths) != before {
		t.Error("the servers changed the history")
	}
}

// A demo keeps no history.
func TestServe_ADemoStartsThoughAnotherVersionIsInstalled(t *testing.T) {
	f := newServeFixture(t)
	putOldHistory(t, f.Paths)
	installAnother(t, f.Paths)
	before := historyFiles(t, f.Paths)

	f.Start(func(o *cli.ServeOptions) { o.Demo = true })

	if historyFiles(t, f.Paths) != before {
		t.Error("the demo changed the history")
	}
}

func TestDoctor_NamesAnInstalledProgramThatIsAnother(t *testing.T) {
	for name, tt := range map[string]struct {
		installed func(t *testing.T, paths config.Paths)
		line      func(program string, err error) string
	}{
		"this version": {installThis, func(program string, _ error) string { return "✔ binary: " + program }},
		"another version": {installAnother, func(program string, _ error) string {
			return "! binary: " + program + " is another version than this loadline; loadline install replaces it with this one, " + cli.Version
		}},
		"a program that cannot be read": {installUnreadable, func(_ string, err error) string {
			return fmt.Sprintf("! binary: cannot be compared with this loadline: %v", err)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			serveHome(t, porttest.Free(t))
			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			tt.installed(t, paths)
			_, err = selfinstall.AnotherInstalled(paths.DataDir)

			got := run(t, "doctor", "--config-dir", t.TempDir())

			want := tt.line(filepath.FromSlash(selfinstall.Path(paths.DataDir)), err)
			if !strings.Contains(got.stdout, "\n"+want+"\n") {
				t.Errorf("doctor's stdout lacks %q:\n%s", want, got.stdout)
			}
		})
	}
}
