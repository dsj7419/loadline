package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// startFailureMessage is the message of the log record a server that could
// not start leaves.
const startFailureMessage = `msg="loadline could not start"`

// serveOnceBound is how long serveOnce lets Serve run: far longer than a
// server takes to refuse to start, or to leave a port another one serves.
const serveOnceBound = 5 * time.Second

// serveOnce runs Serve with o until it returns, and returns what it returned.
// It is bounded, so that a server that wrongly starts gives way to the check;
// one the bound ended fails the test, since a server that serves until it is
// stopped returns nil, as one that leaves does.
func serveOnce(t *testing.T, o cli.ServeOptions) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), serveOnceBound)
	defer cancel()
	err := cli.Serve(ctx, o)
	if ctx.Err() != nil {
		t.Errorf("Serve (%v) ran until the %s bound ended it, want it to return by itself", err, serveOnceBound)
	}
	return err
}

// says reports whether err is there and says want, no more and no less.
func says(err error, want string) bool { return err != nil && err.Error() == want }

// logLines returns the lines of the log in the fixture's data directory,
// none when there is no log.
func logLines(t *testing.T, f *serveFixture) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.Paths.DataDir, "loadline.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// holdPort listens on a free loopback port with a server that is not
// Loadline's, until the test ends, and returns the port.
func holdPort(t *testing.T) int {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	other := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"app":"something-else"}`)
		}),
		ReadHeaderTimeout: time.Second,
	}
	go func() { _ = other.Serve(l) }()
	t.Cleanup(func() { _ = other.Close() })
	return hermetictest.PortOf(t, l.Addr())
}

// A server that a hook or a status line started has a stderr that goes
// nowhere, so why it could not start goes to its log as well: one line,
// which never holds the token.
func TestServe_LogsWhyItCouldNotStart(t *testing.T) {
	for name, setUp := range map[string]func(t *testing.T, f *serveFixture) (reason string){
		"a bad config": func(_ *testing.T, f *serveFixture) string {
			f.writeBrokenConfig(`{"idleExitMinutes":-5}`)
			return "idleExitMinutes -5 is below 0"
		},
		"a port it does not take": func(_ *testing.T, f *serveFixture) string {
			f.Port = 80
			return "port 80 is outside 1024-65535"
		},
		"a port another program holds": func(t *testing.T, f *serveFixture) string {
			t.Helper()
			f.Port = holdPort(t)
			return fmt.Sprintf("port %d is in use by another program", f.Port)
		},
		"another version is installed": func(t *testing.T, f *serveFixture) string {
			t.Helper()
			installAnother(t, f.Paths)
			return anotherInstalled
		},
		"a token file that holds no token": func(t *testing.T, f *serveFixture) string {
			t.Helper()
			// Nearly a token, which the log must not repeat.
			if err := os.WriteFile(f.Paths.TokenFile, []byte(strings.Repeat("5e", 31)), 0o600); err != nil {
				t.Fatalf("write token file: %v", err)
			}
			return "does not hold 64 hex characters"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			// Install made the data directory and the token.
			token := f.Token()
			reason := setUp(t, f)

			err := serveOnce(t, f.Options())

			if err == nil || !strings.Contains(err.Error(), reason) {
				t.Fatalf("Serve: %v, want %q", err, reason)
			}
			lines := logLines(t, f)
			if len(lines) != 1 || !strings.Contains(lines[0], "level=ERROR") ||
				!strings.Contains(lines[0], startFailureMessage) || !strings.Contains(lines[0], reason) {
				t.Errorf("log lines %q, want one error saying %q", lines, reason)
			}
			for _, secret := range []string{string(token), strings.Repeat("5e", 31)} {
				if strings.Contains(strings.Join(lines, ""), secret) {
					t.Errorf("log %q holds %q", lines, secret)
				}
			}
		})
	}
}

// Whoever runs loadline serve in a terminal reads there why it does not
// serve, in one line, and the exit code says that it failed.
func TestRunServe_SaysWhyItDoesNotServe(t *testing.T) {
	for name, setUp := range map[string]func(t *testing.T, paths config.Paths) (reason string){
		"a config that does not load": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			writeAllFiles(t, map[string]string{paths.ConfigFile: `{"idleExitMinutes":-5}`})
			return "invalid config " + paths.ConfigFile + ": idleExitMinutes -5 is below 0"
		},
		"a data directory that holds other things": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			writeAllFiles(t, map[string]string{filepath.Join(paths.DataDir, "notes.txt"): "mine"})
			return paths.DataDir + " holds notes.txt, which is not Loadline's: LOADLINE_HOME must be a folder of Loadline's own, " +
				"since Loadline makes it, and all it holds, private; set LOADLINE_HOME to a new folder"
		},
		"a port another program holds": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			port := holdPort(t)
			hermetictest.WriteConfig(t, paths.ConfigFile, `{}`, port)
			return fmt.Sprintf("port %d is in use by another program", port)
		},
		"another version is installed": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			installAnother(t, paths)
			return anotherInstalled
		},
		"a token file that holds no token": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			writeAllFiles(t, map[string]string{paths.TokenFile: "5e"})
			return "token file " + paths.TokenFile + " does not hold 64 hex characters; delete it to generate a new token"
		},
	} {
		t.Run(name, func(t *testing.T) {
			serveHome(t, porttest.Free(t))
			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			reason := setUp(t, paths)
			ctx, cancel := context.WithTimeout(t.Context(), serveOnceBound)
			defer cancel()
			var stdout, stderr bytes.Buffer

			code := cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

			if want := "loadline: " + reason + "\n"; code != 1 || stderr.String() != want || stdout.Len() != 0 {
				t.Errorf("RunServe = %d, stdout %q, stderr %q; want 1 and %q", code, stdout.String(), stderr.String(), want)
			}
		})
	}
}

// The log takes no word of why it cannot be opened, so only what Serve returns
// says it. The server lets go of the port and the history as it leaves.
func TestServe_SaysWhyItsLogCannotBeOpened(t *testing.T) {
	f := newServeFixture(t)
	log := filepath.Join(f.Paths.DataDir, "loadline.log")
	o := f.Options()
	// The check of the data directory, which would refuse it, comes earlier.
	o.AfterLock(func(error) {
		if err := os.Mkdir(log, 0o700); err != nil {
			t.Error(err)
		}
	})

	err := serveOnce(t, o)

	if err == nil || !strings.Contains(err.Error(), log) {
		t.Errorf("Serve: %v, want %s named", err, log)
	}
	if left, err := os.ReadDir(log); err != nil || len(left) != 0 {
		t.Errorf("%s holds %v (%v), want it as it was", log, left, err)
	}
	listener, err := loopback.Listen(t.Context(), f.Port)
	if err != nil {
		t.Fatalf("the port is not free again: %v", err)
	}
	_ = listener.Close()
	holdHistory(t, f.Paths.ServerLock, serverlock.Holder{})
}

// A server that can no longer accept a connection is of no use, and stops. It
// ends as any other does, its history closed, but says why.
func TestServe_SaysWhyServingFailed(t *testing.T) {
	f := newServeFixture(t)
	var listener net.Listener
	r := f.Start(func(o *cli.ServeOptions) {
		o.ServeOn(func(ctx context.Context, port int) (net.Listener, error) {
			var err error
			listener, err = loopback.Listen(ctx, port)
			return listener, err
		})
	})

	_ = listener.Close()

	err := r.Returned(t)
	want := fmt.Sprintf("the server stopped, since serving on port %d failed: ", f.Port)
	if err == nil || !strings.HasPrefix(err.Error(), want) || !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve: %v, want %q and the listener's own error", err, want)
	}
	log := f.LogText()
	if !strings.Contains(log, `msg="loadline stopping" reason="serving failed" err=`) || !strings.Contains(log, `msg="loadline stopped"`) {
		t.Errorf("the log does not say that the server stopped because serving failed:\n%s", log)
	}
	if strings.Contains(log, startFailureMessage) {
		t.Errorf("the log says the server could not start, though it had:\n%s", log)
	}
	assertHistoryClosed(t, f.Paths.DBFile)
}

// Each start that fails adds its own line, after what the log already holds.
func TestServe_StartFailuresAppendToTheLog(t *testing.T) {
	f := newServeFixture(t)
	f.Token()
	f.Start().Stop(t)
	before := logLines(t, f)
	f.writeBrokenConfig(`{"idleExitMinutes":-5}`)

	_ = serveOnce(t, f.Options())
	_ = serveOnce(t, f.Options())

	lines := logLines(t, f)
	if len(lines) != len(before)+2 || !slices.Equal(lines[:len(before)], before) {
		t.Fatalf("log lines %q, want %q and two more", lines, before)
	}
	for _, line := range lines[len(before):] {
		if !strings.Contains(line, startFailureMessage) {
			t.Errorf("log line %q, want it to say why the server could not start", line)
		}
	}
}

// The log goes only into a data directory that is the user's alone: one that
// is not there yet is the job of a start that gets far enough to secure it,
// and one that Loadline refuses may hold a link, or a file of someone
// else's, where the log would go.
func TestServe_LeavesAStartFailureOutOfADataDirectoryItCannotTrust(t *testing.T) {
	t.Run("no data directory yet", func(t *testing.T) {
		f := newServeFixture(t)
		f.writeBrokenConfig(`{"idleExitMinutes":-5}`)

		if err := serveOnce(t, f.Options()); err == nil {
			t.Fatal("Serve: nil, want why it could not start")
		}
		if _, err := os.Stat(f.Paths.DataDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat data directory: %v; want it never created", err)
		}
	})
	t.Run("a data directory that holds other things", func(t *testing.T) {
		f := newServeFixture(t)
		f.Token()
		if err := os.WriteFile(filepath.Join(f.Paths.DataDir, "notes.txt"), []byte("mine"), 0o600); err != nil {
			t.Fatalf("write notes: %v", err)
		}

		if err := serveOnce(t, f.Options()); err == nil || !strings.Contains(err.Error(), "notes.txt") {
			t.Fatalf("Serve: %v, want the refusal", err)
		}
		if lines := logLines(t, f); lines != nil {
			t.Errorf("log lines %q in a refused data directory, want no log", lines)
		}
	})
}

// A second server that finds a Loadline on the port has nothing to report.
func TestServe_LogsNothingWhenAnotherLoadlineServes(t *testing.T) {
	f := newServeFixture(t)
	f.Start()

	if err := serveOnce(t, f.Options()); err != nil {
		t.Fatalf("second Serve: %v, want nil", err)
	}
	for _, line := range logLines(t, f) {
		if strings.Contains(line, startFailureMessage) {
			t.Errorf("log line %q, want no start failure", line)
		}
	}
}
