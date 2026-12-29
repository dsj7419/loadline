package serverctl_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/wire"
)

// The run is sealed, so that a test that loses its port or its server, as a
// mutant of the code under test can make it, reaches nothing of the user's. A
// copy of the test binary that stands in for a server's process waits until its
// test ends it.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Hold()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) { os.Exit(sealed.Finish(code)) }))
}

// hangBound is how long a wait in these tests lasts before the run is taken
// to have hung. It decides nothing: each wait ends as soon as what it waits
// for holds.
const hangBound = 30 * time.Second

var t0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// healthy is a server's health answer.
const healthy = `{"app":"loadline","version":"0.1.1"}`

// scripted is a server without a port, for a test whose time is synctest's.
type scripted struct {
	t      *testing.T
	answer func(*http.Request) (*http.Response, error)
	// asked holds each request, as its method and path.
	asked []string
}

// RoundTrip answers r, whose sender waits for it, so that no two overlap.
func (s *scripted) RoundTrip(r *http.Request) (*http.Response, error) {
	s.asked = append(s.asked, r.Method+" "+r.URL.Path)
	return s.answer(r)
}

func (s *scripted) client() serverclient.Client {
	s.t.Helper()
	return serverclient.Client{BaseURL: "http://127.0.0.1:1", HTTP: &http.Client{Transport: s}, HealthTimeout: time.Second}
}

func answerOK(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// fakeLoadline stands in for a running Loadline server of any version, on a
// loopback port of its own. It answers health with its version, and a stop
// request with its token as it is told.
type fakeLoadline struct {
	t       *testing.T
	version string
	token   []byte
	// process is the process a stop answer names. Nil means one started for
	// the fake, which it ends once it has answered.
	process *exetest.Process
	// refuse, when set, is the status every stop request gets, whatever its
	// token, as from a server that has no stop route.
	refuse int
	// answer, when set, is the body of the 200 a stop request with the token
	// gets, in place of the one that names process.
	answer string
	// lingers, when set, keeps the fake answering, and its process running,
	// once it has answered a stop request.
	lingers bool
	// keepsProcess, when set, stops the fake answering as it answers a stop
	// request, but leaves its process running.
	keepsProcess bool
	// successor, when set, is the version of a server that has the port the
	// moment the fake has answered a stop request, as one a status line
	// starts may: the fake answers health as that server from then on, while
	// its own process ends.
	successor string
	// diagnostics, when set, is the status every request for the server's
	// diagnostics gets, whatever its token.
	diagnostics int

	port     int
	listener net.Listener
	server   *http.Server
	stops    atomic.Int32
	shutdown sync.Once
}

// newFakeLoadline starts a fake on a free port, as edit sets it up.
func newFakeLoadline(t *testing.T, edit ...func(*fakeLoadline)) *fakeLoadline {
	t.Helper()
	f := &fakeLoadline{t: t, version: "0.1.1"}
	for _, e := range edit {
		e(f)
	}
	if f.process == nil {
		f.process = exetest.Start(t)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f.port = portOf(t, listener.Addr())
	f.serve(listener)
	return f
}

func (f *fakeLoadline) serve(listener net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		version := f.version
		if f.successor != "" && f.stopsAsked() > 0 {
			version = f.successor
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"app": "loadline", "version": version})
	})
	mux.HandleFunc("GET /api/diag", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case f.diagnostics != 0:
			http.Error(w, `{"error":"refused"}`, f.diagnostics)
		case !f.takes(r):
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"app": "loadline", "version": f.version})
		}
	})
	mux.HandleFunc("POST /api/stop", f.handleStop)
	f.listener = listener
	f.server = &http.Server{Handler: mux, ReadHeaderTimeout: hangBound}
	go func() { _ = f.server.Serve(listener) }()
	f.t.Cleanup(func() { f.stopAnswering(context.Background()) })
}

