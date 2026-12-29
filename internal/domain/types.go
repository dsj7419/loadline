// Package domain holds Loadline's core types. It performs no I/O.
package domain

import (
	"fmt"
	"time"
)

// ConfigDir is the normalized absolute path of a Claude Code configuration
// directory. Loadline keys each account by it.
type ConfigDir string

// SessionID is a Claude Code session_id.
type SessionID string

// State is where a session stands, as the dashboard shows it.
type State uint8

const (
	// StateStarting is a session that is running but has not yet shown what
	// it is doing.
	StateStarting State = iota
	// StateWorking is a session running a turn, or a background session between
	// two steps of its work.
	StateWorking
	// StateNeedsYou is a session blocked on the user: a permission prompt, a
	// question or a dialog. WaitReason says which, where Claude Code does.
	StateNeedsYou
	// StateIdle is a session waiting for the next prompt.
	StateIdle
	// StateCompacting is a session compacting its context.
	StateCompacting
	// StateError is a session whose last turn failed.
	StateError
	// StateParked is a background session with no live process that can be
	// resumed.
	StateParked
	// StateEnded is a session that has finished, or disappeared without a
	// trace (Lost).
	StateEnded
)

var stateNames = [...]string{
	StateStarting:   "starting",
	StateWorking:    "working",
	StateNeedsYou:   "needs_you",
	StateIdle:       "idle",
	StateCompacting: "compacting",
	StateError:      "error",
	StateParked:     "parked",
	StateEnded:      "ended",
}

// String returns the state's text form, or State(n) for a value outside the
// defined states.
func (s State) String() string {
	if int(s) < len(stateNames) {
		return stateNames[s]
	}
	return fmt.Sprintf("State(%d)", s)
}

// MarshalText implements encoding.TextMarshaler. It refuses a value outside
// the defined states, which could not be read back.
func (s State) MarshalText() ([]byte, error) {
	if int(s) >= len(stateNames) {
		return nil, fmt.Errorf("unknown session state %d", s)
	}
	return []byte(stateNames[s]), nil
}

// UnmarshalText implements encoding.TextUnmarshaler. Unknown text is an
// error and leaves s unchanged.
func (s *State) UnmarshalText(text []byte) error {
	for state := State(0); int(state) < len(stateNames); state++ {
		if stateNames[state] == string(text) {
			*s = state
			return nil
		}
	}
	return fmt.Errorf("unknown session state %q", text)
}

// Kind says how a session runs.
type Kind uint8

const (
	// KindInteractive is a session in a terminal.
	KindInteractive Kind = iota
	// KindBackground is a background agent session.
	KindBackground
)

var kindNames = [...]string{
	KindInteractive: "interactive",
	KindBackground:  "background",
}

// String returns the kind's text form, or Kind(n) for a value outside the
// defined kinds.
func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return fmt.Sprintf("Kind(%d)", k)
}

// MarshalText implements encoding.TextMarshaler. It refuses a value outside
// the defined kinds, which could not be read back.
func (k Kind) MarshalText() ([]byte, error) {
	if int(k) >= len(kindNames) {
		return nil, fmt.Errorf("unknown session kind %d", k)
	}
	return []byte(kindNames[k]), nil
}

// UnmarshalText implements encoding.TextUnmarshaler. Unknown text is an
// error and leaves k unchanged.
func (k *Kind) UnmarshalText(text []byte) error {
	for kind := Kind(0); int(kind) < len(kindNames); kind++ {
		if kindNames[kind] == string(text) {
			*k = kind
			return nil
		}
	}
	return fmt.Errorf("unknown session kind %q", text)
}

// Window is one rate-limit window.
type Window struct {
	UsedPct  float64
	ResetsAt time.Time
}

// Clone returns a copy of w, so that changing either leaves the other as it
// was, or nil when w is nil.
func (w *Window) Clone() *Window {
	if w == nil {
		return nil
	}
	c := *w
	return &c
}

// Limits are an account's rate-limit windows as one status line reported
// them. A nil window was not reported.
type Limits struct {
	FiveHour, SevenDay *Window
	ObservedAt         time.Time
}

