package domain_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

const (
	sid    domain.SessionID = "3f1c7a52-0d4e-4b8e-9a51-6c2f0e7d9b10"
	dirA   domain.ConfigDir = "/home/dev/.claude"
	dirB   domain.ConfigDir = "/home/dev/.claude-b"
	pid                     = 4242
	newPID                  = 5151
)

// t0 is when every test session is first seen.
var t0 = time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

// Starting sessions.

func fresh() domain.Session { return domain.NewSession(sid, dirA, t0) }

func sessionIn(state domain.State, sinceSec int) domain.Session {
	s := fresh()
	s.State, s.StateAt = state, at(sinceSec)
	return s
}

func endedAt(sec int) domain.Session {
	s := sessionIn(domain.StateEnded, sec)
	s.EndedAt, s.EndReason, s.Exited = at(sec), "prompt_input_exit", true
	return s
}

func lostAt(sec int) domain.Session {
	s := endedAt(sec)
	s.EndReason, s.Lost = "lost", true
	return s
}

// knownPID is s with the process ID the test events come from.
func knownPID(s domain.Session) domain.Session {
	s.PID = pid
	return s
}

// Events.

func hook(sec int, name string) domain.Hook {
	return domain.Hook{At: at(sec), Dir: dirA, Session: sid, PID: pid, Name: name}
}

func notification(sec int, notificationType string) domain.Hook {
	h := hook(sec, "Notification")
	h.NotificationType = notificationType
	return h
}

func preToolUse(sec int, tool string) domain.Hook {
	h := hook(sec, "PreToolUse")
	h.ToolName = tool
	return h
}

func sessionStart(sec int, source string) domain.Hook {
	h := hook(sec, "SessionStart")
	h.Source = source
	return h
}

func sessionEnd(sec int, reason string) domain.Hook {
	h := hook(sec, "SessionEnd")
	h.Reason = reason
	return h
}

func inSubagent(h domain.Hook) domain.Hook {
	h.AgentID = "agent-7"
	return h
}

func hookOnB(h domain.Hook) domain.Hook {
	h.Dir = dirB
	return h
}

func hookFrom(processID int, h domain.Hook) domain.Hook {
	h.PID = processID
	return h
}

// poll is an interactive session's entry while its process is alive.
func poll(sec int, status string) domain.Poll {
	return domain.Poll{
		At: at(sec), Dir: dirA, Session: sid,
		Kind: domain.KindInteractive, PID: pid, Status: status,
	}
}

func waiting(sec int, waitingFor string) domain.Poll {
	p := poll(sec, "waiting")
	p.WaitingFor = waitingFor
	return p
}

// background is a background session's entry with no live process.
func background(sec int, bgState string) domain.Poll {
	return domain.Poll{
		At: at(sec), Dir: dirA, Session: sid,
		Kind: domain.KindBackground, BgState: bgState,
	}
}

func liveBackground(sec int, bgState, status string) domain.Poll {
	p := background(sec, bgState)
	p.PID, p.Status = pid, status
	return p
}

// blockedOn is a background session's entry while a prompt is open in its
// process.
func blockedOn(sec int, waitingFor string) domain.Poll {
	p := liveBackground(sec, "blocked", "waiting")
	p.WaitingFor = waitingFor
	return p
}

func pollOnB(p domain.Poll) domain.Poll {
	p.Dir = dirB
	return p
}

func pollFrom(processID int, p domain.Poll) domain.Poll {
	p.PID = processID
	return p
}

func absent(sec int) domain.Absent {
	return domain.Absent{At: at(sec), Dir: dirA, Session: sid}
}

// unheard is an absence for want of any list.
func unheard(sec int) domain.Absent {
	a := absent(sec)
	a.Unheard = true
	return a
}

func status(sec int) domain.Status {
	return domain.Status{At: at(sec), Dir: dirA, Session: sid}
}

// outcome is the part of a session the state rules decide.
type outcome struct {
	State      domain.State
	StateAt    time.Time
	WaitReason string
	Subagents  int
	Dir        domain.ConfigDir
	Lost       bool
	EndedAt    time.Time
	EndReason  string
}

func outcomeOf(s domain.Session) outcome {
	return outcome{
		State: s.State, StateAt: s.StateAt, WaitReason: s.WaitReason,
		Subagents: s.Subagents, Dir: s.Dir, Lost: s.Lost,
		EndedAt: s.EndedAt, EndReason: s.EndReason,
	}
}

func (o outcome) equal(p outcome) bool {
	return o.State == p.State && o.StateAt.Equal(p.StateAt) &&
		o.WaitReason == p.WaitReason && o.Subagents == p.Subagents &&
		o.Dir == p.Dir && o.Lost == p.Lost &&
		o.EndedAt.Equal(p.EndedAt) && o.EndReason == p.EndReason
}

func (o outcome) String() string {
	return fmt.Sprintf("{%v since %s, wait %q, subagents %d, dir %s, lost %t, ended %s, end reason %q}",
		o.State, sinceT0(o.StateAt), o.WaitReason, o.Subagents, o.Dir, o.Lost, sinceT0(o.EndedAt), o.EndReason)
}

func sinceT0(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Sub(t0).String()
}

func wantIn(state domain.State, sinceSec int) outcome {
	return outcome{State: state, StateAt: at(sinceSec), Dir: dirA}
}

func wantNeedsYou(sinceSec int, reason string) outcome {
	o := wantIn(domain.StateNeedsYou, sinceSec)
	o.WaitReason = reason
	return o
}

func wantEnded(sec int, reason string) outcome {
	o := wantIn(domain.StateEnded, sec)
	o.EndedAt, o.EndReason = at(sec), reason
	return o
}

func wantLost(sec int) outcome {
	o := wantEnded(sec, "lost")
	o.Lost = true
	return o
}

