package domain_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/protocol"
)

func permissionRequest(sec int, tool string) domain.Hook {
	h := hook(sec, "PermissionRequest")
	h.ToolName = tool
	return h
}

func permissionRequestFor(sec int, tool, target string) domain.Hook {
	h := permissionRequest(sec, tool)
	h.ToolTarget = target
	return h
}

func postToolUse(sec int, tool string) domain.Hook {
	h := hook(sec, "PostToolUse")
	h.ToolName = tool
	return h
}

// assertWaitsOn checks that s needs its user, and for what since when.
func assertWaitsOn(t *testing.T, s domain.Session, tool string, since time.Time) {
	t.Helper()
	if s.State != domain.StateNeedsYou || s.WaitTool != tool || !s.WaitSince.Equal(since) {
		t.Errorf("%v, waiting on %q since %s; want needs_you, on %q since %s",
			s.State, s.WaitTool, sinceT0(s.WaitSince), tool, sinceT0(since))
	}
}

// assertWaitsOnNothing checks that s names neither a tool nor a time, and
// that it is in state.
func assertWaitsOnNothing(t *testing.T, s domain.Session, state domain.State) {
	t.Helper()
	if s.State != state || s.WaitTool != "" || !s.WaitSince.IsZero() {
		t.Errorf("%v, waiting on %q since %s; want %v, on nothing", s.State, s.WaitTool, sinceT0(s.WaitSince), state)
	}
}

func TestSession_APermissionRequestRecordsWhatItWaitsOn(t *testing.T) {
	s := applyAll(working(), permissionRequest(20, "Bash"))

	assertWaitsOn(t, s, "Bash", at(20))
}

// A hook without a tool's name, or with one too long to keep, still asks.
func TestSession_APermissionRequestForAnUnnamedToolKeepsNoOlderName(t *testing.T) {
	s := applyAll(working(), permissionRequest(20, "Bash"), permissionRequest(30, ""))

	assertWaitsOn(t, s, "", at(30))
}

func TestSession_ANewPromptReplacesTheOldOneAndItsTime(t *testing.T) {
	for name, tc := range map[string]struct {
		first, second domain.Hook
		tool          string
	}{
		"another permission":          {permissionRequest(20, "Bash"), permissionRequest(30, "Edit"), "Edit"},
		"the same tool again":         {permissionRequest(20, "Bash"), permissionRequest(30, "Bash"), "Bash"},
		"a question after a prompt":   {permissionRequest(20, "Bash"), preToolUse(30, "AskUserQuestion"), "AskUserQuestion"},
		"a permission after question": {preToolUse(20, "AskUserQuestion"), permissionRequest(30, "Bash"), "Bash"},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(working(), tc.first, tc.second)

			assertWaitsOn(t, s, tc.tool, at(30))
			if alone := applyAll(working(), tc.second); s.WaitReason != alone.WaitReason {
				t.Errorf("wait reason %q, want %q as for the second prompt alone", s.WaitReason, alone.WaitReason)
			}
			if !s.StateAt.Equal(at(20)) {
				t.Errorf("in its state since %s, want since the first prompt at %s", sinceT0(s.StateAt), sinceT0(at(20)))
			}
		})
	}
}

// Hooks run side by side, and one that could not be delivered is sent again
// later, so an event can come in after a newer one, or twice.
func TestSession_AnOlderPromptNeverReplacesANewerOne(t *testing.T) {
	bash, edit := permissionRequest(20, "Bash"), permissionRequest(30, "Edit")
	for name, events := range map[string][]domain.Event{
		"a permission":                     {edit, bash},
		"a question":                       {edit, preToolUse(20, "AskUserQuestion")},
		"the first prompt, a second time":  {bash, edit, bash},
		"the newest prompt, a second time": {bash, edit, edit},
		"after a later notification":       {edit, notification(36, "permission_prompt"), bash},
		"after a later poll":               {edit, waiting(36, "permission prompt"), bash},
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOn(t, applyAll(working(), events...), "Edit", at(30))
		})
	}
}

