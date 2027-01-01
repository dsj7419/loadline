package domain

import (
	"slices"
	"time"
)

// maxTrackedSubagents is how many subagents a session holds of each kind:
// those running, and those stopped.
const maxTrackedSubagents = 32

// SeenSubagent is a subagent by its agent ID, with the time of its newest hook:
// the start of one that runs, and the stop of one that stopped. The time is zero
// when it isn't known.
type SeenSubagent struct {
	ID string
	At time.Time
}

// SubagentIDs are the subagents a session tells apart, those seen first in
// front: those it counts as running, those that stopped, and those that ran when
// its process ended and that its next one may run.
type SubagentIDs struct {
	Running, Stopped, Carried []SeenSubagent
}

// SubagentIDs returns the subagents the session tells apart, for a store to
// keep with it.
func (s Session) SubagentIDs() SubagentIDs {
	return SubagentIDs{Running: s.running.list(), Stopped: s.stopped.list(), Carried: s.carried.list()}
}

// WithSubagentIDs returns s holding ids, as a store restores them. Empty and
// repeated IDs are left out, and of more than 32 of a kind the newest are
// kept. Subagents rises to count every running ID, since the count includes
// them.
func (s Session) WithSubagentIDs(ids SubagentIDs) Session {
	s.running, s.stopped, s.carried = seenSubagentsOf(ids.Running), seenSubagentsOf(ids.Stopped), seenSubagentsOf(ids.Carried)
	s.Subagents = max(s.Subagents, s.running.n)
	return s
}

// seenSubagents is a bounded set of subagents, those seen first in front. It is
// an array rather than a slice, so that a copy of a Session shares nothing with
// the original and Sessions stay comparable.
type seenSubagents struct {
	seen [maxTrackedSubagents]SeenSubagent
	n    int
}

func seenSubagentsOf(list []SeenSubagent) seenSubagents {
	var a seenSubagents
	for _, seen := range list {
		if _, held := a.at(seen.ID); seen.ID != "" && !held {
			a = a.with(seen.ID, seen.At)
		}
	}
	return a
}

func (a seenSubagents) list() []SeenSubagent { return slices.Clone(a.seen[:a.n]) }

func (a seenSubagents) index(id string) int {
	return slices.IndexFunc(a.seen[:a.n], func(held SeenSubagent) bool { return held.ID == id })
}

// at returns when the subagent id was last seen, or false when a lacks it.
func (a seenSubagents) at(id string) (time.Time, bool) {
	i := a.index(id)
	if i < 0 {
		return time.Time{}, false
	}
	return a.seen[i].At, true
}

func (a seenSubagents) full() bool { return a.n == maxTrackedSubagents }

// with returns a with the subagent id seen at at. An older time than the one it
// has changes nothing. A new one goes to the end, and the first is forgotten
// when a is full.
func (a seenSubagents) with(id string, at time.Time) seenSubagents {
	if i := a.index(id); i >= 0 {
		if at.After(a.seen[i].At) {
			a.seen[i].At = at
		}
		return a
	}
	if a.full() {
		a = a.without(a.seen[0].ID)
	}
	a.seen[a.n] = SeenSubagent{ID: id, At: at}
	a.n++
	return a
}

// without returns a with the subagent id taken out.
func (a seenSubagents) without(id string) seenSubagents {
	if i := a.index(id); i >= 0 {
		copy(a.seen[i:], a.seen[i+1:a.n])
		a.n--
		a.seen[a.n] = SeenSubagent{}
	}
	return a
}

// countSubagents applies a subagent's start or stop to the running count. It
// runs even for a stale hook: each hook is a delta, and dropping one would
// leave the count wrong for good. A subagent with an agent ID runs when the
// newest of its hooks is a start, whatever order they arrive in: one drained
// from the spool comes late, and Claude Code resumes a subagent under the ID
// that it had. A hook without an agent ID moves a count of its own kind instead.
func countSubagents(s Session, h Hook) Session {
	switch {
	case h.Name == "SubagentStart" && h.AgentID == "":
		s.Subagents++
	case h.Name == "SubagentStop" && h.AgentID == "":
		// Only the subagents that came without an ID are counted this way.
		if s.Subagents > s.running.n {
			s.Subagents--
		}
	case h.Name == "SubagentStart":
		s = startSubagent(s, h.AgentID, h.At)
	case h.Name == "SubagentStop":
		s = stopSubagent(s, h.AgentID, h.At)
	}
	return s
}

// startSubagent counts the subagent id as running, unless it already counts or
// has stopped since. Beyond maxTrackedSubagents running at once a subagent is
// not counted.
func startSubagent(s Session, id string, at time.Time) Session {
	if stoppedAt, stopped := s.stopped.at(id); stopped && !at.After(stoppedAt) {
		return s
	}
	_, counted := s.running.at(id)
	if !counted && s.running.full() {
		return s
	}
	s.stopped, s.running = s.stopped.without(id), s.running.with(id, at)
	if !counted {
		s.Subagents++
	}
	return s
}

// stopSubagent takes the subagent id off the running count, unless it has
// started again since, and remembers the stop for a start that comes late.
func stopSubagent(s Session, id string, at time.Time) Session {
	startedAt, counted := s.running.at(id)
	if counted && at.Before(startedAt) {
		return s
	}
	s.running, s.stopped = s.running.without(id), s.stopped.with(id, at)
	if counted {
		s.Subagents--
	}
	return s
}

// endProcess returns s with no subagent running, as its process has ended. Those
// that ran may go on in the next one.
func (s Session) endProcess() Session {
	for _, seen := range s.running.list() {
		s.carried = s.carried.with(seen.ID, seen.At)
	}
	s.Subagents, s.running = 0, seenSubagents{}
	return s
}

// countAfterEnd applies h to the subagents that ran when the process of s ended.
// It comes late, or from the next process before that is known.
func (s Session) countAfterEnd(h Hook) Session {
	s.running, s.carried = s.carried, seenSubagents{}
	return countSubagents(s, h).endProcess()
}

// startProcess returns s with its subagents as a process that a poll lists runs
// them. Claude Code hands those of the process before to a background session's
// next one. A process in a terminal starts without any.
func (s Session) startProcess() Session {
	carried := s.carried.list()
	s.carried = seenSubagents{}
	if s.Kind != KindBackground {
		return s
	}
	for _, seen := range carried {
		s = startSubagent(s, seen.ID, seen.At)
	}
	return s
}
