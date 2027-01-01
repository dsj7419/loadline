// Package servertest has a stand-in for a running Loadline server, for tests of
// what finds one, asks it and stops it; package daemontest runs a real one. It
// answers as the server's own handler does, or as a test tells it to, and its
// test compares the two. ServeOn puts another program on the server's port.
//
// A package whose tests use it calls exetest.Hold first thing in its TestMain:
// each stand-in has a process, which its answer to a stop request names.
package servertest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/wire"
)

// hangBound is how long a wait here lasts before the run is taken to have
// hung. It decides nothing: each wait ends as soon as what it waits for holds.
const hangBound = 30 * time.Second

// lateEnd is how long a stand-in with EndsLate keeps its process once it has
// stopped answering: well past what install does between a stop and its own
// end. Whoever waits for the process passes however long that is.
const lateEnd = 500 * time.Millisecond

// Server stands in for a running Loadline server of any version, on a loopback
// port. It answers health with its version, and a stop request with its token
// as it is told.
type Server struct {
	t *testing.T
	// Port is where it answers. Serve sets it.
	Port    int
	Version string
	Token   []byte
	// TokenFile, when set, is the file whose current contents are taken as the
	// token, read afresh for each request, as from a server that read the token
	// after it had waited for the history's lock.
	TokenFile string
	// Process is the process a stop answer names. New starts one when it is
	// nil. It ends once the stand-in has answered a stop request.
	Process *exetest.Process
	// Refuse, when set, is the status every stop request gets, whatever its
	// token, as from a server that has no stop route.
	Refuse int
	// Answer, when set, is the body of the 200 a stop request with the token
	// gets, in place of the one that names Process.
	Answer string
	// Lingers, when set, keeps the stand-in answering, and its process running,
	// once it has answered a stop request.
	Lingers bool
	// KeepsProcess, when set, stops the stand-in answering as it answers a stop
	// request, but leaves its process running.
	KeepsProcess bool
	// EndsLate, when set, keeps the process running for lateEnd once the
	// stand-in has stopped answering, as a server that still writes its history
	// does. So one that goes on without waiting for the process finds it
	// running.
	EndsLate bool
	// Successor, when set, is the version of a server that has the port the
	// moment the stand-in has answered a stop request, as one a status line
	// starts may: health is answered as by that server from then on, while the
	// stand-in's own process ends.
	Successor string
	// Demo has health answered as by a demo, and SuccessorDemo does so for the
	// successor.
	Demo, SuccessorDemo bool
	// Diagnostics, when set, is the status every request for the server's
	// diagnostics gets, whatever its token.
	Diagnostics int
	// Silently, when set, runs for each health request, which then gets no
	// answer before its caller gives up.
	Silently func()
	// OnStop, when set, runs when a stop request with the token comes in,
	// before it is answered.
	OnStop func()
	// LetGo, when set, lets go of the history that a test holds for the
	// stand-in. It runs before the process ends: a real server's lock on the
	// history goes with its process, so nobody finds the process gone and the
	// history still held.
	LetGo func()

	listener net.Listener
	server   *http.Server
	stops    atomic.Int32
	shutdown sync.Once
}

// New returns a stand-in for a server of version 0.1.1, as edit sets it up. It
// answers once Serve is called.
func New(t *testing.T, edit ...func(*Server)) *Server {
	t.Helper()
	s := &Server{t: t, Version: "0.1.1"}
	for _, e := range edit {
		e(s)
	}
	if s.Process == nil {
		s.Process = exetest.Start(t)
	}
	return s
}

// Start starts a stand-in on a free port, as edit sets it up.
func Start(t *testing.T, edit ...func(*Server)) *Server {
	t.Helper()
	s := New(t, edit...)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", wire.ListenAddress(0))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s.Serve(listener)
	return s
}

// ServeOn answers what comes in at port with handler until the test ends.
func ServeOn(t *testing.T, port int, handler http.HandlerFunc) {
	t.Helper()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: hangBound}
	listener := porttest.Listen(t, port)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

// Ours has a stand-in take token, the installation's own.
func Ours(token []byte) func(*Server) { return func(s *Server) { s.Token = token } }

// Earlier makes a stand-in for 0.1.0, which predates the stop route and answers
// a stop request with status.
func Earlier(status int) func(*Server) {
	return func(s *Server) { s.Version, s.Refuse = "0.1.0", status }
}

// Late has a stand-in's process outlast its answers.
func Late(s *Server) { s.EndsLate = true }

