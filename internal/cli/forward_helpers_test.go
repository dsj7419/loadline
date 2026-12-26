package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
)

// The hook and tap start the server as "<executable> serve". In these tests
// the executable is the test binary, which must then exit at once instead
// of running the tests again, and a copy of it standing in for a running
// loadline waits until its test ends it. Otherwise every server a test
// starts must be gone, goroutines and all, by the end of the run.
//
// The tests work below a private temporary folder of their own. The
// system's may let other accounts in, as it does on some machines, and
// install, serve and doctor refuse a data directory below such a folder.
//
// The run is sealed: claude on PATH is a stand-in that fails the run, and
// the home directory, Claude Code's config dir and Loadline's files are in
// that folder, with a config naming a port nothing listens on. Every command
// takes that port where it would take the default one, as with a config that is
// missing or cannot be loaded. A test that loses its fake claude or its port, as
// a mutant of the code under test can make it, then reaches neither the user's
// claude nor the user's server.
//
// The tests of loadline start do run a claude, a stand-in that reports what it
// was given. They run start itself in a process of its own, which claude takes
// the place of on Unix.
func TestMain(m *testing.M) {
	if fakeclaude.Invoked() {
		fakeclaude.Main()
	}
	playMCPClaude()
	hermetictest.StandIn()
	playStartPart()
	exetest.Hold()
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(0)
	}
	root, err := privateTempRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	unsealedEnv = os.Environ()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}
	restore := cli.TrustFoldersFrom(root)
	unsealConfig := cli.SealConfig(sealed.Defaults())
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		code = sealed.Finish(code)
		unsealConfig()
		restore()
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}

// unsealedEnv is the test binary's environment as it was before TestMain
// sealed it, with the user's own home, where the go command has its caches.
var unsealedEnv []string

// privateTempRoot creates a temporary folder that admits only the user,
// SYSTEM and Administrators, and makes it the one every later temporary
// folder of the run is created in. It returns the folder's real path: the system's
// can be behind a link or have a short name, the commands name some folders by
// their real path, and TrustFoldersFrom goes by how a path is written.
func privateTempRoot() (string, error) {
	root, err := os.MkdirTemp("", "loadline-cli-")
	if err != nil {
		return "", err
	}
	if root, err = fsperm.FinalPath(root); err != nil {
		return "", err
	}
	if err := fsperm.Private(root); err != nil {
		return "", err
	}
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		if err := os.Setenv(name, root); err != nil {
			return "", err
		}
	}
	return root, nil
}

// canary is planted in every content field of the test payloads. It must
// never leave the process.
const canary = "CANARY-c0ffee"

var t0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// postWindow replaces the tap's 100 ms and the hook's 300 ms bound on their
// post in tests that count what reaches the server but are not about that
// bound: a loaded machine, or a command such as PowerShell starting, must
// not make the post miss its window.
const postWindow = 30 * time.Second

// probeWindow replaces the hook's 150 ms bound on its check that a server
// answers, in tests that need the check to find a running server but are
// not about that bound.
const probeWindow = 30 * time.Second

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// spawner records the processes the command under test starts.
type spawner struct {
	// delay, when set, is how long each start takes, as starting a process
	// can on a loaded machine.
	delay time.Duration

	mu    sync.Mutex
	calls []string
}

func (s *spawner) spawn(exe string, args ...string) error {
	time.Sleep(s.delay)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, strings.Join(append([]string{exe}, args...), " "))
	return nil
}

func (s *spawner) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

const testExe = "loadline-under-test"

// fixture is one hook or tap invocation's world: its Loadline directories,
// configuration, environment, clock and spawns.
type fixture struct {
	t      *testing.T
	paths  config.Paths
	cfg    config.Config
	clock  *fakeClock
	spawns *spawner
	home   string
	vars   map[string]string
	// healthTimeout is the Env's bound on the hook's check that a server
	// answers; zero leaves the hook's own.
	healthTimeout time.Duration
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	f := &fixture{
		t: t,
		paths: config.Paths{
			DataDir:    filepath.Join(dir, "data"),
			ConfigFile: filepath.Join(dir, "config", "config.json"),
			TokenFile:  filepath.Join(dir, "data", "token"),
			SpoolDir:   filepath.Join(dir, "data", "spool"),
			DBFile:     filepath.Join(dir, "data", "loadline.db"),
		},
		cfg:    config.Defaults(),
		clock:  &fakeClock{now: t0},
		spawns: &spawner{},
		home:   home,
		vars: map[string]string{
			"CLAUDE_PID":        "4242",
			"CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude-b"),
		},
	}
	// Until the test serves one, a port nothing listens on: the defaults'
	// is where the user's own server may be listening.
	f.serverDown()
	return f
}

