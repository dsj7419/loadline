package cli_test

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/accounts"
	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/poll"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/relay"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/spool"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// fakeClaude stands in for the claude binary: it answers `agents` and
// `auth status` for each config dir with canned output, and records every
// call.
type fakeClaude struct {
	mu     sync.Mutex
	agents map[domain.ConfigDir]string
	auth   map[domain.ConfigDir]string
	// fail, when set, is the error every call returns.
	fail error
	// onAgents, when set, runs at the start of each agents call.
	onAgents func(domain.ConfigDir)
	calls    []claudeCall
	called   chan struct{}
}

type claudeCall struct {
	dir     domain.ConfigDir
	command string
}

func newFakeClaude() *fakeClaude {
	return &fakeClaude{
		agents: make(map[domain.ConfigDir]string),
		auth:   make(map[domain.ConfigDir]string),
		called: make(chan struct{}, 10000),
	}
}

func (c *fakeClaude) Run(_ context.Context, dir domain.ConfigDir, args ...string) ([]byte, error) {
	command := strings.Join(args, " ")
	c.mu.Lock()
	c.calls = append(c.calls, claudeCall{dir: dir, command: command})
	fail, onAgents := c.fail, c.onAgents
	agents, auth := c.agents[dir], c.auth[dir]
	c.mu.Unlock()
	defer func() { c.called <- struct{}{} }()

	if fail != nil {
		return nil, fail
	}
	switch command {
	case "agents --json --all":
		if onAgents != nil {
			onAgents(dir)
		}
		return []byte(cmp.Or(agents, "[]")), nil
	case "auth status --json":
		return []byte(cmp.Or(auth, `{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com"}`)), nil
	default:
		return nil, fmt.Errorf("unexpected claude %s", command)
	}
}

func (c *fakeClaude) setAgents(dir domain.ConfigDir, output string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agents[dir] = output
}

func (c *fakeClaude) history() []claudeCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

// dirsCalled returns the dirs command ran for, in order, once each.
func (c *fakeClaude) dirsCalled(command string) []domain.ConfigDir {
	var dirs []domain.ConfigDir
	for _, call := range c.history() {
		if call.command == command && !slices.Contains(dirs, call.dir) {
			dirs = append(dirs, call.dir)
		}
	}
	return dirs
}

const (
	agentsCommand = "agents --json --all"
	authCommand   = "auth status --json"
)

// waitFor polls cond until it holds, failing the test after five seconds.
// Each wait is for work already under way, which ends in milliseconds, so
// the five seconds only stop a run that hung. A wait that spans a server's
// start is waitServing's.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	waitWithin(t, 5*time.Second, what, cond)
}

// waitServing waits until the server client points at answers, allowing as
// long as start allows Serve to listen.
func waitServing(t *testing.T, what string, client serverclient.Client) {
	t.Helper()
	waitWithin(t, serveStartPatience, what, func() bool { return client.Healthy(t.Context()) })
}

// waitWithin polls cond until it holds, failing the test once patience has
// passed without it.
func waitWithin(t *testing.T, patience time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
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

// serveFixture is one server's world: its Loadline directories and config,
// the user's home, a fake claude, a free port and a manual clock.
type serveFixture struct {
	t      *testing.T
	home   string
	paths  config.Paths
	port   int
	claude *fakeClaude
	clock  *clocktest.Clock
	http   *http.Client
}

func newServeFixture(t *testing.T) *serveFixture {
	t.Helper()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	f := &serveFixture{
		t:    t,
		home: filepath.Join(dir, "home"),
		paths: config.Paths{
			DataDir:    data,
			ConfigFile: filepath.Join(dir, "config.json"),
			TokenFile:  filepath.Join(data, "token"),
			SpoolDir:   filepath.Join(data, "spool"),
			DBFile:     filepath.Join(data, "loadline.db"),
			ServerLock: filepath.Join(data, "server.lock"),
			// Where config.DefaultPaths puts it, in the data directory.
			BrowserProfileDir: filepath.Join(data, "browser"),
		},
		port:   freePort(t),
		claude: newFakeClaude(),
		clock:  clocktest.New(t0),
		http:   &http.Client{Transport: &http.Transport{Proxy: nil}},
	}
	t.Cleanup(f.http.CloseIdleConnections)
	// Serve takes its port from the options and runs the fake claude; the
	// config names them too, so that a server that loses either still serves
	// on the fixture's port and runs no real claude.
	f.writeConfig(`{}`)
	// Claude Code has run on this machine, so its default config dir is
	// there.
	f.mkdirs(f.defaultDir())
	return f
}

// mkdirs creates config dirs, as claude leaves them once it has run there.
func (f *serveFixture) mkdirs(dirs ...domain.ConfigDir) {
	f.t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(string(dir), 0o700); err != nil {
			f.t.Fatalf("create %s: %v", dir, err)
		}
	}
}

// callsFor returns how many times claude ran with command for dir.
func (c *fakeClaude) callsFor(dir domain.ConfigDir, command string) int {
	n := 0
	for _, call := range c.history() {
		if call.dir == dir && call.command == command {
			n++
		}
	}
	return n
}

// freePort returns a port that nothing listens on, and that no other test gets.
func freePort(t *testing.T) int {
	t.Helper()
	return porttest.Free(t)
}

// writeConfig writes the fixture's config, which names the fixture's port
// and the stand-in claude unless contents names its own.
func (f *serveFixture) writeConfig(contents string) {
	f.t.Helper()
	hermetictest.WriteConfig(f.t, f.paths.ConfigFile, contents, f.port)
}

// writeBrokenConfig writes contents, a config that does not load, as it is.
// Serve and open refuse it before they listen, ask a server or run claude.
func (f *serveFixture) writeBrokenConfig(contents string) {
	f.t.Helper()
	if err := os.WriteFile(f.paths.ConfigFile, []byte(contents), 0o600); err != nil {
		f.t.Fatalf("write config: %v", err)
	}
}

// defaultDir is the config dir Claude Code uses with no CLAUDE_CONFIG_DIR.
func (f *serveFixture) defaultDir() domain.ConfigDir { return config.ResolveConfigDir("", f.home) }

// dir is another account's config dir under the home directory.
func (f *serveFixture) dir(name string) domain.ConfigDir {
	return config.ResolveConfigDir(filepath.Join(f.home, name), f.home)
}

func (f *serveFixture) options() cli.ServeOptions {
	return cli.ServeOptions{
		Paths:    f.paths,
		Version:  cli.Version,
		Home:     f.home,
		Platform: cli.SealedPlatform,
		Port:     f.port,
		NoOpen:   true,
		Open: func(string, browser.Browser) error {
			f.t.Error("the server opened the dashboard, want --no-open to keep it from opening any")
			return nil
		},
		Runner: f.claude,
		Clock:  f.clock.Now,
		Ticker: f.clock,
		// Short, as most tests that find the port taken find it silent, and
		// wait this out.
		HealthTimeout: 150 * time.Millisecond,
	}
}

// running is a Serve call in progress.
type running struct {
	cancel context.CancelFunc
	done   chan error
	ready  chan string
	// addr is the address Serve said it listens on.
	addr string
}

// start runs Serve with the fixture's options, as edit changes them, and
// waits until it listens. The test's end stops it and waits for it.
func (f *serveFixture) start(edit ...func(*cli.ServeOptions)) *running {
	f.t.Helper()
	r := f.launch(edit...)
	r.awaitReady(f.t)
	return r
}

// launch runs Serve as start does, and returns at once.
func (f *serveFixture) launch(edit ...func(*cli.ServeOptions)) *running {
	f.t.Helper()
	o := f.options()
	for _, e := range edit {
		e(&o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, done: make(chan error, 1), ready: make(chan string, 1)}
	o.Ready = func(addr string) { r.ready <- addr }
	go func() { r.done <- cli.Serve(ctx, o) }()
	f.t.Cleanup(func() {
		r.cancel()
		_ = r.returned(f.t) // the test has judged it, where it is to be an error
	})
	return r
}

// awaitReady waits until Serve listens.
func (r *running) awaitReady(t *testing.T) {
	t.Helper()
	select {
	case r.addr = <-r.ready:
		r.ready <- r.addr
	case err := <-r.done:
		r.done <- err
		t.Fatalf("Serve returned before it listened: %v", err)
	case <-time.After(serveStartPatience):
		t.Fatalf("Serve did not listen within %v", serveStartPatience)
	}
}

// listening reports whether Serve has said it listens.
func (r *running) listening() bool {
	select {
	case addr := <-r.ready:
		r.ready <- addr
		return true
	default:
		return false
	}
}

// serveStartPatience is how long start waits for Serve to listen. How soon
// the server starts is no test's concern, and a loaded machine with the
// race detector on can take seconds to open the history and restore it.
const serveStartPatience = 30 * time.Second

// stop ends the server's context, and checks that Serve returns no error.
func (r *running) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	if err := r.returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
}

// returned waits for Serve to return, and returns what it returned.
func (r *running) returned(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
		return nil
	}
}

// exited reports whether Serve has returned.
func (r *running) exited() bool {
	select {
	case err := <-r.done:
		r.done <- err
		return true
	default:
		return false
	}
}

func (f *serveFixture) url(path string) string { return wire.BaseURL(f.port) + path }

func (f *serveFixture) token() []byte {
	f.t.Helper()
	token, err := token.Ensure(f.paths.TokenFile)
	if err != nil {
		f.t.Fatalf("Ensure: %v", err)
	}
	return token
}

// get fetches path with the ingest token.
func (f *serveFixture) get(path string) *http.Response {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.t.Context(), http.MethodGet, f.url(path), http.NoBody)
	if err != nil {
		f.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Loadline-Token", string(f.token()))
	resp, err := f.http.Do(req)
	if err != nil {
		f.t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func (f *serveFixture) snapshot() tracker.View {
	f.t.Helper()
	resp := f.get("/api/snapshot")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		f.t.Fatalf("snapshot status %d", resp.StatusCode)
	}
	var v tracker.View
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		f.t.Fatalf("decode snapshot: %v", err)
	}
	return v
}

func (f *serveFixture) envelope(kind protocol.Kind, dir domain.ConfigDir, at time.Time, payload string) protocol.Envelope {
	f.t.Helper()
	id, err := protocol.NewEventID()
	if err != nil {
		f.t.Fatalf("NewEventID: %v", err)
	}
	return protocol.Envelope{
		V: protocol.SchemaVersion, ID: id, Kind: kind, At: at, ConfigDir: string(dir), PID: 4242,
		Payload: json.RawMessage(payload),
	}
}

func (f *serveFixture) send(path string, env protocol.Envelope) {
	f.t.Helper()
	client := serverclient.Client{BaseURL: wire.BaseURL(f.port), Token: f.token(), HTTP: f.http}
	if err := client.Send(f.t.Context(), path, env); err != nil {
		f.t.Fatalf("send %s: %v", path, err)
	}
}

func (f *serveFixture) hook(dir domain.ConfigDir, session, event string) {
	f.t.Helper()
	payload := fmt.Sprintf(`{"session_id":%q,"hook_event_name":%q}`, session, event)
	f.send(wire.HookPath, f.envelope(protocol.KindHook, dir, f.clock.Now(), payload))
}

func (f *serveFixture) statusLine(dir domain.ConfigDir, session string) {
	f.t.Helper()
	payload := fmt.Sprintf(`{"session_id":%q,"model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"}}`, session)
	f.send(wire.StatusPath, f.envelope(protocol.KindStatus, dir, f.clock.Now(), payload))
}

// statusLineIn sends a status line of the main account's session s1 in
// folder.
func (f *serveFixture) statusLineIn(folder string) {
	f.t.Helper()
	f.statusLineOf(f.defaultDir(), folder, "s1")
}

