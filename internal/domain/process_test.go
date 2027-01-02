package domain_test

import (
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

// beside is e from a second process that runs the session while the first one
// still does, on another account. It started at second 15, the first one at -60.
func beside(e domain.Event) domain.Event {
	switch e := e.(type) {
	case domain.Hook:
		return hookOnB(hookFrom(newPID, e))
	case domain.Poll:
		return pollOnB(pollFrom(newPID, startedAt(15, e)))
	case domain.Status:
		e.Dir, e.PID = dirB, newPID
		return e
	case domain.Absent:
		e.Dir = dirB
		return e
	default:
		return e
	}
}

// first is the entry of the first process.
func first(p domain.Poll) domain.Poll { return startedAt(-60, p) }

// The states of a session whose first process counts, all since before second 30.
func firstIdle() domain.Session {
	return applyAll(fresh(), hook(1, "UserPromptSubmit"), hook(10, "Stop"), first(poll(12, "idle")))
}

func firstWorks() domain.Session { return applyAll(firstIdle(), hook(20, "UserPromptSubmit")) }

func firstWaits() domain.Session { return applyAll(firstWorks(), permissionRequest(25, "Bash")) }

// untouched reports whether all that got shows, and all that a history keeps of
// it, is as in want.
func untouched(got, want domain.Session) bool {
	return got.WithoutWait() == want.WithoutWait() && got.Wait == want.Wait
}

func assertUntouched(t *testing.T, got, want domain.Session) {
	t.Helper()
	if !untouched(got, want) {
		t.Errorf("the session is\n%+v\nwant it as it was:\n%+v", got, want)
	}
}

func assertRunsIn(t *testing.T, s domain.Session, dir domain.ConfigDir, processID int) {
	t.Helper()
	if s.Dir != dir || s.PID != processID {
		t.Errorf("the session runs on %s in process %d, want on %s in process %d", s.Dir, s.PID, dir, processID)
	}
}

func TestApply_AProcessBesideTheOneThatCountsChangesNothing(t *testing.T) {
	named := status(30)
	named.Name, named.ProjectDir, named.Metrics = "other", "/src/other", metrics(1.25)
	record := pollOnB(background(30, "done"))

	for name, tc := range map[string]struct {
		session domain.Session
		event   domain.Event
	}{
		"listed idle while the first one waits":                                    {firstWaits(), beside(poll(30, "idle"))},
		"listed at work while the first one works":                                 {firstWorks(), beside(poll(30, "busy"))},
		"listed waiting while the first one works":                                 {firstWorks(), beside(waiting(30, "permission prompt"))},
		"listed without a process":                                                 {firstWaits(), record},
		"listed idle while the first one, not named, works":                        {applyAll(fresh(), hookFrom(0, hook(20, "UserPromptSubmit"))), beside(poll(30, "idle"))},
		"listed no more":                                                           {firstWaits(), beside(absent(300))},
		"no list to be had":                                                        {firstWaits(), beside(unheard(90000))},
		"it uses a tool while the first one works":                                 {firstWorks(), beside(preToolUse(30, "Read"))},
		"its turn ends while the first one works":                                  {firstWorks(), beside(hook(30, "Stop"))},
		"its turn ends while the first one waits":                                  {firstWaits(), beside(hook(30, "Stop"))},
		"its turn ends while the first one compacts":                               {applyAll(firstWorks(), hook(25, "PreCompact")), beside(hook(30, "Stop"))},
		"its turn ends while the first one, listed without its start, works":       {applyAll(fresh(), poll(20, "busy")), beside(hook(30, "Stop"))},
		"its turn fails while the first one works":                                 {firstWorks(), beside(hook(30, "StopFailure"))},
		"it finishes a tool while the first one waits":                             {firstWaits(), beside(postToolUse(30, "Bash"))},
		"it compacts while the first one works":                                    {firstWorks(), beside(hook(30, "PreCompact"))},
		"it has compacted while the first one waits":                               {firstWaits(), beside(sessionStart(30, "compact"))},
		"a subagent of it that has no ID stops":                                    {firstWorks(), beside(hook(30, "SubagentStop"))},
		"it says that it idles":                                                    {firstIdle(), beside(notification(30, "idle_prompt"))},
		"it says that it idles while the first waits":                              {firstWaits(), beside(notification(30, "idle_prompt"))},
		"it says that it still waits":                                              {firstWorks(), beside(notification(30, "permission_prompt"))},
		"it says that its usage limit has reset":                                   {firstWorks(), beside(notification(30, "quota_auto_resume_stale"))},
		"its turn's end, neither process named":                                    {applyAll(fresh(), hookFrom(0, hook(20, "UserPromptSubmit"))), hookOnB(hookFrom(0, hook(30, "Stop")))},
		"its prompt from before the first one's":                                   {firstWorks(), beside(hook(19, "UserPromptSubmit"))},
		"its status line":                                                          {firstIdle(), beside(named)},
		"its late hook, and it was listed waiting 31 s before the first one idles": {applyAll(firstWorks(), beside(waiting(21, "permission prompt")), hook(52, "Stop")), beside(hook(22, "Stop"))},
		"its status line while the first one waits":                                {firstWaits(), beside(named)},
		"its end":                               {firstIdle(), beside(sessionEnd(30, "prompt_input_exit"))},
		"its end while the first one waits":     {firstWaits(), beside(sessionEnd(30, "prompt_input_exit"))},
		"its end, overtaken":                    {applyAll(firstWaits(), first(waiting(40, "permission prompt"))), beside(sessionEnd(30, "other"))},
		"its turn's end, its process not named": {firstWaits(), hookOnB(hookFrom(0, hook(30, "Stop")))},
		"its turn's end, overtaken":             {applyAll(firstWaits(), first(waiting(40, "permission prompt"))), beside(hook(30, "Stop"))},
	} {
		t.Run(name, func(t *testing.T) {
			assertUntouched(t, domain.Apply(tc.session, tc.event), tc.session)
		})
	}
}

func TestApply_TheProcessThatTheUserGoesOnInCounts(t *testing.T) {
	onlyListed := applyAll(fresh(), first(poll(5, "busy")))
	starting, working, idle, needsYou := domain.StateStarting, domain.StateWorking, domain.StateIdle, domain.StateNeedsYou
	failed := applyAll(firstWorks(), hook(25, "StopFailure"))
	for name, tc := range map[string]struct {
		session domain.Session
		event   domain.Event
		state   domain.State
		reason  string
	}{
		"it started later, known from lists alone":             {onlyListed, poll(30, "idle"), idle, ""},
		"it started after the first one's last hook":           {firstIdle(), poll(30, "busy"), working, ""},
		"it resumes the session":                               {firstIdle(), sessionStart(30, "resume"), starting, ""},
		"it resumes the session that starts":                   {applyAll(fresh(), sessionStart(1, "startup")), sessionStart(30, "resume"), starting, ""},
		"it resumes the session at work":                       {firstWorks(), sessionStart(30, "resume"), starting, ""},
		"it resumes the session that waits":                    {firstWaits(), sessionStart(30, "resume"), starting, ""},
		"the user writes in it":                                {firstWorks(), hook(30, "UserPromptSubmit"), working, ""},
		"the user writes in it, the first one waits":           {firstWaits(), hook(30, "UserPromptSubmit"), working, ""},
		"it asks for permission":                               {firstWorks(), permissionRequest(30, "Edit"), needsYou, "permission prompt"},
		"it asks for permission, as the first one":             {firstWaits(), permissionRequest(30, "Edit"), needsYou, "permission prompt"},
		"it has a question":                                    {firstWorks(), preToolUse(30, "AskUserQuestion"), needsYou, "input needed"},
		"it has a form":                                        {firstWorks(), notification(30, "elicitation_dialog"), needsYou, "input needed"},
		"it needs input, as only a notification tells":         {firstWorks(), notification(30, "agent_needs_input"), needsYou, "input needed"},
		"a subagent of it asks":                                {firstWorks(), inSubagent(permissionRequest(30, "Edit")), starting, ""},
		"it uses a tool, and the first one idles":              {firstIdle(), preToolUse(30, "Read"), starting, ""},
		"it finishes a tool, and the first one idles":          {firstIdle(), postToolUse(30, "Read"), starting, ""},
		"its turn ends, and the first one idles":               {firstIdle(), hook(30, "Stop"), idle, ""},
		"its turn fails, and the first one idles":              {firstIdle(), hook(30, "StopFailure"), domain.StateError, ""},
		"its turn ends, and the first one starts":              {applyAll(fresh(), sessionStart(1, "startup")), hook(30, "Stop"), idle, ""},
		"its turn ends, and the first one has failed":          {failed, hook(30, "Stop"), idle, ""},
		"it says that it still waits, and the first one idles": {firstIdle(), notification(30, "permission_prompt"), needsYou, "permission prompt"},
		"it compacts, and the first one has failed":            {failed, hook(30, "PreCompact"), domain.StateCompacting, ""},
		"it is listed waiting, and the first one idles":        {firstIdle(), waiting(30, "dialog open"), needsYou, "dialog open"},
		"it is listed waiting, and the first one starts":       {applyAll(fresh(), sessionStart(20, "resume")), waiting(30, "permission prompt"), needsYou, "permission prompt"},
		"it is listed waiting, and the first one has failed":   {failed, waiting(30, "permission prompt"), needsYou, "permission prompt"},
		"it waits for Enter, and the first one idles":          {firstIdle(), notification(30, "quota_auto_resume_stale"), needsYou, "usage limit reset, press Enter to continue"},
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Apply(tc.session, beside(tc.event))

			assertRunsIn(t, got, dirB, newPID)
			if got.State != tc.state || got.WaitReason != tc.reason {
				t.Errorf("%v, waiting for %q; want %v, for %q", got.State, got.WaitReason, tc.state, tc.reason)
			}
			if !got.StateAt.Equal(at(30)) || !got.LastSeenAt.Equal(at(30)) {
				t.Errorf("in its state since %s, last seen at %s; want 30s for both", sinceT0(got.StateAt), sinceT0(got.LastSeenAt))
			}
		})
	}
}

