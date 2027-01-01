package cli_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/cli/daemontest"
	"github.com/dsj7419/loadline/internal/porttest"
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