func (f *fixture) env() cli.Env {
	return cli.Env{
		Getenv:        func(name string) string { return f.vars[name] },
		Home:          f.home,
		Now:           f.clock.Now,
		Exe:           testExe,
		Spawn:         f.spawns.spawn,
		HealthTimeout: f.healthTimeout,
	}
}

// wantConfigDir is the config dir every envelope of the fixture names.
func (f *fixture) wantConfigDir() string {
	return string(config.ResolveConfigDir(f.vars["CLAUDE_CONFIG_DIR"], f.home))
}

func (f *fixture) token() []byte {
	f.t.Helper()
	token, err := token.Ensure(f.paths.TokenFile)
	if err != nil {
		f.t.Fatalf("Ensure: %v", err)
	}
	return token
}

// serverDown points the fixture at a loopback port nothing listens on.
func (f *fixture) serverDown() {
	f.t.Helper()
	l, err := (&net.ListenConfig{}).Listen(f.t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatalf("listen: %v", err)
	}
	f.cfg.Port = portOf(f.t, l.Addr())
	if err := l.Close(); err != nil {
		f.t.Fatalf("close listener: %v", err)
	}
}

func portOf(tb testing.TB, addr net.Addr) int {
	tb.Helper()
	_, portText, err := net.SplitHostPort(addr.String())
	if err != nil {
		tb.Fatalf("split address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		tb.Fatalf("parse port: %v", err)
	}
	return port
}

// spooled returns the envelopes in the fixture's spool, leaving them there.
func (f *fixture) spooled() []protocol.Envelope {
	f.t.Helper()
	entries, err := os.ReadDir(f.paths.SpoolDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatalf("read spool: %v", err)
	}
	var envelopes []protocol.Envelope
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(f.paths.SpoolDir, entry.Name()))
		if err != nil {
			f.t.Fatalf("read spool file: %v", err)
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			f.t.Fatalf("decode spool file %s: %v", entry.Name(), err)
		}
		envelopes = append(envelopes, env)
	}
	return envelopes
}

// arrival is one request of any kind, a health check or a post, as it
// reached a test server.
type arrival struct {
	path string
	// afterEcho is what the server's echoComplete reported as the request
	// arrived.
	afterEcho bool
	// at is when the request reached the server's handler.
	at time.Time
	// gaveUp is when the server, holding the request, saw its client give
	// up on it. It stays zero for a request the server answered, or let go
	// at the end of the test.
	gaveUp time.Time
	// done is closed once the server has finished with the request.
	done chan struct{}
}

// post is one ingest request a test server received.
type post struct {
	path     string
	raw      []byte
	envelope protocol.Envelope
	// answered says that a held request was answered at the end of its
	// hold, its client still waiting for the answer.
	answered bool
}

// ingestServer is the real server on a free loopback port, fed into a
// recording sink, that also keeps the raw ingest requests it receives. It
// can hold or refuse those requests instead of serving them.
type ingestServer struct {
	sink *recordingSink
	// answer, when set, is the status every ingest request gets.
	answer int
	// hold, when set, is how long each ingest request waits before it is
	// answered, with a 200 and no body.
	hold time.Duration
	// slowHealth, when set, is how long every other request, such as the
	// health check, waits before it is answered.
	slowHealth time.Duration
	// echoComplete, when set, reports whether the tap's echo is complete;
	// each request notes what it reports as the request arrives.
	echoComplete func() bool
	// noKeepAlive, when set, closes each connection after its answer, so
	// that no client connection lingers.
	noKeepAlive bool

	mu       sync.Mutex
	arrivals []arrival
	posts    []post
}

// serve starts an ingest server for the fixture, configured by opts, and
// points the fixture at it.
func (f *fixture) serve(opts ...func(*ingestServer)) *ingestServer {
	f.t.Helper()
	s := &ingestServer{sink: &recordingSink{}}
	for _, opt := range opts {
		opt(s)
	}
	ts := httptest.NewUnstartedServer(nil)
	f.t.Cleanup(ts.Close)
	port := portOf(f.t, ts.Listener.Addr())
	loadline := server.New(server.Deps{State: s.sink, Token: f.token(), Port: port}).Handler()
	release := make(chan struct{})
	// wait holds r, the arrival at index a, for d, and reports false when
	// its client or the test gave up first.
	wait := func(r *http.Request, a int, d time.Duration) bool {
		select {
		case <-time.After(d):
			return true
		case <-r.Context().Done():
			s.gaveUp(a)
		case <-release:
		}
		return false
	}
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := s.arrive(r.URL.Path)
		defer s.finish(a)
		if !strings.HasPrefix(r.URL.Path, "/ingest/") {
			if s.slowHealth == 0 || wait(r, a, s.slowHealth) {
				loadline.ServeHTTP(w, r)
			}
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		i := s.record(r.URL.Path, raw)
		switch {
		case s.hold > 0:
			if wait(r, a, s.hold) {
				s.answered(i)
			}
		case s.answer != 0:
			w.WriteHeader(s.answer)
		default:
			r.Body = io.NopCloser(bytes.NewReader(raw))
			loadline.ServeHTTP(w, r)
		}
	})
	ts.Config.SetKeepAlivesEnabled(!s.noKeepAlive)
	ts.Start()
	// Runs before the server's Close, which waits for held requests.
	f.t.Cleanup(func() { close(release) })
	f.cfg.Port = port
	return s
}