// Both accounts list the session every five seconds, one right after the other.
func TestApply_ListsOfTwoAccountsLeaveTheSessionWhereItRuns(t *testing.T) {
	type list func(sec int) domain.Event
	firstIdles := func(sec int) domain.Event { return first(poll(sec, "idle")) }
	firstBusy := func(sec int) domain.Event { return first(poll(sec, "busy")) }
	firstWaits := func(sec int) domain.Event { return first(waiting(sec, "permission prompt")) }
	secondIdles := func(sec int) domain.Event { return beside(poll(sec, "idle")) }
	secondWaits := func(sec int) domain.Event { return beside(waiting(sec, "permission prompt")) }

	for name, tc := range map[string]struct {
		events        []domain.Event
		first, second list
		dir           domain.ConfigDir
		processID     int
		state         domain.State
		since         int
	}{
		"the second one asks": {
			[]domain.Event{beside(sessionStart(15, "resume")), beside(hook(16, "UserPromptSubmit")), beside(permissionRequest(18, "Bash"))},
			firstIdles, secondWaits, dirB, newPID, domain.StateNeedsYou, 18,
		},
		"the second one asks, with no hook of it": {nil, firstIdles, secondWaits, dirB, newPID, domain.StateNeedsYou, 20},
		"the user went back to the first one": {
			[]domain.Event{beside(sessionStart(15, "resume")), beside(poll(16, "idle")), hook(18, "UserPromptSubmit")},
			firstBusy, secondIdles, dirA, pid, domain.StateWorking, 18,
		},
		"the first one asks, with no hook of it, as the second one idles": {
			[]domain.Event{beside(hook(16, "UserPromptSubmit")), beside(hook(18, "Stop"))},
			firstWaits, secondIdles, dirA, pid, domain.StateNeedsYou, 20,
		},
		"both started at once": {
			[]domain.Event{hook(15, "UserPromptSubmit")},
			firstBusy, secondIdles, dirA, pid, domain.StateWorking, 15,
		},
		"a hook of the first one comes after a newer one of its subagent": {
			[]domain.Event{hook(12, "UserPromptSubmit"), inSubagent(postToolUse(18, "Read")), beside(poll(19, "idle")), postToolUse(14, "Read")},
			firstBusy, secondIdles, dirA, pid, domain.StateWorking, 12,
		},
		"the user goes on in the second one, whose hooks don't name it": {
			[]domain.Event{beside(sessionStart(15, "resume")), hook(16, "UserPromptSubmit"), hookOnB(hookFrom(0, hook(17, "UserPromptSubmit"))), hookOnB(hookFrom(0, permissionRequest(18, "Bash")))},
			firstBusy, secondWaits, dirB, newPID, domain.StateNeedsYou, 18,
		},
		"both ask": {
			[]domain.Event{permissionRequest(16, "Edit"), beside(hook(17, "UserPromptSubmit")), beside(permissionRequest(18, "Bash"))},
			firstWaits, secondWaits, dirB, newPID, domain.StateNeedsYou, 18,
		},
	} {
		for order, lists := range map[string][2]list{"first account first": {tc.first, tc.second}, "second account first": {tc.second, tc.first}} {
			t.Run(name+", "+order, func(t *testing.T) {
				s := applyAll(firstIdle(), tc.events...)
				for sec := 20; sec <= 80; sec += 5 {
					s = applyAll(s, lists[0](sec), lists[1](sec))
					assertRunsIn(t, s, tc.dir, tc.processID)
					if s.State != tc.state || !s.StateAt.Equal(at(tc.since)) {
						t.Fatalf("at %d s: %v since %s, want %v since %s", sec, s.State, sinceT0(s.StateAt), tc.state, sinceT0(at(tc.since)))
					}
				}
			})
		}
	}
}