// A hook that comes in after a newer poll no longer says where the session
// stands. It still says what became of the prompt it is newer than, which the
// session must not go on naming.
func TestSession_AnOvertakenHookStillAnswersOrReplacesThePrompt(t *testing.T) {
	asked := applyAll(working(), permissionRequest(20, "Bash"), waiting(40, "permission prompt"))
	for name, tc := range map[string]struct {
		late  []domain.Event
		tool  string
		since time.Time
	}{
		"the next prompt":                      {[]domain.Event{permissionRequest(30, "Edit")}, "Edit", at(30)},
		"the next prompt, its process unnamed": {[]domain.Event{hookFrom(0, permissionRequest(30, "Edit"))}, "Edit", at(30)},
		"a question":                           {[]domain.Event{preToolUse(30, "AskUserQuestion")}, "AskUserQuestion", at(30)},
		"the tool's end":                       {[]domain.Event{postToolUse(30, "Bash")}, "", time.Time{}},
		"the user's next prompt":               {[]domain.Event{hook(30, "UserPromptSubmit")}, "", time.Time{}},
		"the end of the turn":                  {[]domain.Event{hook(30, "Stop")}, "", time.Time{}},
		"the end of the session":               {[]domain.Event{sessionEnd(30, "other")}, "", time.Time{}},
		"a failed turn":                        {[]domain.Event{hook(30, "StopFailure")}, "", time.Time{}},
		"a compaction":                         {[]domain.Event{hook(30, "PreCompact")}, "", time.Time{}},
		"a notification that it is idle":       {[]domain.Event{notification(30, "idle_prompt")}, "", time.Time{}},
		"a notification of another wait":       {[]domain.Event{notification(30, "elicitation_dialog")}, "", time.Time{}},
		"another start of the session":         {[]domain.Event{hookFrom(0, sessionStart(30, "resume"))}, "", time.Time{}},
		"a first start of the session":         {[]domain.Event{hookFrom(0, sessionStart(30, "startup"))}, "", time.Time{}},
		"another process's prompt":             {[]domain.Event{hookFrom(newPID, permissionRequest(30, "Edit"))}, "", time.Time{}},
		"another process's subagent":           {[]domain.Event{hookFrom(newPID, inSubagent(preToolUse(30, "Read")))}, "", time.Time{}},
		"another process, before the prompt":   {[]domain.Event{hookFrom(newPID, permissionRequest(15, "Edit"))}, "Bash", at(20)},
		"the next prompt before the answer":    {[]domain.Event{permissionRequest(30, "Edit"), postToolUse(25, "Bash")}, "Edit", at(30)},
		"the answer before the next prompt":    {[]domain.Event{postToolUse(25, "Bash"), permissionRequest(30, "Edit")}, "", time.Time{}},
		"a prompt and its answer, reversed":    {[]domain.Event{postToolUse(35, "Edit"), hook(34, "Stop"), permissionRequest(30, "Edit")}, "", time.Time{}},
		"a notification of the same wait":      {[]domain.Event{notification(26, "permission_prompt")}, "Bash", at(20)},
		"an answer from before the prompt":     {[]domain.Event{postToolUse(15, "Bash"), hook(18, "Stop")}, "Bash", at(20)},
		"the prompt itself, a second time":     {[]domain.Event{permissionRequest(20, "Bash")}, "Bash", at(20)},
		"a subagent's prompt":                  {[]domain.Event{inSubagent(permissionRequest(30, "Edit"))}, "", time.Time{}},
		"a subagent's older prompt":            {[]domain.Event{inSubagent(permissionRequest(15, "Edit"))}, "Bash", at(20)},
		"a tool that a subagent has used":      {[]domain.Event{inSubagent(postToolUse(30, "Bash"))}, "Bash", at(20)},
		"a hook that says nothing about it":    {[]domain.Event{hook(30, "TeammateIdle")}, "Bash", at(20)},
		"a compaction of the same process's":   {[]domain.Event{sessionStart(30, "compact")}, "Bash", at(20)},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(asked, tc.late...)

			assertWaitsOn(t, s, tc.tool, tc.since)
			if got, want := outcomeOf(s), outcomeOf(asked); !got.equal(want) || !domain.ObservedAt(s).Equal(at(40)) || s.PID != pid {
				t.Errorf("the session is %v in process %d, observed at %s; want %v in process %d, as before", got, s.PID, sinceT0(domain.ObservedAt(s)), want, pid)
			}
		})
	}
}

func TestSession_AnAnsweredPromptThatComesInLateSetsNothing(t *testing.T) {
	late := permissionRequest(20, "Bash")

	assertWaitsOnNothing(t, applyAll(working(), hook(30, "PostToolUse"), late), domain.StateWorking)
	assertWaitsOnNothing(t, applyAll(working(), late, hook(30, "PostToolUse"), late), domain.StateWorking)
	assertWaitsOnNothing(t, applyAll(working(), sessionEnd(30, "other"), late), domain.StateEnded)
	assertWaitsOnNothing(t, applyAll(working(), sessionEnd(30, "other"), permissionRequest(40, "Bash")), domain.StateEnded)
}

