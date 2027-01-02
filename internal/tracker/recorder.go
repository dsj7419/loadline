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
	// AccountChanged reports an account when it is first seen, each time who it
	// belongs to changes, or a window's values, the response behind them or since
	// when its limit is ahead, each time its spend limit is reported, and after
	// the clock was set back and its times moved to match. A probe that finds the
	// account as it was, or a status line that repeats what the last response
	// said, is not reported: LimitSampled carries when the windows were observed.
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
	// ProcessReported reports what a process of a session last said in its status
	// line, each time that changes, and after the clock was set back.
	ProcessReported(r ProcessReport)
	// ValueBaseSet reports the value base of the account in dir when a reading
	// changed it and the account's windows did not take that reading.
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

// ProcessReported implements Recorder.
func (NopRecorder) ProcessReported(ProcessReport) {}

// ValueBaseSet implements Recorder.
func (NopRecorder) ValueBaseSet(domain.ConfigDir, ValueBase) {}