// takes reports whether r carries the fake's token.
func (f *fakeLoadline) takes(r *http.Request) bool {
	return len(f.token) > 0 && r.Header.Get("X-Loadline-Token") == string(f.token)
}

func (f *fakeLoadline) handleStop(w http.ResponseWriter, r *http.Request) {
	f.stops.Add(1)
	if f.refuse != 0 {
		http.Error(w, `{"error":"refused"}`, f.refuse)
		return
	}
	if !f.takes(r) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	if f.keepsProcess {
		// Before the answer is out, so that whoever has it finds the fake
		// silent, however busy the computer is.
		f.server.SetKeepAlivesEnabled(false)
		_ = f.listener.Close()
	}
	w.Header().Set("Content-Type", "application/json")
	answer := f.answer
	if answer == "" {
		answer = fmt.Sprintf(`{"stopping":true,"pid":%d}`, f.process.PID())
	}
	_, _ = fmt.Fprint(w, answer)
	switch {
	case f.lingers:
	case f.successor != "":
		go f.process.End()
	default:
		// Once the answer is out, as a real server shuts down: its listener
		// first, the process last.
		go func(ctx context.Context) {
			f.stopAnswering(ctx)
			if !f.keepsProcess {
				f.process.End()
			}
		}(context.WithoutCancel(r.Context()))
	}
}

// stopAnswering closes the fake's listener, waiting for the requests it is
// answering.
func (f *fakeLoadline) stopAnswering(ctx context.Context) {
	f.shutdown.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, hangBound)
		defer cancel()
		_ = f.server.Shutdown(ctx)
	})
}

// stopsAsked returns how many stop requests reached the fake.
func (f *fakeLoadline) stopsAsked() int { return int(f.stops.Load()) }

// client gives the fake far longer to answer than it takes: these tests are not
// about that bound.
func (f *fakeLoadline) client(token []byte) serverclient.Client {
	return serverclient.Client{BaseURL: wire.BaseURL(f.port), Token: token, HealthTimeout: hangBound}
}

// answers reports whether the fake answers health.
func (f *fakeLoadline) answers() bool { return f.client(nil).Healthy(f.t.Context()) }

// ours makes a fake that takes token, the installation's own.
func ours(token []byte) func(*fakeLoadline) { return func(f *fakeLoadline) { f.token = token } }

// earlier makes a fake of 0.1.0, which predates the stop route.
func earlier(status int) func(*fakeLoadline) {
	return func(f *fakeLoadline) { f.version, f.refuse = "0.1.0", status }
}

// tokenFor is a token of the form the server takes.
func tokenFor(b byte) []byte { return []byte(strings.Repeat(fmt.Sprintf("%02x", b), 32)) }

// freePort returns a loopback port that nothing listened on a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	return hermetictest.ClosedPort(t)
}

func portOf(t *testing.T, addr net.Addr) int {
	t.Helper()
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		t.Fatalf("listening on %v, want a TCP address", addr)
	}
	return tcp.Port
}

// waitFor waits until cond holds, and fails the test if it does not within
// hangBound.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(hangBound); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s", hangBound, what)
		}
	}
}

func receiveWithin[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(hangBound):
		t.Fatalf("nothing received within %v", hangBound)
		var zero T
		return zero
	}
}

// leaveLock makes the lock's file at path hold record, unless that is the zero
// Holder, and holds the lock until the test ends when held says so. Otherwise
// it leaves the file as a server that crashed does.
func leaveLock(t *testing.T, path string, record serverlock.Holder, held bool) {
	t.Helper()
	if !held {
		var contents []byte
		if record != (serverlock.Holder{}) {
			var err error
			if contents, err = json.Marshal(record); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	lock, err := serverlock.Acquire(t.Context(), path, 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if record == (serverlock.Holder{}) {
		return
	}
	if err := lock.Record(record); err != nil {
		t.Fatalf("Record: %v", err)
	}
}

// readLock returns what the lock's file at path holds.
func readLock(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}
