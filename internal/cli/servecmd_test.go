package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// waitServing waits until the server client points at answers.
func waitServing(t *testing.T, what string, client serverclient.Client) {
	t.Helper()
	daemontest.WaitFor(t, what, func() bool { return client.Healthy(t.Context()) })
}

// syncBuffer is a buffer the server's goroutines may write while the test
// reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// serveHome gives RunServe a Loadline home and a user's home of the test's
// own, with a config that names port and a claude that is not there: a
// server must not reach the machine's real one.
func serveHome(t *testing.T, port int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	writeConfigPort(t, home, port)
}

// Two sessions that start together each start a server; the one that finds
// the port taken by a running loadline must go at once, saying that Loadline
// runs already: no sleep, timer, retry or deadline on its way out. It runs in
// a synctest bubble, whose clock moves only while all that runs in the bubble
// waits on time, so any of those shows as time passed, however slow the
// machine. A wait on the running server is no wait on time, and the bubble
// cannot show it; TestServe_SecondInstanceAsksTheRunningServerOnlyWhoItIs
// rules that out.
func TestServe_SecondInstanceSaysThatALoadlineRunsAndGoes(t *testing.T) {
	port := porttest.Free(t)
	serveHome(t, port)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstDone := make(chan int, 1)
	var firstErr syncBuffer
	go func() {
		firstDone <- cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: &firstErr}, cli.SealedPlatform)
	}()
	// Asked over a connection of the test's own: the second instance's
	// health check must open its connection inside its bubble, not take up
	// one opened outside it.
	own := &http.Client{Transport: &http.Transport{Proxy: nil}}
	t.Cleanup(own.CloseIdleConnections)
	waitServing(t, "the first server to answer", serverclient.Client{BaseURL: wire.BaseURL(port), HTTP: own})
	// While the connection the health check left open stays open, the
	// bubble's clock stands still, so a wait after the check would hang the
	// run. Ending the first server once the hang bound has passed closes that
	// connection and lets such a wait show as time passed. A second
	// instance still there by then was held by the first server, which is a
	// failure of its own. On one that waits on nothing it decides nothing: that
	// one is long gone by then.
	var endedAtBound atomic.Bool
	endFirst := time.AfterFunc(hangBound, func() {
		endedAtBound.Store(true)
		cancel()
	})
	defer endFirst.Stop()

	synctest.Test(t, func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		started := time.Now()
		code := cli.RunServe(t.Context(), nil, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)
		waited := time.Since(started)

		if endedAtBound.Load() {
			t.Errorf("the second RunServe returned only once the first server was ended at the hang bound (%v), want it gone without waiting on that server",
				hangBound)
		}
		if want := cli.AlreadyServingNotice; code != 0 || stdout.String() != want || stderr.Len() != 0 {
			t.Errorf("second RunServe = %d, stdout %q, stderr %q; want 0 and %q", code, stdout.String(), stderr.String(), want)
		}
		if waited != 0 {
			t.Errorf("second RunServe waited %v before it returned, want it to wait on nothing", waited)
		}
		// The bubble ends once the connection its health check left open
		// closes, which the first server's shutdown does.
		cancel()
	})
	select {
	case code := <-firstDone:
		if code != 0 || firstErr.String() != "" {
			t.Errorf("first RunServe = %d, stderr %q; want 0 and no output", code, firstErr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first server did not stop")
	}
}

// The second instance asks the running loadline who it is and, once it has
// the answer, goes: it opens nothing more on that server, neither a request
// nor a connection, and so waits on nothing that server holds. The running
// server here holds open everything beyond the health check, so a second
// instance that waits on any of it is still there when the server sees it.
// One that opens more without waiting on it shows once it has returned: the
// server takes connections in the order they were opened, so once it has
// taken one the test opens then, it has taken every one opened before.
func TestServe_SecondInstanceAsksTheRunningServerOnlyWhoItIs(t *testing.T) {
	first := newHoldingLoadline(t)
	serveHome(t, first.port)
	done := make(chan int, 1)
	var stdout, stderr syncBuffer
	go func() {
		done <- cli.RunServe(t.Context(), nil, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)
	}()

	select {
	case code := <-done:
		if want := cli.AlreadyServingNotice; code != 0 || stdout.String() != want || stderr.String() != "" {
			t.Errorf("second RunServe = %d, stdout %q, stderr %q; want 0 and %q", code, stdout.String(), stderr.String(), want)
		}
		if opened := first.connectionsBefore(t); opened != 1 {
			t.Errorf("the second instance opened %d connections to the running server, want one, for its health check", opened)
		}
	case <-first.holding:
		t.Error("the second RunServe opened more than its health check on the running server before it returned, want it gone once that server had answered")
		first.release()
		receiveWithin(t, done)
	case <-time.After(hangBound):
		t.Fatalf("the second RunServe did not return within %v", hangBound)
	}
	if requests := first.requestsSeen(); !slices.Equal(requests, []string{"GET /healthz"}) {
		t.Errorf("the running server saw requests %q from the second instance, want the health check alone", requests)
	}
}

// holdingLoadline stands in for a running loadline that answers one health
// check and holds open whatever else reaches it, a further request or a
// further connection, until it is released or the test ends.
type holdingLoadline struct {
	port   int
	server *http.Server
	// holding is closed once the server holds something open.
	holding     chan struct{}
	holdingOnce sync.Once
	released    chan struct{}
	release     func()

	mu sync.Mutex
	// connections holds the address each connection came from, in the
	// order the server took them.
	connections []string
	requests    []string
}

func newHoldingLoadline(t *testing.T) *holdingLoadline {
	t.Helper()
	f := &holdingLoadline{holding: make(chan struct{}), released: make(chan struct{})}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f.port = hermetictest.PortOf(t, listener.Addr())
	f.server = &http.Server{Handler: http.HandlerFunc(f.answer), ConnState: f.noteConnection, ReadHeaderTimeout: hangBound}
	f.release = sync.OnceFunc(func() {
		close(f.released)
		_ = f.server.Close()
	})
	go func() { _ = f.server.Serve(listener) }()
	t.Cleanup(f.release)
	return f
}

// noteConnection notes each connection the server takes. The server holds
// each beyond the first, waiting for a request on it.
func (f *holdingLoadline) noteConnection(conn net.Conn, state http.ConnState) {
	if state != http.StateNew {
		return
	}
	f.mu.Lock()
	f.connections = append(f.connections, conn.RemoteAddr().String())
	further := len(f.connections) > 1
	f.mu.Unlock()
	if further {
		f.hold()
	}
}

// answer answers the first request, when it is the health check, as a
// running loadline does, and holds every other.
func (f *holdingLoadline) answer(w http.ResponseWriter, r *http.Request) {
	request := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.requests = append(f.requests, request)
	healthCheck := len(f.requests) == 1 && request == "GET /healthz"
	f.mu.Unlock()
	if healthCheck {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"app":"loadline","version":"0.1.1"}`)
		return
	}
	f.hold()
	select {
	case <-f.released:
	case <-r.Context().Done():
	}
}

func (f *holdingLoadline) hold() { f.holdingOnce.Do(func() { close(f.holding) }) }

// connectionsBefore opens a connection of the test's own to the server,
// waits until the server has taken it, and returns how many the server took
// before it: every connection opened to the server before this call, since
// the server takes them in the order they were opened.
func (f *holdingLoadline) connectionsBefore(t *testing.T) int {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port)))
	if err != nil {
		t.Fatalf("connect to the running server: %v", err)
	}
	defer func() { _ = conn.Close() }()
	own := conn.LocalAddr().String()
	before := -1
	daemontest.WaitFor(t, "the running server to take the test's own connection", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		before = slices.Index(f.connections, own)
		return before >= 0
	})
	return before
}

// requestsSeen returns the requests that reached the server, in order.
func (f *holdingLoadline) requestsSeen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// A demo has the port as a server does, so a serve that finds one says that
// Loadline runs already, and where the dashboard is.
func TestServe_SaysThatLoadlineRunsWhenADemoHasThePort(t *testing.T) {
	port := porttest.Free(t)
	serveHome(t, port)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	demoDone := make(chan int, 1)
	go func() {
		demoDone <- cli.RunServe(ctx, []string{"--demo", "--no-open"},
			console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	waitServing(t, "the demo to answer", serverclient.Client{BaseURL: wire.BaseURL(port)})

	var stdout, stderr bytes.Buffer
	code := cli.RunServe(t.Context(), []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)
	cancel()

	if want := cli.AlreadyServingNotice; code != 0 || stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("RunServe beside a demo = %d, stdout %q, stderr %q; want 0 and %q", code, stdout.String(), stderr.String(), want)
	}
	receiveWithin(t, demoDone)
}

// loadline open opens the port in the config, so a --port that is not it makes
// the notice name the port and stop there: the dashboard line would lead to the
// other port.
func TestServe_NamesThePortItWasGivenAlone(t *testing.T) {
	serveHome(t, porttest.Free(t))
	port := porttest.Free(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	demoDone := make(chan int, 1)
	go func() {
		demoDone <- cli.RunServe(ctx, []string{"--demo", "--no-open", "--port", fmt.Sprint(port)},
			console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	waitServing(t, "the demo on the port given", serverclient.Client{BaseURL: wire.BaseURL(port)})

	var stdout, stderr bytes.Buffer
	code := cli.RunServe(t.Context(), []string{"--no-open", "--port", fmt.Sprint(port)},
		console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)
	cancel()

	if want := fmt.Sprintf("Loadline is already running on port %d.\n", port); code != 0 || stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("RunServe on the port given = %d, stdout %q, stderr %q; want 0 and %q", code, stdout.String(), stderr.String(), want)
	}
	receiveWithin(t, demoDone)
}

// The server cannot know which release runs it, so RunServe says so: install
// and the doctor compare what the server answers with their own, and the log
// names it.
func TestRunServe_TheServerSaysWhichReleaseItIs(t *testing.T) {
	setVersion(t, "0.2.0-test")
	port := porttest.Free(t)
	serveHome(t, port)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	client := serverclient.Client{BaseURL: wire.BaseURL(port)}
	waitServing(t, "the server to answer", client)

	info, answers := client.ServerInfo(t.Context())
	cancel()

	if code := receiveWithin(t, done); code != 0 {
		t.Errorf("RunServe = %d, want 0", code)
	}
	if !answers || info.Version != "0.2.0-test" {
		t.Errorf("the server answers %t and says it is %q, want 0.2.0-test", answers, info.Version)
	}
	log, err := os.ReadFile(filepath.Join(paths.DataDir, "loadline.log"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `msg="loadline started" version=0.2.0-test `; !strings.Contains(string(log), want) {
		t.Errorf("the log lacks %q:\n%s", want, log)
	}
}

func TestRunServe_RejectsBadFlags(t *testing.T) {
	loadlineHome(t)
	for name, args := range map[string][]string{
		"privileged port": {"--port", "80"},
		"port too high":   {"--port", "65536"},
		"unknown flag":    {"--frobnicate"},
		"argument":        {"now"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := cli.RunServe(t.Context(), args, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

			if code != 2 || stderr.Len() == 0 || stdout.Len() != 0 {
				t.Errorf("RunServe(%q) = %d, stdout %q, stderr %q; want 2 and a usage error", args, code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestRunServe_DemoAndPortFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	port := porttest.Free(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- cli.RunServe(ctx, []string{"--demo", "--no-open", "--port", fmt.Sprint(port)},
			console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	client := serverclient.Client{BaseURL: wire.BaseURL(port)}
	waitServing(t, "the demo on the --port port", client)

	token, err := token.Read(filepath.Join(home, "token"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	client.Token = token
	body, err := client.Get(t.Context(), "/api/snapshot", 32<<20)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var v tracker.View
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(v.Sessions) != 6 {
		t.Errorf("--demo served %d sessions, want the demo's 6", len(v.Sessions))
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("RunServe = %d, want 0", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the demo did not stop")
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
			port := porttest.Free(t)
			servertest.ServeOn(t, port, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"app":"something-else"}`)
			})
			hermetictest.WriteConfig(t, paths.ConfigFile, `{}`, port)
			return fmt.Sprintf("port %d is in use by another program", port)
		},
		"another version is installed": func(t *testing.T, paths config.Paths) string {
			t.Helper()
			daemontest.InstallAnother(t, paths)
			return daemontest.AnotherInstalled(cli.Version)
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
			ctx, cancel := context.WithTimeout(t.Context(), hangBound)
			defer cancel()
			var stdout, stderr bytes.Buffer

			code := cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

			if want := "loadline: " + reason + "\n"; code != 1 || stderr.String() != want || stdout.Len() != 0 {
				t.Errorf("RunServe = %d, stdout %q, stderr %q; want 1 and %q", code, stdout.String(), stderr.String(), want)
			}
		})
	}
}
