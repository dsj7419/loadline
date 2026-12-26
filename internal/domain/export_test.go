package domain

import "time"

// ObservedAt exposes the unexported staleness reference to the external
// tests.
func ObservedAt(s Session) time.Time { return s.observedAt }

// UnclearUntil exposes the time up to which a prompt names nothing, and
// WithUnclearUntil sets it.
func UnclearUntil(s Session) time.Time { return s.unclearUntil }

func WithUnclearUntil(s Session, t time.Time) Session {
	s.unclearUntil = t
	return s
}

// StartedUnnamed reports whether the process that runs s has yet to be named.
func StartedUnnamed(s Session) bool { return s.startedUnnamed }

// Previous returns the state the session was in before its current one.
func (s Session) Previous() State { return s.prev }
