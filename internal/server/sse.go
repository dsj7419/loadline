package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/dsj7419/loadline/internal/tracker"
)

// errSubscriptionClosed ends a stream whose subscription the state closed.
var errSubscriptionClosed = errors.New("the subscription closed")

// handleEvents streams the view as server-sent events: what the server is
// first, then the whole view on connect and each time the state publishes one,
// with a comment in between often enough to keep the connection open.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	views, unsubscribe := s.state.Subscribe()
	defer unsubscribe()

	s.clients.Add(1)
	defer s.clients.Add(-1)
	s.log.Debug("event stream opened", "clients", s.Clients())

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	// Tells a proxy not to buffer the stream.
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	stream := eventStream{w: w, rc: http.NewResponseController(w), timeout: s.streamWriteTimeout}
	ended := s.stream(r.Context(), stream, views)
	s.log.Debug("event stream closed", "reason", ended)
}

// serverEvent is what each stream begins with. A page left open while the
// server was replaced learns from it that it is from another version, or that
// a demo and the real server changed places. It needs it before the first view,
// which it may not be able to read, or must not show.
type serverEvent struct {
	Version string `json:"version"`
	Demo    bool   `json:"demo,omitempty"`
}

// stream writes the events of one client until something ends the stream, and
// returns what did.
func (s *Server) stream(ctx context.Context, stream eventStream, views <-chan tracker.View) error {
	server, err := json.Marshal(serverEvent{Version: s.version, Demo: s.demo})
	if err != nil {
		return fmt.Errorf("encode what the server is: %w", err)
	}
	if err := stream.sendEvent("server", server); err != nil {
		return err
	}

	ping := time.NewTicker(s.pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the request ended: %w", context.Cause(ctx))
		case view, ok := <-views:
			if !ok {
				return errSubscriptionClosed
			}
			data, err := json.Marshal(view)
			if err != nil {
				// Skipped: the next view may encode.
				s.log.Error("encode view", "err", err)
				continue
			}
			if err := stream.sendEvent("view", data); err != nil {
				return err
			}
		case <-ping.C:
			if err := stream.send(": ping\n\n"); err != nil {
				return err
			}
		}
	}
}

// eventStream writes to one client's event stream.
type eventStream struct {
	w       io.Writer
	rc      *http.ResponseController
	timeout time.Duration
}

// sendEvent writes an encoded value as one event. encoding/json escapes
// newlines inside strings, so the value fits on a single data line.
func (es eventStream) sendEvent(name string, data []byte) error {
	return es.send("event: " + name + "\ndata: " + string(data) + "\n\n")
}

// send writes text and flushes it to the client, within a deadline set
// afresh for each write: a client that stops reading fills the socket's
// buffers and then blocks the write, which no context can interrupt.
func (es eventStream) send(text string) error {
	// A socket deadline is wall-clock time, whatever clock the state reads.
	if err := es.rc.SetWriteDeadline(time.Now().Add(es.timeout)); err != nil {
		return fmt.Errorf("set the stream's write deadline: %w", err)
	}
	if _, err := io.WriteString(es.w, text); err != nil {
		return fmt.Errorf("write to the stream: %w", err)
	}
	if err := es.rc.Flush(); err != nil {
		return fmt.Errorf("flush the stream: %w", err)
	}
	return nil
}