func TestApply_TheOtherProcessTakesOverFromOneThatIsGone(t *testing.T) {
	inBackground := func(p domain.Poll) domain.Poll {
		p.Kind, p.BgState = domain.KindBackground, "done"
		return p
	}
	ended, lost := wantEnded(30, "other"), wantLost(60)
	for name, tc := range map[string]struct {
		events []domain.Event
		want   outcome
		pid    int
	}{
		"it ended": {
			[]domain.Event{beside(poll(28, "idle")), sessionEnd(30, "other")},
			outcome{State: domain.StateIdle, StateAt: at(30), Dir: dirB},
			newPID,
		},
		"it ended, and the other one waits": {
			[]domain.Event{beside(waiting(28, "permission prompt")), sessionEnd(30, "other")},
			outcome{State: domain.StateNeedsYou, StateAt: at(30), WaitReason: "permission prompt", Dir: dirB},
			newPID,
		},
		"its end came after a newer list of the other": {
			[]domain.Event{beside(poll(31, "busy")), sessionEnd(30, "other")},
			outcome{State: domain.StateWorking, StateAt: at(31), Dir: dirB},
			newPID,
		},
		"its account lists it no more": {
			[]domain.Event{beside(poll(58, "busy")), absent(60)},
			outcome{State: domain.StateWorking, StateAt: at(60), Dir: dirB},
			newPID,
		},
		"its account lists it without a process": {
			[]domain.Event{beside(inBackground(poll(58, "idle"))), background(60, "done")},
			outcome{State: domain.StateIdle, StateAt: at(60), Dir: dirB},
			newPID,
		},
		"it failed, and its account lists it without a process": {
			[]domain.Event{beside(inBackground(poll(58, "idle"))), background(60, "failed")},
			outcome{State: domain.StateIdle, StateAt: at(60), Dir: dirB},
			newPID,
		},
		"it waited, and its account lists it without a process": {
			[]domain.Event{permissionRequest(40, "Bash"), beside(inBackground(poll(58, "paused"))), background(60, "blocked")},
			outcome{State: domain.StateStarting, StateAt: at(60), Dir: dirB},
			newPID,
		},
		"its account lists it without a process, in an unknown state": {
			[]domain.Event{beside(inBackground(poll(58, "idle"))), background(60, "queued")},
			outcome{State: domain.StateIdle, StateAt: at(60), Dir: dirB},
			newPID,
		},
		"it ended, and no hook of it had named it": {
			[]domain.Event{hookOnB(hookFrom(0, sessionStart(21, "resume"))), first(poll(28, "idle")), hookOnB(hookFrom(0, sessionEnd(30, "other")))},
			outcome{State: domain.StateIdle, StateAt: at(30), Dir: dirA},
			pid,
		},
		"it ended, and its account's next list still has it": {
			[]domain.Event{beside(hook(21, "UserPromptSubmit")), first(poll(28, "idle")), beside(sessionEnd(30, "other")), beside(poll(31, "idle"))},
			outcome{State: domain.StateIdle, StateAt: at(30), Dir: dirA},
			pid,
		},
		"it was listed anew, without its start": {
			[]domain.Event{beside(poll(28, "idle")), pollFrom(newPID+1, poll(30, "busy"))},
			outcome{State: domain.StateWorking, StateAt: at(20), Dir: dirA},
			newPID + 1,
		},
		"it ended, and a third one before it": {
			[]domain.Event{beside(poll(27, "idle")), hookOnB(hookFrom(newPID+1, sessionEnd(28, "other"))), sessionEnd(30, "other")},
			outcome{State: domain.StateIdle, StateAt: at(30), Dir: dirB},
			newPID,
		},
		"it ended, and the other was listed 30 s before": {
			[]domain.Event{beside(poll(21, "idle")), sessionEnd(51, "other")},
			outcome{State: domain.StateIdle, StateAt: at(51), Dir: dirB},
			newPID,
		},
		"it ended, and the other was listed 31 s before": {[]domain.Event{beside(poll(21, "idle")), sessionEnd(52, "other")}, wantEnded(52, "other"), pid},
		"it was lost, and a hook of it comes late":       {[]domain.Event{beside(poll(21, "idle")), absent(60), hook(45, "Stop")}, lost, pid},
		"the other one was listed without one":           {[]domain.Event{beside(poll(27, "idle")), pollOnB(background(29, "done")), sessionEnd(30, "other")}, ended, pid},
		"the other one is listed no more":                {[]domain.Event{beside(poll(55, "idle")), beside(absent(58)), absent(60)}, lost, pid},
		"the other one counted since, and ended": {
			[]domain.Event{beside(poll(21, "idle")), beside(hook(25, "UserPromptSubmit")), beside(sessionEnd(30, "other"))},
			outcome{State: domain.StateEnded, StateAt: at(30), EndedAt: at(30), EndReason: "other", Dir: dirB},
			newPID,
		},
		"the other one has ended":                           {[]domain.Event{beside(poll(27, "idle")), beside(sessionEnd(28, "other")), sessionEnd(30, "other")}, ended, pid},
		"the other one has ended, and was listed once more": {[]domain.Event{beside(poll(27, "idle")), beside(sessionEnd(28, "other")), beside(poll(29, "idle")), sessionEnd(30, "other")}, ended, pid},
		"the other one counted, ended, and was listed once more": {
			[]domain.Event{beside(hook(21, "UserPromptSubmit")), first(poll(26, "idle")), beside(sessionEnd(28, "other")), beside(poll(29, "idle")), sessionEnd(30, "other")},
			ended,
			pid,
		},
		"the other one has the ID of one that ended": {
			[]domain.Event{beside(poll(25, "idle")), beside(sessionEnd(26, "other")), beside(absent(27)), beside(poll(28, "idle")), sessionEnd(30, "other")},
			outcome{State: domain.StateIdle, StateAt: at(30), Dir: dirB},
			newPID,
		},
		"it ended, known by then under the path of the other one": {
			[]domain.Event{beside(poll(25, "idle")), pollOnB(first(poll(28, "busy"))), hookOnB(sessionEnd(30, "other"))},
			outcome{State: domain.StateEnded, StateAt: at(30), EndedAt: at(30), EndReason: "other", Dir: dirB},
			pid,
		},
		"the other one is being stopped": {[]domain.Event{beside(liveBackground(28, "stopped", "idle")), sessionEnd(30, "other")}, ended, pid},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(firstWorks(), tc.events...)

			if got := outcomeOf(s); !got.equal(tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			assertRunsIn(t, s, tc.want.Dir, tc.pid)
			if s.LastSeenAt.Before(s.LastActivityAt) {
				t.Errorf("last active at %s, after it was last seen at %s", sinceT0(s.LastActivityAt), sinceT0(s.LastSeenAt))
			}
		})
	}
}

