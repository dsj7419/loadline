package cli_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

// oldHeaderToken is the token the settings and the token file start with: 64
// hex digits, the form the server takes.
const oldHeaderToken = "abababababababababababababababababababababababababababababababab" //nolint:gosec // G101: a dummy token for tests, not a credential

// headerSettings is a settings file whose OpenTelemetry header carries
// oldHeaderToken, as install writes it, among other settings it leaves alone.
func headerSettings() string {
	return `{
  "model": "opus",
  "env": {
    "OTEL_LOGS_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_PROTOCOL": "http/json",
    "OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=` + oldHeaderToken + `"
  }
}
`
}

// writeTokenFile writes oldHeaderToken as the ingest token in home, the one the
// installation starts with.
func writeTokenFile(t *testing.T, home string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "token"), []byte(oldHeaderToken), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readTokenFile returns the ingest token in home.
func readTokenFile(t *testing.T, home string) string {
	t.Helper()
	return string(filetest.Read(t, filepath.Join(home, "token")))
}

// is64Hex reports whether s is 64 hexadecimal digits, the form of a token.
func is64Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// uiCookie is the UI cookie value for token: the hex HMAC-SHA256 of "ui" under
// it, as the server computes it for a signed-in dashboard.
func uiCookie(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("ui"))
	return hex.EncodeToString(mac.Sum(nil))
}

// rotateHome is an installation in a sandbox whose token file and settings
// hold oldHeaderToken, with a fake server on the configured port that takes
// that token. Rotate runs as from a normal shell.
func rotateHome(t *testing.T) (home, dir string, fake *servertest.Server) {
	t.Helper()
	cli.SetElevated(t, false)
	home = stopHome(t)
	writeTokenFile(t, home)
	dir = t.TempDir()
	writeSettings(t, dir, headerSettings())
	fake = servertest.Start(t, servertest.Ours([]byte(oldHeaderToken)))
	writeConfigPort(t, home, fake.Port)
	return home, dir, fake
}

// recordStartsThatServe records every server rotate starts and, in its place,
// starts a fake on port that takes whatever token the token file in home holds
// by then, so the start answers as a server on the new token does.
func recordStartsThatServe(t *testing.T, home string, port int) *serverStarts {
	t.Helper()
	starts := &serverStarts{}
	cli.SetServerSpawn(t, func(exe string, args ...string) error {
		starts.record(exe, args...)
		fakeAt(t, port, servertest.Ours([]byte(readTokenFile(t, home))))
		return nil
	})
	return starts
}

// runRealServeInBackground starts a real in-process serve, reading
// config.DefaultPaths and the config's port, as the hooks' server runs. It
// waits for the serve to stop at the test's end, so its data directory can be
// removed.
func runRealServeInBackground(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	t.Cleanup(func() {
		cancel()
		waittest.Receive(t, "the background serve to stop", done)
	})
}

// startsRealServe records every server rotate starts and, in its place, runs
// a real in-process serve on the configured port and data directory. It reads
// the new token behind the history's lock.
func startsRealServe(t *testing.T) {
	t.Helper()
	starts := &serverStarts{}
	cli.SetServerSpawn(t, func(exe string, args ...string) error {
		starts.record(exe, args...)
		runRealServeInBackground(t)
		return nil
	})
}

