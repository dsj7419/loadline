package domain

import (
	"slices"
	"time"
)

// The wait reasons hooks give match the poll's waitingFor text, so a session
// reads the same whichever signal arrives first.
const (
	reasonPermission = "permission prompt"
	reasonInput      = "input needed"
)

// reasonLimitReset is Loadline's own: no poll tells of a session that waits for
// Enter since its usage limit has reset. It is also what marks that wait in the
// history, so another wording ends those kept there.
const reasonLimitReset = "usage limit reset, press Enter to continue"

// Wait is what is known of the prompts that a session waits on.
//
// A prompt has no ID to match a finished tool by, and no hook tells that the
// user denied one. So while polls come, any wait goes on when a tool finishes,
// and the next poll tells whether something is still open. Only the end of a
// question, with nothing open beside it, is certain. The newest wait dates the
// alert, even when an older one is what stays open. A hook tells of each
// permission request, question and form, the session's or a subagent's. Of any
// other wait only the reason tells, and the next one can have the same. So
// there another reason is a new wait, and a finished tool may have begun one,
// unless a hook told of the newest. Once the session goes on, its own prompts
// are over. While polls come, a subagent's may wait still, so it keeps its
// date.
type Wait struct {
	// WaitTool is the tool of the session's newest prompt, a permission
	// request or a question, and WaitSince when it came. Both are set only in
	// StateNeedsYou, and only while nothing speaks against that prompt being
	// the one the user is asked, so both are often unset there too. WaitTool
	// alone is empty when the prompt named no tool, or one too long to send.
	//
	// WaitTarget is the short target of that prompt — what it is for, a file's
	// name, a program's name or a web host — set and cleared with WaitTool, and
	// empty when the prompt has none (a question, say). No store, spool, log,
	// timeline or alert ever keeps it: it lives only here and in the view, for
	// as long as the prompt waits.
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
	// askedAt is when the newest wait began. It is zero when nothing waits, and
	// for a wait known from the session's state alone. A subagent's prompt is a
	// wait before a poll has moved the session to StateNeedsYou for it.
	askedAt time.Time
	// subagentAskedAt is when the newest prompt of a subagent came. It is zero
	// once a poll has found that nothing waits, or none tells.
	subagentAskedAt time.Time
	// told says that a hook told of the newest wait. No finished tool moves its
	// date then.
	told bool
	// beside says that an older prompt may be open as well.
	beside bool
}

// asks reports whether h tells of a new prompt: a request for permission, a
// question or an MCP server's form. A question of the session's own asks for
// permission too, but its PreToolUse has told of it.
func (h Hook) asks() bool {
	switch h.Name {
	case "PermissionRequest":
		return !h.isQuestion() || h.AgentID != ""
	case "PreToolUse":
		return h.isQuestion()
	case "Notification":
		return h.NotificationType == NotificationElicitationDialog || h.NotificationType == NotificationElicitationURLDialog
	default:
		return false
	}
}

// isQuestion reports whether h is about a tool that puts a question to the user.
func (h Hook) isQuestion() bool { return slices.Contains(AskingTools(), h.ToolName) }

// waitsForEnter reports whether s waits for Enter since its usage limit has reset.
func (s Session) waitsForEnter() bool { return s.WaitReason == reasonLimitReset }

// entersOrLeavesWaitForEnter reports whether h, no older than the state of s,
// begins a wait for Enter in the process that runs s, or comes from s in one. In
// a session whose process has gone, no late hook does either.
func (s Session) entersOrLeavesWaitForEnter(h Hook) bool {
	if s.Exited || h.AgentID != "" || h.At.Before(s.StateAt) {
		return false
	}
	begins := h.Name == "Notification" && h.NotificationType == NotificationQuotaAutoResumeStale
	return s.waitsForEnter() || begins && !s.runsElsewhere(h.PID)
}

// unnamed returns w naming no prompt.
func (w Wait) unnamed() Wait {
	w.WaitTool, w.WaitTarget, w.WaitSince = "", "", time.Time{}
	return w
}

// naming returns w naming h, a prompt of the session's own, unless another may
// be the one the user is asked.
func (w Wait) naming(h Hook) Wait {
	if h.At.Before(w.unclearUntil) {
		return w.unnamed()
	}
	w.WaitTool, w.WaitTarget, w.WaitSince = h.ToolName, h.ToolTarget, h.At
	return w
}

// besideSubagent returns w once a subagent has asked at at. Nothing tells which
// of several open prompts the user has answered, so one of the session's own
// that is no newer may be gone while the session goes on waiting.
func (w Wait) besideSubagent(at time.Time) Wait {
	w.unclearUntil, w.subagentAskedAt = latest(w.unclearUntil, at), latest(w.subagentAskedAt, at)
	if !at.Before(w.WaitSince) {
		return w.unnamed()
	}
	return w
}

// asked returns what s waits on with something new since at. told says whether a
// hook told of it.
func (s Session) asked(at time.Time, told bool) Wait {
	w, newest := s.Wait, s.askedAt
	if s.State == StateNeedsYou {
		newest = s.WaitingSince()
	}
	w.beside = !newest.IsZero()
	if at.After(newest) {
		w.askedAt, w.told = at, told
	}
	return w
}

// over returns w once nothing waited at at. A subagent may have asked since: its
// prompt does not make an older poll stale.
func (w Wait) over(at time.Time) Wait {
	if !at.Before(w.askedAt) {
		w.askedAt, w.subagentAskedAt = time.Time{}, time.Time{}
	}
	return w
}

// afterTool returns what s, which goes on waiting, waits on once h, a tool of its
// own, has finished. With several prompts open, the one named may be gone: h can
// have been its tool, and no hook tells of a question that was dismissed.
func (s Session) afterTool(h Hook) Wait {
	switch {
	case !s.told && !hookTells(s.WaitReason):
		return s.asked(h.At, false)
	case s.beside:
		return s.unnamed()
	default:
		return s.Wait
	}
}

// hookTells reports whether a hook tells of each wait for reason: permission
// requests, questions and forms have one each.
func hookTells(reason string) bool { return reason == reasonPermission || reason == reasonInput }

func (w Wait) onQuestion() bool { return slices.Contains(AskingTools(), w.WaitTool) }

// canBeFor reports whether the prompt that w names can be what a wait for
// reason is about. Claude Code may call a question a permission too.
func (w Wait) canBeFor(reason string) bool {
	return reason == "" || reason == reasonPermission ||
		reason == reasonInput && w.onQuestion()
}