// A question that waits in the process that doesn't count is shown once the other
// one has nothing to do, and is the same one then.
func TestApply_AQuestionKeepsTheTimeItBegan(t *testing.T) {
	prompt, stop := hook(20, "UserPromptSubmit"), hook(40, "Stop")
	for name, tc := range map[string]struct {
		events    []domain.Event
		dir       domain.ConfigDir
		processID int
		since     int
	}{
		"its process counted when it began": {
			[]domain.Event{prompt, permissionRequest(25, "Bash"), beside(hook(30, "UserPromptSubmit")), first(waiting(35, "permission prompt")), beside(stop)},
			dirA, pid, 25,
		},
		"the other one starts again by itself": {
			[]domain.Event{prompt, permissionRequest(25, "Bash"), beside(sessionStart(38, "resume")), first(waiting(40, "permission prompt"))},
			dirA, pid, 25,
		},
		"a list told of it, and the next one too": {
			[]domain.Event{prompt, beside(waiting(30, "dialog open")), beside(waiting(35, "dialog open")), stop},
			dirB, newPID, 30,
		},
		"the other one is opened and closed again before the next list": {
			[]domain.Event{prompt, permissionRequest(25, "Bash"), beside(hook(38, "UserPromptSubmit")), beside(sessionEnd(39, "other")), first(waiting(40, "permission prompt"))},
			dirA, pid, 25,
		},
		"the other one is closed again before the next list, and draws its status line": {
			[]domain.Event{prompt, permissionRequest(25, "Bash"), beside(hook(37, "UserPromptSubmit")), beside(sessionEnd(38, "other")), beside(status(39)), first(waiting(40, "permission prompt"))},
			dirA, pid, 25,
		},
		"its process worked when it last counted": {
			[]domain.Event{prompt, beside(hook(30, "UserPromptSubmit")), beside(hook(35, "Stop")), first(waiting(40, "permission prompt"))},
			dirA, pid, 40,
		},
		"one before it was answered": {
			[]domain.Event{prompt, beside(waiting(30, "dialog open")), beside(poll(33, "busy")), beside(waiting(36, "dialog open")), stop},
			dirB, newPID, 36,
		},
		"another process there waited before": {
			[]domain.Event{prompt, pollOnB(pollFrom(newPID+1, startedAt(15, waiting(30, "dialog open")))), beside(waiting(35, "dialog open")), stop},
			dirB, newPID, 35,
		},
		"the process that counts ends": {
			[]domain.Event{prompt, beside(waiting(30, "dialog open")), beside(waiting(35, "dialog open")), sessionEnd(40, "other")},
			dirB, newPID, 30,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(firstIdle(), tc.events...)

			assertRunsIn(t, s, tc.dir, tc.processID)
			if s.State != domain.StateNeedsYou || !s.StateAt.Equal(at(40)) || !s.WaitingSince().Equal(at(tc.since)) {
				t.Errorf("%v at %s, waiting since %s; want it waiting for the user at 40s, since %ds",
					s.State, sinceT0(s.StateAt), sinceT0(s.WaitingSince()), tc.since)
			}
		})
	}
}

