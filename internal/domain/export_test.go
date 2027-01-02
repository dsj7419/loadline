package domain

import "time"

// ObservedAt exposes the unexported staleness reference to the external
// tests.
func ObservedAt(s Session) time.Time { return s.observedAt }

// UnclearUntil exposes the time up to which a prompt names nothing.
func UnclearUntil(s Session) time.Time { return s.unclearUntil }

// StartedUnnamed reports whether the process that runs s has yet to be named.
func StartedUnnamed(s Session) bool { return s.startedUnnamed }

// Previous returns the state the session was in before its current one.
func (s Session) Previous() State { return s.prev }

// ClaimedAt exposes the newest sign that the process of s is the one that counts.
func ClaimedAt(s Session) time.Time { return s.claimedAt }

// KnowingBeside returns s with the other process that of knows.
func (s Session) KnowingBeside(of Session) Session {
	s.other = of.other
	return s
}

// Beside returns the newest entry of the other process that s knows, and when what
// that one waits on began, zero while it waits for nothing.
func (s Session) Beside() (Poll, time.Time) { return s.other.Poll, s.other.askedAt }