// snapshotWithCookie asks the server on port for the dashboard's snapshot with
// a UI cookie and no token, and returns the status: 200 when the server takes
// the cookie, 401 when it refuses it.
func snapshotWithCookie(t *testing.T, port int, cookie string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, wire.BaseURL(port)+wire.SnapshotPath, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "loadline_ui="+cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET snapshot: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// makeSettingsWriteFail makes the next write to the settings file in dir fail,
// however this platform best forbids it: a read-only file cannot be replaced
// on Windows, even by an administrator, and a directory with no write bit
// takes no backup or temporary file elsewhere.
func makeSettingsWriteFail(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, "settings.json")
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		return
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

// diagStatusOn asks the server on port for its diagnostics with tok and
// returns the status: 200 when the server takes the token, 401 when it refuses
// it.
func diagStatusOn(t *testing.T, port int, tok string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, wire.BaseURL(port)+wire.DiagPath, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.TokenHeader, tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET diag: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// takeHistoryOnPortWhenFree holds the data directory's history as f before it
// returns, and then has f answer on its port once the server that had the port
// lets it go, as a session's server does after rotate stops the one it found.
// It retries the bind rather than probe and release, which on Windows can leave
// the port briefly taken. That runs on a goroutine of its own, so a failed bind
// is reported, not fatal.
func takeHistoryOnPortWhenFree(t *testing.T, home string, f *servertest.Server) {
	t.Helper()
	holdHistoryUntilGone(t, home, f)
	go func() {
		deadline := time.Now().Add(waittest.HangBound)
		for {
			listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.Port)))
			if err == nil {
				f.Serve(listener)
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("take port %d within %v: %v", f.Port, waittest.HangBound, err)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
}

// bindWhenFree binds port once it is free, retrying since Windows can hold a
// just-closed port a moment before another listener may take it. It is for a
// caller on the test's own goroutine, where a failure is fatal.
func bindWhenFree(t *testing.T, port int) net.Listener {
	t.Helper()
	deadline := time.Now().Add(waittest.HangBound)
	for {
		l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("take port %d within %v: %v", port, waittest.HangBound, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// serveTokenWhenFree stands up a fake that takes token on port, once the port
// is free. It stands in for a server a session started that read the token
// before it listened and so holds that token, whatever the file says now.
func serveTokenWhenFree(t *testing.T, port int, token []byte) {
	t.Helper()
	servertest.New(t, servertest.Ours(token)).Serve(bindWhenFree(t, port))
}

// assertNoTokenPrinted fails when either token appears in rotate's output.
func assertNoTokenPrinted(t *testing.T, got result, home string) {
	t.Helper()
	all := got.stdout + got.stderr
	if strings.Contains(all, oldHeaderToken) {
		t.Error("the old token was printed")
	}
	if data, err := os.ReadFile(filepath.Join(home, "token")); err == nil && strings.Contains(all, string(data)) {
		t.Error("the new token was printed")
	}
}

// Rotate stops the server, changes the token in the file and the settings, and
// starts a server again on the new token, saying what it did without printing
// either token.
func TestTokenRotate_ChangesTheTokenAndTheSettingsAndRestartsTheServer(t *testing.T) {
	home, dir, fake := rotateHome(t)
	starts := recordStartsThatServe(t, home, fake.Port)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken || !is64Hex(newTok) {
		t.Errorf("token file holds %q, want a new 64-hex token", newTok)
	}
	settings := readSettings(t, dir)
	if !strings.Contains(settings, "x-loadline-token="+newTok) || strings.Contains(settings, oldHeaderToken) {
		t.Errorf("settings = %q, want the new token and not the old", settings)
	}
	if want := filepath.FromSlash(installedExe(home)) + " serve --no-open"; !slices.Equal(starts.started(), []string{want}) {
		t.Errorf("rotate started %q, want %q", starts.started(), []string{want})
	}
	for _, want := range []string{
		"Changed the ingest token. Every dashboard sign-in made with the old one has ended: run loadline open to sign in again.\n",
		"Changed the token in " + filepath.Join(dir, "settings.json") + ".\n",
		"run loadline install with the same --config-dir flags",
		"send OpenTelemetry with the old token until they restart",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout %q lacks %q", got.stdout, want)
		}
	}
	if strings.Contains(got.stdout, "did not start") {
		t.Errorf("stdout %q says the server did not start, though it restarted one", got.stdout)
	}
	assertNoTokenPrinted(t, got, home)
}

// Rotate names each settings file whose token it changed.
func TestTokenRotate_NamesTheSettingsFilesItChanged(t *testing.T) {
	home, dir, fake := rotateHome(t)
	second := t.TempDir()
	writeSettings(t, second, headerSettings())
	recordStartsThatServe(t, home, fake.Port)

	got := run(t, "token", "rotate", "--config-dir", dir, "--config-dir", second)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	for _, d := range []string{dir, second} {
		if s := readSettings(t, d); !strings.Contains(s, "x-loadline-token="+newTok) || strings.Contains(s, oldHeaderToken) {
			t.Errorf("settings in %s = %q, want the new token and not the old", d, s)
		}
		if want := "Changed the token in " + filepath.Join(d, "settings.json") + ".\n"; !strings.Contains(got.stdout, want) {
			t.Errorf("stdout %q lacks %q", got.stdout, want)
		}
	}
	assertNoTokenPrinted(t, got, home)
}

// A live server that holds the data directory on another port keeps rotate
// from taking the lock, so rotate changes nothing and does not stop the server
// on the configured port.
func TestTokenRotate_RefusesWhileAServerOnAnotherPortHoldsTheDataDirectory(t *testing.T) {
	home, dir, fake := rotateHome(t)
	elsewhere := porttest.Free(t)
	lock, err := serverlock.Acquire(context.Background(), filepath.Join(home, "server.lock"), 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if err := lock.Record(serverlock.Holder{Port: elsewhere, PID: os.Getpid()}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	before := readSettings(t, dir)
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	want := fmt.Sprintf("loadline: the server on port %d holds the data directory; stop it with loadline stop --port %d, then run loadline token rotate again\n",
		elsewhere, elsewhere)
	if got.code != 1 || got.stderr != want {
		t.Errorf("token rotate = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
	}
	if n := fake.StopsAsked(); n != 0 {
		t.Errorf("the server on the configured port was asked to stop %d times, want none", n)
	}
	if readTokenFile(t, home) != oldHeaderToken {
		t.Error("the token changed")
	}
	if readSettings(t, dir) != before {
		t.Error("the settings changed")
	}
}

// Where the file system takes no lock, rotate goes on without one, as serve
// does.
func TestTokenRotate_ChangesTheTokenWhereNoLockCanBeTaken(t *testing.T) {
	home, dir, fake := rotateHome(t)
	cli.LocksUnsupported(t)
	recordStartsThatServe(t, home, fake.Port)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken || !is64Hex(newTok) {
		t.Errorf("token file holds %q, want a new token", newTok)
	}
	if s := readSettings(t, dir); !strings.Contains(s, "x-loadline-token="+newTok) {
		t.Errorf("settings = %q, want the new token", s)
	}
}

// Rotate elevated stops the server that held the old token but starts no
// server: one it started would run elevated for as long as it lived. It says
// to run loadline open from a normal shell.
func TestTokenRotate_StartsNoServerWhenElevated(t *testing.T) {
	home, dir, fake := rotateHome(t)
	cli.SetElevated(t, true)
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	if fake.Answers() {
		t.Error("the server on the old token still answers, want it stopped")
	}
	if !strings.Contains(got.stdout, "run loadline open from a normal shell") {
		t.Errorf("stdout %q does not say to run loadline open from a normal shell", got.stdout)
	}
}

// When no server was running, rotate stops and starts none.
func TestTokenRotate_StartsNoServerWhenNoneWasRunning(t *testing.T) {
	cli.SetElevated(t, false)
	// On Windows the folder above the data directory is open to others, so that
	// every computer notices when the command loses the folder it trusts.
	home := sharedHome(t)
	writeTokenFile(t, home)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout = %q, want the success sentence", got.stdout)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken || !is64Hex(newTok) {
		t.Errorf("token file holds %q, want a new token", newTok)
	}
	if s := readSettings(t, dir); !strings.Contains(s, "x-loadline-token="+newTok) {
		t.Errorf("settings = %q, want the new token", s)
	}
}

// Without a token there is nothing to change, and rotate makes no folder.
func TestTokenRotate_WithoutATokenSaysToInstall(t *testing.T) {
	cli.SetElevated(t, false)
	home := stopHome(t)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	writeConfigPort(t, home, porttest.Free(t))

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 1 || got.stdout != "" || got.stderr != "loadline: no token to change yet; run loadline install\n" {
		t.Errorf("token rotate = %d, stdout %q, stderr %q; want 1 and the install note", got.code, got.stdout, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "token")); !os.IsNotExist(err) {
		t.Errorf("rotate made a token (%v)", err)
	}
}

// Rotate prints neither the old token nor the new one.
func TestTokenRotate_NeverPrintsAToken(t *testing.T) {
	home, dir, fake := rotateHome(t)
	recordStartsThatServe(t, home, fake.Port)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 {
		t.Fatalf("token rotate = %d, stderr %q; want 0", got.code, got.stderr)
	}
	assertNoTokenPrinted(t, got, home)
}

// A dashboard sign-in made with the old token no longer opens the server that
// starts; one made with the new token does.
func TestTokenRotate_EndsEverySignInMadeWithTheOldToken(t *testing.T) {
	home, dir, fake := rotateHome(t)
	startsRealServe(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if code := snapshotWithCookie(t, fake.Port, uiCookie(oldHeaderToken)); code != http.StatusUnauthorized {
		t.Errorf("snapshot with the old sign-in = %d, want 401", code)
	}
	if code := snapshotWithCookie(t, fake.Port, uiCookie(readTokenFile(t, home))); code != http.StatusOK {
		t.Errorf("snapshot with the new sign-in = %d, want 200", code)
	}
}

// A settings write that fails after the token changed names the file it could
// not write and says to install, and starts the server again all the same.
func TestTokenRotate_RestartsTheServerWhenASettingsWriteFails(t *testing.T) {
	home, dir, fake := rotateHome(t)
	starts := recordStartsThatServe(t, home, fake.Port)
	makeSettingsWriteFail(t, dir)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 1 {
		t.Fatalf("token rotate = %d, stderr %q; want 1", got.code, got.stderr)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change, though the swap reached the settings write")
	}
	if want := "loadline: " + filepath.Join(dir, "settings.json") + ": it could not be written:"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr %q does not name the file it could not write", got.stderr)
	}
	if !strings.Contains(got.stderr, "run loadline install with the same --config-dir flags to finish") {
		t.Errorf("stderr %q does not say how to finish", got.stderr)
	}
	if len(starts.started()) != 1 {
		t.Errorf("rotate started %d servers, want it to restart the one it stopped", len(starts.started()))
	}
}

// A session can start a server that takes the history before rotate does: in the
// moment after rotate has stopped the one on the configured port, or so shortly
// before that it does not answer yet when rotate looks for one to stop. Rotate
// stops that one too and tries again, and so changes the token.
func TestTokenRotate_AServerThatTakesTheHistoryFirstIsStoppedAgain(t *testing.T) {
	for name, starts := range map[string]func(t *testing.T, home string, session *servertest.Server){
		// The one before it has a process that outlasts its answers, so the
		// session's server has the port and the history before rotate takes the
		// lock.
		"after rotate has stopped the one before it": func(t *testing.T, home string, session *servertest.Server) {
			t.Helper()
			fakeAt(t, session.Port, servertest.Ours([]byte(oldHeaderToken)), servertest.Late, func(f *servertest.Server) {
				f.OnStop = func() { takeHistoryOnPortWhenFree(t, home, session) }
			})
		},
		// A server takes the port, then the history, and answers only then.
		"shortly before rotate looks": func(t *testing.T, home string, session *servertest.Server) {
			t.Helper()
			cli.SetServerHealthTimeout(t, 150*time.Millisecond)
			cli.SetRotateLockWait(t, 20*time.Millisecond)
			listener := porttest.Listen(t, session.Port)
			holdHistoryUntilGone(t, home, session)
			var acquires atomic.Int32
			cli.AfterHistoryLock(t, func(error) {
				if acquires.Add(1) == 2 {
					session.Serve(listener)
				}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetElevated(t, false)
			home := stopHome(t)
			writeTokenFile(t, home)
			dir := t.TempDir()
			writeSettings(t, dir, headerSettings())
			port := porttest.Free(t)
			writeConfigPort(t, home, port)
			session := servertest.New(t, servertest.Ours([]byte(oldHeaderToken)))
			session.Port = port
			starts(t, home, session)
			started := recordStartsThatServe(t, home, port)

			got := run(t, "token", "rotate", "--config-dir", dir)

			if got.code != 0 || got.stderr != "" {
				t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
			}
			newTok := readTokenFile(t, home)
			if newTok == oldHeaderToken || !is64Hex(newTok) {
				t.Errorf("token file holds %q, want a new token", newTok)
			}
			if n := session.StopsAsked(); n != 1 {
				t.Errorf("the session's server was asked to stop %d times, want once", n)
			}
			if n := len(started.started()); n != 1 {
				t.Fatalf("rotate started %d servers, want it to start one once the token changed", n)
			}
			if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
				t.Errorf("diag with the new token = %d, want 200", code)
			}
			if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
				t.Errorf("diag with the old token = %d, want 401", code)
			}
		})
	}
}

// When a server that waited for the lock is already answering on the
// configured port by the time rotate would start one, and it takes the new
// token, rotate starts none and the port takes the new token, not the old.
func TestTokenRotate_StartsNoServerWhenOneAlreadyAnswers(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	// Rotate takes the lock twice: the pre-stop check and then the lock it holds
	// to change the token. On the second, a session's server comes up again on
	// the configured port, which rotate's stop had freed. It takes whichever
	// token the file holds when asked, so once rotate has written the new one
	// behind the lock, it answers the new token and refuses the old.
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			f := servertest.New(t, func(s *servertest.Server) { s.TokenFile = filepath.Join(home, "token") })
			f.Serve(bindWhenFree(t, port))
		}
	})
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken {
		t.Error("the token did not change")
	}
	if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
		t.Errorf("diag with the new token = %d, want 200", code)
	}
	if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
		t.Errorf("diag with the old token = %d, want 401", code)
	}
}