// Token is a token of the form that the server takes, another for each b.
func Token(b byte) []byte { return []byte(strings.Repeat(fmt.Sprintf("%02x", b), 32)) }

// Serve has s answer what comes in at listener, until it is stopped or the test
// ends. Any goroutine may call it.
func (s *Server) Serve(listener net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/diag", s.handleDiagnostics)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	s.Port = hermetictest.PortOf(s.t, listener.Addr())
	s.listener = listener
	s.server = &http.Server{Handler: mux, ReadHeaderTimeout: hangBound}
	go func() { _ = s.server.Serve(listener) }()
	s.t.Cleanup(func() { s.StopAnswering(context.Background()) })
}

// health is what a server says of itself to anyone.
type health struct {
	App     string `json:"app"`
	Version string `json:"version"`
	Demo    bool   `json:"demo,omitempty"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if s.Silently != nil {
		s.Silently()
		<-r.Context().Done()
		return
	}
	says := health{App: "loadline", Version: s.Version, Demo: s.Demo}
	if s.Successor != "" && s.StopsAsked() > 0 {
		says = health{App: "loadline", Version: s.Successor, Demo: s.SuccessorDemo}
	}
	answer(w, http.StatusOK, says)
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	switch {
	case s.Diagnostics != 0:
		refuse(w, s.Diagnostics, "refused")
	case !s.takes(r):
		refuse(w, http.StatusUnauthorized, "unauthorized")
	default:
		// Of a server that no event has reached.
		feeds := map[string]any{"hook": nil, "status": nil, "otlp": nil, "poll": nil}
		answer(w, http.StatusOK, map[string]any{"app": "loadline", "version": s.Version, "clients": 0, "feeds": feeds})
	}
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.stops.Add(1)
	if s.Refuse != 0 {
		refuse(w, s.Refuse, "refused")
		return
	}
	if !s.takes(r) {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if s.OnStop != nil {
		s.OnStop()
	}
	if s.KeepsProcess {
		// Before the answer is out, so that whoever has it finds the stand-in
		// silent, however busy the computer is.
		s.server.SetKeepAlivesEnabled(false)
		_ = s.listener.Close()
	}
	if s.Answer != "" {
		send(w, http.StatusOK, []byte(s.Answer))
	} else {
		answer(w, http.StatusOK, map[string]any{"stopping": true, "pid": s.Process.PID()})
	}
	if s.Lingers {
		return
	}
	if s.Successor != "" {
		go s.End()
		return
	}
	// Once the answer is out, as a real server shuts down: its listener
	// first, the process last.
	go func(ctx context.Context) {
		s.StopAnswering(ctx)
		if s.EndsLate {
			select {
			case <-time.After(lateEnd):
			case <-s.t.Context().Done():
			}
		}
		s.End()
	}(context.WithoutCancel(r.Context()))
}

// takes reports whether r carries the stand-in's token.
func (s *Server) takes(r *http.Request) bool {
	token := s.Token
	if s.TokenFile != "" {
		var err error
		if token, err = os.ReadFile(s.TokenFile); err != nil {
			return false
		}
	}
	return len(token) > 0 && bytes.Equal([]byte(r.Header.Get("X-Loadline-Token")), token)
}

// refuse answers with status and a reason, as the server does.
func refuse(w http.ResponseWriter, status int, reason string) {
	answer(w, status, map[string]string{"error": reason})
}

func answer(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(err.Error())
	}
	send(w, status, body)
}

func send(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// End ends the stand-in's process, unless it keeps that one.
func (s *Server) End() {
	if s.LetGo != nil {
		s.LetGo()
	}
	if !s.KeepsProcess {
		s.Process.End()
	}
}

// StopAnswering closes the stand-in's listener, waiting for the requests it is
// answering.
func (s *Server) StopAnswering(ctx context.Context) {
	s.shutdown.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, hangBound)
		defer cancel()
		_ = s.server.Shutdown(ctx)
	})
}

// StopsAsked returns how many stop requests reached the stand-in.
func (s *Server) StopsAsked() int { return int(s.stops.Load()) }

// Client asks the stand-in with token. It gives it far longer to answer than it
// takes, for tests that are not about that bound.
func (s *Server) Client(token []byte) serverclient.Client {
	return serverclient.Client{BaseURL: wire.BaseURL(s.Port), Token: token, HealthTimeout: hangBound}
}

// Answers reports whether the stand-in answers health.
func (s *Server) Answers() bool { return s.Client(nil).Healthy(s.t.Context()) }