// What a subagent asks in the first one is no wait of the second one.
func TestApply_AnAnswerInTheOtherProcessEndsItsWait(t *testing.T) {
	s := applyAll(firstWorks(), inSubagent(permissionRequest(25, "Edit")), beside(hook(30, "UserPromptSubmit")), beside(preToolUse(35, "AskUserQuestion")))

	if got := domain.Apply(s, beside(postToolUse(40, "AskUserQuestion"))); got.State != domain.StateWorking {
		t.Errorf("%v, waiting for %q; want it at work", got.State, got.WaitReason)
	}
}

// What is newest is told for each process alone.
func TestApply_AListOfOneProcessOvertakesNothingOfTheOther(t *testing.T) {
	s := applyAll(firstIdle(), first(poll(35, "idle")))
	for name, events := range map[string][]domain.Event{
		"its hooks": {beside(hook(31, "UserPromptSubmit")), beside(permissionRequest(32, "Bash"))},
		"its list":  {beside(waiting(32, "permission prompt"))},
	} {
		t.Run(name, func(t *testing.T) {
			got := applyAll(s, events...)

			assertRunsIn(t, got, dirB, newPID)
			if got.State != domain.StateNeedsYou || !got.WaitingSince().Equal(at(32)) {
				t.Errorf("%v since %s, want it waiting for the user since 32s", got.State, sinceT0(got.WaitingSince()))
			}
		})
	}
}