// A session can start a server between rotate's look at the port and the start
// of its own. Here that look is answered by another program, or by nobody, as by
// a server that has only just taken the port, and the session's server answers
// whatever is asked next.
func TestTokenRotate_TakesAServerThatASessionStartsRightAfterItsLook(t *testing.T) {
	for look, answer := range map[string]http.HandlerFunc{
		"another program": http.NotFound,
		"no answer":       func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		for shell, elevated := range map[string]bool{"a normal shell": false, "an elevated shell": true} {
			t.Run(look+", "+shell, func(t *testing.T) {
				_, dir, fake := rotateHome(t)
				cli.SetElevated(t, elevated)
				noStarts(t)
				var acquires, looks atomic.Int32
				cli.AfterHistoryLock(t, func(err error) {
					if err != nil || acquires.Add(1) != 2 {
						return
					}
					cli.SetServerHealthTimeout(t, 150*time.Millisecond)
					servertest.ServeOn(t, fake.Port, func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == wire.HealthPath && looks.Add(1) == 1 {
							answer(w, r)
							return
						}
						_, _ = io.WriteString(w, `{"app":"loadline","version":"0.2.0-test"}`)
					})
				})

				got := run(t, "token", "rotate", "--config-dir", dir)

				const first = "Changed the ingest token. Every dashboard sign-in made with the old one has ended: run loadline open to sign in again.\n"
				if got.code != 0 || got.stderr != "" || !strings.HasPrefix(got.stdout, first) {
					t.Errorf("token rotate = %d, stderr %q, stdout:\n%s\nwant 0, nothing and stdout to begin %q", got.code, got.stderr, got.stdout, first)
				}
			})
		}
	}
}