// statusLineOf sends a status line of a session of dir's account in folder.
func (f *serveFixture) statusLineOf(dir domain.ConfigDir, folder, session string) {
	f.t.Helper()
	payload, err := json.Marshal(protocol.StatusInput{SessionID: session, Workspace: &protocol.StatusWorkspace{ProjectDir: folder}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.send(wire.StatusPath, f.envelope(protocol.KindStatus, dir, f.clock.Now(), string(payload)))
}

func (f *serveFixture) spool(env protocol.Envelope) {
	f.t.Helper()
	if err := (spool.Queue{Dir: f.paths.SpoolDir}).Put(env); err != nil {
		f.t.Fatalf("spool: %v", err)
	}
}

// waitArmed waits until some code under test has just armed a timer for d:
// one that has all of d still to run. The server's timers share the clock,
// so one armed earlier for longer, such as the 10 s drain, comes to have d
// left; that one is not it.
func (f *serveFixture) waitArmed(d time.Duration) {
	f.t.Helper()
	waitFor(f.t, fmt.Sprintf("a %v timer", d), func() bool { return slices.Contains(f.clock.JustArmed(), d) })
}

// passDebounce waits until the poller has scheduled the polls a hook asked
// for, one for each of the dirs it knows, and moves the clock to them and no
// further. The poller then schedules the next ones on a clock that has stopped,
// with all of their interval to run.
func (f *serveFixture) passDebounce(dirs int) {
	f.t.Helper()
	waitFor(f.t, fmt.Sprintf("the pause of %d dirs", dirs), func() bool {
		pauses := slices.DeleteFunc(f.clock.JustArmed(), func(d time.Duration) bool { return d != poll.DefaultDebounce })
		return len(pauses) == dirs
	})
	f.clock.Advance(poll.DefaultDebounce)
}

// nextPollIn waits until the poller of a single dir has scheduled its next
// poll, which it does once the poll before has come back, and returns how far
// off that is: the fast interval while a session is live, the slow one while
// none is. With several dirs, it can be that of a dir whose poll is back while
// another's still runs, so a test that has claude run for more than one fails.
// The poller's timer is the one just armed for either: the drain's and the
// idle check's come to have 5 s left too, and a move of the clock to one of
// those would leave the poller's short of its whole interval for good.
func (f *serveFixture) nextPollIn() time.Duration {
	f.t.Helper()
	if dirs := f.claude.dirsCalled(agentsCommand); len(dirs) > 1 {
		f.t.Fatalf("claude ran for %v, want one dir alone, or the next poll can be of any", dirs)
	}
	var next time.Duration
	waitFor(f.t, "the poller to schedule its next poll", func() bool {
		armed := f.clock.JustArmed()
		for _, d := range []time.Duration{poll.DefaultFast, poll.DefaultSlow} {
			if slices.Contains(armed, d) {
				next = d
				return true
			}
		}
		return false
	})
	return next
}

// missed is whether the poller has found dir missing.
func (f *serveFixture) missed(dir domain.ConfigDir) bool {
	return strings.Contains(f.logText(), fmt.Sprintf("subject=%s ", dir))
}

// holdPolls makes each `claude agents` call wait until release is called or
// the test ends, so that a poll begun meanwhile cannot come back, nor the
// poller schedule the next.
func (f *serveFixture) holdPolls() (release func()) {
	held := make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	f.t.Cleanup(release)
	f.claude.mu.Lock()
	defer f.claude.mu.Unlock()
	f.claude.onAgents = func(domain.ConfigDir) { <-held }
	return release
}

func (f *serveFixture) logText() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.paths.DataDir, "loadline.log"))
	if err != nil {
		f.t.Fatalf("read log: %v", err)
	}
	return string(data)
}

func sessionByID(v tracker.View, id domain.SessionID) (tracker.SessionView, bool) {
	for _, s := range v.Sessions {
		if s.ID == id {
			return s, true
		}
	}
	return tracker.SessionView{}, false
}