// Claude Code's list can lack a session that lives.
func TestApply_AProcessListedAgainCountsAgain(t *testing.T) {
	second := applyAll(firstIdle(), beside(sessionStart(16, "resume")), beside(hook(40, "UserPromptSubmit")))
	for name, events := range map[string][]domain.Event{
		"the first one was listed before": {first(poll(58, "idle")), beside(absent(60))},
		"the first one is listed then":    {beside(absent(60)), first(poll(61, "idle"))},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(second, events...)
			assertRunsIn(t, s, dirA, pid)

			s = applyAll(s, beside(poll(65, "busy")), first(poll(66, "idle")))

			assertRunsIn(t, s, dirB, newPID)
			if s.State != domain.StateWorking {
				t.Errorf("%v, want working", s.State)
			}
		})
	}
}

// A list can be taken before its process ends, and come in once the next one runs.
func TestApply_ALateListOfTheProcessThatEndedBringsNothingBack(t *testing.T) {
	line := status(41)
	line.Dir, line.PID = dirB, newPID
	resume, late := beside(sessionStart(42, "resume")), first(waiting(39, "permission prompt"))
	for name, tc := range map[string]struct {
		events []domain.Event
		want   domain.State
	}{
		"the next one starts": {[]domain.Event{resume, late}, domain.StateStarting},
		"the next one draws its status line before it starts": {[]domain.Event{line, resume, late}, domain.StateStarting},
		"the next one is listed before its start is heard":    {[]domain.Event{beside(poll(43, "idle")), resume, late}, domain.StateIdle},
		"the late one comes before the start":                 {[]domain.Event{line, late, resume}, domain.StateStarting},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(firstWaits(), slices.Concat([]domain.Event{sessionEnd(40, "prompt_input_exit")}, tc.events)...)

			assertRunsIn(t, s, dirB, newPID)
			if s.State != tc.want {
				t.Errorf("%v, want %v", s.State, tc.want)
			}
		})
	}
}

// Both processes are on one account here: nothing but an end tells them apart.
func TestApply_TheEndOfAnEarlierProcessEndsNothing(t *testing.T) {
	s := applyAll(firstWorks(), hookFrom(newPID, sessionStart(30, "resume")))

	assertUntouched(t, domain.Apply(s, sessionEnd(31, "other")), s)
}

func TestApply_AResumeThatNamesNoProcessStaysOnItsAccount(t *testing.T) {
	s := applyAll(firstWorks(), hookOnB(hookFrom(0, sessionStart(30, "resume"))), first(poll(31, "busy")))
	if s.Dir != dirB {
		t.Errorf("the session runs on %s, want on %s", s.Dir, dirB)
	}

	assertRunsIn(t, applyAll(s, beside(poll(32, "idle")), first(poll(33, "busy"))), dirB, newPID)
}

// The same, when its list had it before any hook or list of its account named it.
func TestApply_TheOtherProcessThatTurnsOutToBeTheSameIsNoOther(t *testing.T) {
	question := hookOnB(hookFrom(0, preToolUse(20, "AskUserQuestion")))
	s := applyAll(fresh(), question, first(poll(22, "busy")), pollOnB(first(waiting(23, "input needed"))), first(poll(30, "busy")))

	assertRunsIn(t, s, dirA, pid)
	if s.State != domain.StateWorking {
		t.Errorf("%v, want working", s.State)
	}
}

// Until its folder can be looked at, an account can go by two paths.
func TestApply_TheSameProcessUnderAnotherPathIsNoOther(t *testing.T) {
	s := domain.Apply(firstWorks(), pollOnB(first(poll(30, "idle"))))
	assertRunsIn(t, s, dirB, pid)
	if got, want := outcomeOf(domain.Apply(s, hookOnB(sessionEnd(40, "other")))), wantEnded(40, "other"); got.State != want.State {
		t.Errorf("after its end: %v, want %v", got, want)
	}
}