// When the server it stopped cannot be started again, rotate says so and leaves
// it to loadline open, the token already changed.
func TestTokenRotate_SaysWhenTheServerDoesNotStartAgain(t *testing.T) {
	home, dir, _ := rotateHome(t)
	cli.SetServerSpawn(t, func(string, ...string) error { return fmt.Errorf("no server binary here") })

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 {
		t.Fatalf("token rotate = %d, stderr %q; want 0", got.code, got.stderr)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	if !strings.Contains(got.stdout, "The server did not start again:") || !strings.Contains(got.stdout, "run loadline open") {
		t.Errorf("stdout %q does not say the server did not start again", got.stdout)
	}
}

// A stop outcome that is neither a clean stop nor no server leaves the token
// and the settings as they are and starts no server.
func TestTokenRotate_AStopOutcomeThatIsNotCleanChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		edit        func(*servertest.Server)
		stopWait    time.Duration
		cannotWatch bool
		want        string
	}{
		"still running": {
			edit:     func(f *servertest.Server) { f.KeepsProcess = true },
			stopWait: 100 * time.Millisecond,
			want:     "still runs after",
		},
		"a process that cannot be watched": {
			edit:        func(f *servertest.Server) { f.KeepsProcess = true },
			cannotWatch: true,
			want:        "could not be watched",
		},
		"a refused stop": {
			edit: func(f *servertest.Server) { f.Refuse = http.StatusInternalServerError },
			want: "stop the server on port",
		},
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetElevated(t, false)
			if tc.stopWait > 0 {
				cli.SetStopWait(t, tc.stopWait)
			}
			if tc.cannotWatch {
				cli.CannotWatchProcesses(t)
			}
			home := stopHome(t)
			writeTokenFile(t, home)
			dir := t.TempDir()
			writeSettings(t, dir, headerSettings())
			fake := servertest.Start(t, servertest.Ours([]byte(oldHeaderToken)), tc.edit)
			writeConfigPort(t, home, fake.Port)
			before := readSettings(t, dir)
			noStarts(t)

			got := run(t, "token", "rotate", "--config-dir", dir)

			if got.code != 1 || !strings.Contains(got.stderr, tc.want) {
				t.Errorf("token rotate = %d, stderr %q; want 1 and %q", got.code, got.stderr, tc.want)
			}
			if readTokenFile(t, home) != oldHeaderToken {
				t.Error("the token changed")
			}
			if readSettings(t, dir) != before {
				t.Error("the settings changed")
			}
		})
	}
}