func accountByDir(v tracker.View, dir domain.ConfigDir) (tracker.AccountView, bool) {
	for _, a := range v.Accounts {
		if a.Dir == dir {
			return a, true
		}
	}
	return tracker.AccountView{}, false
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
// the port taken by a running loadline must go quietly, and at once: no
// sleep, timer, retry or deadline on its way out. It runs in a synctest
// bubble, whose clock moves only while all that runs in the bubble waits on
// time, so any of those shows as time passed, however slow the machine. A
// wait on the running server is no wait on time, and the bubble cannot show
// it; TestServe_SecondInstanceAsksTheRunningServerOnlyWhoItIs rules that out.
func TestServe_SecondInstanceExitsQuietly(t *testing.T) {
	port := freePort(t)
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
	// run. Ending the first server once start's patience has run out closes
	// that connection and lets such a wait show as time passed. A second
	// instance still there by then was held by the first server, which is a
	// failure of its own. On one that waits on nothing it decides nothing: that
	// one is long gone by then.
	var endedAtBound atomic.Bool
	endFirst := time.AfterFunc(serveStartPatience, func() {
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
				serveStartPatience)
		}
		if code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Errorf("second RunServe = %d, stdout %q, stderr %q; want 0 and no output", code, stdout.String(), stderr.String())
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
		if code != 0 || stdout.String() != "" || stderr.String() != "" {
			t.Errorf("second RunServe = %d, stdout %q, stderr %q; want 0 and no output", code, stdout.String(), stderr.String())
		}
		if opened := first.connectionsBefore(t); opened != 1 {
			t.Errorf("the second instance opened %d connections to the running server, want one, for its health check", opened)
		}
	case <-first.holding:
		t.Error("the second RunServe opened more than its health check on the running server before it returned, want it gone once that server had answered")
		first.release()
		receiveWithin(t, done)
	case <-time.After(serveStartPatience):
		t.Fatalf("the second RunServe did not return within %v", serveStartPatience)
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
	waitFor(t, "the running server to take the test's own connection", func() bool {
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

func TestServe_PortHeldByOtherAppFails(t *testing.T) {
	f := newServeFixture(t)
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
	f.port = hermetictest.PortOf(t, l.Addr())

	err = cli.Serve(t.Context(), f.options())

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
	if calls := f.claude.history(); len(calls) != 0 {
		t.Errorf("ran claude %v without a port to serve on", calls)
	}
}

// The server cannot know which release runs it, so RunServe says so: install
// and the doctor compare what the server answers with their own, and the log
// names it.
func TestRunServe_TheServerSaysWhichReleaseItIs(t *testing.T) {
	setVersion(t, "0.2.0-test")
	port := freePort(t)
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

func TestServe_InvalidConfigFails(t *testing.T) {
	f := newServeFixture(t)
	f.writeBrokenConfig(`{"accounts":[{"configDir":".claude-b"}]}`)

	err := cli.Serve(t.Context(), f.options())

	if err == nil || !strings.Contains(err.Error(), "accounts[0].configDir") {
		t.Errorf("Serve: %v, want the bad setting named", err)
	}
}

func TestServe_DemoServesTheScenarioWithoutClaude(t *testing.T) {
	f := newServeFixture(t)
	f.start(func(o *cli.ServeOptions) { o.Demo = true })

	v := f.snapshot()

	if len(v.Sessions) != 6 || len(v.Accounts) != 3 {
		t.Errorf("demo shows %d sessions and %d accounts, want 6 and 3", len(v.Sessions), len(v.Accounts))
	}
	if len(v.Alerts) == 0 || len(v.Models) == 0 {
		t.Errorf("demo shows %d alerts and %d models, want some of each", len(v.Alerts), len(v.Models))
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url("/api/snapshot"), http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := f.http.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("snapshot without a cookie or token: status %d, want 401", resp.StatusCode)
	}
	if calls := f.claude.history(); len(calls) != 0 {
		t.Errorf("demo ran claude %v, want no calls", calls)
	}
}

func TestServe_ServesTheEmbeddedDashboard(t *testing.T) {
	f := newServeFixture(t)
	f.start()

	resp := f.get("/")
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Contains(bytes.ToLower(body), []byte("<!doctype html")) {
		t.Errorf("GET / = %d %.80q, want the dashboard page", resp.StatusCode, body)
	}
}

// An open event stream ends with the server's shutdown instead of holding
// it for its five seconds: the shutdown finishes rather than times out, which
// the server would log.
func TestServe_ShutdownWithAnOpenEventStreamIsPrompt(t *testing.T) {
	f := newServeFixture(t)
	r := f.start()
	resp := f.get("/api/events")
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewReader(resp.Body)
	if line, err := lines.ReadString('\n'); err != nil || line != "event: server\n" {
		t.Fatalf("stream began %q, %v; want the server's version", line, err)
	}

	r.stop(t)

	if log := f.logText(); strings.Contains(log, cli.ShutdownTimedOutMessage) {
		t.Errorf("the shutdown waited out its timeout with a stream open, want the stream to end with it:\n%s", log)
	}
	if _, err := io.Copy(io.Discard, lines); err != nil {
		t.Errorf("stream ended with %v, want a clean end", err)
	}
}

func TestServe_ExitsOnceIdleForTheConfiguredMinutes(t *testing.T) {
	f := newServeFixture(t)
	f.writeConfig(`{"idleExitMinutes":1}`)
	r := f.start()

	elapsed := advanceUntilExit(t, f.clock, r, 5*time.Minute)

	if elapsed < time.Minute {
		t.Errorf("exited after %v idle, want at least a minute", elapsed)
	}
	if err := r.returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if log := f.logText(); !strings.Contains(log, "reason=idle") {
		t.Errorf("log does not say the server stopped for being idle:\n%s", log)
	}
}

func TestServe_IdleExitWaitsWhileASessionIsLive(t *testing.T) {
	f := newServeFixture(t)
	f.writeConfig(`{"idleExitMinutes":1}`)
	r := f.start()
	f.hook(f.defaultDir(), "s1", "SessionStart")
	f.claude.setAgents(f.defaultDir(), `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/x","startedAt":1795299000000}]`)

	for range 20 {
		if !awaitIdleCheck(t, f.clock, r) {
			t.Fatal("exited with a session live")
		}
		f.clock.Advance(cli.IdleCheckEvery)
	}

	f.hook(f.defaultDir(), "s1", "SessionEnd")
	f.claude.setAgents(f.defaultDir(), `[]`)
	if elapsed := advanceUntilExit(t, f.clock, r, 5*time.Minute); elapsed < time.Minute {
		t.Errorf("exited %v after the session ended, want at least the idle minute", elapsed)
	}
}

func TestServe_IdleExitZeroNeverExits(t *testing.T) {
	f := newServeFixture(t)
	f.writeConfig(`{"idleExitMinutes":0}`)
	r := f.start()

	// From one drain of the spool to the next, for an hour: a server that is
	// about to exit drains no more.
	for range 360 {
		f.waitArmed(10 * time.Second)
		f.clock.Advance(10 * time.Second)
	}
	f.waitArmed(10 * time.Second)

	if r.exited() {
		t.Fatal("exited although idle exit is off")
	}
}

// advanceUntilExit moves the clock from one idle check to the next until
// Serve returns, and returns how far it moved. It fails the test once the
// clock has moved limit without Serve returning.
func advanceUntilExit(t *testing.T, clock *clocktest.Clock, r *running, limit time.Duration) time.Duration {
	t.Helper()
	var elapsed time.Duration
	for awaitIdleCheck(t, clock, r) {
		if elapsed >= limit {
			t.Fatalf("still serving after %v", limit)
		}
		clock.Advance(cli.IdleCheckEvery)
		elapsed += cli.IdleCheckEvery
	}
	return elapsed
}

// awaitIdleCheck waits until the server has scheduled its next check for
// being idle, and reports true, or until Serve has returned, and reports
// false. A move of the clock by the check's interval then runs that check.
// The check's timer is the one just armed for that interval: the poller's
// 30 s timer has as long left halfway through.
func awaitIdleCheck(t *testing.T, clock *clocktest.Clock, r *running) bool {
	t.Helper()
	scheduled := false
	waitFor(t, "the next idle check, or Serve to return", func() bool {
		if r.exited() {
			return true
		}
		scheduled = slices.Contains(clock.JustArmed(), cli.IdleCheckEvery)
		return scheduled
	})
	return scheduled
}

// After a restart the spool holds what the hooks could not deliver. All of
// it is applied before the first poll, which would otherwise find those
// sessions missing. The spool holds enough events that a drain running
// beside the first poll would still be at it.
func TestServe_DrainsTheSpoolBeforeTheFirstPoll(t *testing.T) {
	f := newServeFixture(t)
	const spooled = 200
	for i := range spooled {
		f.spool(f.envelope(protocol.KindHook, f.defaultDir(), t0.Add(-time.Minute),
			fmt.Sprintf(`{"session_id":"s%03d","hook_event_name":"SessionStart","source":"startup"}`, i)))
	}
	firstPoll := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	f.claude.onAgents = func(domain.ConfigDir) {
		once.Do(func() {
			close(firstPoll)
			<-release
		})
	}
	f.start()

	select {
	case <-firstPoll:
	case <-time.After(5 * time.Second):
		t.Fatal("no poll")
	}
	drained := len(f.snapshot().Sessions)
	close(release)
	if drained != spooled {
		t.Errorf("the first poll ran with %d of the %d spooled sessions applied", drained, spooled)
	}
}

func TestServe_DrainsTheSpoolEvery10sAndSetsAsideWhatCanNeverApply(t *testing.T) {
	f := newServeFixture(t)
	f.start()
	waitFor(t, "the first poll", func() bool { return len(f.claude.dirsCalled(agentsCommand)) > 0 })
	f.waitArmed(10 * time.Second)

	f.spool(f.envelope(protocol.KindHook, f.defaultDir(), t0, `{"session_id":"s2","hook_event_name":"SessionStart"}`))
	f.spool(f.envelope(protocol.KindHook, f.defaultDir(), t0, `{"hook_event_name":"Stop"}`))
	polls := f.claude.callsFor(f.defaultDir(), agentsCommand)
	f.clock.Advance(10 * time.Second)

	waitFor(t, "the drained session", func() bool {
		_, ok := sessionByID(f.snapshot(), "s2")
		return ok
	})
	waitFor(t, "the event without a session to be set aside", func() bool {
		bad, _ := os.ReadDir(filepath.Join(f.paths.SpoolDir, "bad"))
		left, _ := os.ReadDir(f.paths.SpoolDir)
		return len(bad) == 1 && len(left) == 1
	})
	// The drain asks for a poll to confirm what it applied.
	f.waitArmed(500 * time.Millisecond)
	f.clock.Advance(500 * time.Millisecond)
	waitFor(t, "the poll the drain asked for", func() bool { return f.claude.callsFor(f.defaultDir(), agentsCommand) > polls })
	waitFor(t, "the drain to be logged", func() bool { return strings.Contains(f.logText(), "events=1") })
}

func TestServe_PollsAndProbesEveryKnownDir(t *testing.T) {
	f := newServeFixture(t)
	f.mkdirs(f.dir(".claude-b"), f.dir(".claude-work"))
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B"}]}`)
	f.start()

	want := []domain.ConfigDir{f.defaultDir(), f.dir(".claude-b")}
	slices.Sort(want)
	waitFor(t, "both dirs polled and probed", func() bool {
		polled, probed := f.claude.dirsCalled(agentsCommand), f.claude.dirsCalled(authCommand)
		slices.Sort(polled)
		slices.Sort(probed)
		return slices.Equal(polled, want) && slices.Equal(probed, want)
	})

	// A dir first named by a status line is probed at once, and polled once the
	// next poll of any dir begins.
	f.waitArmed(30 * time.Second)
	f.statusLine(f.dir(".claude-work"), "s9")
	waitFor(t, "the new dir probed", func() bool {
		return slices.Contains(f.claude.dirsCalled(authCommand), f.dir(".claude-work"))
	})
	f.clock.Advance(30 * time.Second)
	waitFor(t, "the new dir polled", func() bool {
		return slices.Contains(f.claude.dirsCalled(agentsCommand), f.dir(".claude-work"))
	})
}

// The server a hook starts keeps none of that session's Claude variables,
// so the accounts it knows come from its config and the home directory
// alone: the same whichever session started it, and the same as a server
// that kept them.
func TestServe_KnowsTheSameAccountsWhicheverSessionStartedIt(t *testing.T) {
	f := newServeFixture(t)
	f.mkdirs(f.dir(".claude-b"))
	t.Setenv("CLAUDE_CONFIG_DIR", string(f.dir(".claude-b")))
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-canary")
	r := f.start()

	want := []domain.ConfigDir{f.defaultDir()}
	waitFor(t, "the default dir polled and probed", func() bool {
		return slices.Equal(f.claude.dirsCalled(agentsCommand), want) && slices.Equal(f.claude.dirsCalled(authCommand), want)
	})
	// Every dir known from the start is polled at once, and the server waits for
	// those polls before it has stopped.
	f.waitArmed(30 * time.Second)
	r.stop(t)
	if got := f.claude.callsFor(f.dir(".claude-b"), agentsCommand) + f.claude.callsFor(f.dir(".claude-b"), authCommand); got != 0 {
		t.Errorf("claude ran %d times for the inherited CLAUDE_CONFIG_DIR, want none until an event names it", got)
	}
}

func TestServe_LabelsAndBudgetsComeFromTheConfig(t *testing.T) {
	f := newServeFixture(t)
	f.mkdirs(f.dir(".claude-b"))
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"Work","dailyBudgetUSD":25}]}`)
	f.start()

	waitFor(t, "the configured account", func() bool {
		a, ok := accountByDir(f.snapshot(), f.dir(".claude-b"))
		return ok && a.Label == "Work" && a.BudgetUSD == 25
	})
}

// The plan the config names for an account replaces the tier claude reports
// for it, and no other account's. It is only shown: the history keeps the
// reported tier, beside the label the config gives.
func TestServe_PlanComesFromTheConfig(t *testing.T) {
	f := newServeFixture(t)
	b := f.dir(".claude-b")
	f.mkdirs(b)
	const maxTier = `{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com","subscriptionType":"max","planTier":"max_20x"}`
	f.claude.auth[b], f.claude.auth[f.defaultDir()] = maxTier, maxTier
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B","plan":"Ultra"}]}`)
	r := f.start()

	waitFor(t, "both accounts probed", func() bool {
		view := f.snapshot()
		configured, okB := accountByDir(view, b)
		other, okDefault := accountByDir(view, f.defaultDir())
		return okB && okDefault && configured.Email != "" && other.Email != ""
	})
	view := f.snapshot()
	for dir, want := range map[domain.ConfigDir]string{b: "Ultra", f.defaultDir(): "Max 20x"} {
		if a, _ := accountByDir(view, dir); a.Plan != want {
			t.Errorf("account %s shows the plan %q, want %q", dir, a.Plan, want)
		}
	}

	r.stop(t)
	kept, _, err := f.openHistory().Load(t.Context(), time.Time{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for dir, label := range map[domain.ConfigDir]string{b: "B", f.defaultDir(): ""} {
		if !slices.ContainsFunc(kept.Accounts, func(a domain.Account) bool {
			return a.Dir == dir && a.Label == label && a.Plan == "Max 20x"
		}) {
			t.Errorf("the history keeps %+v, want %s labeled %q on the reported Max 20x", kept.Accounts, dir, label)
		}
	}
}

// Every account the config names is listed, under its label, from the
// moment the server is ready, and stays listed though nothing is ever seen
// of it: claude cannot be run for one, and the other's dir is missing.
func TestServe_ListsEveryConfiguredAccountFromTheStart(t *testing.T) {
	f := newServeFixture(t)
	work := f.dir(".claude-work")
	f.mkdirs(work)
	f.claude.fail = errors.New("locate claude: executable file not found")
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B"},{"configDir":"~/.claude-work","label":"Work"}]}`)
	f.start()

	configured := []struct {
		dir   domain.ConfigDir
		label string
	}{{f.dir(".claude-b"), "B"}, {work, "Work"}}
	assertListed := func(when string) {
		t.Helper()
		view := f.snapshot()
		for _, want := range configured {
			if a, ok := accountByDir(view, want.dir); !ok || a.Label != want.label {
				t.Errorf("%s: account %s listed %t with label %q, want it listed as %q", when, want.dir, ok, a.Label, want.label)
			}
		}
	}
	assertListed("once the server is ready")
	waitFor(t, "a failed poll and probe of Work", func() bool {
		return f.claude.callsFor(work, agentsCommand) > 0 && f.claude.callsFor(work, authCommand) > 0
	})
	assertListed("after claude failed for Work")
}

// The view shows what the config says each account is for, and which account
// each session's project folder belongs to. An account's label in projects is
// written in any letter case, and shown as the account has it.
func TestServe_ShowsPurposesAndAssignments(t *testing.T) {
	f := newServeFixture(t)
	main, b := f.defaultDir(), f.dir(".claude-b")
	f.mkdirs(b)
	f.writeConfig(`{
		"accounts": [
			{"configDir": "~/.claude", "label": "Main", "purpose": "Client work"},
			{"configDir": "~/.claude-b", "label": "B"}
		],
		"projects": [
			{"path": "~/work/**", "account": "main"},
			{"path": "~/work/tide-tables", "account": "B"}
		]
	}`)
	f.start()

	for dir, want := range map[domain.ConfigDir]string{main: "Client work", b: ""} {
		if a, ok := accountByDir(f.snapshot(), dir); !ok || a.Purpose != want {
			t.Errorf("account %s listed %t with the purpose %q, want %q", dir, ok, a.Purpose, want)
		}
	}

	for _, tc := range []struct {
		session, project string
		dir              domain.ConfigDir
		account, by      string
		mismatch         bool
	}{
		{session: "s1", project: "work/harbor-api", dir: main, account: "Main", by: "~/work/**"},
		{session: "s2", project: "work/harbor-api", dir: b, account: "Main", by: "~/work/**", mismatch: true},
		{session: "s3", project: "work/tide-tables", dir: b, account: "B", by: "~/work/tide-tables"},
		{session: "s4", project: "notes", dir: b},
	} {
		f.statusLineOf(tc.dir, filepath.Join(f.home, filepath.FromSlash(tc.project)), tc.session)

		s, ok := sessionByID(f.snapshot(), domain.SessionID(tc.session))
		if !ok || s.AssignedAccount != tc.account || s.AssignedBy != tc.by || s.Mismatch != tc.mismatch {
			t.Errorf("session %s in %s: listed %t, assigned to %q by %q, mismatch %t; want %q by %q, %t",
				tc.session, tc.project, ok, s.AssignedAccount, s.AssignedBy, s.Mismatch, tc.account, tc.by, tc.mismatch)
		}
	}
}

// A session's folder is assigned by the path it really has: here Claude Code
// reports a link to it, and the pattern names the folder itself.
func TestServe_AssignsAFolderReachedThroughALink(t *testing.T) {
	f := newServeFixture(t)
	folder, linked := filepath.Join(f.home, "work", "harbor-api"), filepath.Join(f.home, "shortcut")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkFolder(t, linked, folder)
	// The home directory can itself be reached through a link, as the
	// temporary folder is on macOS.
	really, err := fspath.FinalPath(f.home)
	if err != nil {
		t.Fatal(err)
	}
	pattern := filepath.Join(really, "work", "**")
	f.writeConfig(fmt.Sprintf(`{"accounts":[{"configDir":"~/.claude","label":"Main"}],"projects":[{"path":%q,"account":"Main"}]}`, pattern))
	f.start()

	f.statusLineIn(linked)

	waitFor(t, "the session to be assigned by the folder's own path", func() bool {
		s, ok := sessionByID(f.snapshot(), "s1")
		return ok && s.AssignedAccount == "Main" && s.AssignedBy == pattern && s.Project == linked
	})
}

// A folder on a drive whose server is gone can take longer to look up than the
// server runs. The server starts, takes events, shows its view and stops all
// the same, and so does the next one, which finds the session in its history.
func TestServe_AFolderThatCannotBeReachedHoldsNothingUp(t *testing.T) {
	f := newServeFixture(t)
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude","label":"Main"}],"projects":[{"path":"~/work/**","account":"Main"}]}`)
	folder := filepath.Join(f.home, "work", "harbor-api")
	release := make(chan struct{})
	var asked atomic.Int32
	hang := func(o *cli.ServeOptions) {
		o.FindPhysicalPathsWith(func(string) (string, error) {
			asked.Add(1)
			<-release
			return "", errors.New("the network path was not found")
		})
	}
	// Once both servers have stopped.
	t.Cleanup(func() { close(release) })
	assertAssigned := func(when string) {
		t.Helper()
		if s, ok := sessionByID(f.snapshot(), "s1"); !ok || s.AssignedAccount != "Main" {
			t.Errorf("%s: session listed %t, assigned to %q; want it assigned to Main by its reported path", when, ok, s.AssignedAccount)
		}
	}

	first := f.start(hang)
	f.statusLineIn(folder)
	waitFor(t, "the folder to be looked up", func() bool { return asked.Load() == 1 })
	f.statusLineIn(folder)
	assertAssigned("while the look-up hangs")
	first.stop(t)

	second := f.start(hang)
	waitFor(t, "the restored session's folder to be looked up", func() bool { return asked.Load() == 2 })
	assertAssigned("restored")
	second.stop(t)
}

// Without projects no folder can belong to an account, so the server leaves
// the folders alone, network drives among them.
func TestServe_LooksUpNoFolderWithoutProjects(t *testing.T) {
	f := newServeFixture(t)
	asked := make(chan string, 1)
	f.start(func(o *cli.ServeOptions) {
		o.FindPhysicalPathsWith(func(path string) (string, error) {
			select {
			case asked <- path:
			default:
			}
			return path, nil
		})
	})
	f.statusLineIn(filepath.Join(f.home, "work", "harbor-api"))
	if _, ok := sessionByID(f.snapshot(), "s1"); !ok {
		t.Fatal("the session is not listed")
	}
	select {
	case path := <-asked:
		t.Errorf("looked %q up, want nothing looked up", path)
	default:
	}
}

func TestServe_CreditsComeFromTheConfig(t *testing.T) {
	f := newServeFixture(t)
	b, c := f.dir(".claude-b"), f.dir(".claude-c")
	f.mkdirs(b, c)
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B","credits":[` +
		`{"usd":20,"addedAt":"2026-11-21T12:00:00-08:00"},{"usd":5.5,"addedAt":"2026-11-22T08:00:00-08:00"}]},` +
		`{"configDir":"~/.claude-c","label":"C"}]}`)
	// The first grant is dated two hours after t0, so it did not pay for this
	// call, though the account was at its limit.
	call := domain.APIRequest{At: t0.Add(-time.Minute), Session: "s1", Model: "claude-opus-5-5", CostUSD: 1}
	atLimit := domain.Limits{SevenDay: &domain.Window{UsedPct: 100, ResetsAt: t0.Add(24 * time.Hour)}, ObservedAt: t0.Add(-time.Hour)}
	cli.Record(t, f.openHistory(), func(r tracker.Recorder) {
		r.LimitSampled(b, atLimit)
		r.UsageRecorded(b, call, nil)
	})
	f.start()

	var configured, other tracker.AccountView
	waitFor(t, "both accounts probed", func() bool {
		view := f.snapshot()
		configured, _ = accountByDir(view, b)
		other, _ = accountByDir(view, c)
		return configured.Auth == domain.AuthSubscription && other.Auth == domain.AuthSubscription
	})
	if got := configured.Credits; got == nil || got.BalanceUSD != 25.5 || got.Source != domain.CreditSourceEstimate || !got.Active || got.SpentUSD != 0 {
		t.Errorf("B's credits are %+v, want an estimate of $25.50, in use and none of it spent", got)
	}
	if other.Credits != nil {
		t.Errorf("C's credits are %+v, want none", other.Credits)
	}
}

// Credits are estimated over the history the server keeps, so a restart does
// not change them.
func TestServe_CreditsCountTheDaysTheHistoryKeeps(t *testing.T) {
	for name, tc := range map[string]struct {
		retention string
		days      int
	}{
		"a week of history":    {retention: `"retentionDays":7,`, days: 7},
		"the default 30 days":  {days: 30},
		"a year, capped at 30": {retention: `"retentionDays":365,`, days: 30},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			f.mkdirs(f.dir(".claude-b"))
			f.writeConfig(`{` + tc.retention + `"accounts":[{"configDir":"~/.claude-b","credits":[{"usd":20,"addedAt":"2026-11-21T12:00:00-08:00"}]}]}`)
			f.start()

			waitFor(t, "the credits", func() bool {
				a, ok := accountByDir(f.snapshot(), f.dir(".claude-b"))
				return ok && a.Credits != nil && a.Credits.Days == tc.days
			})
		})
	}
}

func TestServe_DemoShowsAnAccountOnCredits(t *testing.T) {
	f := newServeFixture(t)
	f.start(func(o *cli.ServeOptions) { o.Demo = true })

	var onCredits []string
	for _, a := range f.snapshot().Accounts {
		if a.Credits != nil && a.Credits.Active {
			onCredits = append(onCredits, a.Label)
		}
	}
	if !slices.Equal(onCredits, []string{"Main"}) {
		t.Errorf("accounts on credits %v, want Main", onCredits)
	}
}

// Main reports the tier claude reports for max_20x; the demo's config names
// its plan Ultra, as an owner's would.
func TestServe_DemoNamesMainsPlanInItsConfig(t *testing.T) {
	f := newServeFixture(t)
	f.start(func(o *cli.ServeOptions) { o.Demo = true })

	plans := make(map[string]string)
	for _, a := range f.snapshot().Accounts {
		plans[a.Label] = a.Plan
	}
	if want := map[string]string{"Main": "Ultra", "Work": "Max 20x", "API": ""}; !maps.Equal(plans, want) {
		t.Errorf("demo plans %v, want %v", plans, want)
	}
}

func TestServe_LogsStartupShutdownAndFailuresOncePerMinute(t *testing.T) {
	f := newServeFixture(t)
	f.claude.fail = fmt.Errorf("locate claude: executable file not found")
	r := f.start()
	waitFor(t, "a failed poll", func() bool { return len(f.claude.dirsCalled(agentsCommand)) > 0 })
	// A probe that comes back once the server stops is not logged.
	waitFor(t, "a failed probe", func() bool { return strings.Contains(f.logText(), "probe failed") })
	f.waitArmed(30 * time.Second)

	// Slow polls every 30 s fail the same way; one line a minute says so.
	for range 3 {
		polls := f.claude.callsFor(f.defaultDir(), agentsCommand)
		f.clock.Advance(30 * time.Second)
		waitFor(t, "the next poll", func() bool { return f.claude.callsFor(f.defaultDir(), agentsCommand) > polls })
		f.waitArmed(30 * time.Second)
	}
	r.stop(t)

	log := f.logText()
	if got := strings.Count(log, "msg=\"poll failed\""); got != 2 {
		t.Errorf("logged %d poll failures over 90 s, want 2:\n%s", got, log)
	}
	for _, want := range []string{"msg=\"loadline started\"", fmt.Sprintf("port=%d", f.port), "version=", "msg=\"loadline stopping\"", "probe failed"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, string(f.token())) {
		t.Error("log holds the ingest token")
	}
}

// A demo server takes none of the real hooks' events: they would show as
// made up, and the hooks, finding them taken, would not keep them for the
// real server. Refused, a hook spools its event as it does when no server
// runs.
func TestServe_DemoRefusesTheHooksSoTheySpool(t *testing.T) {
	f := newServeFixture(t)
	f.start(func(o *cli.ServeOptions) { o.Demo = true })
	client := serverclient.Client{BaseURL: wire.BaseURL(f.port), Token: f.token(), HTTP: f.http}

	err := client.Send(t.Context(), wire.HookPath, f.envelope(protocol.KindHook, f.defaultDir(), t0,
		`{"session_id":"real-1","hook_event_name":"SessionStart"}`))
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("Send to a demo server = %v, want a 503 refusal", err)
	}

	env := relay.Env{
		Getenv: func(string) string { return "" },
		Home:   f.home,
		Now:    f.clock.Now,
		Exe:    testExe,
		Spawn:  (&spawner{}).spawn,
	}
	cfg := config.Defaults()
	cfg.Port = f.port
	in := strings.NewReader(`{"session_id":"real-2","hook_event_name":"UserPromptSubmit"}`)
	if code := relay.RunHook(t.Context(), in, env, f.paths, cfg); code != 0 {
		t.Fatalf("RunHook = %d, want 0", code)
	}
	spooled, err := os.ReadDir(f.paths.SpoolDir)
	if err != nil || len(spooled) != 1 {
		t.Errorf("spool holds %d entries (%v), want the refused hook's event", len(spooled), err)
	}
	v := f.snapshot()
	if len(v.Sessions) != 6 {
		t.Errorf("demo shows %d sessions, want its own 6", len(v.Sessions))
	}
	for _, id := range []domain.SessionID{"real-1", "real-2"} {
		if _, ok := sessionByID(v, id); ok {
			t.Errorf("demo shows the real session %s", id)
		}
	}
}

// The demo never takes the place of a server quietly: on a port a server
// already holds it says so, where a second real server leaves without a word.
func TestServe_DemoOnAHeldPortFails(t *testing.T) {
	f := newServeFixture(t)
	f.start()

	o := f.options()
	o.Demo = true
	err := cli.Serve(t.Context(), o)

	want := fmt.Sprintf("port %d is in use (a Loadline server may be running); pass --port to run the demo elsewhere", f.port)
	if !says(err, want) {
		t.Errorf("demo Serve: %v, want %q", err, want)
	}
}

func TestRunServe_DemoAndPortFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, freePort(t), filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	port := freePort(t)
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

// The startup drain runs before the first poll, which already covers what it
// applied: it asks for no poll of its own.
func TestServe_StartupDrainAsksForNoExtraPoll(t *testing.T) {
	f := newServeFixture(t)
	f.spool(f.envelope(protocol.KindHook, f.defaultDir(), t0.Add(-time.Minute),
		`{"session_id":"s1","hook_event_name":"SessionStart","source":"startup"}`))
	f.start()
	waitFor(t, "the first poll", func() bool { return len(f.claude.dirsCalled(agentsCommand)) > 0 })
	// The poll does not list s1, which ended a minute ago, so the poller
	// waits its idle interval.
	f.waitArmed(30 * time.Second)

	// A kick would arm its debounce at once beside the poller's own timer.
	time.Sleep(50 * time.Millisecond)
	if pending := f.clock.Pending(); slices.Contains(pending, 500*time.Millisecond) {
		t.Errorf("timers %v hold a debounced poll after the startup drain, want none", pending)
	}
}

// claude, pointed at a config dir that is not there, creates it, and
// Loadline only observes. So claude never runs for a dir that is missing: a
// default dir Claude Code never made, a mistyped account in the config, a
// dir an event named that has since been deleted, or a path that is a file.
// Each is logged once.
func TestServe_NeverRunsClaudeForAMissingConfigDir(t *testing.T) {
	f := newServeFixture(t)
	if err := os.Remove(string(f.defaultDir())); err != nil {
		t.Fatal(err)
	}
	existing := f.dir(".claude-b")
	f.mkdirs(existing)
	typo := f.dir(".cluade-work")
	gone := f.dir(filepath.Join("throwaway", ".claude"))
	file := f.dir(".claude-file")
	if err := os.WriteFile(string(file), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B"},{"configDir":"~/.cluade-work","label":"Work"},` +
		`{"configDir":"~/.claude-file","label":"File"}]}`)
	r := f.start()

	waitFor(t, "the existing account polled and probed", func() bool {
		return f.claude.callsFor(existing, agentsCommand) > 0 && f.claude.callsFor(existing, authCommand) > 0
	})
	// A poll that comes back just as the hook is taken in has the dir it names
	// polled at once, without the pause.
	waitFor(t, "the poller to miss the dirs known from the start", func() bool {
		return f.missed(f.defaultDir()) && f.missed(typo) && f.missed(file)
	})
	// No probe of a missing dir is tried again: the next is the existing
	// account's, six hours on.
	f.waitArmed(accounts.DefaultEvery)
	f.waitArmed(30 * time.Second)
	f.hook(gone, "s-gone", "SessionEnd")
	// The hook asks for a poll of its own, before the two on schedule.
	f.passDebounce(2)
	waitFor(t, "the poller to miss the dir the hook named", func() bool { return f.missed(gone) })
	f.waitArmed(30 * time.Second)
	for range 2 {
		before := f.claude.callsFor(existing, agentsCommand)
		f.clock.Advance(30 * time.Second)
		waitFor(t, "the next round of polls", func() bool { return f.claude.callsFor(existing, agentsCommand) > before })
		f.waitArmed(30 * time.Second)
	}
	r.stop(t)

	log := f.logText()
	for _, missing := range []domain.ConfigDir{f.defaultDir(), typo, gone, file} {
		if info, err := os.Stat(string(missing)); !errors.Is(err, fs.ErrNotExist) && (err != nil || info.IsDir()) {
			t.Fatalf("%s: %v; the test needs it missing or a file", missing, err)
		}
		for _, call := range f.claude.history() {
			if call.dir == missing {
				t.Errorf("claude %s ran for %s, which does not exist", call.command, missing)
				break
			}
		}
		// The log has a path with a blank in it in quotes.
		plain, quoted := fmt.Sprintf("subject=%s ", missing), fmt.Sprintf("subject=%q ", missing)
		if got := strings.Count(log, plain) + strings.Count(log, quoted); got != 1 {
			t.Errorf("the log names %s %d times, want once:\n%s", missing, got, log)
		}
	}
}

// A dir deleted while none of its sessions is live is no longer polled or
// probed, even once it is back, until an event names it again.
func TestServe_ADeletedDirIsDroppedUntilAnEventNamesIt(t *testing.T) {
	wantDroppedUntilNamed(t, func(string) {})
}

// There is nothing to lose in such a dir either, and one on a drive that never
// comes back would be asked for ever.
func TestServe_ADirThatCannotBeLookedAtIsDroppedUntilAnEventNamesIt(t *testing.T) {
	wantDroppedUntilNamed(t, func(dir string) { fspermtest.LinkAway(t, dir) })
}

// wantDroppedUntilNamed deletes the dir of an account without a live session,
// has putInPlace put something else there, and fails the test unless the dir is
// dropped, and stays so once it is back, until an event names it.
func wantDroppedUntilNamed(t *testing.T, putInPlace func(dir string)) {
	t.Helper()
	f := newServeFixture(t)
	b := f.dir(".claude-b")
	f.mkdirs(b)
	// The clock runs past the next probe, which an idle exit would cut short.
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b","label":"B"}],"idleExitMinutes":0}`)
	f.start()
	waitFor(t, "the account polled and probed", func() bool {
		return f.claude.callsFor(b, agentsCommand) > 0 && f.claude.callsFor(b, authCommand) > 0
	})
	f.waitArmed(30 * time.Second)

	if err := os.RemoveAll(string(b)); err != nil {
		t.Fatal(err)
	}
	putInPlace(string(b))
	polls, probes := f.claude.callsFor(b, agentsCommand), f.claude.callsFor(b, authCommand)
	// A poll or a probe that comes back once the clock has moved is due that much
	// later, so one step of the clock need not reach the next.
	stepUntil := func(step time.Duration, what string, happened func() bool) {
		t.Helper()
		waitFor(t, what, func() bool {
			f.clock.Advance(step)
			return happened()
		})
	}
	stepUntil(30*time.Second, "the poller to miss the deleted dir", func() bool { return f.missed(b) })
	if err := os.RemoveAll(string(b)); err != nil {
		t.Fatal(err)
	}
	f.mkdirs(b)
	defaultPolls := f.claude.callsFor(f.defaultDir(), agentsCommand)
	stepUntil(30*time.Second, "the next poll of the default dir", func() bool {
		return f.claude.callsFor(f.defaultDir(), agentsCommand) > defaultPolls
	})
	// Past the six hours after which both accounts were due to be probed
	// again: only the one still known is.
	defaultProbes := f.claude.callsFor(f.defaultDir(), authCommand)
	stepUntil(accounts.DefaultEvery, "the default dir probed again", func() bool {
		return f.claude.callsFor(f.defaultDir(), authCommand) > defaultProbes
	})
	time.Sleep(50 * time.Millisecond)
	if got := f.claude.callsFor(b, agentsCommand); got != polls {
		t.Errorf("the dropped dir was polled %d more times, want none until an event names it", got-polls)
	}
	if got := f.claude.callsFor(b, authCommand); got != probes {
		t.Errorf("the dropped dir was probed %d more times, want none until an event names it", got-probes)
	}
	// While its dir is put back there is none, and a second look then would drop
	// it for that.
	if log := f.logText(); strings.Count(log, fmt.Sprintf("subject=%s ", b)) != 1 {
		t.Errorf("the log does not name the dir once, for the one look that dropped it:\n%s", log)
	}

	f.statusLine(b, "s1")
	waitFor(t, "the named dir probed at once", func() bool { return f.claude.callsFor(b, authCommand) > probes })
	stepUntil(30*time.Second, "the named dir polled again", func() bool { return f.claude.callsFor(b, agentsCommand) > polls })
}

// A dir deleted while a session in it is live lists nothing, as claude
// would say of it, without claude being run: the session ends once it has
// been missing and silent for the grace, and then the dir is dropped.
func TestServe_ADeletedDirWithALiveSessionListsNothing(t *testing.T) {
	f := newServeFixture(t)
	// With the default dir missing, every poll on the clock is one of b.
	if err := os.Remove(string(f.defaultDir())); err != nil {
		t.Fatal(err)
	}
	b := f.dir(".claude-b")
	f.mkdirs(b)
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b"}]}`)
	f.claude.setAgents(b, `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/x","startedAt":1795299000000}]`)
	f.start()
	f.hook(b, "s1", "UserPromptSubmit")
	waitFor(t, "s1 working", func() bool {
		s, ok := sessionByID(f.snapshot(), "s1")
		return ok && s.State == domain.StateWorking
	})
	// A live session is what the first poll of b found, so it ran while b was
	// there.
	f.waitArmed(poll.DefaultFast)

	if err := os.RemoveAll(string(b)); err != nil {
		t.Fatal(err)
	}
	polls := f.claude.callsFor(b, agentsCommand)
	// The poll the hook asked for, then a minute and a half of them: the clock
	// moves to each once the poller has scheduled it.
	end := f.clock.Now().Add(90 * time.Second)
	f.passDebounce(1)
	for f.clock.Now().Before(end) {
		f.clock.Advance(f.nextPollIn())
	}
	f.nextPollIn() // the last poll has come back

	if s, _ := sessionByID(f.snapshot(), "s1"); s.State != domain.StateEnded || !s.Lost {
		t.Errorf("s1 is %v (lost %t) with its dir gone and no status line for over a minute, want ended and lost", s.State, s.Lost)
	}
	if got := f.claude.callsFor(b, agentsCommand); got != polls {
		t.Errorf("claude ran %d more times for the deleted dir, want none", got-polls)
	}
	if log := f.logText(); !strings.Contains(log, fmt.Sprintf(`msg="config dir not found; claude is not run for it" subject=%s `, b)) {
		t.Errorf("the log does not say that the deleted dir was not found:\n%s", log)
	}
}

// The same goes for a session without a process, which keeps no server up. One
// deleted within its grace isn't missed by the first round.
func TestServe_ADeletedDirWithABlockedSessionListsNothing(t *testing.T) {
	f := newServeFixture(t)
	// With the default dir missing, every poll on the clock is one of b.
	if err := os.Remove(string(f.defaultDir())); err != nil {
		t.Fatal(err)
	}
	b := f.dir(".claude-b")
	f.mkdirs(b)
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b"}],"idleExitMinutes":0}`)
	f.claude.setAgents(b, `[{"sessionId":"s1","kind":"background","state":"blocked","cwd":"/x"}]`)
	f.start()
	waitFor(t, "s1 needs you", func() bool {
		s, ok := sessionByID(f.snapshot(), "s1")
		return ok && s.State == domain.StateNeedsYou
	})
	f.waitArmed(poll.DefaultSlow)
	f.statusLine(b, "s1")

	if err := os.RemoveAll(string(b)); err != nil {
		t.Fatal(err)
	}
	for end := f.clock.Now().Add(90 * time.Second); f.clock.Now().Before(end); {
		f.clock.Advance(f.nextPollIn())
	}
	f.nextPollIn() // the last round has ended

	if s, _ := sessionByID(f.snapshot(), "s1"); s.State != domain.StateEnded || !s.Lost {
		t.Errorf("s1 is %v (lost %t) with its dir gone and no status line for over a minute, want ended and lost", s.State, s.Lost)
	}
}

// While a dir cannot be looked at, as on a drive that is away, nobody knows its
// sessions gone. One that waits for a permission waits on, and its alert stays.
func TestServe_ADirThatCannotBeLookedAtKeepsItsSessions(t *testing.T) {
	for name, tt := range map[string]struct {
		waiting, working string
		every            time.Duration
	}{
		"a session in a process": {
			every:   poll.DefaultFast,
			waiting: `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"waiting","waitingFor":"permission prompt","cwd":"/x","startedAt":1795299000000}]`,
			working: `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/x","startedAt":1795299000000}]`,
		},
		"a session without one": {
			every:   poll.DefaultSlow,
			waiting: `[{"sessionId":"s1","kind":"background","state":"blocked","cwd":"/x"}]`,
			working: `[{"sessionId":"s1","kind":"background","pid":4242,"status":"busy","cwd":"/x"}]`,
		},
	} {
		t.Run(name, func(t *testing.T) { wantKeptWhileAway(t, tt.waiting, tt.working, tt.every) })
	}
}

// wantKeptWhileAway has claude list s1 as waiting, takes its dir out of reach
// for 90 seconds, and fails the test unless s1 waits on until a poll of the dir,
// back in its place, lists it as working. The dir is polled every so often.
func wantKeptWhileAway(t *testing.T, waiting, working string, every time.Duration) {
	t.Helper()
	f := newServeFixture(t)
	// With the default dir missing, every poll on the clock is one of b, and
	// every warning is about it.
	if err := os.Remove(string(f.defaultDir())); err != nil {
		t.Fatal(err)
	}
	b := f.dir(".claude-b")
	f.mkdirs(b)
	f.writeConfig(`{"accounts":[{"configDir":"~/.claude-b"}],"idleExitMinutes":0}`)
	f.claude.setAgents(b, waiting)
	f.start()
	waitFor(t, "s1 waiting", func() bool {
		s, ok := sessionByID(f.snapshot(), "s1")
		return ok && s.State == domain.StateNeedsYou
	})
	f.waitArmed(every)

	aside := string(b) + "-aside"
	if err := os.Rename(string(b), aside); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkAway(t, string(b))
	polls := f.claude.callsFor(b, agentsCommand)
	for end := f.clock.Now().Add(90 * time.Second); f.clock.Now().Before(end); {
		f.clock.Advance(f.nextPollIn())
	}
	f.nextPollIn() // the last poll has come back

	view := f.snapshot()
	if s, _ := sessionByID(view, "s1"); s.State != domain.StateNeedsYou || s.Lost {
		t.Errorf("s1 is %v (lost %t) after 90 s in which nobody could look, want it waiting still", s.State, s.Lost)
	}
	if !slices.ContainsFunc(view.Alerts, func(a tracker.AlertView) bool { return a.Kind == domain.AlertNeedsYou && a.Session == "s1" }) {
		t.Errorf("the alerts are %+v, want the one of s1 among them", view.Alerts)
	}
	if got := f.claude.callsFor(b, agentsCommand); got != polls {
		t.Errorf("claude ran %d more times for a dir that cannot be looked at, want none", got-polls)
	}
	log := f.logText()
	if got := strings.Count(log, fmt.Sprintf(`msg="config dir cannot be looked at; claude is not run for it" subject=%s `, b)); got != 2 {
		t.Errorf("the log says %d times that the dir cannot be looked at, want 2, a minute apart:\n%s", got, log)
	}
	if strings.Contains(log, fmt.Sprintf(`msg="config dir not found; claude is not run for it" subject=%s `, b)) {
		t.Errorf("the log calls the dir not found, which nobody knows:\n%s", log)
	}

	if err := os.Remove(string(b)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(aside, string(b)); err != nil {
		t.Fatal(err)
	}
	f.claude.setAgents(b, working)
	f.clock.Advance(f.nextPollIn())
	waitFor(t, "the next poll to find s1 at work", func() bool {
		s, _ := sessionByID(f.snapshot(), "s1")
		return s.State == domain.StateWorking
	})
}

// The tracker moves its times back when the system clock is set back, and
// the server's log says so.
func TestServe_LogsTheClockBeingSetBack(t *testing.T) {
	f := newServeFixture(t)
	var mu sync.Mutex
	var offset time.Duration
	f.start(func(o *cli.ServeOptions) {
		o.Clock = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return f.clock.Now().Add(offset)
		}
	})
	f.snapshot()

	mu.Lock()
	offset = -time.Hour
	mu.Unlock()
	f.snapshot()

	if log := f.logText(); !strings.Contains(log, "system clock was set back") {
		t.Errorf("the log does not mention the clock being set back:\n%s", log)
	}
}

// The server says where it listens: the loopback address, on its port.
func TestServe_ListensOnTheLoopbackAddress(t *testing.T) {
	f := newServeFixture(t)

	r := f.start()

	if want := fmt.Sprintf("127.0.0.1:%d", f.port); r.addr != want {
		t.Errorf("Serve listens on %q, want %q", r.addr, want)
	}
}

// A header block over 64 KiB is refused before any handler sees it.
func TestServe_RefusesAnOversizedHeaderBlock(t *testing.T) {
	f := newServeFixture(t)
	f.start()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url("/healthz"), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Padding", strings.Repeat("a", 80<<10))

	resp, err := f.http.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("status %d for an 80 KiB header, want 431", resp.StatusCode)
	}
}

// A login code signs a browser in, so the log must never hold one, whether
// it was handed out or redeemed.
func TestServe_LogNeverHoldsALoginCode(t *testing.T) {
	f := newServeFixture(t)
	r := f.start()
	var codes []string
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url("/api/login-code"), http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Loadline-Token", string(f.token()))
		resp, err := f.http.Do(req)
		if err != nil {
			t.Fatalf("POST /api/login-code: %v", err)
		}
		var body struct {
			Code string `json:"code"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		if err != nil || body.Code == "" {
			t.Fatalf("login code: %v, %+v", err, body)
		}
		codes = append(codes, body.Code)
	}
	redeem, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url("/login?code="+codes[0]), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := f.http.Do(redeem); err == nil {
		_ = resp.Body.Close()
	}
	r.stop(t)

	log := f.logText()
	for _, code := range codes {
		if strings.Contains(log, code) {
			t.Errorf("the log holds a login code it handed out:\n%s", log)
		}
	}
	// A code is 32 hex digits; so is half the token. No such run belongs in
	// the log.
	if secret := regexp.MustCompile(`[0-9a-f]{32}`).FindString(log); secret != "" {
		t.Errorf("the log holds %s, which looks like a login code or the token:\n%s", secret, log)
	}
}

const (
	// removedMessage and unremovedMessage are what the server logs of the
	// binaries earlier upgrades moved aside.
	removedMessage   = "removed a binary an earlier upgrade replaced"
	unremovedMessage = "could not remove the binaries earlier upgrades replaced"
)

// plantAside puts the installed binary in the fixture's data directory, and
// two that earlier upgrades moved aside, and returns their paths.
func (f *serveFixture) plantAside() (installed string, aside []string) {
	f.t.Helper()
	installed = filepath.FromSlash(installedExe(f.paths.DataDir))
	aside = []string{installed + ".old", installed + ".old-1"}
	installThis(f.t, f.paths)
	for _, path := range aside {
		if err := os.WriteFile(path, []byte("an earlier loadline"), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	return installed, aside
}

// loggedPath reports whether log holds a line with msg that ends with the
// attribute path=path, written as slog writes it.
func loggedPath(log, msg, path string) bool {
	for line := range strings.SplitSeq(log, "\n") {
		if strings.Contains(line, `msg="`+msg+`"`) &&
			(strings.HasSuffix(line, " path="+path) || strings.HasSuffix(line, " path="+strconv.Quote(path))) {
			return true
		}
	}
	return false
}

// An upgrade on Windows moves the running binary aside. The next server to
// start, once nothing runs that binary, removes it and logs so.
func TestServe_RemovesBinariesAnUpgradeMovedAside(t *testing.T) {
	f := newServeFixture(t)
	installed, aside := f.plantAside()

	f.start().stop(t)

	log := f.logText()
	for _, path := range aside {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there (%v)", path, err)
		}
		if !loggedPath(log, removedMessage, path) {
			t.Errorf("log does not say it removed %s:\n%s", path, log)
		}
	}
	if _, err := os.Lstat(installed); err != nil {
		t.Errorf("the server removed the installed binary: %v", err)
	}
	if strings.Contains(log, "level=WARN") {
		t.Errorf("log warns:\n%s", log)
	}
}

// Only a server that serves this machine tidies its data directory. A demo
// serves a made-up one, and a server that finds the port taken by another
// leaves at once, to that one.
func TestServe_RemovesNothingInADemoOrAfterLosingThePortRace(t *testing.T) {
	check := func(t *testing.T, aside []string) {
		t.Helper()
		for _, path := range aside {
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("%s was removed: %v", path, err)
			}
		}
	}

	t.Run("demo", func(t *testing.T) {
		f := newServeFixture(t)
		_, aside := f.plantAside()

		f.start(func(o *cli.ServeOptions) { o.Demo = true }).stop(t)

		check(t, aside)
	})

	t.Run("lost the port race", func(t *testing.T) {
		f := newServeFixture(t)
		f.start()
		_, aside := f.plantAside()

		err := cli.Serve(t.Context(), f.options())
		if err != nil {
			t.Errorf("second Serve: %v, want nil", err)
		}
		check(t, aside)
	})
}

// Housekeeping never keeps the server from starting: what it cannot do is
// a warning in the log.
func TestServe_WarnsOfWhatItCannotRemoveAndServesAnyway(t *testing.T) {
	f := newServeFixture(t)
	_, aside := f.plantAside()
	failure := errors.New("the disk is failing")

	r := f.start(func(o *cli.ServeOptions) {
		o.AfterRemovingAside(func() error { return failure })
	})
	f.snapshot()
	r.stop(t)

	log := f.logText()
	warned := false
	for line := range strings.SplitSeq(log, "\n") {
		warned = warned || strings.Contains(line, "level=WARN") && strings.Contains(line, `msg="`+unremovedMessage+`"`) &&
			strings.Contains(line, failure.Error())
	}
	if !warned {
		t.Errorf("log does not warn of the failure:\n%s", log)
	}
	for _, path := range aside {
		if !loggedPath(log, removedMessage, path) {
			t.Errorf("log does not say it removed %s, as it did:\n%s", path, log)
		}
	}
}

// post posts to path with the ingest token and no body.
func (f *serveFixture) post(path string) *http.Response {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.t.Context(), http.MethodPost, f.url(path), http.NoBody)
	if err != nil {
		f.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Loadline-Token", string(f.token()))
	resp, err := f.http.Do(req)
	if err != nil {
		f.t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

// subagentStart sends the hook of a subagent agent starting in session.
func (f *serveFixture) subagentStart(dir domain.ConfigDir, session, agent string) {
	f.t.Helper()
	payload := fmt.Sprintf(`{"session_id":%q,"hook_event_name":"SubagentStart","agent_id":%q,"agent_type":"general-purpose"}`, session, agent)
	f.send(wire.HookPath, f.envelope(protocol.KindHook, dir, f.clock.Now(), payload))
}

// subagentsOf returns how many subagents the server counts in session.
func (f *serveFixture) subagentsOf(session domain.SessionID) int {
	f.t.Helper()
	s, ok := sessionByID(f.snapshot(), session)
	if !ok {
		f.t.Fatalf("the server shows no session %s", session)
	}
	return s.Subagents
}

// assertHistoryClosed fails unless the history database can be opened with
// SQLite's exclusive locking, which no other connection may have open: a
// connection in write-ahead logging mode holds a shared lock on the file for
// as long as it is open.
func assertHistoryClosed(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)&_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		t.Fatalf("open the history: %v", err)
	}
	defer func() { _ = db.Close() }()
	var objects int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		t.Errorf("the history cannot be opened exclusively, so something still has it open: %v", err)
	}
}

// A stop request takes the path of any other stop: everything shuts down
// gracefully, and the history is written and closed, before Serve returns.
func TestServe_StopsWhenAsked(t *testing.T) {
	f := newServeFixture(t)
	r := f.start()
	f.hook(f.defaultDir(), "s1", "SessionStart")

	resp := f.post("/api/stop")
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if want := fmt.Sprintf(`{"stopping":true,"pid":%d}`, os.Getpid()); err != nil || resp.StatusCode != http.StatusOK || string(body) != want {
		t.Errorf("POST /api/stop = %d %q (%v), want 200 %s", resp.StatusCode, body, err, want)
	}
	if err := r.returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if log := f.logText(); !strings.Contains(log, `msg="loadline stopping" reason="asked to stop"`) || !strings.Contains(log, `msg="loadline stopped"`) {
		t.Errorf("the log does not say the server stopped because it was asked to:\n%s", log)
	}
	assertHistoryClosed(t, f.paths.DBFile)
	if left := f.clock.Pending(); len(left) != 0 {
		t.Errorf("the server left timers of %v behind", left)
	}
}

// holdHistoryClose has a server say that it is about to close its history, by
// closing reached, and holds the close until release is closed.
func holdHistoryClose(reached, release chan struct{}) func(*cli.ServeOptions) {
	return func(o *cli.ServeOptions) {
		o.BeforeHistoryClose(func() {
			close(reached)
			<-release
		})
	}
}

// onClock runs a server on a clock of its own.
func onClock(clock *clocktest.Clock) func(*cli.ServeOptions) {
	return func(o *cli.ServeOptions) {
		o.Clock = clock.Now
		o.Ticker = clock
	}
}

// awaitClosed waits until ch is closed.
func awaitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(serveStartPatience):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// A server stops answering well before it exits: it closes its listener
// first, and writes and closes the history last. A server that starts in
// between, as one a hook starts does, takes the port at once, but must not
// read the history until the old one has closed it, or it misses what the
// old one wrote last.
func TestServe_ANewServerWaitsForTheOldOneToCloseItsHistory(t *testing.T) {
	// begin runs a first server whose history close is held, has it apply
	// a subagent's start as the last event before it is asked to stop, and
	// asks it. It returns once the first server's listener has closed and
	// its history is about to close, with two binaries an upgrade moved
	// aside planted, and a second server started on the same paths, on a
	// clock of its own, and waiting.
	begin := func(t *testing.T) (f *serveFixture, first, second *running, clock *clocktest.Clock, release chan struct{}, aside []string) {
		t.Helper()
		f = newServeFixture(t)
		reached, release := make(chan struct{}), make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		first = f.start(holdHistoryClose(reached, release))
		f.hook(f.defaultDir(), "s1", "SessionStart")
		f.subagentStart(f.defaultDir(), "s1", "agent-1")
		if n := f.subagentsOf("s1"); n != 1 {
			t.Fatalf("the first server counts %d subagents, want 1", n)
		}

		first.cancel()
		awaitClosed(t, "the first server's history close", reached)
		_, aside = f.plantAside()
		clock = clocktest.New(t0)
		second = f.launch(onClock(clock))
		clock.WaitForTimers(t, 2)
		return f, first, second, clock, release, aside
	}

	t.Run("the old one closes it within the wait", func(t *testing.T) {
		f, first, second, clock, release, _ := begin(t)
		for range 3 {
			clock.Advance(clock.Pending()[0])
			clock.WaitForTimers(t, 2)
			if second.listening() {
				t.Fatal("the second server listens while the first still holds the history")
			}
		}

		close(release)
		if err := first.returned(t); err != nil {
			t.Errorf("the first Serve: %v, want nil", err)
		}
		clock.Advance(clock.Pending()[0])
		second.awaitReady(t)

		log := f.logText()
		stopped := strings.Index(log, `msg="loadline stopped"`)
		restarted := strings.LastIndex(log, `msg="loadline started"`)
		restored := strings.LastIndex(log, `msg="history restored"`)
		if stopped < 0 || restarted < stopped || restored < restarted {
			t.Errorf("the log does not show the second server starting, and restoring, only after the first closed the history:\n%s", log)
		}
		if n := f.subagentsOf("s1"); n != 1 {
			t.Errorf("the second server counts %d subagents in s1, want the 1 the first applied last", n)
		}
	})

	// The old one may take its whole shutdown before it writes and closes
	// the history: the new one is still waiting then, and starts once the
	// history is closed.
	t.Run("the old one closes it after its whole shutdown", func(t *testing.T) {
		_, first, second, clock, release, _ := begin(t)

		clock.Advance(cli.ShutdownTimeout)
		clock.WaitForTimers(t, 2)
		close(release)
		if err := first.returned(t); err != nil {
			t.Errorf("the first Serve: %v, want nil", err)
		}
		clock.Advance(clock.Pending()[0])
		second.awaitReady(t)
	})

	// The old one served this port, and no longer answers there: it is
	// stopping, and there is nothing to ask it.
	t.Run("the old one holds it past the wait", func(t *testing.T) {
		f, first, second, clock, release, aside := begin(t)
		if waits := clock.Pending(); waits[len(waits)-1] != 10*time.Second {
			t.Errorf("the second server's timers run for %v, want it to wait 10 s for the lock", waits)
		}

		clock.Advance(serverlock.ReleaseWithin)

		held := fmt.Sprintf("the Loadline server stopping on port %d (process %d) still holds the data directory; try again once it has exited",
			f.port, os.Getpid())
		if err := second.returned(t); !says(err, held) {
			t.Errorf("the second Serve: %v, want %q", err, held)
		}
		close(release)
		if err := first.returned(t); err != nil {
			t.Errorf("the first Serve: %v, want nil", err)
		}
		log := f.logText()
		if n := strings.Count(log, `msg="loadline started"`); n != 1 {
			t.Errorf("the log shows %d servers starting, want the first alone:\n%s", n, log)
		}
		if n := strings.Count(log, `msg="history restored"`); n != 1 {
			t.Errorf("the log shows the history restored %d times, want by the first alone:\n%s", n, log)
		}
		if !strings.Contains(log, `msg="loadline could not start" err="`+held+`"`) {
			t.Errorf("the log does not say why the second server did not start:\n%s", log)
		}
		// Tidying the data directory is for a server that starts, as it is
		// for one that wins the port.
		for _, path := range aside {
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("%s was removed by a server that did not start: %v", path, err)
			}
		}
	})

	// A server stopped as it waits, as by Ctrl+C, leaves, and opens nothing
	// once the old one has closed the history either.
	t.Run("the new one is stopped while it waits", func(t *testing.T) {
		f, first, second, _, release, _ := begin(t)

		second.cancel()
		close(release)
		if err := first.returned(t); err != nil {
			t.Errorf("the first Serve: %v, want nil", err)
		}

		if err := second.returned(t); err != nil {
			t.Errorf("the second Serve: %v, want nil", err)
		}
		if n := strings.Count(f.logText(), `msg="loadline started"`); n != 1 {
			t.Errorf("the log shows %d servers starting, want the first alone:\n%s", n, f.logText())
		}
	})

	// The stop counts even with the end of the wait right behind it: the
	// new one has nothing to report, as it was not going to start, and the
	// old one goes on to close the history.
	t.Run("the new one is stopped while the old one holds on", func(t *testing.T) {
		f, first, second, clock, release, _ := begin(t)

		second.cancel()
		clock.Advance(serverlock.ReleaseWithin)

		if err := second.returned(t); err != nil {
			t.Errorf("the second Serve: %v, want nil", err)
		}
		close(release)
		if err := first.returned(t); err != nil {
			t.Errorf("the first Serve: %v, want nil", err)
		}
		if log := f.logText(); strings.Contains(log, "could not start") {
			t.Errorf("the log says the stopped server could not start:\n%s", log)
		}
	})
}

// A poll about a folder that does not answer can outlast the server that
// began it. The next server has the data directory by then.
func TestServe_ANewServerStartsWhileAPollOfTheOldOneHangs(t *testing.T) {
	f := newServeFixture(t)
	release := f.holdPolls()
	first := f.start()
	waitFor(t, "the first poll", func() bool { return f.claude.callsFor(f.defaultDir(), agentsCommand) == 1 })
	f.hook(f.defaultDir(), "s1", "SessionStart")
	// The clock jumps to the limit, so only the poll may still be at work.
	f.waitArmed(24 * time.Hour) // the next prune
	f.waitArmed(accounts.DefaultEvery)

	first.cancel()
	f.waitArmed(3 * time.Second)
	f.clock.Advance(3 * time.Second)
	if err := first.returned(t); err != nil {
		t.Errorf("the first Serve: %v, want nil", err)
	}
	claude := newFakeClaude()
	claude.setAgents(f.defaultDir(), `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy"}]`)
	second := f.start(onClock(clocktest.New(f.clock.Now())), func(o *cli.ServeOptions) { o.Runner = claude })
	release()

	if holder, ok := serverlock.ReadHolder(f.paths.ServerLock); !ok || holder.Port != f.port {
		t.Errorf("the lock's file names %+v (%t), want the second server, on port %d, as its holder", holder, ok, f.port)
	}
	waitFor(t, "the second server to list s1 at work", func() bool {
		s, ok := sessionByID(f.snapshot(), "s1")
		return ok && s.State == domain.StateWorking
	})
	second.stop(t)
	log := f.logText()
	// The clock may have jumped before the others, told to stop, had ended.
	if strings.Count(log, "level=WARN") != 1 || !strings.Contains(log, `work="listing the sessions`) {
		t.Errorf("the log does not hold one warning, of the poll that the first server gave up on:\n%s", log)
	}
}

// A server stopped as it waits for the history's lock, as by Ctrl+C on
// loadline serve, leaves at once, not when the wait runs out: its clock
// stands still throughout. It says nothing, since it was not going to start.
func TestServe_StoppedWhileItWaitsForTheLockLeavesAtOnce(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{})
	clock := clocktest.New(t0)

	r := f.launch(onClock(clock))
	clock.WaitForTimers(t, 2)
	r.cancel()

	if err := r.returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if left := clock.Pending(); len(left) != 0 {
		t.Errorf("timers %v left pending", left)
	}
	if lines := logLines(t, f); len(lines) != 0 {
		t.Errorf("the stopped server logged %q, want nothing", lines)
	}
}

// A server stopped just as its wait for the history's lock runs out, too
// late for the wait to end early, does not say that it could not start: it
// was not going to.
func TestServe_StoppedAsItsWaitForTheLockRunsOutSaysNothing(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{})
	clock := clocktest.New(t0)
	var r *running
	r = f.launch(onClock(clock), func(o *cli.ServeOptions) {
		o.AfterLock(func(err error) {
			if !errors.Is(err, serverlock.ErrHeld) {
				t.Errorf("the wait for the lock ended with %v, want ErrHeld", err)
			}
			r.cancel()
		})
	})
	clock.WaitForTimers(t, 2)
	clock.Advance(serverlock.ReleaseWithin)

	if err := r.returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if lines := logLines(t, f); len(lines) != 0 {
		t.Errorf("the stopped server logged %q, want nothing", lines)
	}
}

// A server stopped just as it gets the lock leaves the history alone all the
// same: that is the next server's.
func TestServe_StoppedAsItTakesTheLockOpensNothing(t *testing.T) {
	f := newServeFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o := f.options()
	o.AfterLock(func(err error) {
		if err != nil {
			t.Errorf("the server did not get the lock: %v", err)
		}
		cancel()
	})
	err := cli.Serve(ctx, o)
	if err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if lines := logLines(t, f); len(lines) != 0 {
		t.Errorf("the stopped server logged %q, want nothing", lines)
	}
	if _, err := os.Stat(f.paths.DBFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the stopped server opened the history: stat = %v, want no such file", err)
	}
	// It lets go of the lock as it leaves.
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{})
}

// A spare server, as a hook starts one, that finds the port taken by a
// server still starting or stopping, which answers nothing yet or any more,
// leaves quietly, as it does when that server answers: that server holds the
// history's lock.
func TestServe_LeavesQuietlyWhileAnotherServerStartsOrStops(t *testing.T) {
	f := newServeFixture(t)
	lock, err := serverlock.Acquire(context.Background(), f.paths.ServerLock, 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	silent, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = silent.Close() })

	err = cli.Serve(t.Context(), f.options())
	if err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
}

// diagStatus asks the server for its diagnostics with tok and returns the
// status: 200 when the server takes the token, 401 when it refuses it.
func diagStatus(t *testing.T, f *serveFixture, tok []byte) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url("/api/diag"), http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Loadline-Token", string(tok))
	resp, err := f.http.Do(req)
	if err != nil {
		t.Fatalf("GET /api/diag: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// A server that keeps the history reads the ingest token only once it holds
// the history's lock, so a loadline token rotate that swaps the token while it
// holds that lock has finished before the server reads it. Here the test holds
// the lock and rotates the token while the server waits for it; once the test
// lets go, the server takes the new token on /api/diag and refuses the old.
func TestServe_ReadsTheTokenOnceItHoldsTheHistory(t *testing.T) {
	f := newServeFixture(t)
	old := f.token()
	lock, err := serverlock.Acquire(context.Background(), f.paths.ServerLock, 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	released := false
	defer func() {
		if !released {
			_ = lock.Release()
		}
	}()

	r := f.launch()
	// The server arms the budget for its wait on the lock and the first retry.
	f.clock.WaitForTimers(t, 2)

	fresh, err := token.Rotate(f.paths.TokenFile)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if bytes.Equal(fresh, old) {
		t.Fatal("Rotate returned the old token")
	}

	// Let go of the lock and let the server's next try take it and read the
	// token that is there now.
	released = true
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	f.clock.Advance(f.clock.Pending()[0])
	r.awaitReady(t)

	if code := diagStatus(t, f, fresh); code != http.StatusOK {
		t.Errorf("GET /api/diag with the new token = %d, want 200", code)
	}
	if code := diagStatus(t, f, old); code != http.StatusUnauthorized {
		t.Errorf("GET /api/diag with the old token = %d, want 401", code)
	}
}

// holdHistory takes the history's lock at path, as a server does, records
// holder in it unless holder is the zero Holder, as a server from before
// servers recorded themselves leaves it, and holds it until the test ends.
func holdHistory(t *testing.T, path string, holder serverlock.Holder) {
	t.Helper()
	lock, err := serverlock.Acquire(context.Background(), path, 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if holder == (serverlock.Holder{}) {
		return
	}
	if err := lock.Record(holder); err != nil {
		t.Fatalf("Record: %v", err)
	}
}

// A server busy enough to miss the health check, as one under load is,
// still holds the port and the history: a spare server, as a hook starts
// one, leaves as quietly as it does beside a server that answers, and logs
// nothing. So it does when the lock's file does not say which port its
// holder serves, as a server that has yet to write it, or one from before
// servers did, leaves it.
func TestServe_ASpareLeavesQuietlyBesideABusyServerOnItsPort(t *testing.T) {
	for name, record := range map[string]func(port int) serverlock.Holder{
		"its record names this port": func(port int) serverlock.Holder { return serverlock.Holder{Port: port, PID: os.Getpid()} },
		"it records nothing":         func(int) serverlock.Holder { return serverlock.Holder{} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			holdHistory(t, f.paths.ServerLock, record(f.port))
			// It answers nothing before the client gives up.
			serveOnPort(t, f.port, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })

			err := serveOnce(t, f.options())
			if err != nil {
				t.Errorf("Serve: %v, want nil", err)
			}
			if lines := logLines(t, f); len(lines) != 0 {
				t.Errorf("the spare server logged %q, want nothing", lines)
			}
		})
	}
}

// Where the file system takes no lock, nothing tells a silent server from
// another program, whatever the lock's file says. So a spare says that another
// program has the port, as it does where nobody holds the history.
func TestServe_ASpareTakesASilentServerForAnotherProgramWhereTheFileSystemTakesNoLock(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: f.port, PID: os.Getpid()})
	listenSilently(t, f.port)
	o := f.options()
	o.WithoutLocks()

	err := serveOnce(t, o)

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
}

// The history's lock is one per data directory, whatever port its holder
// serves. A server that finds its port taken by another program says so,
// whichever Loadline server holds the history on another port: none of
// Loadline's answers on this one, and none will.
func TestServe_PortHeldByAnotherProgramWhileAServerOnAnotherPortHoldsTheHistory(t *testing.T) {
	f := newServeFixture(t)
	elsewhere := freePort(t)
	f.start(func(o *cli.ServeOptions) { o.Port = elsewhere })
	other, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = other.Close() })

	err = serveOnce(t, f.options())

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
}

// Between a change of port in the config and the install that moves the
// server, the one on the old port holds the history, and every hook starts a
// spare on the new port. One of those holds the port while it waits for the
// history, answering nothing, and the next leaves quietly beside it, as a
// spare does beside a server on its own port: the port is no other
// program's.
func TestServe_ASpareLeavesQuietlyWhileTheServerFromBeforeAPortChangeHoldsTheHistory(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: freePort(t), PID: os.Getpid()})
	listenSilently(t, f.port)
	o := f.options()
	// As a hook starts it, on the port the config names.
	o.Port = 0

	err := serveOnce(t, o)
	if err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
	if lines := logLines(t, f); len(lines) != 0 {
		t.Errorf("the spare server logged %q, want nothing", lines)
	}
}

// A spare that waits for the history answers nothing. So a program that
// answers on the new port, and not as Loadline does, is no spare: a server
// that finds it there names the cause, and logs it, though the
// server from before the port change still holds the history.
func TestServe_NamesAProgramThatAnswersOnTheNewPortAfterAPortChange(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: freePort(t), PID: os.Getpid()})
	serveOnPort(t, f.port, http.NotFound)
	o := f.options()
	// As a hook starts it, on the port the config names.
	o.Port = 0
	o.HealthTimeout = hangBound

	err := serveOnce(t, o)

	cause := fmt.Sprintf("port %d is in use by another program", f.port)
	if !says(err, cause) {
		t.Errorf("Serve: %v, want %q", err, cause)
	}
	if lines := logLines(t, f); len(lines) != 1 || !strings.Contains(lines[0], startFailureMessage+` err="`+cause+`"`) {
		t.Errorf("the log holds %q, want one line that names the cause", lines)
	}
}

// A program may be slow to answer, as a development server that builds its
// first page is. It is no spare either, and is named as long as it answers
// within the server's HealthTimeout, however long a hook would have waited.
// That timeout is long here, so that a loaded machine cannot make the answer
// miss it; TestServe_GivesWhatHoldsItsPortTwoSecondsToAnswer pins the
// server's own.
func TestServe_NamesAProgramThatIsSlowToAnswerOnTheNewPort(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: freePort(t), PID: os.Getpid()})
	serveOnPort(t, f.port, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(pastAHooksWait):
			http.NotFound(w, r)
		case <-r.Context().Done():
		}
	})
	o := f.options()
	o.Port = 0
	o.HealthTimeout = hangBound

	err := serveOnce(t, o)

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
}

// A server that finds its port taken is off the hooks' hot path, and gives
// what holds the port 2 s to say what it is. The program that holds it times
// the wait, from the request's arrival until the server gives up
// (deadlinetest).
func TestServe_GivesWhatHoldsItsPortTwoSecondsToAnswer(t *testing.T) {
	f := newServeFixture(t)
	held := make(chan time.Duration, 1)
	serveOnPort(t, f.port, func(_ http.ResponseWriter, r *http.Request) {
		arrived := time.Now()
		<-r.Context().Done()
		select {
		case held <- time.Since(arrived):
		default:
		}
	})
	o := f.options()
	o.HealthTimeout = 0

	err := serveOnce(t, o)

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
	select {
	case d := <-held:
		deadlinetest.AssertHeldFor(t, "the server's health check", d, 2*time.Second)
	case <-time.After(hangBound):
		t.Fatal("the program on the port saw no health check end")
	}
}

// serveOnPort serves handler on port of the loopback interface until the
// test ends.
func serveOnPort(t *testing.T, port int, handler http.HandlerFunc) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: hangBound}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

// Install leaves a server started with serve --port where it is, so nothing
// of Loadline's is on its way to the configured port: a spare that finds it
// taken says so.
func TestServe_ASpareSaysItsPortIsTakenWhileAServePortServerHoldsTheHistory(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: freePort(t), PID: os.Getpid(), PortGiven: true})
	listenSilently(t, f.port)
	o := f.options()
	o.Port = 0

	err := serveOnce(t, o)

	if want := fmt.Sprintf("port %d is in use by another program", f.port); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
}

// A server given a port with serve --port is no spare: whoever typed it is
// told that the port is taken, though the server on the configured port
// holds the history.
func TestServe_GivenAPortAnotherProgramHoldsSaysSoBesideTheConfiguredPortsServer(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{Port: f.port, PID: os.Getpid()})
	taken := freePort(t)
	listenSilently(t, taken)
	o := f.options()
	o.Port = taken

	err := serveOnce(t, o)

	if want := fmt.Sprintf("port %d is in use by another program", taken); !says(err, want) {
		t.Errorf("Serve: %v, want %q", err, want)
	}
}

// listenSilently listens on port of the loopback interface, answering
// nothing, until the test ends.
func listenSilently(t *testing.T, port int) {
	t.Helper()
	silent, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = silent.Close() })
}

// After the port changes in the config, every hook starts the server on the
// new port, while the one on the old port holds the history for as long as
// a session keeps it busy. The server that cannot start names it, and what
// ends it.
func TestServe_OnANewlyConfiguredPortWhileTheOldPortsServerRuns(t *testing.T) {
	f := newServeFixture(t)
	old := f.start()
	f.hook(f.defaultDir(), "s1", "SessionStart")
	clock := clocktest.New(t0)

	second := f.launch(onClock(clock), func(o *cli.ServeOptions) { o.Port = freePort(t) })
	clock.WaitForTimers(t, 2)
	clock.Advance(serverlock.ReleaseWithin)
	err := second.returned(t)

	held := fmt.Sprintf("the Loadline server on port %d (process %d) holds the data directory; stop it with loadline stop --port %d",
		f.port, os.Getpid(), f.port)
	if !says(err, held) {
		t.Errorf("the server on the new port: Serve: %v, want %q", err, held)
	}
	if !strings.Contains(f.logText(), `msg="loadline could not start" err="`+held+`"`) {
		t.Errorf("the log does not name the server that holds the data directory:\n%s", f.logText())
	}
	if old.exited() {
		t.Error("the old port's server exited")
	}
}

// A server that holds the history without saying which port it serves, as
// one from before servers recorded themselves does, is named as far as it
// can be, with what ends it.
func TestServe_SaysWhatEndsAHolderOfTheHistoryThatRecordedNothing(t *testing.T) {
	f := newServeFixture(t)
	holdHistory(t, f.paths.ServerLock, serverlock.Holder{})
	clock := clocktest.New(t0)

	second := f.launch(onClock(clock))
	clock.WaitForTimers(t, 2)
	clock.Advance(serverlock.ReleaseWithin)
	err := second.returned(t)

	held := "another Loadline server holds the data directory; if you changed port in the config, or started a server with serve --port, " +
		"stop that one with loadline stop --port <its port>"
	if !says(err, held) {
		t.Errorf("Serve: %v, want %q", err, held)
	}
}

// The server records whether it was given its port, as serve --port gives
// it, or took the configured one: install moves only a server of the
// configured port, which a port change leaves on the old one.
func TestServe_RecordsWhetherItWasGivenItsPort(t *testing.T) {
	for name, given := range map[string]bool{"the configured port": false, "a port given with --port": true} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			f.writeConfig(fmt.Sprintf(`{"port":%d,"claudePath":%q}`, f.port, filepath.Join(f.home, "no-claude")))
			port := 0
			if given {
				port = f.port
			}

			f.start(func(o *cli.ServeOptions) { o.Port = port })

			want := serverlock.Holder{Port: f.port, PID: os.Getpid(), PortGiven: given}
			if got, ok := serverlock.ReadHolder(f.paths.ServerLock); !ok || got != want {
				t.Errorf("the lock's record = %+v, %v; want %+v", got, ok, want)
			}
		})
	}
}

// A data directory on a file system that takes no lock, as some network
// shares do, served before servers took one there: the server still starts,
// and says in its log that servers are not kept from the history there.
func TestServe_RunsWithoutTheLockWhereTheFileSystemTakesNone(t *testing.T) {
	f := newServeFixture(t)

	r := f.start((*cli.ServeOptions).WithoutLocks)
	f.hook(f.defaultDir(), "s1", "SessionStart")
	r.stop(t)

	log := f.logText()
	warned := false
	for line := range strings.SplitSeq(log, "\n") {
		warned = warned || strings.Contains(line, "level=WARN") && strings.Contains(line, "takes no lock")
	}
	if !warned || !strings.Contains(log, `msg="history restored"`) {
		t.Errorf("the log does not warn of the missing lock, or the server kept no history:\n%s", log)
	}
}
