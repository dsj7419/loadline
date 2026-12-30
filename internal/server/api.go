package server

import (
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/tracker"
)

const appName = "loadline"

// feed is one of the ways news of sessions reaches the server.
type feed int

const (
	feedHook feed = iota
	feedStatus
	feedOTLP
	feedPoll
	feedCount
)

// feedLog is when each feed last delivered something the server accepted.
type feedLog struct {
	mu   sync.Mutex
	last [feedCount]time.Time
}

// note keeps the newest time: a poll that hangs is noted after quicker ones
// that began later.
func (l *feedLog) note(f feed, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if at.After(l.last[f]) {
		l.last[f] = at
	}
}

func (l *feedLog) times() [feedCount]time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// NotePoll records that a poll of the sessions which began at at succeeded.
func (s *Server) NotePoll(at time.Time) { s.feeds.note(feedPoll, at) }

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, struct {
		App     string `json:"app"`
		Version string `json:"version"`
		Demo    bool   `json:"demo,omitempty"`
	}{App: appName, Version: s.version, Demo: s.demo})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, s.state.Snapshot())
}

type diagResponse struct {
	App     string    `json:"app"`
	Version string    `json:"version"`
	Clients int       `json:"clients"`
	Feeds   diagFeeds `json:"feeds"`
}

// diagFeeds are the feeds' last receipt times, null for a feed not heard
// from.
type diagFeeds struct {
	Hook   tracker.Timestamp `json:"hook"`
	Status tracker.Timestamp `json:"status"`
	OTLP   tracker.Timestamp `json:"otlp"`
	Poll   tracker.Timestamp `json:"poll"`
}

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request) {
	last := s.feeds.times()
	s.writeJSON(w, r, http.StatusOK, diagResponse{
		App:     appName,
		Version: s.version,
		Clients: s.Clients(),
		Feeds: diagFeeds{
			Hook:   tracker.Timestamp(last[feedHook]),
			Status: tracker.Timestamp(last[feedStatus]),
			OTLP:   tracker.Timestamp(last[feedOTLP]),
			Poll:   tracker.Timestamp(last[feedPoll]),
		},
	})
}

// stopAnswer is the answer to a stop request. The server stops answering
// well before it exits, as it writes what it holds first, so it names the
// process to wait for.
type stopAnswer struct {
	Stopping bool `json:"stopping"`
	PID      int  `json:"pid"`
}

// handleStop asks the server to stop. A request repeated while it stops is
// answered alike, and changes nothing.
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.stop()
	s.writeJSON(w, r, http.StatusOK, stopAnswer{Stopping: true, PID: os.Getpid()})
}