func TestApply_AHistoryKeepsWhichProcessCounts(t *testing.T) {
	kept := domain.NewSession(sid, dirA, at(-60))
	kept.PID, kept.State, kept.StateAt, kept.LastSeenAt = pid, domain.StateNeedsYou, at(20), at(50)
	kept = kept.CountAsListed(at(100))

	assertUntouched(t, domain.Apply(kept, beside(poll(101, "idle"))), kept)
	assertRunsIn(t, domain.Apply(kept, beside(hook(101, "UserPromptSubmit"))), dirB, newPID)
	assertRunsIn(t, domain.Apply(kept, pollOnB(pollFrom(newPID, startedAt(51, poll(101, "idle"))))), dirB, newPID)
}

// Subagents are the session's, whichever of its processes counts.
func TestApply_SubagentsOfTwoProcesses(t *testing.T) {
	start, stop := subagentHook(22, "SubagentStart", "agent-1"), subagentHook(50, "SubagentStop", "agent-1")
	resumed, prompt := beside(sessionStart(30, "resume")), beside(hook(31, "UserPromptSubmit"))
	startInSecond, stopInSecond := beside(subagentHook(32, "SubagentStart", "agent-2")), beside(subagentHook(50, "SubagentStop", "agent-2"))
	lists := []domain.Event{first(poll(35, "busy")), beside(poll(35, "busy")), first(poll(40, "busy")), beside(poll(40, "busy"))}
	for name, tc := range map[string]struct {
		events []domain.Event
		want   int
	}{
		"the other one starts":                                  {slices.Concat([]domain.Event{start, resumed}, lists), 1},
		"the user goes on in the other one":                     {slices.Concat([]domain.Event{start, prompt}, lists), 1},
		"the user goes on in the other one, and it stops":       {slices.Concat([]domain.Event{start, prompt}, lists, []domain.Event{stop}), 0},
		"the user goes on in the other one, and the first ends": {slices.Concat([]domain.Event{start, prompt}, lists, []domain.Event{sessionEnd(50, "other")}), 0},
		"the user goes on in the other one, and comes back":     {slices.Concat([]domain.Event{start, prompt, hook(33, "UserPromptSubmit")}, lists), 1},
		"one starts in the other one":                           {slices.Concat([]domain.Event{startInSecond}, lists), 1},
		"one starts in the other one, and stops":                {slices.Concat([]domain.Event{startInSecond}, lists, []domain.Event{stopInSecond}), 0},
		"one starts in the other one, while the first idles":    {slices.Concat([]domain.Event{hook(25, "Stop"), startInSecond}, lists), 1},
		"one starts in the other one, which ends":               {slices.Concat([]domain.Event{startInSecond}, lists, []domain.Event{beside(sessionEnd(50, "other"))}), 0},
		"the first one idles, and the other one waits":          {[]domain.Event{start, hook(25, "Stop"), beside(waiting(30, "permission prompt"))}, 1},
		"the first one is gone from its list":                   {[]domain.Event{start, beside(liveBackground(58, "done", "idle")), absent(60), beside(liveBackground(61, "done", "idle"))}, 0},
		"the first one is listed without one":                   {[]domain.Event{start, beside(liveBackground(28, "done", "idle")), background(30, "blocked")}, 0},
		"the first one ends":                                    {[]domain.Event{start, beside(liveBackground(28, "done", "idle")), sessionEnd(30, "other")}, 0},
		"two windows on one account": {
			[]domain.Event{
				hookFrom(newPID, hook(30, "UserPromptSubmit")), hookFrom(newPID, subagentHook(31, "SubagentStart", "agent-1")), hookFrom(newPID, subagentHook(32, "SubagentStart", "agent-2")),
				first(poll(35, "idle")), pollFrom(newPID, poll(35, "busy")), first(poll(40, "idle")), pollFrom(newPID, poll(40, "busy")),
			},
			2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := applyAll(firstWorks(), tc.events...); got.Subagents != tc.want {
				t.Errorf("Subagents = %d, want %d", got.Subagents, tc.want)
			}
		})
	}
}

func dirOf(e domain.Event) domain.ConfigDir {
	switch e := e.(type) {
	case domain.Hook:
		return e.Dir
	case domain.Poll:
		return e.Dir
	case domain.Status:
		return e.Dir
	case domain.Absent:
		return e.Dir
	default:
		return ""
	}
}

// hasProcess reports whether a process is known to run s.
func hasProcess(s domain.Session) bool {
	return !s.Exited && !s.ListedWithoutProcess() && (s.PID > 0 || !domain.ClaimedAt(s).IsZero())
}

