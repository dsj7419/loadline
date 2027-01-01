// Package daemontest runs a real Loadline server for a test, on files, a port
// and a clock of the test's own; the stand-in for a server is package
// servertest's.
package daemontest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// hangBound is how long a wait here lasts before the run is taken to have
// hung. It decides nothing: each wait ends as soon as what it waits for
// holds, and a loaded machine with the race detector on can take seconds to
// open the history and restore it.
const hangBound = 30 * time.Second

// T0 is when a machine's clock starts.
var T0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// Machine is one server's world: its platform, its Loadline directories and
// config, the user's home, a stand-in for claude, a free port and a manual
// clock. A test may replace any of them before it starts a server.
type Machine struct {
	Platform config.Platform
	Home     string
	Paths    config.Paths
	Port     int
	Claude   *Claude
	Clock    *clocktest.Clock
	HTTP     *http.Client

	t       *testing.T
	version string
}

// New returns a machine for servers of version on platform. Claude Code has
// run on it, so its default config dir is there.
func New(t *testing.T, platform config.Platform, version string) *Machine {
	t.Helper()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	m := &Machine{
		Platform: platform,
		Home:     filepath.Join(dir, "home"),
		Paths: config.Paths{
			DataDir:    data,
			ConfigFile: filepath.Join(dir, "config.json"),
			TokenFile:  filepath.Join(data, "token"),
			SpoolDir:   filepath.Join(data, "spool"),
			DBFile:     filepath.Join(data, "loadline.db"),
			ServerLock: filepath.Join(data, "server.lock"),
			// Where config.DefaultPaths puts it, in the data directory.
			BrowserProfileDir: filepath.Join(data, "browser"),
		},
		Port:    porttest.Free(t),
		Claude:  &Claude{},
		Clock:   clocktest.New(T0),
		HTTP:    &http.Client{Transport: &http.Transport{Proxy: nil}},
		t:       t,
		version: version,
	}
	t.Cleanup(m.HTTP.CloseIdleConnections)
	// Serve takes its port from the options and runs the stand-in for claude;
	// the config names them too, so that a server that loses either still serves
	// on the machine's port and runs no real claude.
	m.WriteConfig(`{}`)
	m.MakeDirs(m.DefaultDir())
	return m
}

// MakeDirs creates config dirs, as claude leaves them once it has run there.
func (m *Machine) MakeDirs(dirs ...domain.ConfigDir) {
	m.t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(string(dir), 0o700); err != nil {
			m.t.Fatalf("create %s: %v", dir, err)
		}
	}
}

// WriteConfig writes the machine's config, which names the machine's port
// and the stand-in claude unless contents names its own.
func (m *Machine) WriteConfig(contents string) {
	m.t.Helper()
	hermetictest.WriteConfig(m.t, m.Paths.ConfigFile, contents, m.Port)
}

// DefaultDir is the config dir Claude Code uses with no CLAUDE_CONFIG_DIR.
func (m *Machine) DefaultDir() domain.ConfigDir { return config.ResolveConfigDir("", m.Home) }

// Dir is another account's config dir under the home directory.
func (m *Machine) Dir(name string) domain.ConfigDir {
	return config.ResolveConfigDir(filepath.Join(m.Home, name), m.Home)
}

// Options are those Start runs Serve with.
func (m *Machine) Options() cli.ServeOptions {
	return cli.ServeOptions{
		Paths:    m.Paths,
		Version:  m.version,
		Home:     m.Home,
		Platform: m.Platform,
		Port:     m.Port,
		NoOpen:   true,
		Open: func(string, browser.Browser) error {
			m.t.Error("the server opened the dashboard, want --no-open to keep it from opening any")
			return nil
		},
		Runner: m.Claude,
		Clock:  m.Clock.Now,
		Ticker: m.Clock,
		// Short, as most tests that find the port taken find it silent, and
		// wait this out.
		HealthTimeout: 150 * time.Millisecond,
	}
}

// Running is a Serve call in progress.
type Running struct {
	// Cancel ends the server's context.
	Cancel context.CancelFunc
	// Listening is closed once Serve listens, on Addr as it says.
	Listening chan struct{}
	Addr      string
	// Done is closed once Serve has returned.
	Done chan struct{}
	err  error
}

// Start runs Serve with the machine's options, as edit changes them, and
// waits until it listens. The test's end stops it and waits for it.
func (m *Machine) Start(edit ...func(*cli.ServeOptions)) *Running {
	m.t.Helper()
	r := m.Launch(edit...)
	r.AwaitReady(m.t)
	return r
}