// When a session keeps starting a server that takes the history back before
// rotate can take the lock, rotate gives up after a few tries and says so,
// changing nothing.
func TestTokenRotate_GivesUpWhenTheLockStaysHeld(t *testing.T) {
	cli.SetElevated(t, false)
	cli.SetRotateLockWait(t, 20*time.Millisecond)
	var attempts atomic.Int32
	cli.AfterHistoryLock(t, func(error) { attempts.Add(1) })
	home := stopHome(t)
	writeTokenFile(t, home)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	port := porttest.Free(t)
	writeConfigPort(t, home, port)
	// Hold the history on the configured port and never let go.
	lock, err := serverlock.Acquire(context.Background(), filepath.Join(home, "server.lock"), 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if err := lock.Record(serverlock.Holder{Port: port, PID: os.Getpid()}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	before := readSettings(t, dir)
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)

	want := "loadline: a session started the server again before the token could change; run loadline token rotate again\n"
	if got.code != 1 || got.stderr != want {
		t.Errorf("token rotate = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
	}
	// The step-3 holder check, then maxRotateStops tries that each take the lock
	// once and check the holder once: 1 + 3*2 attempts before it gives up. More
	// would mean it tried past its budget.
	if n := attempts.Load(); n != 7 {
		t.Errorf("rotate made %d lock attempts, want 7", n)
	}
	if readTokenFile(t, home) != oldHeaderToken {
		t.Error("the token changed")
	}
	if readSettings(t, dir) != before {
		t.Error("the settings changed")
	}
}

// Once the token has changed, rotate goes through every settings file: it puts
// the new token into the one it can and names the one it cannot, with the
// reason and how to finish, and exits non-zero. Each case breaks the first of
// two files and leaves the second healthy.
func TestTokenRotate_ChangesWhatItCanAndReportsTheRest(t *testing.T) {
	for name, tc := range map[string]struct {
		breakFirst func(t *testing.T, dir string)
		reason     string
		cause      bool // the reason ends in ": <OS cause>"
		noFile     bool // the dir holds no settings file, and none is made
	}{
		"not valid JSON": {
			breakFirst: func(t *testing.T, dir string) {
				t.Helper()
				writeSettings(t, dir, "{ not json")
			},
			reason: "it is not valid JSON",
		},
		"cannot be read": {
			breakFirst: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(dir, "settings.json"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			reason: "it cannot be read",
			cause:  true,
		},
		"no header of this installation's": {
			breakFirst: func(t *testing.T, dir string) {
				t.Helper()
				writeSettings(t, dir, `{"model":"opus"}`)
			},
			reason: "it holds no header with this installation's token",
		},
		"no settings file in the dir": {
			breakFirst: func(t *testing.T, _ string) { t.Helper() },
			reason:     "it holds no header with this installation's token",
			noFile:     true,
		},
		"cannot be written": {
			breakFirst: func(t *testing.T, dir string) {
				t.Helper()
				writeSettings(t, dir, headerSettings())
				makeSettingsWriteFail(t, dir)
			},
			reason: "it could not be written",
			cause:  true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetElevated(t, false)
			home := stopHome(t)
			writeTokenFile(t, home)
			fake := servertest.Start(t, servertest.Ours([]byte(oldHeaderToken)))
			writeConfigPort(t, home, fake.Port)
			recordStartsThatServe(t, home, fake.Port)

			first, second := t.TempDir(), t.TempDir()
			tc.breakFirst(t, first)
			writeSettings(t, second, headerSettings())

			got := run(t, "token", "rotate", "--config-dir", first, "--config-dir", second)

			if got.code != 1 {
				t.Fatalf("token rotate = %d, stderr %q; want 1", got.code, got.stderr)
			}
			newTok := readTokenFile(t, home)
			if newTok == oldHeaderToken || !is64Hex(newTok) {
				t.Error("the token did not change")
			}
			// The healthy file changed and was named on stdout.
			if s := readSettings(t, second); !strings.Contains(s, "x-loadline-token="+newTok) {
				t.Errorf("second file = %q, want the new token", s)
			}
			if want := "Changed the token in " + filepath.Join(second, "settings.json") + ".\n"; !strings.Contains(got.stdout, want) {
				t.Errorf("stdout %q lacks %q", got.stdout, want)
			}
			// The broken file was named on stderr, once, with its reason and how
			// to finish. A read or write failure adds the OS cause.
			firstFile := filepath.Join(first, "settings.json")
			line := stderrLineNaming(got.stderr, firstFile)
			prefix := "loadline: " + firstFile + ": " + tc.reason
			if tc.cause {
				if !strings.HasPrefix(line, prefix+": ") || line == prefix+": " {
					t.Errorf("stderr line %q does not give the reason and a cause", line)
				}
			} else if line != prefix {
				t.Errorf("stderr line %q is not %q", line, prefix)
			}
			if n := strings.Count(line, firstFile); n != 1 {
				t.Errorf("stderr line %q names the file %d times, want once", line, n)
			}
			if tc.noFile {
				if _, err := os.Stat(firstFile); !os.IsNotExist(err) {
					t.Errorf("rotate left a settings file at %s (err %v), want none where the dir held none", firstFile, err)
				}
			}
			if !strings.Contains(got.stderr, "run loadline install with the same --config-dir flags to finish") {
				t.Errorf("stderr %q lacks the install hint", got.stderr)
			}
		})
	}
}

// stderrLineNaming returns the first line of stderr that names substr, without
// its trailing newline.
func stderrLineNaming(stderr, substr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

// Even when stdout cannot be written, rotate still prints to stderr the files
// it left behind, so the user learns what to finish.
func TestTokenRotate_PrintsLeftBehindFilesWhenStdoutFails(t *testing.T) {
	home, dir, fake := rotateHome(t)
	recordStartsThatServe(t, home, fake.Port)
	writeSettings(t, dir, `{"model":"opus"}`) // foreign: rotate leaves it behind

	var stderr bytes.Buffer
	code := cli.Run(context.Background(), []string{"token", "rotate", "--config-dir", dir}, console.IO{
		In:  strings.NewReader(""),
		Out: failingWriter{},
		Err: &stderr,
	}, cli.SealedPlatform)

	if code != 1 {
		t.Fatalf("token rotate = %d, stderr %q; want 1", code, stderr.String())
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	got := stderr.String()
	if want := filepath.Join(dir, "settings.json") + ": it holds no header with this installation's token"; !strings.Contains(got, want) {
		t.Errorf("stderr %q does not name the left-behind file", got)
	}
	if !strings.Contains(got, "run loadline install with the same --config-dir flags to finish") {
		t.Errorf("stderr %q lacks the install hint", got)
	}
}

// The old token is read again under the lock for the swap, so a rotate that
// another changed the token under does not call its settings foreign. Here a
// change lands between rotate's first read and the lock, and rotate still
// matches and rewrites the header.
func TestTokenRotate_SwapReadsTheTokenUnderTheLock(t *testing.T) {
	home, dir, fake := rotateHome(t)
	recordStartsThatServe(t, home, fake.Port)
	concurrent := strings.Repeat("cd", 32)
	// On the lock rotate holds for the swap (its second take), stand in for
	// another rotate that already replaced the token and the header.
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err != nil || acquires.Add(1) != 2 {
			return
		}
		if e := os.WriteFile(filepath.Join(home, "token"), []byte(concurrent), 0o600); e != nil {
			t.Error(e)
		}
		writeSettings(t, dir, strings.Replace(headerSettings(), oldHeaderToken, concurrent, 1))
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	if n := acquires.Load(); n < 2 {
		t.Fatalf("rotate took the lock %d times; the test needs the second take", n)
	}

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	settings := readSettings(t, dir)
	if !strings.Contains(settings, "x-loadline-token="+newTok) {
		t.Errorf("settings = %q, want the new token read under the lock", settings)
	}
	if strings.Contains(settings, concurrent) || strings.Contains(settings, oldHeaderToken) {
		t.Errorf("settings = %q, want neither the token swapped in under the lock nor the first one", settings)
	}
}

// When the token could not be changed and the stopped server does not start
// again either, rotate's sentence is neutral: it never claims the token
// changed.
func TestTokenRotate_NeutralSentenceWhenNothingChangedAndNoRestart(t *testing.T) {
	cli.SetElevated(t, false)
	cli.SetRotateLockWait(t, 20*time.Millisecond)
	home := stopHome(t)
	writeTokenFile(t, home)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	fake := servertest.Start(t, servertest.Ours([]byte(oldHeaderToken)))
	port := fake.Port
	writeConfigPort(t, home, port)
	// Hold the history on the configured port and never let go: rotate stops the
	// fake, then cannot take the lock and gives up, the token still unchanged.
	lock, err := serverlock.Acquire(context.Background(), filepath.Join(home, "server.lock"), 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if err := lock.Record(serverlock.Holder{Port: port, PID: os.Getpid()}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	cli.SetServerSpawn(t, func(string, ...string) error { return fmt.Errorf("no server binary here") })

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if readTokenFile(t, home) != oldHeaderToken {
		t.Error("the token changed, though the lock could not be taken")
	}
	if !strings.Contains(got.stdout, "The server did not start again:") || !strings.Contains(got.stdout, "run loadline open") {
		t.Errorf("stdout %q is not the neutral did-not-start sentence", got.stdout)
	}
	if strings.Contains(got.stdout, "token changed") || strings.Contains(got.stdout, "Changed the ingest token") {
		t.Errorf("stdout %q claims the token changed, but it did not", got.stdout)
	}
}

// Where the token cannot change, as another holds the history or the file is
// damaged, the port is to have a server again in place of the one that rotate
// stopped. Any Loadline server will do that a session has started there: the
// token is still its own.
func TestTokenRotate_LeavesAServerOnThePortWhenTheTokenCannotChange(t *testing.T) {
	const elevatedNote = "This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n"
	for _, tc := range []struct {
		name string
		next func(stopped *servertest.Server)
		// starts is how many servers rotate starts from a normal shell, and
		// note what it prints from an elevated one, which starts none.
		starts int
		note   string
		// damaged says that the token file is, and that nobody holds the
		// history.
		damaged bool
	}{
		{name: "a session has started a server of this version", next: func(s *servertest.Server) { s.Successor = cli.Version }},
		{name: "a session has started a server of another version", next: func(s *servertest.Server) { s.Successor = "0.0.9" }},
		{name: "a demo has the port", next: func(s *servertest.Server) { s.Successor, s.SuccessorDemo = cli.Version, true }},
		{name: "nothing has the port", next: func(*servertest.Server) {}, starts: 1, note: elevatedNote},
		{name: "nothing has the port, and the token file is damaged", next: func(*servertest.Server) {}, starts: 1, note: elevatedNote, damaged: true},
	} {
		for shell, elevated := range map[string]bool{"a normal shell": false, "an elevated shell": true} {
			t.Run(tc.name+", "+shell, func(t *testing.T) {
				cli.SetRotateLockWait(t, 20*time.Millisecond)
				home, dir, fake := rotateHome(t)
				tc.next(fake)
				stderr := "loadline: a session started the server again before the token could change; run loadline token rotate again\n"
				if tc.damaged {
					tokenFile := filepath.Join(home, "token")
					stderr = "loadline: token file " + tokenFile + " does not hold 64 hex characters; delete it to generate a new token\n"
					var acquires atomic.Int32
					cli.AfterHistoryLock(t, func(err error) {
						if err == nil && acquires.Add(1) == 2 {
							filetest.Write(t, tokenFile, []byte("damaged"))
						}
					})
				} else {
					holdLock(t, home, serverlock.Holder{Port: fake.Port, PID: os.Getpid()})
				}
				cli.SetElevated(t, elevated)
				starts := recordStartsThatServe(t, home, fake.Port)
				wantStarts, stdout := tc.starts, ""
				if elevated {
					wantStarts, stdout = 0, tc.note
				}

				got := run(t, "token", "rotate", "--config-dir", dir)

				if got.code != 1 || got.stdout != stdout || got.stderr != stderr {
					t.Errorf("token rotate = %d, stdout %q, stderr %q; want 1, %q and %q", got.code, got.stdout, got.stderr, stdout, stderr)
				}
				if n := len(starts.started()); n != wantStarts {
					t.Errorf("rotate started %d servers, want %d", n, wantStarts)
				}
			})
		}
	}
}

// A stop that rotate cannot make leaves the token and the settings as they are
// and starts no server.
func TestTokenRotate_AStopItCannotMakeChangesNothing(t *testing.T) {
	for name, edit := range map[string]func(*servertest.Server){
		"cannot be asked":        servertest.Earlier(http.StatusMethodNotAllowed),
		"another installation's": servertest.Ours(servertest.Token(2)),
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetElevated(t, false)
			home := stopHome(t)
			writeTokenFile(t, home)
			dir := t.TempDir()
			writeSettings(t, dir, headerSettings())
			fake := servertest.Start(t, edit)
			writeConfigPort(t, home, fake.Port)
			before := readSettings(t, dir)
			noStarts(t)

			got := run(t, "token", "rotate", "--config-dir", dir)

			if got.code != 1 {
				t.Errorf("token rotate = %d, stderr %q; want 1", got.code, got.stderr)
			}
			if readTokenFile(t, home) != oldHeaderToken {
				t.Error("the token changed")
			}
			if readSettings(t, dir) != before {
				t.Error("the settings changed")
			}
			if !fake.Answers() {
				t.Error("the server stopped answering, want it left running")
			}
		})
	}
}

// With no lock to serialize them, a session can start a server that reads the
// old token in the window between rotate stopping the one it found and the
// token changing. Rotate makes certain the port takes the new token: it stops
// that server with the old token and starts the installed one, which reads the
// new token. A dashboard signed in with the old token no longer opens.
func TestTokenRotate_ReplacesAServerOnTheOldTokenWithoutALock(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	cli.LocksUnsupported(t)
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(error) {
		if acquires.Add(1) == 2 {
			serveTokenWhenFree(t, port, []byte(oldHeaderToken))
		}
	})
	startsRealServe(t)

	got := run(t, "token", "rotate", "--config-dir", dir)
	if n := acquires.Load(); n < 2 {
		t.Fatalf("rotate took the lock %d times; the test needs the second take", n)
	}
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken {
		t.Fatal("the token did not change")
	}
	if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
		t.Errorf("the server on the port answers the old token with %d, want 401", code)
	}
	if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
		t.Errorf("the server on the port answers the new token with %d, want 200", code)
	}
	if code := snapshotWithCookie(t, port, uiCookie(oldHeaderToken)); code != http.StatusUnauthorized {
		t.Errorf("a dashboard signed in with the old token gets %d, want 401", code)
	}
}

// An installed binary from before rotate changed the token behind a lock — one
// that reads the token before it waits for the lock — can hold the configured
// port on the old token after rotate stops the server it found. Rotate stops it
// with the old token and starts the installed server, which reads the new one.
func TestTokenRotate_ReplacesAServerThatReadTheOldTokenBeforeTheLock(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			serveTokenWhenFree(t, port, []byte(oldHeaderToken))
		}
	})
	cli.SetServerSpawn(t, func(string, ...string) error {
		serveTokenWhenFree(t, port, []byte(readTokenFile(t, home)))
		return nil
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	if n := acquires.Load(); n < 2 {
		t.Fatalf("rotate took the lock %d times; the test needs the second take", n)
	}
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if newTok == oldHeaderToken {
		t.Fatal("the token did not change")
	}
	if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
		t.Errorf("the server on the port answers the old token with %d, want 401", code)
	}
	if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
		t.Errorf("the server on the port answers the new token with %d, want 200", code)
	}
}