// fromAnother reports whether e comes from another process of s than the one
// known, which runs: on another account, or on the same one as it ends. Without
// one that runs, only a list tells of the other one known.
func fromAnother(s domain.Session, e domain.Event) bool {
	processID, ends := 0, false
	switch e := e.(type) {
	case domain.Hook:
		processID, ends = e.PID, e.Name == "SessionEnd"
	case domain.Poll:
		processID = e.PID
	case domain.Status:
		processID = e.PID
	default:
	}
	if _, isPoll := e.(domain.Poll); isPoll && dirOf(e) != s.Dir && !hasProcess(s) {
		other, _ := s.Beside()
		return processID > 0 && processID != s.PID && processID == other.PID
	}
	if dirOf(e) == s.Dir {
		return hasProcess(s) && ends && processID > 0 && s.PID > 0 && processID != s.PID && !domain.StartedUnnamed(s)
	}
	return hasProcess(s) && (processID == 0 || processID != s.PID)
}

// checkBeside holds an event from another process than the one that counts to
// leave the session as it is, but for its subagents, or hand it over, and reports
// whether it did either.
func checkBeside(t *testing.T, before domain.Session, te timedEvent, after domain.Session) bool {
	t.Helper()
	if other, _ := after.Beside(); other.Dir == after.Dir || after.Exited && !other.At.IsZero() {
		t.Fatalf("%#v left another process known, %+v, with the session on %s, exited %t", te.event, other, after.Dir, after.Exited)
	}
	another := fromAnother(before, te.event)
	if after.Dir != before.Dir && (another || after.Dir != dirOf(te.event)) {
		checkHandover(t, before, te, after)
		return true
	}
	want := before
	if _, isHook := te.event.(domain.Hook); isHook {
		want = want.WithSubagentIDs(after.SubagentIDs())
		want.Subagents = after.Subagents
	}
	if another && !untouched(after, want) {
		t.Fatalf("%#v, from a process that doesn't count, changed\n%+v\ninto\n%+v", te.event, before, after)
	}
	return another
}

// checkHandover holds a session to change its process for a reason only, and then
// to keep nothing of what it did in the one before.
func checkHandover(t *testing.T, before domain.Session, te timedEvent, after domain.Session) {
	t.Helper()
	if other, askedAt := before.Beside(); after.Dir != dirOf(te.event) {
		asks := !askedAt.IsZero() && after.State == domain.StateNeedsYou
		if after.Dir != other.Dir || !asks && !endsItsProcess(te.event) || asks && !after.WaitingSince().Equal(askedAt) {
			t.Fatalf("%#v moved the session from %s to %s, as %v since %s", te.event, before.Dir, after.Dir, after.State, sinceT0(after.WaitingSince()))
		}
	} else if !countsInstead(before, te.event, after.State) {
		t.Fatalf("%#v, from a process that doesn't count, moved the session from %s to %s", te.event, before.Dir, after.Dir)
	}
	h, _ := te.event.(domain.Hook)
	if after.State == domain.StateEnded || after.Exited || after.LastSeenAt.Before(before.LastSeenAt) || after.LastActivityAt.After(after.LastSeenAt) ||
		after.Subagents != 0 && endsItsProcess(te.event) || !after.WaitSince.IsZero() && !after.WaitSince.Equal(h.At) {
		t.Fatalf("%#v handed\n%+v\nover as\n%+v", te.event, before, after)
	}
}

// endsItsProcess reports whether e tells that the process it is of has gone. The
// entry of a session in a terminal may only leave its process out.
func endsItsProcess(e domain.Event) bool {
	switch e := e.(type) {
	case domain.Hook:
		return e.Name == "SessionEnd"
	case domain.Poll:
		return e.Kind == domain.KindBackground && (e.PID == 0 || e.BgState == "stopped")
	case domain.Absent:
		return true
	default:
		return false
	}
}

// countsInstead reports whether e can make its process the one that counts, in
// place of the one that runs s. It leaves the session in state.
func countsInstead(s domain.Session, e domain.Event, state domain.State) bool {
	free := slices.Contains([]domain.State{domain.StateIdle, domain.StateStarting, domain.StateError}, s.State)
	switch e := e.(type) {
	case domain.Poll:
		return e.PID != 0 && (!hasProcess(s) || e.StartedAt.After(domain.ClaimedAt(s)) || free && state == domain.StateNeedsYou)
	case domain.Hook:
		always := e.StartsProcess() || e.Name == "UserPromptSubmit" || e.Name == "PermissionRequest" || e.Name == "PreToolUse" ||
			slices.Contains([]string{"elicitation_dialog", "elicitation_url_dialog", "agent_needs_input"}, e.NotificationType)
		never := e.Name == "SessionEnd" || e.NotificationType == "idle_prompt"
		return !e.At.Before(domain.ClaimedAt(s)) && !never && (always || free)
	default:
		return false
	}
}