func TestSession_ANotificationKeepsWhatThePromptNamed(t *testing.T) {
	asked := applyAll(working(), permissionRequest(20, "Bash"))
	for name, e := range map[string]domain.Event{
		"a permission notification":   notification(26, "permission_prompt"),
		"an unrelated notification":   notification(26, "auth_success"),
		"a poll that finds it so":     waiting(26, "permission prompt"),
		"a poll that says little":     poll(26, "paused"),
		"a poll without a reason":     waiting(26, ""),
		"a record in another account": pollOnB(background(26, "done")),
		"a status line":               status(26),
		"an absence within grace":     absent(26),
		"a tool that asks nothing":    preToolUse(26, "Read"),
		"a poll at the prompt's own":  waiting(20, "permission prompt"),
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOn(t, domain.Apply(asked, e), "Bash", at(20))
		})
	}
}

// startedAt is p of a process that started at sec.
func startedAt(sec int, p domain.Poll) domain.Poll {
	p.StartedAt = at(sec)
	return p
}

// What the session waits on goes as soon as something says that it is not, or
// may not be, the prompt known: with a wait for another reason, and with a look
// at the list that no longer finds the process that asked.
func TestSession_AWaitForSomethingElseForgetsThePrompt(t *testing.T) {
	permission := applyAll(working(), permissionRequest(20, "Bash"))
	question := applyAll(working(), preToolUse(20, "AskUserQuestion"))
	for name, tc := range map[string]struct {
		asked domain.Session
		event domain.Event
		tool  string
	}{
		"a permission, and input is needed":             {permission, waiting(30, "input needed"), ""},
		"a permission, and the sandbox asks":            {permission, waiting(30, "sandbox request"), ""},
		"a permission, and a tool's dialog":             {permission, notification(30, "elicitation_dialog"), ""},
		"a permission, and an agent needs input":        {permission, notification(30, "agent_needs_input"), ""},
		"a permission for a tool without a name":        {applyAll(working(), permissionRequest(20, "")), waiting(30, "input needed"), ""},
		"a question, and input is needed":               {question, waiting(30, "input needed"), "AskUserQuestion"},
		"a question, and a permission":                  {question, waiting(30, "permission prompt"), "AskUserQuestion"},
		"a question, and an agent needs input":          {question, notification(30, "agent_needs_input"), "AskUserQuestion"},
		"a question, and the sandbox asks":              {question, waiting(30, "sandbox request"), ""},
		"listed without a process, in an unknown state": {permission, background(30, "resuming"), ""},
		"listed without a process, in the background":   {permission, background(30, "blocked"), ""},
		"listed as blocked, in an idle process":         {permission, liveBackground(30, "blocked", "idle"), ""},
		"listed as blocked, still on the permission":    {permission, blockedOn(30, "permission prompt"), "Bash"},
		"listed with a process younger than the prompt": {applyAll(fresh(), hookFrom(0, permissionRequest(20, "Bash"))), startedAt(25, waiting(30, "permission prompt")), ""},
		"listed with a process as old as the prompt":    {permission, startedAt(20, waiting(30, "permission prompt")), "Bash"},
	} {
		t.Run(name, func(t *testing.T) {
			s := domain.Apply(tc.asked, tc.event)
			if tc.tool == "" {
				assertWaitsOnNothing(t, s, domain.StateNeedsYou)
				return
			}
			assertWaitsOn(t, s, tc.tool, at(20))
		})
	}
}

// A poll is dated before Claude Code is asked for its list, so a hook can
// overtake it.
func TestSession_AnOvertakenPollForgetsAPromptItNoLongerFound(t *testing.T) {
	asked := applyAll(working(), permissionRequest(20, "Bash"), notification(40, "permission_prompt"))
	for name, tc := range map[string]struct {
		late domain.Poll
		gone bool
	}{
		"it was busy":                        {poll(30, "busy"), true},
		"it was idle":                        {poll(30, "idle"), true},
		"it had failed":                      {background(30, "failed"), true},
		"it waited for something else":       {waiting(30, "sandbox request"), true},
		"another process waited":             {pollFrom(newPID, waiting(30, "permission prompt")), true},
		"a younger process waited":           {startedAt(25, waiting(30, "permission prompt")), true},
		"it had no process":                  {background(30, "resuming"), true},
		"it waited":                          {waiting(30, "permission prompt"), false},
		"it did what no version here knows":  {poll(30, "paused"), false},
		"it was busy before the prompt":      {poll(15, "busy"), false},
		"another process before the prompt":  {pollFrom(newPID, poll(15, "busy")), false},
		"another account still had a record": {pollOnB(background(30, "done")), false},
	} {
		t.Run(name, func(t *testing.T) {
			s := domain.Apply(asked, tc.late)

			want := asked
			if tc.gone {
				want.WaitTool, want.WaitSince = "", time.Time{}
			}
			if s != want {
				t.Errorf("got\n%+v\nwant\n%+v", s, want)
			}
		})
	}
}