// arrive notes a request as it arrives, with whether the tap's echo was
// complete by then, and returns its index among the arrivals.
func (s *ingestServer) arrive(path string) int {
	at := time.Now()
	afterEcho := s.echoComplete != nil && s.echoComplete()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arrivals = append(s.arrivals, arrival{path: path, afterEcho: afterEcho, at: at, done: make(chan struct{})})
	return len(s.arrivals) - 1
}

// gaveUp notes that the client of the held arrival at index i gave up on
// it.
func (s *ingestServer) gaveUp(i int) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arrivals[i].gaveUp = now
}

// finish notes that the server has finished with the arrival at index i.
func (s *ingestServer) finish(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.arrivals[i].done)
}

// heldFor returns how long the server held each request to path whose
// client gave up on it, from its arrival until the server saw the client
// go. It first waits until the server has finished with every request to
// path so far, since a client that gave up can return before the server
// notices.
func (s *ingestServer) heldFor(path string) []time.Duration {
	for _, a := range s.arrived() {
		if a.path == path {
			<-a.done
		}
	}
	var held []time.Duration
	for _, a := range s.arrived() {
		if a.path == path && !a.gaveUp.IsZero() {
			held = append(held, a.gaveUp.Sub(a.at))
		}
	}
	return held
}

// arrived returns every request that has reached the server so far.
func (s *ingestServer) arrived() []arrival {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]arrival(nil), s.arrivals...)
}

// record keeps an ingest request and returns its index among the posts.
func (s *ingestServer) record(path string, raw []byte) int {
	var env protocol.Envelope
	_ = json.Unmarshal(raw, &env) // a body that is no envelope is kept raw
	s.mu.Lock()
	defer s.mu.Unlock()
	s.posts = append(s.posts, post{path: path, raw: raw, envelope: env})
	return len(s.posts) - 1
}

// answered notes that the held post at index i is being answered.
func (s *ingestServer) answered(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.posts[i].answered = true
}

func (s *ingestServer) received() []post {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]post(nil), s.posts...)
}

// recordingSink is the live state behind the test server.
type recordingSink struct {
	mu     sync.Mutex
	events []domain.Event
}

func (s *recordingSink) Apply(e domain.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *recordingSink) RecordAPI(domain.APIRequest) {}

func (s *recordingSink) Snapshot() tracker.View { return tracker.View{} }

func (s *recordingSink) Subscribe() (<-chan tracker.View, func()) {
	return make(chan tracker.View), func() {}
}

func (s *recordingSink) applied() []domain.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.Event(nil), s.events...)
}

// payloadFields decodes an envelope's payload into its top-level fields.
func payloadFields(t *testing.T, env protocol.Envelope) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(env.Payload, &fields); err != nil {
		t.Fatalf("decode payload %s: %v", env.Payload, err)
	}
	return fields
}

// assertEnvelope checks what every envelope the fixture sends must carry.
func (f *fixture) assertEnvelope(t *testing.T, env protocol.Envelope, kind protocol.Kind) {
	t.Helper()
	if err := env.Validate(); err != nil {
		t.Errorf("envelope is invalid: %v", err)
	}
	if env.Kind != kind || env.V != protocol.SchemaVersion {
		t.Errorf("envelope kind %q version %d, want %q version %d", env.Kind, env.V, kind, protocol.SchemaVersion)
	}
	if !env.At.Equal(f.clock.Now()) {
		t.Errorf("envelope time = %v, want the clock's %v", env.At, f.clock.Now())
	}
	if env.ConfigDir != f.wantConfigDir() {
		t.Errorf("envelope config dir = %q, want %q", env.ConfigDir, f.wantConfigDir())
	}
	if env.PID != 4242 {
		t.Errorf("envelope pid = %d, want CLAUDE_PID 4242", env.PID)
	}
}

// assertNoContent fails when raw carries anything planted as content.
func assertNoContent(t *testing.T, raw []byte) {
	t.Helper()
	if bytes.Contains(raw, []byte(canary)) {
		t.Errorf("forwarded body carries content: %.300s", raw)
	}
}

func marshal(tb testing.TB, v any) string {
	tb.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		tb.Fatalf("marshal: %v", err)
	}
	return string(b)
}
