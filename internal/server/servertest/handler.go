package servertest

import (
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/tracker"
)

// Unstarted returns an HTTP server on a free loopback port, not yet serving,
// and its port.
func Unstarted(t *testing.T) (*httptest.Server, int) {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	t.Cleanup(ts.Close)
	return ts, hermetictest.PortOf(t, ts.Listener.Addr())
}

// Sink is a live state that records the events applied, and shows nothing.
type Sink struct {
	mu     sync.Mutex
	events []domain.Event
}

// Apply records e.
func (s *Sink) Apply(e domain.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

// RecordAPI does nothing.
func (s *Sink) RecordAPI(domain.APIRequest) {}

// Snapshot returns the empty view.
func (s *Sink) Snapshot() tracker.View { return tracker.View{} }

// Subscribe returns a channel that no view comes from.
func (s *Sink) Subscribe() (<-chan tracker.View, func()) {
	return make(chan tracker.View), func() {}
}

// Applied returns the events applied so far.
func (s *Sink) Applied() []domain.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}