// Without a prompt of its own, a wait names no tool. The time it began is
// StateAt.
func TestSession_AWaitThatNoPromptNamedWaitsOnNothingKnown(t *testing.T) {
	for name, events := range map[string][]domain.Event{
		"a notification": {notification(26, "permission_prompt")},
		"a poll":         {waiting(26, "permission prompt")},
		"a poll after the answer to a prompt": {
			permissionRequest(20, "Bash"), hook(22, "PostToolUse"), waiting(26, "permission prompt"),
		},
		"a poll after another tool finished beside the prompt": {
			permissionRequest(20, "Bash"), postToolUse(22, "WebFetch"), waiting(26, "permission prompt"),
		},
		"a compaction that ends in the state it began in": {
			permissionRequest(20, "Bash"), hook(22, "PreCompact"), hook(26, "PostCompact"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOnNothing(t, applyAll(working(), events...), domain.StateNeedsYou)
		})
	}
}

func TestSession_LeavingNeedsYouClearsWhatItWaitedOn(t *testing.T) {
	asked := applyAll(working(), permissionRequest(20, "Bash"))
	for name, tc := range map[string]struct {
		event domain.Event
		want  domain.State
	}{
		"PostToolUse":                        {hook(30, "PostToolUse"), domain.StateWorking},
		"UserPromptSubmit":                   {hook(30, "UserPromptSubmit"), domain.StateWorking},
		"Stop":                               {hook(30, "Stop"), domain.StateIdle},
		"a notification that it is idle":     {notification(30, "idle_prompt"), domain.StateIdle},
		"StopFailure":                        {hook(30, "StopFailure"), domain.StateError},
		"PreCompact":                         {hook(30, "PreCompact"), domain.StateCompacting},
		"SessionEnd":                         {sessionEnd(30, "other"), domain.StateEnded},
		"a busy poll":                        {poll(30, "busy"), domain.StateWorking},
		"an idle poll":                       {poll(30, "idle"), domain.StateIdle},
		"its process gone, finished":         {background(30, "done"), domain.StateParked},
		"its process gone, at work":          {background(30, "working"), domain.StateWorking},
		"its process gone, failed":           {background(30, "failed"), domain.StateError},
		"its process gone, stopped":          {background(30, "stopped"), domain.StateEnded},
		"missing from the poll for too long": {absent(60), domain.StateEnded},
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOnNothing(t, domain.Apply(asked, tc.event), tc.want)
		})
	}
}

func TestSession_APermissionRequestRecordsItsTarget(t *testing.T) {
	s := applyAll(working(), permissionRequestFor(20, "Edit", `…\memory\notes.md`))

	assertWaitsOn(t, s, "Edit", at(20))
	if s.WaitTarget != `…\memory\notes.md` {
		t.Errorf("WaitTarget = %q, want the short target", s.WaitTarget)
	}
}

func TestSession_ANewPromptReplacesItsTarget(t *testing.T) {
	s := applyAll(working(),
		permissionRequestFor(20, "Edit", "…/a/first.go"),
		permissionRequestFor(30, "Write", "…/b/second.go"),
	)
	if s.WaitTarget != "…/b/second.go" {
		t.Errorf("WaitTarget = %q, want the newest prompt's target", s.WaitTarget)
	}

	// A newer prompt that names no target clears the one before it, as it does
	// the tool.
	cleared := applyAll(working(),
		permissionRequestFor(20, "Edit", "…/a/first.go"),
		permissionRequest(30, "Bash"),
	)
	if cleared.WaitTarget != "" {
		t.Errorf("WaitTarget = %q, want it cleared by a prompt with no target", cleared.WaitTarget)
	}
}

