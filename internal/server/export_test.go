package server

import (
	"sync"
	"time"
)

// SetPingInterval sets how often an event stream sends its heartbeat
// comment. Call it before the server handles a request.
func SetPingInterval(s *Server, d time.Duration) { s.pingEvery = d }

// SetStreamWriteTimeout sets how long one write to an event stream may take.
// Call it before the server handles a request.
func SetStreamWriteTimeout(s *Server, d time.Duration) { s.streamWriteTimeout = d }

// ResetNoDeadlineWarning lets the next stream without write deadlines warn
// again. Call it only while no stream is being served.
func ResetNoDeadlineWarning() { noDeadlineWarning = sync.Once{} }

var feedNames = [feedCount]string{
	feedHook:   "hook",
	feedStatus: "status",
	feedOTLP:   "otlp",
	feedPoll:   "poll",
}

// Feeds returns when each feed last delivered something the server accepted,
// keyed hook, status, otlp and poll. A feed not heard from has the zero time.
func (s *Server) Feeds() map[string]time.Time {
	last := s.feeds.times()
	feeds := make(map[string]time.Time, len(last))
	for f, at := range last {
		feeds[feedNames[f]] = at
	}
	return feeds
}
