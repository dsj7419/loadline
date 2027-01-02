package domain

import "time"

// otherProcess is a process that runs a session beside the one that counts, on
// another account.
type otherProcess struct {
	// Poll is its newest list entry. Only its account and ID are set while none
	// has come since it counted itself, and once it or the one that counted is gone.
	Poll
	// askedAt is when what it waits on began, zero while it waits for nothing.
	askedAt time.Time
	// ended says that a hook told of its end. A list can still have it then.
	ended bool
}

// runsBeside reports whether an event of the account in dir and the process
// pid, 0 when unknown, comes from another process than the one that counts: on
// another account, while that one still runs as far as is known.
func (s Session) runsBeside(dir ConfigDir, pid int) bool {
	return dir != s.Dir && s.hasProcess() && (pid == 0 || pid != s.PID)
}

// hasProcess reports whether a process is known to run s. A hook may not name its
// process, and a list may leave out when its own started.
func (s Session) hasProcess() bool {
	return !s.Exited && !s.listedWithoutProcess && (s.PID > 0 || !s.claimedAt.IsZero())
}

// hasNothingToDo reports whether the process of s neither works nor waits for the
// user, by all that is known.
func (s Session) hasNothingToDo() bool {
	return s.State == StateIdle || s.State == StateStarting || s.State == StateError
}

// leavesAside reports whether h is of a process that doesn't count, and leaves
// it so. Of those on the session's own account only the end is told apart.
func (s Session) leavesAside(h Hook) bool {
	if s.runsBeside(h.Dir, h.PID) {
		return !s.claimedBy(h)
	}
	return h.Name == "SessionEnd" && s.hasProcess() && s.runsElsewhere(h.PID)
}

// claimedBy reports whether h, from a process beside the one that counts, makes
// that process the one that counts: see Apply.
func (s Session) claimedBy(h Hook) bool {
	switch {
	case h.At.Before(s.claimedAt), h.Name == "SessionEnd", h.NotificationType == NotificationIdlePrompt:
		return false
	case h.StartsProcess(), h.Name == "UserPromptSubmit", h.asks(), h.NotificationType == NotificationAgentNeedsInput:
		return true
	default:
		return s.hasNothingToDo()
	}
}

// afterHookAside returns s after h, which it leaves aside. The subagents are the
// session's, so what h tells of them counts. Nothing keeps which process each runs
// in, so they end with any.
func (s Session) afterHookAside(h Hook) Session {
	if h.Name != "SessionEnd" {
		return countSubagents(s, h)
	}
	if h.PID == s.other.PID {
		s.other = otherProcess{Poll: Poll{Dir: s.other.Dir, PID: s.other.PID}, ended: true}
	}
	if s.staleAt(h.At) {
		return s
	}
	return s.endProcess()
}

// noting returns s with p as the newest entry of the other process. What that one
// waits on keeps the time it began, for as long as its entries say that it waits.
func (s Session) noting(p Poll) Session {
	if p.PID == 0 {
		return s.noneBeside(p.Dir)
	}
	known := s.other
	if p.PID != known.PID {
		known = otherProcess{}
	}
	if known.ended {
		return s
	}
	s.other = otherProcess{Poll: p}
	if state, _, _ := reportedState(StateStarting, p); state == StateNeedsYou {
		s.other.askedAt = known.askedAt
		if known.askedAt.IsZero() {
			s.other.askedAt = p.At
		}
	}
	return s
}

// noneBeside returns s with no other process known on the account in dir.
func (s Session) noneBeside(dir ConfigDir) Session {
	if dir == s.other.Dir {
		s.other = otherProcess{}
	}
	return s
}

// movedTo returns s as run on the account in dir. What it ended in on another one
// stays known: a list from before that end can still come in.
func (s Session) movedTo(dir ConfigDir) Session {
	if s.State == StateEnded && dir != s.Dir {
		s.other = s.leftBehind()
	}
	s.Dir = dir
	return s.noneBeside(dir)
}

// MissedBy reports whether a list of the account in dir tells anything of s by
// lacking it: of the process that counts, or of the other one.
func (s Session) MissedBy(dir ConfigDir) bool {
	return dir == s.Dir || dir == s.other.Dir
}

// takenOver returns s, after an event at at, as run by the other process if that
// one counts now: see Apply. It has to have been listed lately.
func (s Session) takenOver(at time.Time) Session {
	other, gone := s.other, !s.hasProcess()
	at = latest(at, s.LastSeenAt)
	if gone {
		s.other.Poll = Poll{Dir: other.Dir, PID: other.PID}
	}
	counts := gone || other.StartedAt.After(s.claimedAt) || !other.askedAt.IsZero() && s.hasNothingToDo()
	if !counts || other.At.IsZero() || at.Sub(other.At) > pollGrace {
		return s
	}
	other.At = latest(other.At, at)
	next := s.handedOver(other.At)
	if gone {
		// The other one has run all along, so it took none of the subagents over.
		next = next.endProcess()
		next.carried = seenSubagents{}
	}
	if next = next.listed(other.Poll); next.State == StateEnded {
		return s
	}
	next.LastSeenAt, next.askedAt = other.At, other.askedAt
	return next
}

// leftBehind returns the process that counts, with what it waits on, as the other
// one of s.
func (s Session) leftBehind() otherProcess {
	left := otherProcess{Poll: Poll{Dir: s.Dir, PID: s.PID}, ended: s.State == StateEnded && !s.Lost}
	if s.State == StateNeedsYou {
		left.askedAt = s.WaitingSince()
	}
	return left
}

// handedOver returns s as another process has it that counts from at on, before
// anything is known of what that one does.
func (s Session) handedOver(at time.Time) Session {
	left := s.leftBehind()
	s = moveTo(s, StateStarting, "", at).observed(at)
	s.StateAt, s.PID, s.Wait, s.other = at, 0, Wait{}, left
	return s
}