func TestSession_LeavingNeedsYouClearsTheTarget(t *testing.T) {
	asked := applyAll(working(), permissionRequestFor(20, "Edit", "…/memory/notes.md"))
	if asked.WaitTarget == "" {
		t.Fatal("the target was not recorded, so the test would prove nothing")
	}
	for name, event := range map[string]domain.Event{
		"the tool ran":      hook(30, "PostToolUse"),
		"the turn ended":    hook(30, "Stop"),
		"the session ended": sessionEnd(30, "other"),
		"another prompt":    permissionRequest(30, "Bash"),
		"the process gone":  poll(30, "idle"),
	} {
		t.Run(name, func(t *testing.T) {
			if got := domain.Apply(asked, event).WaitTarget; got != "" {
				t.Errorf("WaitTarget = %q, want it cleared on leaving the prompt", got)
			}
		})
	}
}

// A background session can go on or wait once its turn is over, but not on what
// it asked in that turn.
func TestSession_ABackgroundSessionWaitsOnNothingItsLastTurnAsked(t *testing.T) {
	asked := applyAll(working(), liveBackground(15, "working", "busy"), permissionRequest(20, "Bash"))
	if asked.WaitTool != "Bash" {
		t.Fatalf("it waits on %q, want its prompt", asked.WaitTool)
	}
	for name, e := range map[string]domain.Event{
		"Stop":        hook(30, "Stop"),
		"idle_prompt": notification(30, "idle_prompt"),
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOnNothing(t, domain.Apply(asked, e), domain.StateNeedsYou)
		})
	}
}

// A prompt is gone with the process that showed it, even where nothing told
// that the process had ended.
func TestSession_AnotherProcessWaitsOnNothingTheLastOneAsked(t *testing.T) {
	asked := applyAll(working(), permissionRequest(20, "Bash"))
	for name, e := range map[string]domain.Event{
		"a poll finds another process waiting": pollFrom(newPID, waiting(30, "input needed")),
		"another process resumed the session":  hookFrom(newPID, sessionStart(30, "resume")),
		"a process that is not named did":      hookFrom(0, sessionStart(30, "resume")),
		"a subagent's hook from another":       hookFrom(newPID, inSubagent(preToolUse(30, "Read"))),
		"the process has the last one's ID":    sessionStart(30, "resume"),
		"a process began the session":          hookFrom(0, sessionStart(30, "startup")),
	} {
		t.Run(name, func(t *testing.T) {
			assertWaitsOnNothing(t, domain.Apply(asked, e), domain.StateNeedsYou)
		})
	}

	t.Run("which asks itself", func(t *testing.T) {
		assertWaitsOn(t, domain.Apply(asked, hookFrom(newPID, permissionRequest(30, "Edit"))), "Edit", at(30))
	})
	t.Run("which asks itself, and only a poll names it", func(t *testing.T) {
		s := applyAll(asked, hookFrom(0, sessionStart(30, "resume")), hookFrom(0, permissionRequest(40, "Edit")),
			pollFrom(newPID, waiting(41, "permission prompt")))
		assertWaitsOn(t, s, "Edit", at(40))
	})
	t.Run("which asks itself, and a late poll names it", func(t *testing.T) {
		s := applyAll(asked, hookFrom(0, sessionStart(30, "resume")), hookFrom(0, permissionRequest(40, "Edit")),
			hookFrom(0, notification(50, "permission_prompt")), pollFrom(newPID, waiting(45, "permission prompt")))
		assertWaitsOn(t, s, "Edit", at(40))
	})
	t.Run("and once named, yet another one does not", func(t *testing.T) {
		s := applyAll(asked, hookFrom(0, sessionStart(30, "resume")), hookFrom(0, permissionRequest(40, "Edit")),
			pollFrom(newPID, waiting(41, "permission prompt")), waiting(45, "permission prompt"))
		assertWaitsOnNothing(t, s, domain.StateNeedsYou)
	})
	t.Run("but the same one named again still waits", func(t *testing.T) {
		unnamed := applyAll(fresh(), hookFrom(0, permissionRequest(20, "Bash")))
		assertWaitsOn(t, domain.Apply(unnamed, waiting(30, "permission prompt")), "Bash", at(20))
		assertWaitsOn(t, domain.Apply(asked, hookFrom(0, notification(30, "permission_prompt"))), "Bash", at(20))
		assertWaitsOn(t, domain.Apply(asked, sessionStart(30, "compact")), "Bash", at(20))
	})
	t.Run("and one from before the prompt changes nothing", func(t *testing.T) {
		assertWaitsOn(t, domain.Apply(asked, hookFrom(newPID, sessionStart(10, "resume"))), "Bash", at(20))
	})
}