// Launch runs Serve as Start does, and returns at once.
func (m *Machine) Launch(edit ...func(*cli.ServeOptions)) *Running {
	m.t.Helper()
	o := m.Options()
	for _, e := range edit {
		e(&o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Running{Cancel: cancel, Listening: make(chan struct{}), Done: make(chan struct{})}
	o.Ready = func(addr string) {
		r.Addr = addr
		close(r.Listening)
	}
	go func() {
		r.err = cli.Serve(ctx, o)
		close(r.Done)
	}()
	m.t.Cleanup(func() {
		cancel()
		_ = r.Returned(m.t) // the test has judged it, where it is to be an error
	})
	return r
}

// AwaitReady waits until Serve listens.
func (r *Running) AwaitReady(t *testing.T) {
	t.Helper()
	select {
	case <-r.Listening:
	case <-r.Done:
		t.Fatalf("Serve returned before it listened: %v", r.err)
	case <-time.After(hangBound):
		t.Fatalf("Serve did not listen within %v", hangBound)
	}
}

// Stop ends the server's context, and checks that Serve returns no error.
func (r *Running) Stop(t *testing.T) {
	t.Helper()
	r.Cancel()
	if err := r.Returned(t); err != nil {
		t.Errorf("Serve: %v, want nil", err)
	}
}

// Returned waits for Serve to return, and returns what it returned.
func (r *Running) Returned(t *testing.T) error {
	t.Helper()
	select {
	case <-r.Done:
	case <-time.After(hangBound):
		t.Fatalf("Serve did not return within %v", hangBound)
	}
	return r.err
}

// Token returns the token of the machine's Loadline, which it makes if there
// is none.
func (m *Machine) Token() []byte {
	m.t.Helper()
	token, err := token.Ensure(m.Paths.TokenFile)
	if err != nil {
		m.t.Fatalf("Ensure: %v", err)
	}
	return token
}

// Client asks the machine's server, with its token.
func (m *Machine) Client() serverclient.Client {
	m.t.Helper()
	return serverclient.Client{BaseURL: wire.BaseURL(m.Port), Token: m.Token(), HTTP: m.HTTP}
}

// Snapshot returns what the server shows.
func (m *Machine) Snapshot() tracker.View {
	m.t.Helper()
	body, err := m.Client().Get(m.t.Context(), "/api/snapshot", 32<<20)
	if err != nil {
		m.t.Fatalf("snapshot: %v", err)
	}
	var v tracker.View
	if err := json.Unmarshal(body, &v); err != nil {
		m.t.Fatalf("decode snapshot: %v", err)
	}
	return v
}

// SessionByID returns the session id that v shows, if it does.
func SessionByID(v tracker.View, id domain.SessionID) (tracker.SessionView, bool) {
	for _, s := range v.Sessions {
		if s.ID == id {
			return s, true
		}
	}
	return tracker.SessionView{}, false
}

// AccountByDir returns the account of dir that v shows, if it does.
func AccountByDir(v tracker.View, dir domain.ConfigDir) (tracker.AccountView, bool) {
	for _, a := range v.Accounts {
		if a.Dir == dir {
			return a, true
		}
	}
	return tracker.AccountView{}, false
}

// Envelope wraps payload, which Claude Code gave a hook or the status line
// at the time at in a session of dir's account.
func (m *Machine) Envelope(kind protocol.Kind, dir domain.ConfigDir, at time.Time, payload string) protocol.Envelope {
	m.t.Helper()
	id, err := protocol.NewEventID()
	if err != nil {
		m.t.Fatalf("NewEventID: %v", err)
	}
	return protocol.Envelope{
		V: protocol.SchemaVersion, ID: id, Kind: kind, At: at, ConfigDir: string(dir), PID: 4242,
		Payload: json.RawMessage(payload),
	}
}

// Send posts env to the server's path.
func (m *Machine) Send(path string, env protocol.Envelope) {
	m.t.Helper()
	if err := m.Client().Send(m.t.Context(), path, env); err != nil {
		m.t.Fatalf("send %s: %v", path, err)
	}
}

// Hook sends the event of a session of dir's account.
func (m *Machine) Hook(dir domain.ConfigDir, session, event string) {
	m.t.Helper()
	payload := fmt.Sprintf(`{"session_id":%q,"hook_event_name":%q}`, session, event)
	m.Send(wire.HookPath, m.Envelope(protocol.KindHook, dir, m.Clock.Now(), payload))
}

// LogText returns what the server's log holds.
func (m *Machine) LogText() string {
	m.t.Helper()
	return string(filetest.Read(m.t, filepath.Join(m.Paths.DataDir, "loadline.log")))
}

// WaitArmed waits until some code under test has just armed a timer for d:
// one that has all of d still to run. The server's timers share the clock,
// so one armed earlier for longer, such as the 10 s drain, comes to have d
// left; that one is not it.
func (m *Machine) WaitArmed(d time.Duration) {
	m.t.Helper()
	WaitFor(m.t, fmt.Sprintf("a %v timer", d), func() bool { return slices.Contains(m.Clock.JustArmed(), d) })
}

// WaitFor polls cond until it holds.
func WaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(hangBound)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
