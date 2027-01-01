package cli_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/wire"
)

// platformOnPort returns a platform on port whose paths are an empty temporary
// directory: no config.json, no token, no server lock. A command given it has
// no config that names a port, so it must take the port from the platform and
// never a port baked into the code.
func platformOnPort(t *testing.T, port int) config.Platform {
	t.Helper()
	dir := t.TempDir()
	return config.Platform{
		Port: port,
		Paths: func() (config.Paths, error) {
			return config.Paths{
				DataDir:    dir,
				ConfigFile: filepath.Join(dir, "config.json"),
				TokenFile:  filepath.Join(dir, "token"),
				SpoolDir:   filepath.Join(dir, "spool"),
				ServerLock: filepath.Join(dir, "server.lock"),
			}, nil
		},
	}
}

// TestRun_ACommandWithNoConfigUsesThePlatformsPort checks that every command
// that talks to the server reaches the port of the platform it was given when
// no config file names one, and so never a port baked into the code. A plain
// listener stands in for the server: it is not a Loadline server, so it has
// only to be reached. open, meeting a program on the port that is not Loadline,
// opens nothing and fails; that it reaches the port at all is what this pins.
func TestRun_ACommandWithNoConfigUsesThePlatformsPort(t *testing.T) {
	for name, tc := range map[string]struct {
		args         []string
		stdin        string
		opensNothing bool
	}{
		"stop":   {args: []string{"stop"}},
		"status": {args: []string{"status"}},
		"open":   {args: []string{"open"}, opensNothing: true},
		"hook":   {args: []string{"hook"}, stdin: `{"session_id":"s1","hook_event_name":"PostToolUse"}`},
		"tap":    {args: []string{"tap"}, stdin: `{"session_id":"s1"}`},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Bool
			port := porttest.Free(t)
			servertest.ServeOn(t, port, func(w http.ResponseWriter, _ *http.Request) {
				asked.Store(true)
				w.WriteHeader(http.StatusOK)
			})

			stdio := console.IO{In: strings.NewReader(tc.stdin), Out: io.Discard, Err: io.Discard}
			code := cli.Run(t.Context(), tc.args, stdio, platformOnPort(t, port))

			if !asked.Load() {
				t.Errorf("%s did not reach the platform's port %d", name, port)
			}
			// A non-Loadline program on the port is refused before the dashboard
			// is opened, so a zero exit would mean open opened something.
			if tc.opensNothing && code == 0 {
				t.Errorf("%s exited 0 after meeting a non-Loadline program on the port; it should open nothing and fail", name)
			}
		})
	}
}

// TestRunServe_WithNoConfiguredPortServesOnThePlatformsPort checks that serve,
// given a config that names no port, binds the port the platform supplies and
// never a port baked into the code. A port baked in would serve elsewhere, and
// the server would not answer where the platform said.
func TestRunServe_WithNoConfiguredPortServesOnThePlatformsPort(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	// A config that names no port leaves the port to the platform. The
	// claudePath need not exist, as serve never runs claude.
	contents := fmt.Sprintf(`{"claudePath":%q}`, filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	port := porttest.Free(t)
	platform := cli.SealedPlatform
	platform.Port = port
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- cli.RunServe(ctx, []string{"--no-open"},
			console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, platform)
	}()

	waitServing(t, "the server on the platform's port", serverclient.Client{BaseURL: wire.BaseURL(port)})

	cancel()
	if code := <-done; code != 0 {
		t.Errorf("RunServe = %d, want 0", code)
	}
}