func TestSession_AQuestionNamesNoText(t *testing.T) {
	const text = "Which harbor"
	in, err := protocol.ReadHookInput(strings.NewReader(`{
		"session_id": "` + string(sid) + `", "hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion",
		"message": "` + text + `", "tool_input": {"questions": [{"question": "` + text + `?", "header": "` + text + `",
			"options": [{"label": "` + text + ` A", "description": "` + text + ` B"}]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	h, err := protocol.HookEvent(protocol.Envelope{At: at(20), ConfigDir: string(dirA), PID: pid}, in)
	if err != nil {
		t.Fatal(err)
	}

	s := applyAll(working(), h)

	assertWaitsOn(t, s, "AskUserQuestion", at(20))
	if s.WaitReason != "input needed" {
		t.Errorf("wait reason %q, want input needed", s.WaitReason)
	}
	if all := fmt.Sprintf("%+v", s); strings.Contains(all, text) {
		t.Errorf("the session holds the question's text: %s", all)
	}
}

// The process shows a subagent's prompt as its own, so a poll finds it waiting,
// but the subagent's hooks say nothing about the session's state. Which of two
// prompts the user is asked first is not known, so with a subagent's beside it
// the session's own may be the one that was answered.
func TestSession_ASubagentsPromptSetsNothing(t *testing.T) {
	for name, ask := range map[string]func(sec int) domain.Hook{
		"a permission": func(sec int) domain.Hook { return inSubagent(permissionRequest(sec, "Edit")) },
		"a question":   func(sec int) domain.Hook { return inSubagent(preToolUse(sec, "AskUserQuestion")) },
	} {
		t.Run(name, func(t *testing.T) {
			own, still := permissionRequest(20, "Bash"), waiting(40, "permission prompt")
			assertWaitsOnNothing(t, applyAll(working(), ask(30)), domain.StateWorking)
			assertWaitsOnNothing(t, applyAll(working(), ask(30), still), domain.StateNeedsYou)
			assertWaitsOnNothing(t, applyAll(working(), own, ask(30)), domain.StateNeedsYou)
			assertWaitsOnNothing(t, applyAll(working(), own, ask(20), still), domain.StateNeedsYou)
			assertWaitsOnNothing(t, applyAll(working(), ask(30), own, still), domain.StateNeedsYou)
			assertWaitsOnNothing(t, applyAll(working(), ask(30), ask(10), own, still), domain.StateNeedsYou)
			assertWaitsOnNothing(t, applyAll(working(), own, still, ask(30), permissionRequest(25, "Read")), domain.StateNeedsYou)

			assertWaitsOn(t, applyAll(working(), ask(10), own, still), "Bash", at(20))
			assertWaitsOn(t, applyAll(working(), own, ask(10), still), "Bash", at(20))
			assertWaitsOn(t, applyAll(working(), ask(10), poll(12, "busy"), own, ask(8)), "Bash", at(20))
		})
	}
	t.Run("a tool that asks nothing", func(t *testing.T) {
		assertWaitsOn(t, applyAll(working(), permissionRequest(20, "Bash"), inSubagent(preToolUse(30, "Read"))), "Bash", at(20))
	})
}

// A session that a store kept does not know its newest prompt, so an older one
// that comes in again must not pass for it.
func TestSession_ARestoredSessionTakesNoPromptOlderThanItsLastSighting(t *testing.T) {
	restored := domain.Session{
		ID: sid, Dir: dirA, PID: pid, State: domain.StateNeedsYou, WaitReason: "permission prompt",
		StateAt: at(20), StartedAt: at(0), LastSeenAt: at(30), LastActivityAt: at(30),
	}
	older, last := permissionRequest(20, "Bash"), permissionRequest(30, "Edit")

	assertWaitsOnNothing(t, applyAll(restored, older), domain.StateNeedsYou)
	assertWaitsOnNothing(t, applyAll(restored, older, permissionRequest(25, "Read")), domain.StateNeedsYou)
	assertWaitsOnNothing(t, applyAll(restored, waiting(22, "permission prompt"), permissionRequest(25, "Read")), domain.StateNeedsYou)
	assertWaitsOn(t, applyAll(restored, last), "Edit", at(30))
	assertWaitsOn(t, applyAll(restored, older, last), "Edit", at(30))
	assertWaitsOn(t, applyAll(restored, permissionRequest(40, "Edit")), "Edit", at(40))
}
