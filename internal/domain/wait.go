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

// Wait is what the hooks tell of the prompt that a session waits on. The
// history keeps none of it.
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
}

// asks reports whether h is a prompt: a request for permission or a question.
func (h Hook) asks() bool {
	return h.Name == "PermissionRequest" || h.Name == "PreToolUse" && slices.Contains(AskingTools(), h.ToolName)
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
	w.unclearUntil = latest(w.unclearUntil, at)
	if !at.Before(w.WaitSince) {
		return w.unnamed()
	}
	return w
}

// canBeFor reports whether the prompt that w names can be what a wait for
// reason is about. Claude Code may call a question a permission too.
func (w Wait) canBeFor(reason string) bool {
	return reason == "" || reason == reasonPermission ||
		reason == reasonInput && slices.Contains(AskingTools(), w.WaitTool)
}