// The server rotate starts may not be the one that answers: a server that
// waited for the lock can take the port first, on the old token. Rotate checks
// the token again after it starts a server, stops that old-token server, and
// starts again, so the port ends on the new token.
func TestTokenRotate_ChecksTheTokenAgainAfterItStartsAServer(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var starts atomic.Int32
	cli.SetServerSpawn(t, func(string, ...string) error {
		if starts.Add(1) == 1 {
			serveTokenWhenFree(t, port, []byte(oldHeaderToken))
			return nil
		}
		serveTokenWhenFree(t, port, []byte(readTokenFile(t, home)))
		return nil
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d starts %d\n--- stdout\n%s--- stderr\n%s", got.code, starts.Load(), got.stdout, got.stderr)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
		t.Errorf("the server on the port answers the old token with %d, want 401", code)
	}
	if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
		t.Errorf("the server on the port answers the new token with %d, want 200", code)
	}
	if n := starts.Load(); n != 2 {
		t.Errorf("rotate started %d servers, want it to re-check after the first took the old token and start a second", n)
	}
}

// When a server on the old token holds the port and cannot be stopped, rotate
// does not claim every sign-in has ended. It says on stderr that the port still
// takes the old token and how to clear it, and exits non-zero. It never advises
// loadline stop there: stop sends the new token, which that server refuses.
func TestTokenRotate_DoesNotClaimSuccessWhenAnOldTokenServerStays(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			stale := servertest.New(t, servertest.Ours([]byte(oldHeaderToken)), func(s *servertest.Server) { s.Refuse = http.StatusInternalServerError })
			stale.Serve(bindWhenFree(t, port))
		}
	})
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d, stderr %q; want 1", got.code, got.stderr)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	if !strings.Contains(got.stdout, "Changed the ingest token.") {
		t.Errorf("stdout %q does not say the token changed", got.stdout)
	}
	if strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q claims every sign-in has ended, but a server still takes the old token", got.stdout)
	}
	if !strings.Contains(got.stderr, "still answers the old token") || !strings.Contains(got.stderr, "run loadline open") {
		t.Errorf("stderr %q does not warn that the port still takes the old token and how to clear it", got.stderr)
	}
	if strings.Contains(got.stderr, "loadline stop") {
		t.Errorf("stderr %q advises loadline stop, which would send the new token the server refuses", got.stderr)
	}
}

