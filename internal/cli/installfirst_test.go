package cli_test

import (
	"context"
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
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/store"
)

func TestServe_WaitsForTheInstallWhereTheInstalledVersionMayNotReadItsHistory(t *testing.T) {
	for name, tt := range daemontest.Starts {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			want, before := tt.Put(t, f.Paths, cli.Version)

			serves, err := serveUntilListening(t.Context(), f.Options())

			if want != "" {
				if serves || !says(err, want) {
					t.Errorf("Serve listened: %t, and returned %v; want no server and %q", serves, err, want)
				}
				if daemontest.HistoryFiles(t, f.Paths) != before {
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

// open starts the server detached, where nobody reads what it says, so it says
// itself why none starts.
func TestOpen_SaysThatTheServerWaitsForTheInstall(t *testing.T) {
	for name, tt := range daemontest.Starts {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			want, before := tt.Put(t, f.Paths, cli.Version)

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
			if urls, _ := f.opens.Opened(); len(f.spawns.started()) != 0 || len(urls) != 0 {
				t.Errorf("open started %q and opened %q, want neither", f.spawns.started(), urls)
			}
			if daemontest.HistoryFiles(t, f.Paths) != before {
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
		found   daemontest.Found
		refused bool
	}{
		"this version, with its history": {found: daemontest.Found{Installed: daemontest.InstallThis, History: daemontest.PutHistory}},
		"nothing":                        {},
		"another version, with an earlier one's history": {found: daemontest.Found{Installed: daemontest.InstallAnother, History: daemontest.PutOldHistory}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			f.Paths = daemontest.New(t, cli.SealedPlatform, cli.Version).Paths // whose config is apart from the data directory
			f.configureBrowser(f.browser, "")
			if err := os.MkdirAll(filepath.Join(f.Paths.DataDir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			_, before := tt.found.Put(t, f.Paths, cli.Version)
			lockOutOfAll(t, f.Paths)
			o := f.options(func(string, ...string) error {
				if tt.refused {
					if err := f.Launch().Returned(t); err == nil || err.Error() != daemontest.AnotherInstalled(cli.Version) {
						t.Errorf("Serve: %v, want %q", err, daemontest.AnotherInstalled(cli.Version))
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
				if err := f.Launch().Returned(t); err == nil || err.Error() != daemontest.AnotherInstalled(cli.Version) {
					t.Errorf("loadline serve then says %v, want %q", err, daemontest.AnotherInstalled(cli.Version))
				}
				if daemontest.HistoryFiles(t, f.Paths) != before {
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
	daemontest.InstallAnother(t, f.Paths)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got != (openResult{}) {
		t.Errorf("open = %+v, want 0 without a word", got)
	}
	f.assertOpenedSignedIn(t, f.inOwnProfile())
}

func TestServe_NeitherOfTwoServersChangesTheHistoryOfAnotherVersion(t *testing.T) {
	f := newServeFixture(t)
	daemontest.PutOldHistory(t, f.Paths)
	daemontest.InstallAnother(t, f.Paths)
	before := daemontest.HistoryFiles(t, f.Paths)
	second := f.Options()
	second.Port = porttest.Free(t)

	returned := make(chan error, 2)
	for _, o := range []cli.ServeOptions{f.Options(), second} {
		// On the real clock, as one of the two waits for the other's lock.
		o.Clock, o.Ticker = nil, nil
		go func() { returned <- serveOnce(t, o) }()
	}

	for range 2 {
		if err := <-returned; !says(err, daemontest.AnotherInstalled(cli.Version)) {
			t.Errorf("Serve: %v, want %q", err, daemontest.AnotherInstalled(cli.Version))
		}
	}
	if daemontest.HistoryFiles(t, f.Paths) != before {
		t.Error("the servers changed the history")
	}
}

// A demo keeps no history.
func TestServe_ADemoStartsThoughAnotherVersionIsInstalled(t *testing.T) {
	f := newServeFixture(t)
	daemontest.PutOldHistory(t, f.Paths)
	daemontest.InstallAnother(t, f.Paths)
	before := daemontest.HistoryFiles(t, f.Paths)

	f.Start(func(o *cli.ServeOptions) { o.Demo = true })

	if daemontest.HistoryFiles(t, f.Paths) != before {
		t.Error("the demo changed the history")
	}
}

func TestDoctor_NamesAnInstalledProgramThatIsAnother(t *testing.T) {
	for name, tt := range map[string]struct {
		installed func(t *testing.T, paths config.Paths)
		line      func(program string, err error) string
	}{
		"this version": {daemontest.InstallThis, func(program string, _ error) string { return "✔ binary: " + program }},
		"another version": {daemontest.InstallAnother, func(program string, _ error) string {
			return "! binary: " + program + " is another version than this loadline; loadline install replaces it with this one, " + cli.Version
		}},
		"a program that cannot be read": {daemontest.InstallUnreadable, func(_ string, err error) string {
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
