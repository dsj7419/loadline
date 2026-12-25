package domain

import "time"

// ObservedAt exposes the unexported staleness reference to the external
// tests.
func ObservedAt(s Session) time.Time { return s.observedAt }

// Previous returns the state the session was in before its current one.
func (s Session) Previous() State { return s.prev }