// A server on the port that refuses both the old and the new token belongs to
// another installation. Rotate leaves it, says so, and exits non-zero.
func TestTokenRotate_ReportsAServerThatRefusesBothTokens(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			serveTokenWhenFree(t, port, servertest.Token(9))
		}
	})
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	want := fmt.Sprintf("the server on port %d did not take this installation's token", port)
	if !strings.Contains(got.stderr, want) {
		t.Errorf("stderr %q does not report a server of another installation", got.stderr)
	}
}

// When a session keeps starting a server that takes the old token, faster than
// rotate can replace it, rotate stops trying after a few rounds. It says the
// port still takes the old token rather than claim every sign-in has ended.
func TestTokenRotate_GivesUpWhenAServerKeepsTakingTheOldToken(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var starts atomic.Int32
	cli.SetServerSpawn(t, func(string, ...string) error {
		starts.Add(1)
		serveTokenWhenFree(t, port, []byte(oldHeaderToken))
		return nil
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d starts %d\n--- stdout\n%s--- stderr\n%s", got.code, starts.Load(), got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	if strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q claims every sign-in has ended, but the port still takes the old token", got.stdout)
	}
	if !strings.Contains(got.stderr, "still answers the old token") {
		t.Errorf("stderr %q does not warn that the port still takes the old token", got.stderr)
	}
	// One start, then a stop and a start for each of maxRotateStops (3) rounds:
	// 1 + 3 = 4. More would mean it tried past its budget.
	if n := starts.Load(); n != 4 {
		t.Errorf("rotate started %d servers, want 1 plus one for each of maxRotateStops rounds", n)
	}
}

// An elevated shell cannot start a server, but it still stops one left on the
// old token, so that no dashboard signed in with the old one keeps working; it
// says the server was not started and to run loadline open from a normal shell.
func TestTokenRotate_ElevatedStopsAServerLeftOnTheOldToken(t *testing.T) {
	_, dir, fake := rotateHome(t)
	port := fake.Port
	cli.SetElevated(t, true)
	noStarts(t)
	var stale *servertest.Server
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			stale = servertest.New(t, servertest.Ours([]byte(oldHeaderToken)))
			stale.Serve(bindWhenFree(t, port))
		}
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if stale == nil {
		t.Fatal("the stale server did not come up")
	}
	if stale.Answers() {
		t.Error("the elevated shell left the server on the old token answering")
	}
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "run loadline open from a normal shell") {
		t.Errorf("stdout %q does not give the elevated note", got.stdout)
	}
	if !strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q does not claim success once the old-token server is stopped", got.stdout)
	}
}

// A server that answers but gives no clear word on the token — a 500 from its
// diagnostics — is not taken for one that serves the new token. Rotate does not
// claim success: it says so with the unclear opening, and exits non-zero.
func TestTokenRotate_DoesNotClaimSuccessWhenTheAnswerIsUnclear(t *testing.T) {
	home, dir, fake := rotateHome(t)
	port := fake.Port
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			f := servertest.New(t, servertest.Ours([]byte(oldHeaderToken)), func(s *servertest.Server) { s.Diagnostics = http.StatusInternalServerError })
			f.Serve(bindWhenFree(t, port))
		}
	})
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if readTokenFile(t, home) == oldHeaderToken {
		t.Error("the token did not change")
	}
	if strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q claims success though the server never said which token it takes", got.stdout)
	}
	want := fmt.Sprintf("the server on port %d did not say which token it takes, so a dashboard signed in with the old one may still work", port)
	if !strings.Contains(got.stderr, want) {
		t.Errorf("stderr %q does not give the unclear opening", got.stderr)
	}
	if strings.Contains(got.stderr, "loadline stop") {
		t.Errorf("stderr %q advises loadline stop, which sends the new token", got.stderr)
	}
}