// Metrics are the figures a session's status line reports.
type Metrics struct {
	Model, ModelID, Effort   string
	ContextPct               float64
	ContextSize, ContextUsed int64
	CostUSD                  float64

	LinesAdded, LinesRemoved int64

	CacheHitRatio float64
}

// Session is everything Loadline knows about one Claude Code session.
type Session struct {
	ID         SessionID
	Dir        ConfigDir
	Kind       Kind
	PID        int
	Name       string
	ProjectDir string

	State, prev State
	// WaitReason says what a session in StateNeedsYou is waiting for.
	WaitReason string
	// WaitTool is the tool of the session's newest prompt, a permission
	// request or a question, and WaitSince when it came. Both are set only in
	// StateNeedsYou, and only while nothing speaks against that prompt being
	// the one the user is asked, so both are often unset there too. WaitTool
	// alone is empty when the prompt named no tool, or one too long to send.
	// The history keeps neither.
	//
	// WaitTarget is the short target of that prompt — what it is for, a file's
	// name, a program's name or a web host — set and cleared with WaitTool, and
	// empty when the prompt has none (a question, say). The history never keeps
	// it, nor does any store, spool, log, timeline or alert: it lives only here
	// and in the view, for as long as the prompt waits.
	//
	// WaitTool is Claude Code's text or an MCP server's; WaitTarget the hook
	// works out from the tool's input. Both can hold anything: they are data,
	// not to be printed as they are.
	WaitTool   string
	WaitTarget string
	WaitSince  time.Time
	// unclearUntil is the time before which a prompt names nothing, as another
	// may be the one the user is asked: a subagent asked then, or a session
	// that a store kept was last seen then.
	unclearUntil time.Time
	// startedUnnamed says that a process has begun or resumed the session that
	// no hook or poll has named yet, so PID is still that of the one before.
	startedUnnamed bool
	// EndReason is the SessionEnd reason, or "lost" for a session that
	// disappeared.
	EndReason string

	// StateAt is when State last changed.
	StateAt time.Time
	// observedAt is the newest main-session hook, poll or absence that was
	// applied, whether or not it changed anything. With StateAt it decides
	// whether an event is stale. Like prev it is unexported, so it is not
	// persisted: a restored session starts without it, and only its first
	// events are judged against StateAt alone.
	observedAt time.Time
	// StartedAt is when the session's process started, as far as Loadline
	// knows: the earliest of first sight and the poll's start time.
	StartedAt time.Time
	// LastSeenAt is the newest hook, poll or status line about the session.
	LastSeenAt time.Time
	// LastActivityAt is when the session last did something: its newest hook
	// or status line, or the poll that last changed its state. A poll that
	// only lists it, or misses it, does not count. A session known only from
	// polls was active when it was first seen. The history does not keep it.
	LastActivityAt time.Time
	// LastStatusAt is the newest status line.
	LastStatusAt time.Time
	// EndedAt is when the session ended; zero unless State is StateEnded.
	EndedAt time.Time

	// Lost marks a session that ended because it vanished from the poll
	// and its status line went quiet, rather than through SessionEnd.
	Lost bool
	// Exited marks a session whose process has gone and that does not go on by
	// itself. An ended session always has exited, a parked one or one in
	// StateError may have, and a session in any other state has not: a blocked
	// or working background session without a process gets another, and its PID
	// is 0. PID keeps the process an exited session last ran in, until it runs
	// again. The history does not keep Exited.
	Exited bool
	// exitPresumed marks an Exited that nothing has shown yet. The history
	// does not say whether the process of a failed background session lives
	// on, so after a restart it is taken to have gone until an event settles
	// that.
	exitPresumed bool
	// listedWithoutProcess marks a background session whose newest sign is a
	// poll that listed it without a process. The history does not keep it.
	listedWithoutProcess bool
	// Subagents is the number of subagents running.
	Subagents int
	// running and stopped are the IDs of the subagents counted as running,
	// and of those whose stop came before their start. SubagentIDs and
	// WithSubagentIDs carry them to and from a store.
	running, stopped agentIDs
	Metrics          Metrics
}

// Transition records a session entering a state. The reducer doesn't keep
// them; whoever applies events records one each time State changes.
type Transition struct {
	At     time.Time
	State  State
	Reason string
}
