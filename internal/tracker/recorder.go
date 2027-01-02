package tracker

import "github.com/dsj7419/loadline/internal/domain"

// Recorder receives each change the tracker makes, so that it can be kept
// across restarts. The tracker calls it with its lock held, in the order the
// changes happen, so an implementation must return at once: it must not
// block, and must not call back into the Tracker. One that persists should
// queue the work for another goroutine and drop what it cannot keep up with.
//
// Values passed in are the recorder's to keep. The tracker never changes a
// rate-limit window after it has handed one out.
type Recorder interface {
	// SessionChanged reports a session as it stands after an event changed
	// it, including when the event first made it known, and after the clock
	// was set back and its times moved to match.
	SessionChanged(domain.Session)
	// AccountChanged reports an account when it is first seen, each time
	// who it belongs to or a window's values change or its spend limit is
	// reported, and after the clock was set back and its times moved to match.
	// A probe that finds the account as it was, or a status line that reports
	// the same windows again, is not reported: LimitSampled carries how fresh
	// the windows are.
	// counted is the account's value base when it changed with the account,
	// or nil when it did not. The two are to be kept together or not at all:
	// a base beside a window that has started over since would be measured
	// against readings it has nothing to do with.
	AccountChanged(a domain.Account, counted *ValueBase)
	// LimitSampled reports the rate-limit windows that gained a sample, as of
	// the limits' ObservedAt. A window that gained none is nil.
	LimitSampled(domain.ConfigDir, domain.Limits)
	// UsageRecorded reports a model call billed to the account in dir. counted
	// is the account's value base with the call's cost in it, or nil when the
	// call does not count toward it. The two are to be kept together or not at
	// all, as a call in one alone would be counted twice or never.
	UsageRecorded(dir domain.ConfigDir, r domain.APIRequest, counted *ValueBase)
	// ValueBaseSet reports the value base of the account in dir when a newer
	// reading changed it and left the account's windows as they were.
	ValueBaseSet(dir domain.ConfigDir, base ValueBase)
}

// NopRecorder is a Recorder that keeps nothing.
type NopRecorder struct{}

// SessionChanged implements Recorder.
func (NopRecorder) SessionChanged(domain.Session) {}

// AccountChanged implements Recorder.
func (NopRecorder) AccountChanged(domain.Account, *ValueBase) {}

// LimitSampled implements Recorder.
func (NopRecorder) LimitSampled(domain.ConfigDir, domain.Limits) {}

// UsageRecorded implements Recorder.
func (NopRecorder) UsageRecorded(domain.ConfigDir, domain.APIRequest, *ValueBase) {}

// ValueBaseSet implements Recorder.
func (NopRecorder) ValueBaseSet(domain.ConfigDir, ValueBase) {}