// Something that takes the connection and says nothing holds the port, as a
// server waiting for the lock with the old token already read does. After the
// wait it is not counted as nothing: rotate gives the unclear opening, exit 1.
func TestTokenRotate_DoesNotClaimSuccessWhenSomethingSilentHasThePort(t *testing.T) {
	cli.SetHandoverStartWait(t, 300*time.Millisecond)
	cli.SetServerHealthTimeout(t, 150*time.Millisecond)
	_, dir, fake := rotateHome(t)
	port := fake.Port
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			f := servertest.New(t, servertest.Ours([]byte(oldHeaderToken)), func(s *servertest.Server) { s.Silently = func() {} })
			f.Serve(bindWhenFree(t, port))
		}
	})
	noStarts(t)

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q claims success while something silent holds the port", got.stdout)
	}
	want := fmt.Sprintf("the server on port %d did not say which token it takes", port)
	if !strings.Contains(got.stderr, want) {
		t.Errorf("stderr %q does not give the unclear opening", got.stderr)
	}
}

// Ctrl+C ends rotate's look at the port too. A server that has not answered by
// then may still do so, or none may run, so rotate blames none. Where it has
// stopped one, only this sentence says that none was started again.
func TestTokenRotate_InterruptedWhileItLooksAtThePort(t *testing.T) {
	const stopped = "token rotate stopped the server on port %d and was interrupted before it started one again"
	for name, tc := range map[string]struct {
		noServer, elevated bool
		opening, open      string
	}{
		"after it stopped a server":   {opening: stopped, open: "loadline open"},
		"elevated, after it did so":   {elevated: true, opening: stopped, open: "loadline open from a normal shell"},
		"where it found none to stop": {noServer: true, opening: "token rotate was interrupted before it was certain of port %d", open: "loadline open"},
	} {
		t.Run(name, func(t *testing.T) {
			_, dir, fake := rotateHome(t)
			cli.SetElevated(t, tc.elevated)
			noStarts(t)
			if tc.noServer {
				fake.StopAnswering(t.Context())
			}
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			var acquires atomic.Int32
			cli.AfterHistoryLock(t, func(err error) {
				if err == nil && acquires.Add(1) == 2 {
					servertest.New(t, func(s *servertest.Server) { s.Silently = interrupt }).Serve(bindWhenFree(t, fake.Port))
				}
			})
			var stdout, stderr bytes.Buffer

			code := cli.Run(ctx, []string{"token", "rotate", "--config-dir", dir}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

			want := fmt.Sprintf("loadline: "+tc.opening+": if a server runs there now, a dashboard signed in with the old token may still work; "+
				"end that process, then run %s to start the server on the new token\n", fake.Port, tc.open)
			if code != 1 || stderr.String() != want {
				t.Errorf("token rotate = %d, stderr %q\nwant 1 and %q", code, stderr.String(), want)
			}
			if first := "Changed the ingest token.\n"; !strings.HasPrefix(stdout.String(), first) {
				t.Errorf("stdout:\n%s\nwant it to begin %q", stdout.String(), first)
			}
		})
	}
}

// A start that fails does not settle the matter: rotate looks again, and when a
// server a session keeps on the old token holds the port, it says so and exits
// non-zero rather than claim success.
func TestTokenRotate_DoesNotClaimSuccessWhenAStartFailsAndAnOldServerRemains(t *testing.T) {
	_, dir, fake := rotateHome(t)
	port := fake.Port
	cli.SetServerSpawn(t, func(string, ...string) error {
		serveTokenWhenFree(t, port, []byte(oldHeaderToken))
		return fmt.Errorf("the server binary is missing")
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 1 {
		t.Fatalf("token rotate = %d; want 1", got.code)
	}
	if !strings.Contains(got.stdout, "The server did not start again:") {
		t.Errorf("stdout %q does not say the start failed", got.stdout)
	}
	if strings.Contains(got.stdout, "Every dashboard sign-in made with the old one has ended") {
		t.Errorf("stdout %q claims success after a failed start left an old-token server", got.stdout)
	}
	if want := fmt.Sprintf("the server on port %d still answers the old token", port); !strings.Contains(got.stderr, want) {
		t.Errorf("stderr %q does not report the old-token server", got.stderr)
	}
}

// A stop that cannot watch the process to confirm it exited is not the old
// token still answering: rotate looks again, finds the port free, starts the
// installed server on the new token, and reports success. No server runs at the
// start here, so the stop that cannot be watched is the one in settle.
func TestTokenRotate_LooksAgainWhenTheOldServerCannotBeWatched(t *testing.T) {
	cli.SetElevated(t, false)
	home := stopHome(t)
	writeTokenFile(t, home)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	port := porttest.Free(t)
	writeConfigPort(t, home, port)
	cli.CannotWatchProcesses(t)
	var acquires atomic.Int32
	cli.AfterHistoryLock(t, func(err error) {
		if err == nil && acquires.Add(1) == 2 {
			stale := servertest.New(t, servertest.Ours([]byte(oldHeaderToken)), func(s *servertest.Server) { s.KeepsProcess = true })
			stale.Serve(bindWhenFree(t, port))
		}
	})
	cli.SetServerSpawn(t, func(string, ...string) error {
		serveTokenWhenFree(t, port, []byte(readTokenFile(t, home)))
		return nil
	})

	got := run(t, "token", "rotate", "--config-dir", dir)
	t.Logf("exit %d\n--- stdout\n%s--- stderr\n%s", got.code, got.stdout, got.stderr)

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("token rotate = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	newTok := readTokenFile(t, home)
	if code := diagStatusOn(t, port, oldHeaderToken); code != http.StatusUnauthorized {
		t.Errorf("the old token answers with %d, want 401", code)
	}
	if code := diagStatusOn(t, port, newTok); code != http.StatusOK {
		t.Errorf("the new token answers with %d, want 200", code)
	}
}