func TestApply(t *testing.T) {
	tests := []struct {
		name   string
		start  domain.Session
		events []domain.Event
		want   outcome
	}{
		// Hooks.
		{
			name:   "UserPromptSubmit starts work",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{hook(20, "UserPromptSubmit")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "PermissionRequest needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PermissionRequest")},
			want:   wantNeedsYou(20, "permission prompt"),
		},
		{
			name:   "permission_prompt notification needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{notification(20, "permission_prompt")},
			want:   wantNeedsYou(20, "permission prompt"),
		},
		{
			name:   "permission_prompt notification after PermissionRequest keeps StateAt",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PermissionRequest"), notification(26, "permission_prompt")},
			want:   wantNeedsYou(20, "permission prompt"),
		},
		{
			name:   "permission_prompt notification of a subagent's prompt needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{inSubagent(hook(20, "PermissionRequest")), notification(26, "permission_prompt")},
			want:   wantNeedsYou(26, "permission prompt"),
		},
		{
			name:   "elicitation_dialog notification needs input",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{notification(20, "elicitation_dialog")},
			want:   wantNeedsYou(20, "input needed"),
		},
		{
			name:   "elicitation_url_dialog notification needs input",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{notification(20, "elicitation_url_dialog")},
			want:   wantNeedsYou(20, "input needed"),
		},
		{
			name:   "agent_needs_input notification needs input",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{notification(20, "agent_needs_input")},
			want:   wantNeedsYou(20, "input needed"),
		},
		{
			name:   "AskUserQuestion needs input",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{preToolUse(20, "AskUserQuestion")},
			want:   wantNeedsYou(20, "input needed"),
		},
		{
			name:   "other PreToolUse keeps working",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{preToolUse(20, "Bash")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "PostToolUse after a prompt resumes work",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PermissionRequest"), hook(30, "PostToolUse")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "PostToolUse outside a prompt changes nothing",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{hook(20, "PostToolUse")},
			want:   wantIn(domain.StateIdle, 10),
		},
		{
			name:   "Stop goes idle",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "Stop")},
			want:   wantIn(domain.StateIdle, 20),
		},
		{
			name:   "idle_prompt notification goes idle",
			start:  sessionIn(domain.StateNeedsYou, 10),
			events: []domain.Event{notification(70, "idle_prompt")},
			want:   wantIn(domain.StateIdle, 70),
		},
		{
			name:   "unknown notification type changes nothing",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{notification(20, "auth_success")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "PreCompact compacts",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PreCompact")},
			want:   wantIn(domain.StateCompacting, 20),
		},
		{
			name:   "PostCompact restores the state before compaction",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{hook(20, "PreCompact"), hook(30, "PostCompact")},
			want:   wantIn(domain.StateIdle, 30),
		},
		{
			name:  "a compaction after an allowed tool, before a poll, goes back to work",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				poll(15, "busy"), permissionRequest(20, "Bash"), postToolUse(24, "Bash"), hook(25, "PreCompact"), hook(30, "PostCompact"),
			},
			want: wantIn(domain.StateWorking, 30),
		},
		{
			name:   "a compaction after a denial goes back to work",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{permissionRequest(20, "Bash"), hook(25, "PreCompact"), hook(30, "PostCompact")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "repeated PreCompact keeps the state to restore",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PreCompact"), hook(25, "PreCompact"), hook(30, "PostCompact")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "PostCompact outside compaction changes nothing",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PostCompact")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "StopFailure is an error",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "StopFailure")},
			want:   wantIn(domain.StateError, 20),
		},
		{
			name:   "the next prompt clears an error",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{hook(20, "UserPromptSubmit")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "error survives Stop",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{hook(20, "Stop")},
			want:   wantIn(domain.StateError, 10),
		},
		{
			name:   "error survives idle_prompt",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{notification(70, "idle_prompt")},
			want:   wantIn(domain.StateError, 10),
		},
		{
			name:   "error survives idle_prompt, cleared by the next prompt",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{notification(70, "idle_prompt"), hook(80, "UserPromptSubmit")},
			want:   wantIn(domain.StateWorking, 80),
		},
		{
			name:   "a prompt for permission clears an error",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{hook(20, "PermissionRequest")},
			want:   wantNeedsYou(20, "permission prompt"),
		},
		{
			name:   "compaction in error returns to error",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{hook(20, "PreCompact"), hook(30, "PostCompact")},
			want:   wantIn(domain.StateError, 30),
		},
		{
			name:   "SessionEnd ends with its reason",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{sessionEnd(20, "logout")},
			want:   wantEnded(20, "logout"),
		},
		{
			name:   "SessionStart keeps a new session starting",
			start:  fresh(),
			events: []domain.Event{sessionStart(5, "startup")},
			want:   wantIn(domain.StateStarting, 0),
		},
		{
			name:   "SessionStart of a fork keeps a new session starting",
			start:  fresh(),
			events: []domain.Event{sessionStart(5, "fork")},
			want:   wantIn(domain.StateStarting, 0),
		},
		{
			name:   "SessionStart compact on working session keeps working",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{sessionStart(20, "compact")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "resume reopens",
			start:  endedAt(20),
			events: []domain.Event{sessionStart(30, "resume")},
			want:   wantIn(domain.StateStarting, 30),
		},
		{
			name:   "resume reopens a lost session",
			start:  lostAt(40),
			events: []domain.Event{sessionStart(50, "resume")},
			want:   wantIn(domain.StateStarting, 50),
		},
		{
			name:   "SessionStart at the end time does not reopen",
			start:  endedAt(20),
			events: []domain.Event{sessionStart(20, "resume")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "hooks other than SessionStart do not reopen",
			start:  endedAt(20),
			events: []domain.Event{hook(30, "UserPromptSubmit"), hook(31, "Stop")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:  "hook after the end does not record its pid",
			start: knownPID(endedAt(20)),
			events: []domain.Event{
				hookFrom(newPID, hook(30, "UserPromptSubmit")), pollFrom(newPID, poll(40, "busy")),
			},
			want: wantIn(domain.StateWorking, 40),
		},
		{
			name:   "hook after the end does not move the account",
			start:  endedAt(20),
			events: []domain.Event{hookOnB(hook(30, "UserPromptSubmit"))},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "subagent SessionStart does not reopen",
			start:  endedAt(20),
			events: []domain.Event{inSubagent(sessionStart(30, "startup"))},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "subagent hook after the end does not count",
			start:  endedAt(20),
			events: []domain.Event{hook(30, "SubagentStart"), inSubagent(hook(31, "SubagentStart"))},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "unknown hook changes nothing",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "TeammateIdle")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "stale hook ignored",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(9, "Stop")},
			want:   wantIn(domain.StateWorking, 10),
		},

		// Subagents.
		{
			name:   "subagent permission hook does not change state",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{inSubagent(hook(20, "PermissionRequest"))},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "SubagentStart counts with or without an agent ID",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "SubagentStart"), inSubagent(hook(21, "SubagentStart"))},
			want:   outcome{State: domain.StateWorking, StateAt: at(10), Dir: dirA, Subagents: 2},
		},
		{
			name:  "SubagentStop without an agent ID counts down, floored at zero",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				hook(20, "SubagentStart"), hook(21, "SubagentStop"), hook(22, "SubagentStop"),
			},
			want: wantIn(domain.StateWorking, 10),
		},
		{
			name:  "SubagentStop older than the state still counts",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				inSubagent(hook(20, "SubagentStart")), waiting(30, "permission prompt"), inSubagent(hook(25, "SubagentStop")),
			},
			want: wantNeedsYou(30, "permission prompt"),
		},
		{
			name:   "ending clears the subagent count",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "SubagentStart"), sessionEnd(30, "other")},
			want:   wantEnded(30, "other"),
		},

		// Polls.
		{
			name:   "stale poll ignored",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(9, "idle")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "busy poll means working",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{poll(20, "busy")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "repeated busy poll keeps StateAt",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{poll(20, "busy"), poll(25, "busy")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "busy poll resolves a prompt",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PermissionRequest"), poll(25, "busy")},
			want:   wantIn(domain.StateWorking, 25),
		},
		{
			name:   "waiting poll needs you for its reason",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{waiting(20, "sandbox request")},
			want:   wantNeedsYou(20, "sandbox request"),
		},
		{
			name:   "waiting poll updates the reason without moving StateAt",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PermissionRequest"), waiting(25, "worker request")},
			want:   wantNeedsYou(20, "worker request"),
		},
		{
			name:   "idle poll goes idle",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(20, "idle")},
			want:   wantIn(domain.StateIdle, 20),
		},
		{
			name:   "compacting survives busy poll",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(20, "PreCompact"), poll(25, "busy")},
			want:   wantIn(domain.StateCompacting, 20),
		},
		{
			name:   "error survives idle poll",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{poll(20, "idle")},
			want:   wantIn(domain.StateError, 10),
		},
		{
			name:   "error survives idle poll, cleared by busy poll",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{poll(20, "idle"), poll(25, "busy")},
			want:   wantIn(domain.StateWorking, 25),
		},
		{
			name:   "unknown poll status changes nothing",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(20, "paused")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "background entry without a process in an unknown state changes nothing",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{background(20, "resuming")},
			want:   wantIn(domain.StateIdle, 10),
		},
		{
			name:   "background parked",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{background(20, "done")},
			want:   wantIn(domain.StateParked, 20),
		},
		{
			// agent-view.md: "blocked always means the session needs something
			// from you before it can continue."
			name:   "blocked background without a process needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{background(20, "blocked")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "blocked background waiting on a prompt needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "blocked", "waiting")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "blocked background with an idle process needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "blocked", "idle")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "blocked background with a busy process needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "blocked", "busy")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "blocked background says what it waits for",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{blockedOn(20, "sandbox request")},
			want:   wantNeedsYou(20, "sandbox request"),
		},
		{
			name:   "blocked background waits since it was first seen blocked",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{blockedOn(20, "input needed"), liveBackground(25, "blocked", "idle"), background(30, "blocked")},
			want:   wantNeedsYou(20, ""),
		},
		{
			// It comes a minute after a turn ended, with a question or without.
			name:   "idle_prompt leaves a blocked background waiting",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "blocked", "idle"), notification(80, "idle_prompt")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "Stop leaves a blocked background waiting",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "blocked", "idle"), hook(30, "Stop")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "an error that only the user can clear needs you",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{liveBackground(20, "blocked", "idle")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "blocked background is done once it has its answer",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{background(20, "blocked"), background(30, "done")},
			want:   wantIn(domain.StateParked, 30),
		},
		{
			// agent-view.md: "or the session is between steps of work it drives
			// on its own".
			name:   "working background without a process is at work",
			start:  sessionIn(domain.StateStarting, 10),
			events: []domain.Event{background(20, "working")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "working background with an idle process is at work",
			start:  sessionIn(domain.StateStarting, 10),
			events: []domain.Event{liveBackground(20, "working", "idle")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:  "working background stays at work from step to step",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				liveBackground(20, "working", "busy"), hook(30, "Stop"), liveBackground(31, "working", "idle"),
				notification(90, "idle_prompt"), liveBackground(91, "working", "idle"), hook(300, "UserPromptSubmit"),
			},
			want: wantIn(domain.StateWorking, 10),
		},
		{
			name:   "Stop leaves a working background at work",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "working", "busy"), hook(30, "Stop")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "idle_prompt leaves a working background at work",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "working", "idle"), notification(80, "idle_prompt")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "Stop ends a background's compaction",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(15, "working", "busy"), hook(20, "PreCompact"), hook(30, "Stop")},
			want:   wantIn(domain.StateIdle, 30),
		},
		{
			name:   "background is idle once its work is done",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "working", "busy"), hook(30, "Stop"), liveBackground(31, "done", "idle")},
			want:   wantIn(domain.StateIdle, 31),
		},
		{
			name:   "working background waiting on a prompt needs you",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{liveBackground(20, "working", "waiting")},
			want:   wantNeedsYou(20, ""),
		},
		{
			name:   "an error stands while a working background's process is idle",
			start:  sessionIn(domain.StateError, 10),
			events: []domain.Event{liveBackground(20, "working", "idle")},
			want:   wantIn(domain.StateError, 10),
		},
		{
			name:   "background with a live process is not parked",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{liveBackground(20, "done", "busy")},
			want:   wantIn(domain.StateWorking, 20),
		},
		{
			name:   "failed background is an error",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{background(20, "failed")},
			want:   wantIn(domain.StateError, 20),
		},
		{
			name:   "stopped background ends",
			start:  sessionIn(domain.StateParked, 10),
			events: []domain.Event{background(20, "stopped")},
			want:   wantEnded(20, ""),
		},
		{
			name:   "poll right after SessionEnd with same pid does not reopen",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(15, "busy"), sessionEnd(20, "prompt_input_exit"), poll(21, "idle")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "SessionEnd records the pid that guards the reopen",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{sessionEnd(20, "prompt_input_exit"), poll(21, "idle")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:  "poll with new pid reopens",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				poll(15, "busy"), sessionEnd(20, "prompt_input_exit"), pollFrom(newPID, poll(30, "busy")),
			},
			want: wantIn(domain.StateWorking, 30),
		},
		{
			name:   "poll reopens a session whose pid was never known",
			start:  endedAt(20),
			events: []domain.Event{poll(30, "busy")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "lost session reopened by poll",
			start:  knownPID(lostAt(20)),
			events: []domain.Event{poll(30, "busy")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "live process with an unknown status reopens as starting",
			start:  knownPID(lostAt(20)),
			events: []domain.Event{poll(30, "paused")},
			want:   wantIn(domain.StateStarting, 30),
		},
		{
			name:   "background entry without a process in an unknown state does not reopen",
			start:  endedAt(20),
			events: []domain.Event{background(30, "resuming")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "status without a process does not reopen",
			start:  knownPID(endedAt(20)),
			events: []domain.Event{pollFrom(0, poll(30, "busy"))},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "finished background session is parked after its end",
			start:  endedAt(20),
			events: []domain.Event{background(30, "done")},
			want:   wantIn(domain.StateParked, 30),
		},
		{
			name:   "blocked background session needs you after its end",
			start:  endedAt(20),
			events: []domain.Event{background(30, "blocked")},
			want:   wantNeedsYou(30, ""),
		},
		{
			name:   "failed background session is an error after its end",
			start:  endedAt(20),
			events: []domain.Event{background(30, "failed")},
			want:   wantIn(domain.StateError, 30),
		},
		{
			name:   "stopped background session stays ended",
			start:  endedAt(20),
			events: []domain.Event{background(30, "stopped")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "background session between steps is at work after its end",
			start:  endedAt(20),
			events: []domain.Event{background(30, "working")},
			want:   wantIn(domain.StateWorking, 30),
		},
		{
			name:   "background session in an unknown state stays ended",
			start:  endedAt(20),
			events: []domain.Event{background(30, "queued")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "stopped background with a live process stays ended",
			start:  endedAt(20),
			events: []domain.Event{liveBackground(30, "stopped", "idle")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:  "pid-0 background entry from the old dir does not move the account back",
			start: sessionIn(domain.StateParked, 10),
			events: []domain.Event{
				hookOnB(sessionStart(20, "resume")), pollOnB(poll(25, "busy")), background(26, "done"),
			},
			want: outcome{State: domain.StateWorking, StateAt: at(25), Dir: dirB},
		},

		// Absent.
		{
			name:   "absent within grace keeps the session",
			start:  fresh(),
			events: []domain.Event{status(0), absent(29)},
			want:   wantIn(domain.StateIdle, 0),
		},
		{
			name:   "absent at exactly the grace keeps the session",
			start:  fresh(),
			events: []domain.Event{status(0), absent(30)},
			want:   wantIn(domain.StateIdle, 0),
		},
		{
			name:   "absent ends only after grace",
			start:  fresh(),
			events: []domain.Event{status(0), absent(29), absent(31)},
			want:   wantLost(31),
		},
		{
			name:   "absent counts from the latest status line",
			start:  fresh(),
			events: []domain.Event{status(0), status(20), absent(45)},
			want:   wantIn(domain.StateIdle, 0),
		},
		{
			name:   "new session without status line survives first absent poll",
			start:  fresh(),
			events: []domain.Event{absent(5)},
			want:   wantIn(domain.StateStarting, 0),
		},
		{
			name:   "new session without status line ends after grace",
			start:  fresh(),
			events: []domain.Event{absent(31)},
			want:   wantLost(31),
		},
		{
			name:   "absent leaves a parked session alone",
			start:  sessionIn(domain.StateParked, 10),
			events: []domain.Event{absent(100)},
			want:   wantIn(domain.StateParked, 10),
		},
		{
			name:   "absent ends a blocked background once its record is gone",
			start:  fresh(),
			events: []domain.Event{background(20, "blocked"), absent(100)},
			want:   wantLost(100),
		},
		{
			name:   "absent leaves an ended session alone",
			start:  endedAt(20),
			events: []domain.Event{absent(100)},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "absent reported by another account is ignored",
			start:  fresh(),
			events: []domain.Event{status(0), domain.Absent{At: at(100), Dir: dirB, Session: sid}},
			want:   wantIn(domain.StateIdle, 0),
		},
		{
			name:   "stale absent ignored",
			start:  fresh(),
			events: []domain.Event{status(0), hook(60, "UserPromptSubmit"), absent(59)},
			want:   wantIn(domain.StateWorking, 60),
		},

		// Status line.
		{
			name:   "status line moves starting to idle",
			start:  fresh(),
			events: []domain.Event{status(5)},
			want:   wantIn(domain.StateIdle, 5),
		},
		{
			name:   "status line leaves other states alone",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{status(20)},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "status line older than the state leaves it starting",
			start:  sessionIn(domain.StateStarting, 10),
			events: []domain.Event{status(9)},
			want:   wantIn(domain.StateStarting, 10),
		},

		// Account move.
		{
			name:   "account moves on resume under B",
			start:  endedAt(20),
			events: []domain.Event{hookOnB(sessionStart(30, "resume"))},
			want:   outcome{State: domain.StateStarting, StateAt: at(30), Dir: dirB},
		},
		{
			name:   "poll under another account moves the session",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{pollOnB(poll(20, "busy"))},
			want:   outcome{State: domain.StateWorking, StateAt: at(10), Dir: dirB},
		},
		{
			name:   "status line under another account moves the session",
			start:  sessionIn(domain.StateIdle, 10),
			events: []domain.Event{domain.Status{At: at(20), Dir: dirB, Session: sid}},
			want:   outcome{State: domain.StateIdle, StateAt: at(10), Dir: dirB},
		},
		{
			name:  "stale event does not move the account",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				pollOnB(poll(9, "busy")), hookOnB(hook(9, "Stop")), domain.Status{At: at(9), Dir: dirB, Session: sid},
			},
			want: wantIn(domain.StateWorking, 10),
		},

		// No resurrection.
		{
			name:   "late PostToolUse after SessionEnd ignored",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{hook(12, "PermissionRequest"), sessionEnd(20, "other"), hook(19, "PostToolUse")},
			want:   wantEnded(20, "other"),
		},
		{
			name:   "old poll after SessionEnd ignored",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{sessionEnd(20, "other"), poll(18, "busy")},
			want:   wantEnded(20, "other"),
		},
		{
			name:   "event at the end time does not reopen",
			start:  endedAt(20),
			events: []domain.Event{poll(20, "busy"), hook(20, "UserPromptSubmit")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
		{
			name:   "event at the end time does not move the account",
			start:  endedAt(20),
			events: []domain.Event{hookOnB(sessionStart(20, "resume")), domain.Status{At: at(20), Dir: dirB, Session: sid}},
			want:   wantEnded(20, "prompt_input_exit"),
		},

		// Newest observation wins.
		{
			name:   "spooled PermissionRequest older than a busy poll is ignored",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(20, "busy"), hook(17, "PermissionRequest")},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:  "spooled PreCompact older than PostCompact is ignored",
			start: sessionIn(domain.StateWorking, 10),
			events: []domain.Event{
				hook(19, "PostCompact"), hook(17, "PreCompact"), poll(25, "busy"), poll(30, "busy"),
			},
			want: wantIn(domain.StateWorking, 10),
		},
		{
			name:   "hook older than an absent poll is ignored",
			start:  fresh(),
			events: []domain.Event{status(0), absent(20), hook(15, "UserPromptSubmit")},
			want:   wantIn(domain.StateIdle, 0),
		},
		{
			name:   "subagent hook does not make older main-session hooks stale",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{inSubagent(preToolUse(20, "Bash")), hook(15, "Stop")},
			want:   wantIn(domain.StateIdle, 15),
		},
		{
			name:   "status line does not make older hooks stale",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{status(20), hook(15, "Stop")},
			want:   wantIn(domain.StateIdle, 15),
		},
		{
			name:   "status line older than the newest poll does not move the account",
			start:  sessionIn(domain.StateWorking, 10),
			events: []domain.Event{poll(20, "busy"), domain.Status{At: at(15), Dir: dirB, Session: sid}},
			want:   wantIn(domain.StateWorking, 10),
		},
		{
			name:   "status line older than a poll still moves starting to idle",
			start:  fresh(),
			events: []domain.Event{poll(20, "paused"), status(15)},
			want:   wantIn(domain.StateIdle, 15),
		},
		{
			name:   "SessionStart older than a later poll does not reopen",
			start:  knownPID(endedAt(20)),
			events: []domain.Event{poll(30, "idle"), sessionStart(25, "resume")},
			want:   wantEnded(20, "prompt_input_exit"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.start
			for _, e := range tc.events {
				s = domain.Apply(s, e)
			}
			if got := outcomeOf(s); !got.equal(tc.want) {
				t.Errorf("after %d events\n got %v\nwant %v", len(tc.events), got, tc.want)
			}
		})
	}
}

// What a list lacks stays lost, or a session that Claude Code never lists would
// come and go with each of its events. One that nobody could look at is back with
// the first sign of it.
func TestApply_AnEventAfterTheLoss(t *testing.T) {
	const loss = 90000
	lost := wantLost(loss)
	nobodyLooked := lost
	nobodyLooked.EndReason = "no sign for 24 hours"
	for name, tc := range map[string]struct {
		event                   domain.Event
		wantUnheard, wantMissed outcome
	}{
		"a permission request": {hook(loss+10, "PermissionRequest"), wantNeedsYou(loss+10, "permission prompt"), lost},
		"a prompt of the user": {hook(loss+10, "UserPromptSubmit"), wantIn(domain.StateWorking, loss+10), lost},
		"a finished tool":      {hook(loss+10, "PostToolUse"), wantIn(domain.StateStarting, loss+10), lost},
		"a subagent's prompt":  {inSubagent(hook(loss+10, "PermissionRequest")), wantIn(domain.StateStarting, loss+10), lost},
		"a status line":        {status(loss + 10), wantIn(domain.StateIdle, loss+10), lost},
		"its end":              {sessionEnd(loss+10, "logout"), wantEnded(loss+10, "logout"), lost},
		"its start":            {sessionStart(loss+10, "resume"), wantIn(domain.StateStarting, loss+10), wantIn(domain.StateStarting, loss+10)},
		"a list with it":       {poll(loss+10, "busy"), wantIn(domain.StateWorking, loss+10), wantIn(domain.StateWorking, loss+10)},
		"no list again":        {unheard(loss + 90000), nobodyLooked, lost},
		"a hook from the loss": {hook(loss, "PermissionRequest"), nobodyLooked, lost},
		"a hook from before":   {hook(loss-10, "PermissionRequest"), nobodyLooked, lost},
		"a line from the loss": {status(loss), nobodyLooked, lost},
	} {
		t.Run(name, func(t *testing.T) {
			working := knownPID(sessionIn(domain.StateWorking, 10))
			for how, got := range map[string]struct {
				loss domain.Absent
				want outcome
			}{
				"nobody could look":  {unheard(loss), tc.wantUnheard},
				"a list had it gone": {absent(loss), tc.wantMissed},
			} {
				if s := outcomeOf(domain.Apply(domain.Apply(working, got.loss), tc.event)); !s.equal(got.want) {
					t.Errorf("%s: got %v, want %v", how, s, got.want)
				}
			}
		})
	}
}

// The end can wait in the spool while lists already lack the session.
func TestApply_AnEndThatOnlyAbsencesHaveOvertaken(t *testing.T) {
	const day = 86400
	end := sessionEnd(20, "logout")
	ended, lost := wantEnded(20, "logout"), wantLost(50)
	onB := func(o outcome) outcome { o.Dir = dirB; return o }
	resumed := func(sec int) domain.Hook { return hookFrom(newPID, sessionStart(sec, "resume")) }
	for name, tc := range map[string]struct {
		events []domain.Event
		want   outcome
	}{
		"before the list that lacks it": {[]domain.Event{end, absent(50)}, ended},
		"after it":                      {[]domain.Event{absent(50), end}, ended},
		"after several":                 {[]domain.Event{absent(50), absent(55), end, absent(60)}, ended},
		"after one that was too early for a loss":                        {[]domain.Event{absent(25), end, absent(50)}, ended},
		"after a day without a list":                                     {[]domain.Event{unheard(day + 20), end}, ended},
		"from the moment it was last seen":                               {[]domain.Event{absent(50), sessionEnd(10, "logout")}, wantEnded(10, "logout")},
		"with an unnamed process":                                        {[]domain.Event{absent(50), hookFrom(0, end)}, ended},
		"while it waited for its user":                                   {[]domain.Event{hook(15, "PermissionRequest"), absent(25), end}, ended},
		"in the background":                                              {[]domain.Event{liveBackground(12, "working", "busy"), absent(50), end}, ended},
		"parked since":                                                   {[]domain.Event{background(30, "done"), absent(50), end}, wantIn(domain.StateParked, 30)},
		"its process resumed it since":                                   {[]domain.Event{resumed(30), absent(50), end}, wantLost(50)},
		"another hook since":                                             {[]domain.Event{hook(30, "Stop"), absent(50), end}, lost},
		"a list with its process since":                                  {[]domain.Event{poll(30, "busy"), absent(50), end}, lost},
		"a process on another account ended":                             {[]domain.Event{absent(50), beside(end)}, lost},
		"a hook in a subagent":                                           {[]domain.Event{absent(50), inSubagent(end)}, lost},
		"resumed, and listed before the end is heard":                    {[]domain.Event{absent(50), pollFrom(newPID, startedAt(25, poll(51, "busy"))), end}, wantIn(domain.StateWorking, 51)},
		"resumed, and heard of after the end":                            {[]domain.Event{absent(50), end, resumed(25)}, wantIn(domain.StateStarting, 25)},
		"resumed on another account, and listed before the end is heard": {[]domain.Event{absent(50), beside(poll(51, "busy")), end}, onB(wantIn(domain.StateWorking, 51))},
		"resumed on another account, and heard of after the end":         {[]domain.Event{absent(50), end, beside(resumed(25))}, onB(wantIn(domain.StateStarting, 25))},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(applyAll(fresh(), hook(10, "UserPromptSubmit")), tc.events...)

			if got := outcomeOf(s); !got.equal(tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNewSession(t *testing.T) {
	want := domain.Session{
		ID: sid, Dir: dirA, State: domain.StateStarting,
		StateAt: at(5), StartedAt: at(5), LastSeenAt: at(5), LastActivityAt: at(5),
	}
	if got := domain.NewSession(sid, dirA, at(5)); !reflect.DeepEqual(got, want) {
		t.Errorf("NewSession = %+v, want %+v", got, want)
	}
}

func TestApply_NilEventChangesNothing(t *testing.T) {
	s := sessionIn(domain.StateWorking, 10)
	if got := domain.Apply(s, nil); !reflect.DeepEqual(got, s) {
		t.Errorf("Apply(s, nil) = %+v, want %+v", got, s)
	}
}

func TestApply_LastSeenAt(t *testing.T) {
	seenAt := func(s domain.Session, sec int) domain.Session {
		s.LastSeenAt = at(sec)
		return s
	}
	tests := []struct {
		name  string
		start domain.Session
		event domain.Event
		want  time.Time
	}{
		{"hook moves it forward", fresh(), hook(20, "Stop"), at(20)},
		{"poll moves it forward", fresh(), poll(20, "busy"), at(20)},
		{"status line moves it forward", fresh(), status(20), at(20)},
		{"stale event still counts as a sighting", sessionIn(domain.StateWorking, 30), poll(20, "idle"), at(20)},
		{"event before the end still counts as a sighting", endedAt(30), hook(20, "PostToolUse"), at(20)},
		{"hook after the end still counts as a sighting", endedAt(20), hook(30, "Stop"), at(30)},
		{"another process's end after the end as well", knownPID(endedAt(20)), hookFrom(newPID, sessionEnd(30, "other")), at(30)},
		{"older event never moves it back", seenAt(fresh(), 40), hook(20, "Stop"), at(40)},
		{"absence is not a sighting", fresh(), absent(100), t0},
		{"its process in another account is a sighting", fresh(), pollOnB(poll(20, "busy")), at(20)},
		{"its old record in another account is none", fresh(), pollOnB(background(20, "stopped")), t0},
		{"its record in its own account is a sighting", fresh(), background(20, "blocked"), at(20)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.Apply(tc.start, tc.event).LastSeenAt; !got.Equal(tc.want) {
				t.Errorf("LastSeenAt = %s, want %s", sinceT0(got), sinceT0(tc.want))
			}
		})
	}
}

func TestApply_PreviousIsTheStateBeforeTheCurrentOne(t *testing.T) {
	s := domain.Apply(sessionIn(domain.StateWorking, 10), hook(20, "PreCompact"))
	if got := s.Previous(); got != domain.StateWorking {
		t.Errorf("after PreCompact, Previous() = %v, want working", got)
	}

	s = domain.Apply(s, hook(30, "PostCompact"))
	if got := s.Previous(); got != domain.StateCompacting {
		t.Errorf("after PostCompact, Previous() = %v, want compacting", got)
	}

	s = domain.Apply(s, poll(35, "busy"))
	if got := s.Previous(); got != domain.StateCompacting {
		t.Errorf("after a poll that changes nothing, Previous() = %v, want compacting", got)
	}
}

func metrics(costUSD float64) domain.Metrics {
	return domain.Metrics{
		Model: "Opus 5.5", ModelID: "claude-opus-5-5", Effort: "high",
		ContextPct: 42, ContextSize: 1_000_000, ContextUsed: 420_000,
		CostUSD: costUSD, LinesAdded: 120, LinesRemoved: 30, CacheHitRatio: 0.8,
	}
}

func TestApply_StatusLine(t *testing.T) {
	t.Run("records metrics, name, project and time", func(t *testing.T) {
		st := status(20)
		st.Name, st.ProjectDir, st.Metrics = "refactor", "/src/app", metrics(1.25)

		s := domain.Apply(fresh(), st)
		if s.Metrics != st.Metrics || s.Name != "refactor" || s.ProjectDir != "/src/app" || !s.LastStatusAt.Equal(at(20)) {
			t.Errorf("got metrics %+v, name %q, project %q, last status %s",
				s.Metrics, s.Name, s.ProjectDir, sinceT0(s.LastStatusAt))
		}
	})

	t.Run("keeps the known name and project when the line has none", func(t *testing.T) {
		first := status(10)
		first.Name, first.ProjectDir = "refactor", "/src/app"

		s := domain.Apply(domain.Apply(fresh(), first), status(20))
		if s.Name != "refactor" || s.ProjectDir != "/src/app" {
			t.Errorf("name %q, project %q; want refactor, /src/app", s.Name, s.ProjectDir)
		}
	})

	t.Run("an older status line does not replace a newer one", func(t *testing.T) {
		newer, older := status(20), status(10)
		newer.Metrics, older.Metrics = metrics(2), metrics(1)
		newer.Name, older.Name = "newer", "older"

		s := domain.Apply(domain.Apply(fresh(), newer), older)
		if s.Metrics != newer.Metrics || s.Name != "newer" || !s.LastStatusAt.Equal(at(20)) {
			t.Errorf("got cost %v, name %q, last status %s; want the newer line at 20s",
				s.Metrics.CostUSD, s.Name, sinceT0(s.LastStatusAt))
		}
	})

	t.Run("metrics update even when the state is newer", func(t *testing.T) {
		st := status(20)
		st.Metrics = metrics(1.25)

		s := domain.Apply(sessionIn(domain.StateWorking, 30), st)
		if s.Metrics != st.Metrics || !s.LastStatusAt.Equal(at(20)) {
			t.Errorf("got metrics %+v, last status %s", s.Metrics, sinceT0(s.LastStatusAt))
		}
	})

	t.Run("a status line from before the end changes nothing", func(t *testing.T) {
		st := status(20)
		st.Name, st.Metrics = "late", metrics(1.25)

		s := domain.Apply(endedAt(30), st)
		if s.Metrics != (domain.Metrics{}) || s.Name != "" || !s.LastStatusAt.IsZero() {
			t.Errorf("got metrics %+v, name %q, last status %s", s.Metrics, s.Name, sinceT0(s.LastStatusAt))
		}
	})
}

func TestApply_PollFills(t *testing.T) {
	t.Run("kind, process, name and project", func(t *testing.T) {
		p := liveBackground(20, "working", "busy")
		p.Name, p.Cwd = "nightly-triage", "/src/app"

		s := domain.Apply(fresh(), p)
		if s.Kind != domain.KindBackground || s.PID != pid || s.Name != "nightly-triage" || s.ProjectDir != "/src/app" {
			t.Errorf("kind %v, pid %d, name %q, project %q", s.Kind, s.PID, s.Name, s.ProjectDir)
		}
	})

	t.Run("keeps the known process and name when the poll has none", func(t *testing.T) {
		first := liveBackground(10, "working", "busy")
		first.Name = "refactor"

		s := domain.Apply(domain.Apply(fresh(), first), background(20, "done"))
		if s.PID != pid || s.Name != "refactor" {
			t.Errorf("pid %d, name %q; want %d, refactor", s.PID, s.Name, pid)
		}
	})

	t.Run("cwd fills only an empty project", func(t *testing.T) {
		st := status(10)
		st.ProjectDir = "/src/app"
		p := poll(20, "busy")
		p.Cwd = "/src/app/internal"

		s := domain.Apply(domain.Apply(fresh(), st), p)
		if s.ProjectDir != "/src/app" {
			t.Errorf("project %q, want /src/app", s.ProjectDir)
		}
	})

	t.Run("an earlier process start replaces StartedAt", func(t *testing.T) {
		p := poll(20, "busy")
		p.StartedAt = at(-300)

		if got := domain.Apply(fresh(), p).StartedAt; !got.Equal(at(-300)) {
			t.Errorf("StartedAt %s, want -5m0s", sinceT0(got))
		}
	})

	t.Run("a later or missing process start keeps StartedAt", func(t *testing.T) {
		later := poll(20, "busy")
		later.StartedAt = at(5)

		s := domain.Apply(domain.Apply(fresh(), later), poll(25, "busy"))
		if !s.StartedAt.Equal(t0) {
			t.Errorf("StartedAt %s, want 0s", sinceT0(s.StartedAt))
		}
	})

	t.Run("a stale poll fills nothing", func(t *testing.T) {
		p := liveBackground(20, "working", "busy")
		p.Name, p.Cwd, p.StartedAt = "old", "/old", at(-300)

		s := domain.Apply(sessionIn(domain.StateWorking, 30), p)
		if s.Kind != domain.KindInteractive || s.PID != 0 || s.Name != "" || s.ProjectDir != "" || !s.StartedAt.Equal(t0) {
			t.Errorf("kind %v, pid %d, name %q, project %q, started %s",
				s.Kind, s.PID, s.Name, s.ProjectDir, sinceT0(s.StartedAt))
		}
	})
}

func TestApply_HookFillsPID(t *testing.T) {
	tests := []struct {
		name   string
		start  domain.Session
		events []domain.Event
		want   int
	}{
		{"a hook with a pid fills it", fresh(), []domain.Event{hook(10, "UserPromptSubmit")}, pid},
		{"a subagent hook fills it too", fresh(), []domain.Event{inSubagent(preToolUse(10, "Bash"))}, pid},
		{
			"a hook from a new process replaces it", fresh(),
			[]domain.Event{poll(5, "busy"), hookFrom(newPID, sessionStart(10, "resume"))},
			newPID,
		},
		{
			"a hook without a pid keeps the known one", fresh(),
			[]domain.Event{poll(5, "busy"), hookFrom(0, hook(10, "Stop"))},
			pid,
		},
		{"a stale hook fills nothing", sessionIn(domain.StateWorking, 30), []domain.Event{hook(20, "Stop")}, 0},
		{"a hook after the end fills nothing", endedAt(20), []domain.Event{hook(30, "UserPromptSubmit")}, 0},
		{
			"the SessionStart that reopens fills it", endedAt(20),
			[]domain.Event{hookFrom(newPID, sessionStart(30, "resume"))},
			newPID,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.start
			for _, e := range tc.events {
				s = domain.Apply(s, e)
			}
			if s.PID != tc.want {
				t.Errorf("PID = %d, want %d", s.PID, tc.want)
			}
		})
	}
}

// Fuzzing decodes the input into a sequence of small events, fuzzEventSize
// bytes each: event type, time in seconds after t0, two selectors, flags and
// a process start time, which picks a subagent hook's agent ID instead. Times
// go up to 255 s, or a day and 255 s, and arrive in any order, so the sequences
// cover stale, duplicate and out-of-order delivery as well as both sides of the
// heartbeat grace and of the time until a session is given up.
const fuzzEventSize = 6

const (
	fuzzOnB = 1 << iota
	fuzzLiveProcess
	fuzzSubagent
	fuzzBackground
	fuzzNamed
	fuzzNewProcess
	fuzzDayLater
)

var (
	fuzzHooks = []string{
		"SessionStart", "UserPromptSubmit", "PermissionRequest", "Notification", "PreToolUse",
		"PostToolUse", "Stop", "StopFailure", "PreCompact", "PostCompact",
		"SubagentStart", "SubagentStop", "SessionEnd", "TeammateIdle",
	}
	fuzzNotifications = []string{
		"permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input", "idle_prompt", "auth_success", "",
		"quota_auto_resume_stale",
	}
	fuzzSources    = []string{"startup", "resume", "clear", "compact", "fork", ""}
	fuzzTools      = []string{"AskUserQuestion", "Bash", ""}
	fuzzStatuses   = []string{"busy", "waiting", "idle", "paused", ""}
	fuzzBgStates   = []string{"working", "blocked", "done", "failed", "stopped", "queued", ""}
	fuzzWaitingFor = []string{"permission prompt", "input needed", ""}
	fuzzReasons    = []string{"clear", "resume", "logout", "prompt_input_exit", "other", ""}
	fuzzAgents     = []string{"agent-7", "agent-8", "agent-9"}

	// fuzzAnswers are the hooks after which no earlier prompt is open.
	fuzzAnswers = []string{"UserPromptSubmit", "Stop", "StopFailure", "PreCompact", "SessionEnd"}
)

type timedEvent struct {
	at    time.Time
	event domain.Event
}

func pick(options []string, b byte) string { return options[int(b)%len(options)] }

func fuzzEvents(data []byte) []timedEvent {
	events := make([]timedEvent, 0, len(data)/fuzzEventSize)
	for ; len(data) >= fuzzEventSize; data = data[fuzzEventSize:] {
		kind, when, first, second, flags, started := data[0], at(int(data[1])), data[2], data[3], data[4], data[5]

		if flags&fuzzDayLater != 0 {
			when = when.Add(domain.UnheardAfter)
		}
		dir := dirA
		if flags&fuzzOnB != 0 {
			dir = dirB
		}
		processID := 0
		switch {
		case flags&fuzzLiveProcess == 0:
		case flags&fuzzNewProcess != 0:
			processID = newPID
		default:
			processID = pid
		}
		name := ""
		if flags&fuzzNamed != 0 {
			name = "refactor"
		}

		var e domain.Event
		switch kind % 4 {
		case 0:
			h := domain.Hook{
				At: when, Dir: dir, Session: sid, PID: processID, Name: pick(fuzzHooks, first),
				Source:           pick(fuzzSources, second),
				Reason:           pick(fuzzReasons, second),
				NotificationType: pick(fuzzNotifications, second),
				ToolName:         pick(fuzzTools, second>>4),
			}
			if flags&fuzzSubagent != 0 {
				h.AgentID = pick(fuzzAgents, started)
			}
			e = h
		case 1:
			p := domain.Poll{
				At: when, Dir: dir, Session: sid, PID: processID, Name: name,
				Status: pick(fuzzStatuses, first), WaitingFor: pick(fuzzWaitingFor, first>>4),
				BgState: pick(fuzzBgStates, second), Cwd: "/src/app",
			}
			if flags&fuzzBackground != 0 {
				p.Kind = domain.KindBackground
			}
			if started != 0 {
				p.StartedAt = at(int(started))
			}
			e = p
		case 2:
			e = domain.Absent{At: when, Dir: dir, Session: sid, Unheard: flags&fuzzNamed != 0}
		default:
			e = domain.Status{At: when, Dir: dir, Session: sid, PID: processID, Name: name, Metrics: metrics(float64(first))}
		}
		events = append(events, timedEvent{at: when, event: e})
	}
	return events
}

func FuzzApply(f *testing.F) {
	// Seeds: a prompt answered and a late PostToolUse after SessionEnd; a
	// compaction with subagents; a permission prompt and a question, a late
	// prompt between them, and the session in another process; a lost session
	// that a live poll brings back; a wait for Enter whose notification and end
	// each come in after a newer list; that notification for a session listed as
	// failed.
	f.Add([]byte{
		0, 70, 1, 0, 0, 0, 0, 80, 2, 0, 0, 0, 0, 100, 12, 4, 0, 0, 0, 90, 5, 0, 0, 0, 1, 100, 0, 0, fuzzLiveProcess, 0,
	})
	f.Add([]byte{
		0, 70, 10, 0, 0, 0, 0, 72, 10, 0, fuzzSubagent, 0, 0, 75, 8, 0, 0, 0,
		1, 76, 0, 0, fuzzLiveProcess, 30, 0, 80, 9, 0, 0, 0, 0, 82, 11, 0, fuzzSubagent, 0,
	})
	// A session that nobody could look at, and its next hooks; then one whose next
	// hook comes in after a newer list.
	f.Add([]byte{
		3, 64, 0, 0, 0, 0, 2, 120, 0, 0, fuzzNamed | fuzzDayLater, 0,
		0, 130, 2, 16, fuzzLiveProcess | fuzzDayLater, 0, 0, 140, 12, 4, fuzzDayLater, 0,
	})
	f.Add([]byte{2, 97, 0, 0, fuzzNamed | fuzzDayLater, 0, 1, 200, 3, 0, fuzzDayLater, 0, 0, 98, 6, 0, fuzzDayLater, 0})
	f.Add([]byte{
		0, 70, 2, 16, fuzzLiveProcess, 0, 0, 80, 4, 0, fuzzLiveProcess, 0, 0, 75, 2, 16, fuzzLiveProcess, 0,
		1, 85, 1, 0, fuzzLiveProcess, 0, 1, 90, 1, 0, fuzzLiveProcess | fuzzNewProcess, 0, 0, 95, 2, 16, fuzzSubagent, 0,
	})
	// A background session whose subagents stop and start around its end, and its
	// next process.
	f.Add([]byte{
		1, 66, 0, 0, fuzzLiveProcess | fuzzBackground, 0, 0, 70, 10, 0, fuzzSubagent, 0, 0, 72, 10, 0, fuzzSubagent, 1, 0, 74, 10, 0, fuzzSubagent, 2,
		0, 90, 12, 4, 0, 0, 0, 85, 11, 0, fuzzSubagent, 0, 0, 95, 11, 0, fuzzSubagent, 1, 0, 96, 10, 0, fuzzSubagent, 0,
		1, 100, 0, 0, fuzzLiveProcess | fuzzNewProcess | fuzzBackground, 0,
	})
	f.Add([]byte{3, 64, 0, 0, 0, 0, 2, 90, 0, 0, 0, 0, 2, 120, 0, 0, 0, 0, 1, 130, 2, 0, fuzzLiveProcess | fuzzOnB, 0})
	f.Add([]byte{
		0, 70, 1, 0, fuzzLiveProcess, 0, 0, 80, 7, 0, fuzzLiveProcess, 0, 1, 92, 2, 0, fuzzLiveProcess, 0,
		0, 90, 3, 7, fuzzLiveProcess, 0, 1, 100, 2, 0, fuzzLiveProcess, 0, 0, 95, 1, 0, fuzzLiveProcess, 0,
	})
	f.Add([]byte{1, 90, 4, 3, fuzzBackground, 0, 0, 80, 3, 7, 0, 0})
	// A session that a list lacked, whose end and next start come in after that.
	f.Add([]byte{
		3, 64, 0, 0, 0, 0, 2, 120, 0, 0, 0, 0, 0, 100, 12, 4, fuzzLiveProcess, 0, 0, 110, 0, 1, fuzzLiveProcess | fuzzNewProcess, 0,
	})
	// A session resumed on another account while its first process idles: the second
	// one asks, the first one is listed, says that it idles and draws its status
	// line, and the second one ends.
	const second = fuzzLiveProcess | fuzzNewProcess | fuzzOnB
	f.Add([]byte{
		0, 70, 6, 0, fuzzLiveProcess, 0, 1, 72, 2, 0, fuzzLiveProcess, 60, 0, 80, 0, 1, second, 0, 0, 84, 2, 16, second, 0,
		1, 90, 2, 0, fuzzLiveProcess, 60, 1, 91, 1, 0, second, 79, 0, 130, 3, 4, fuzzLiveProcess, 0, 3, 132, 0, 0, fuzzLiveProcess, 0,
		1, 135, 2, 0, fuzzLiveProcess, 60, 0, 140, 12, 4, second, 0,
	})
	// The same, with the second one at work and then gone from its account's list.
	f.Add([]byte{
		0, 70, 1, 0, fuzzLiveProcess, 0, 1, 80, 0, 0, second | fuzzBackground, 75, 0, 82, 10, 0, second | fuzzSubagent, 0,
		1, 170, 1, 0, fuzzLiveProcess, 60, 2, 172, 0, 0, fuzzOnB, 0, 1, 180, 0, 0, second | fuzzBackground, 75, 0, 190, 11, 0, second | fuzzSubagent, 0,
	})

	restored := domain.NewSession(sid, dirA, at(64))
	restored.State, restored.Kind, restored.PID = domain.StateError, domain.KindBackground, pid

	f.Fuzz(func(t *testing.T, data []byte) {
		for _, s := range []domain.Session{domain.NewSession(sid, dirA, at(64)), restored.PresumeExited()} {
			for _, te := range fuzzEvents(data) {
				next := domain.Apply(s, te.event)
				checkInvariants(t, s, te, next)
				s = next
			}
		}
	})
}

func checkInvariants(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()

	if checkBeside(t, before, te, after) {
		return
	}
	if endsLate(before, te) {
		if !outcomeOf(after).equal(outcome{State: domain.StateEnded, StateAt: te.at, Dir: before.Dir, EndedAt: te.at, EndReason: after.EndReason}) ||
			!domain.ObservedAt(after).Equal(te.at) || !after.Exited || after.LastSeenAt.Before(before.LastSeenAt) || after.LastSeenAt.After(te.at) {
			t.Fatalf("%#v, which only absences had overtaken, changed\n%+v\ninto\n%+v", te.event, before, after)
		}
		return
	}
	if onlySighting(before, te) {
		unchanged := knowingWhatAListTells(before, te, after)
		unchanged.LastSeenAt, unchanged.LastActivityAt = after.LastSeenAt, after.LastActivityAt
		if h, isHook := te.event.(domain.Hook); isHook && slices.Contains([]string{"SubagentStart", "SubagentStop"}, h.Name) {
			unchanged = unchanged.WithSubagentIDs(after.SubagentIDs())
		}
		if !reflect.DeepEqual(after, unchanged) {
			t.Fatalf("%#v on an ended session changed\n%+v\ninto\n%+v", te.event, before, after)
		}
	}
	if after.LastSeenAt.Before(before.LastSeenAt) || after.StateAt.Before(before.StateAt) ||
		domain.ObservedAt(after).Before(domain.ObservedAt(before)) {
		t.Fatalf("%#v moved time back: LastSeenAt %s -> %s, StateAt %s -> %s, observed %s -> %s", te.event,
			sinceT0(before.LastSeenAt), sinceT0(after.LastSeenAt), sinceT0(before.StateAt), sinceT0(after.StateAt),
			sinceT0(domain.ObservedAt(before)), sinceT0(domain.ObservedAt(after)))
	}
	if stateGuard, accountGuard := staleness(before, te); te.at.Before(stateGuard) && after.State != before.State {
		t.Fatalf("%#v older than %s changed the state from %v to %v", te.event, sinceT0(stateGuard), before.State, after.State)
	} else if te.at.Before(accountGuard) && (after.Dir != before.Dir || after.PID != before.PID) {
		t.Fatalf("%#v older than %s moved the session from %s/%d to %s/%d", te.event, sinceT0(accountGuard),
			before.Dir, before.PID, after.Dir, after.PID)
	}
	if before.State == domain.StateError && after.State == domain.StateIdle {
		t.Fatalf("%#v cleared an error without a new turn", te.event)
	}
	if (after.State == domain.StateEnded) == after.EndedAt.IsZero() || (after.Lost && after.State != domain.StateEnded) {
		t.Fatalf("%#v left state %v with EndedAt %s, Lost %t", te.event, after.State, sinceT0(after.EndedAt), after.Lost)
	}
	if h, isHook := te.event.(domain.Hook); isHook && before.State != domain.StateNeedsYou && after.State == domain.StateNeedsYou &&
		(after.WaitReason == "" || h.AgentID != "" || !slices.Contains([]string{"PermissionRequest", "PreToolUse", "Notification"}, h.Name)) {
		t.Fatalf("%#v moved the session from %v to needs_you, waiting for %q", te.event, before.State, after.WaitReason)
	}
	if after.WaitReason != "" && after.State != domain.StateNeedsYou {
		t.Fatalf("%#v left state %v with wait reason %q", te.event, after.State, after.WaitReason)
	}
	checkWait(t, before, te, after)
	checkActivity(t, before, te, after)
	checkExited(t, before, te, after)
	if after.Subagents < 0 || (after.State == domain.StateEnded && after.Subagents != 0) {
		t.Fatalf("%#v left %d subagents in state %v", te.event, after.Subagents, after.State)
	}
}

// knowingWhatAListTells returns before with the other process that after knows, if
// te is a list of another account: nothing else tells an ended session of it.
func knowingWhatAListTells(before domain.Session, te timedEvent, after domain.Session) domain.Session {
	switch te.event.(type) {
	case domain.Poll, domain.Absent:
		if dirOf(te.event) != before.Dir {
			return before.KnowingBeside(after)
		}
	default:
	}
	return before
}

// checkWait holds what a session waits on to a session that needs its user and
// runs, and the time to one from which it has needed them. Only the session's
// own prompts set either, to the prompt's tool and time.
func checkWait(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()
	h, isHook := te.event.(domain.Hook)
	checkWaitingSince(t, before, te, after)
	if isHook && h.AgentID == "" && h.At.After(before.WaitSince) && !after.WaitSince.IsZero() &&
		(h.StartsProcess() || slices.Contains(fuzzAnswers, h.Name)) {
		t.Fatalf("%#v, after the prompt at %s, left the session waiting on %q", te.event, sinceT0(before.WaitSince), after.WaitTool)
	}
	if after.WaitTool == "" && after.WaitSince.IsZero() {
		return
	}
	if contradicts(te.event, before) {
		t.Fatalf("%#v left the session waiting on %q since %s", te.event, after.WaitTool, sinceT0(after.WaitSince))
	}
	if after.WaitSince.Before(domain.UnclearUntil(after)) {
		t.Fatalf("%#v left the session waiting on %q since %s, while another prompt may be the open one until %s", te.event,
			after.WaitTool, sinceT0(after.WaitSince), sinceT0(domain.UnclearUntil(after)))
	}
	if after.State != domain.StateNeedsYou || after.Exited {
		t.Fatalf("%#v left a session in state %v, exited %t, waiting on %q since %s", te.event,
			after.State, after.Exited, after.WaitTool, sinceT0(after.WaitSince))
	}
	if after.WaitSince.Before(after.StateAt) {
		t.Fatalf("%#v left a session waiting on %q since %s, before it needed its user at %s", te.event,
			after.WaitTool, sinceT0(after.WaitSince), sinceT0(after.StateAt))
	}
	if after.WaitTool == before.WaitTool && after.WaitSince.Equal(before.WaitSince) {
		if before.PID > 0 && after.PID != before.PID && !domain.StartedUnnamed(before) && !te.at.Equal(before.WaitSince) {
			t.Fatalf("%#v left the session waiting on %q, which process %d asked and not %d", te.event,
				after.WaitTool, before.PID, after.PID)
		}
		return
	}
	asks := isHook && h.AgentID == "" &&
		(h.Name == "PermissionRequest" || h.Name == "PreToolUse" && h.ToolName == "AskUserQuestion")
	if !asks || after.WaitTool != h.ToolName || !after.WaitSince.Equal(h.At) || h.At.Before(before.WaitSince) {
		t.Fatalf("%#v changed what the session waits on from %q since %s to %q since %s", te.event,
			before.WaitTool, sinceT0(before.WaitSince), after.WaitTool, sinceT0(after.WaitSince))
	}
}

// checkWaitingSince holds a session that needs its user to a wait no older than
// any prompt it hears of, whoever asks, and has a finished tool leave it as it is
// when each such wait has a hook of its own.
func checkWaitingSince(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()
	if after.State != domain.StateNeedsYou {
		return
	}
	h, isHook := te.event.(domain.Hook)
	question := h.ToolName == "AskUserQuestion"
	asks := isHook && (h.Name == "PermissionRequest" && !question || h.Name == "PreToolUse" && question)
	if asks && after.WaitingSince().Before(h.At) {
		t.Fatalf("%#v left the session waiting since %s, before this prompt", te.event, sinceT0(after.WaitingSince()))
	}
	if after.StateAt.Equal(before.StateAt) && after.WaitingSince().Before(before.WaitingSince()) ||
		isHook && h.Name == "PostToolUse" && before.WaitReason != "" && !after.WaitingSince().Equal(before.WaitingSince()) {
		t.Fatalf("%#v moved the wait from since %s to since %s", te.event, sinceT0(before.WaitingSince()), sinceT0(after.WaitingSince()))
	}
}

// contradicts reports whether e, dated no earlier than the prompt that s waits
// on, says that this prompt is not, or may not be, the one that is open.
func contradicts(e domain.Event, s domain.Session) bool {
	if s.WaitSince.IsZero() {
		return false
	}
	switch e := e.(type) {
	case domain.Hook:
		return e.AgentID != "" && !e.At.Before(s.WaitSince) &&
			(e.Name == "PermissionRequest" || e.Name == "PreToolUse" && e.ToolName == "AskUserQuestion")
	case domain.Poll:
		if e.At.Before(s.WaitSince) || e.PID == 0 && e.Dir != s.Dir {
			return false
		}
		return e.PID == 0 || e.StartedAt.After(s.WaitSince) || e.Status == "busy" || e.Status == "idle" ||
			e.Kind == domain.KindBackground && e.BgState == "blocked" && e.Status != "waiting" ||
			e.Status == "waiting" && e.WaitingFor == "input needed" && s.WaitTool != "AskUserQuestion"
	default:
		return false
	}
}

// checkActivity holds LastActivityAt to the session's own events: it never
// goes back, never passes the last sighting, and stays where it is on an
// absence and on a poll that leaves the state alone.
func checkActivity(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()
	if after.LastActivityAt.Before(before.LastActivityAt) || after.LastActivityAt.After(after.LastSeenAt) {
		t.Fatalf("%#v moved the last activity from %s to %s, last seen at %s", te.event,
			sinceT0(before.LastActivityAt), sinceT0(after.LastActivityAt), sinceT0(after.LastSeenAt))
	}
	_, isPoll := te.event.(domain.Poll)
	_, isAbsent := te.event.(domain.Absent)
	if (isAbsent || isPoll && after.State == before.State) && !after.LastActivityAt.Equal(before.LastActivityAt) {
		t.Fatalf("%#v, no activity, moved the last activity from %s to %s", te.event,
			sinceT0(before.LastActivityAt), sinceT0(after.LastActivityAt))
	}
}

// checkExited holds Exited to the states a session without a process can be
// in, and a presumed exit to a failed session it was presumed of. It keeps a
// stale event from clearing Exited and an absence from changing what it is
// known of, and has a hook that clears it bring the process ID it leaves.
func checkExited(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()
	switch after.State {
	case domain.StateEnded:
		if !after.Exited {
			t.Fatalf("%#v left an ended session running", te.event)
		}
	case domain.StateError, domain.StateParked:
	default:
		if after.Exited {
			t.Fatalf("%#v left a session exited in state %v", te.event, after.State)
		}
	}
	if _, newest := staleness(before, te); te.at.Before(newest) && before.Exited && !after.Exited {
		t.Fatalf("%#v older than %s cleared Exited", te.event, sinceT0(newest))
	}
	if after.ExitPresumed() && (!before.ExitPresumed() || !after.Exited || after.State != domain.StateError) {
		t.Fatalf("%#v left an exit presumed, exited %t in state %v; presumed before: %t",
			te.event, after.Exited, after.State, before.ExitPresumed())
	}
	if _, isAbsent := te.event.(domain.Absent); isAbsent && before.Exited && !before.ExitPresumed() && after != knowingWhatAListTells(before, te, after) {
		t.Fatalf("%#v changed an exited session\n%+v\ninto\n%+v", te.event, before, after)
	}
	if h, isHook := te.event.(domain.Hook); isHook && before.Exited && !after.Exited && after.PID != h.PID {
		t.Fatalf("%#v left a session that runs again in process %d", te.event, after.PID)
	}
}

// endsLate reports whether te ends before's process and was overtaken by absences
// alone: what comes in then counts from its own time on.
func endsLate(before domain.Session, te timedEvent) bool {
	h, isHook := te.event.(domain.Hook)
	_, newest := staleness(before, te)
	return isHook && h.Name == "SessionEnd" && h.AgentID == "" && h.Dir == before.Dir &&
		te.at.Before(newest) && !te.at.Before(before.LastSeenAt)
}

// onlySighting reports whether the rules let te change nothing about an
// ended session but when it was last seen and last active, and which subagents
// its next process may run: anything from before the end, and any hook other
// than the session's own SessionStart.
func onlySighting(before domain.Session, te timedEvent) bool {
	if before.State != domain.StateEnded {
		return false
	}
	if !te.at.After(before.EndedAt) {
		return true
	}
	// Nobody could look at it, and the event shows that it runs.
	if before.EndReason == "no sign for 24 hours" {
		return false
	}
	h, isHook := te.event.(domain.Hook)
	return isHook && (h.Name != "SessionStart" || h.AgentID != "")
}

// staleness gives the times before which te may change neither the state
// nor the account and process. A status line is judged against StateAt for
// the state, but against the newest observation for the account. So is a hook of
// the session's own that begins or ends a wait for Enter, which no poll tells of.
func staleness(before domain.Session, te timedEvent) (state, account time.Time) {
	newest := before.StateAt
	if observed := domain.ObservedAt(before); observed.After(newest) {
		newest = observed
	}
	h, isHook := te.event.(domain.Hook)
	ofEnter := isHook && h.AgentID == "" && (before.WaitReason == "usage limit reset, press Enter to continue" ||
		h.Name == "Notification" && h.NotificationType == "quota_auto_resume_stale")
	if _, isStatus := te.event.(domain.Status); isStatus || ofEnter {
		return before.StateAt, newest
	}
	return newest, newest
}
