package domain_test

import (
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// failedAt20 is a background session that a poll at 20 s found failed, its
// process gone.
func failedAt20() domain.Session {
	return applyAll(knownPID(fresh()), background(20, "failed"))
}

// parkedAt20 is a background session that a poll at 20 s found finished.
func parkedAt20() domain.Session {
	return applyAll(knownPID(fresh()), background(20, "done"))
}

// `claude agents --all` goes on listing a session long after it failed.
func TestSession_APollThatOnlyListsASessionLeavesItsLastActivity(t *testing.T) {
	const failed, listed = 1*3600 + 55*60, 7*3600 + 13*60
	s := applyAll(fresh(), hook(failed-60, "UserPromptSubmit"), background(failed, "failed"))

	for sec := failed + 60; sec <= listed; sec += 60 {
		s = domain.Apply(s, background(sec, "failed"))
	}

	if !s.LastActivityAt.Equal(at(failed)) || !s.LastSeenAt.Equal(at(listed)) {
		t.Errorf("last active at %s and last seen at %s, want %s and %s",
			sinceT0(s.LastActivityAt), sinceT0(s.LastSeenAt), sinceT0(at(failed)), sinceT0(at(listed)))
	}
}

func TestSession_HooksAndStatusLinesAreActivity(t *testing.T) {
	activeAt := func(s domain.Session, sec int) domain.Session {
		s.LastActivityAt = at(sec)
		return s
	}
	for _, tc := range []struct {
		name  string
		start domain.Session
		event domain.Event
		want  time.Time
	}{
		{"a hook that changes the state", fresh(), hook(20, "Stop"), at(20)},
		{"a hook that changes nothing", sessionIn(domain.StateWorking, 10), preToolUse(20, "Bash"), at(20)},
		{"a subagent's hook", sessionIn(domain.StateWorking, 10), inSubagent(preToolUse(20, "Bash")), at(20)},
		{"a hook older than the state", sessionIn(domain.StateWorking, 30), hook(20, "Stop"), at(20)},
		{"a hook after the end", endedAt(20), hook(30, "Stop"), at(30)},
		{"a hook older than the last activity", activeAt(fresh(), 40), hook(20, "Stop"), at(40)},
		{"a status line", sessionIn(domain.StateWorking, 10), status(20), at(20)},
		{"a status line from before the end", endedAt(30), status(20), at(20)},
		{"a status line older than the last activity", activeAt(fresh(), 40), status(20), at(40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.Apply(tc.start, tc.event).LastActivityAt; !got.Equal(tc.want) {
				t.Errorf("last active at %s, want %s", sinceT0(got), sinceT0(tc.want))
			}
		})
	}
}

func TestSession_APollThatChangesTheStateIsActivity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []domain.Event
		want   time.Time
	}{
		{"it finds the session at work", []domain.Event{poll(20, "busy")}, at(20)},
		{"it finds it still at work", []domain.Event{poll(20, "busy"), poll(25, "busy")}, at(20)},
		{"it finds it waiting for something else", []domain.Event{waiting(20, "permission prompt"), waiting(25, "input needed")}, at(20)},
		{"it finds it stopped", []domain.Event{hook(20, "Stop"), background(25, "stopped")}, at(25)},
		{"it is older than the state", []domain.Event{hook(20, "Stop"), poll(15, "busy")}, at(20)},
		{"it is older than the last status line", []domain.Event{status(5), status(20), poll(15, "busy")}, at(20)},
		{"it misses the session", []domain.Event{status(20), absent(60)}, at(20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := applyAll(fresh(), tc.events...).LastActivityAt; !got.Equal(tc.want) {
				t.Errorf("last active at %s, want %s", sinceT0(got), sinceT0(tc.want))
			}
		})
	}
}

// What a session did before it was first listed is not known, so its first
// sight stands for that.
func TestSession_KnownOnlyFromPollsIsActiveWhenItsStateChanges(t *testing.T) {
	first := liveBackground(0, "working", "paused")
	first.StartedAt = at(-3600)

	s := applyAll(fresh(), first)
	if !s.LastActivityAt.Equal(t0) {
		t.Errorf("listed for the first time, it was last active at %s, want 0s", sinceT0(s.LastActivityAt))
	}

	s = applyAll(s, liveBackground(5, "working", "busy"), liveBackground(10, "working", "busy"),
		background(15, "failed"), background(20, "failed"))
	if !s.LastActivityAt.Equal(at(15)) || !s.Exited {
		t.Errorf("last active at %s, exited %t; want 15s, when it failed, and exited", sinceT0(s.LastActivityAt), s.Exited)
	}
}

func TestSession_ABackgroundRecordWithNoProcessHasExited(t *testing.T) {
	for bgState, want := range map[string]domain.State{
		"failed":  domain.StateError,
		"stopped": domain.StateEnded,
		"done":    domain.StateParked,
	} {
		t.Run(bgState, func(t *testing.T) {
			s := applyAll(fresh(), liveBackground(10, "working", "busy"), background(20, bgState))
			if s.State != want || !s.Exited {
				t.Errorf("state %v, exited %t; want %v and exited", s.State, s.Exited, want)
			}
		})
	}

	t.Run("failed in a process that lived on", func(t *testing.T) {
		s := applyAll(fresh(), liveBackground(10, "failed", "idle"), background(20, "failed"))
		if !s.Exited || !s.StateAt.Equal(at(10)) {
			t.Errorf("exited %t, failed at %s; want it exited, and failed at 10s as before", s.Exited, sinceT0(s.StateAt))
		}
	})
}

// Claude Code starts a new process for such a session once the user has
// answered, or for its next step, so it isn't over with the old one.
func TestSession_ABackgroundRecordThatGoesOnHasNotExited(t *testing.T) {
	for bgState, want := range map[string]domain.State{
		"blocked": domain.StateNeedsYou,
		"working": domain.StateWorking,
	} {
		for name, start := range map[string]domain.Session{
			"at work":   applyAll(fresh(), liveBackground(10, "working", "busy")),
			"failed":    failedAt20(),
			"parked":    parkedAt20(),
			"ended":     knownPID(endedAt(20)),
			"presumed":  presumedAt20(),
			"never run": fresh(),
		} {
			t.Run(bgState+", once "+name, func(t *testing.T) {
				if s := domain.Apply(start, background(30, bgState)); s.State != want || s.Exited || s.PID != 0 {
					t.Errorf("state %v, exited %t, process %d; want %v, not exited, in no process", s.State, s.Exited, s.PID, want)
				}
			})
		}
	}
}

func TestSession_AnEndedSessionHasExited(t *testing.T) {
	for name, events := range map[string][]domain.Event{
		"by its hook":                       {sessionEnd(20, "other")},
		"by a hook that names no process":   {hookFrom(0, sessionEnd(20, "other"))},
		"missing from the poll":             {absent(31)},
		"stopped, its process still there":  {liveBackground(20, "stopped", "idle")},
		"its process listed as it exits":    {sessionEnd(20, "other"), poll(21, "idle")},
		"another hook of its process after": {sessionEnd(20, "other"), hook(21, "Stop")},
		"missing from the poll after":       {sessionEnd(20, "other"), absent(25)},
		"listed as stopped after":           {sessionEnd(20, "other"), background(25, "stopped")},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(fresh(), events...)
			if s.State != domain.StateEnded || !s.Exited {
				t.Errorf("state %v, exited %t; want ended and exited", s.State, s.Exited)
			}
		})
	}
}

func TestSession_ALiveProcessIsNotExited(t *testing.T) {
	for _, tc := range []struct {
		name   string
		start  domain.Session
		events []domain.Event
	}{
		{"new", fresh(), nil},
		{"at work", fresh(), []domain.Event{poll(20, "busy")}},
		{"in the background, listed at work without a process", fresh(), []domain.Event{background(20, "working")}},
		{"in a terminal, just missing from the poll", fresh(), []domain.Event{absent(20)}},
		{"failed, its process still there", fresh(), []domain.Event{liveBackground(20, "failed", "idle")}},
		{"its last turn failed", fresh(), []domain.Event{hook(20, "StopFailure")}},
		{"failed, then listed with a process", failedAt20(), []domain.Event{liveBackground(30, "failed", "idle")}},
		{"parked, then listed with a process in an unknown state", parkedAt20(), []domain.Event{liveBackground(30, "resuming", "paused")}},
		{"ended, then listed in another process", endedAt(20), []domain.Event{pollFrom(newPID, poll(30, "busy"))}},
		{"lost and found", lostAt(20), []domain.Event{poll(30, "busy")}},
		{"at work in one account, its old record in another", fresh(), []domain.Event{pollOnB(poll(20, "busy")), background(25, "failed")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if s := applyAll(tc.start, tc.events...); s.Exited {
				t.Errorf("exited in state %v, want it running", s.State)
			}
		})
	}
}

func TestSession_AHookFromALiveProcessClearsExited(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start domain.Session
		event domain.Hook
	}{
		{"a failed session resumed", failedAt20(), hookFrom(newPID, sessionStart(30, "resume"))},
		{"a parked session resumed", parkedAt20(), hookFrom(newPID, sessionStart(30, "resume"))},
		{"an ended session resumed", endedAt(20), hookFrom(newPID, sessionStart(30, "resume"))},
		{"a subagent of a failed session", failedAt20(), inSubagent(preToolUse(30, "Bash"))},
		// Not every Claude Code says which process its hooks come from. A
		// session that starts or works has one all the same.
		{"an ended session resumed, no process named", endedAt(20), hookFrom(0, sessionStart(30, "resume"))},
		{"a prompt in a parked session, no process named", parkedAt20(), hookFrom(0, hook(30, "UserPromptSubmit"))},
		{"a prompt in a failed session, no process named", failedAt20(), hookFrom(0, hook(30, "UserPromptSubmit"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.start.Exited {
				t.Fatal("the session has not exited to begin with")
			}
			if s := domain.Apply(tc.start, tc.event); s.Exited {
				t.Errorf("exited in state %v, want it running", s.State)
			}
		})
	}
}

// A hook that names no process and moves the session nowhere does not show
// that anything runs.
func TestSession_AHookThatShowsNoProcessLeavesExited(t *testing.T) {
	if s := domain.Apply(failedAt20(), hookFrom(0, hook(30, "Stop"))); s.State != domain.StateError || !s.Exited {
		t.Errorf("state %v, exited %t; want it failed and exited", s.State, s.Exited)
	}
}

// A hook that could not be delivered is spooled, and can come in once the
// session is known to be over.
func TestSession_AStaleHookDoesNotClearExited(t *testing.T) {
	failedAndListed := applyAll(failedAt20(), background(30, "failed"))
	for name, tc := range map[string]struct {
		start domain.Session
		event domain.Event
	}{
		"from before it failed":                  {failedAt20(), hook(15, "UserPromptSubmit")},
		"from before it was parked":              {parkedAt20(), hook(15, "UserPromptSubmit")},
		"from before it ended":                   {endedAt(20), hook(15, "UserPromptSubmit")},
		"a start from before it ended":           {endedAt(20), sessionStart(15, "resume")},
		"from before the last poll":              {failedAndListed, hook(25, "UserPromptSubmit")},
		"a subagent's, from before the last one": {failedAndListed, inSubagent(hook(25, "SubagentStop"))},
		"a poll from before the last one":        {failedAndListed, liveBackground(25, "working", "busy")},
	} {
		t.Run(name, func(t *testing.T) {
			s := domain.Apply(tc.start, tc.event)
			if !s.Exited || s.State != tc.start.State || !s.StateAt.Equal(tc.start.StateAt) {
				t.Errorf("exited %t, state %v since %s; want it exited, and %v since %s as before",
					s.Exited, s.State, sinceT0(s.StateAt), tc.start.State, sinceT0(tc.start.StateAt))
			}
		})
	}
}

// A status line says that something wrote it, not which process runs now.
func TestSession_AStatusLineLeavesExited(t *testing.T) {
	line := status(30)
	line.PID = pid
	for name, start := range map[string]domain.Session{
		"failed": failedAt20(),
		"parked": parkedAt20(),
		"ended":  knownPID(endedAt(20)),
	} {
		t.Run(name, func(t *testing.T) {
			if s := domain.Apply(start, line); !s.Exited || s.State != start.State || !s.StateAt.Equal(at(20)) {
				t.Errorf("exited %t, state %v since %s; want it exited, and %v since 20s",
					s.Exited, s.State, sinceT0(s.StateAt), start.State)
			}
		})
	}
}

func TestSession_AResumeThatNamesNoProcessForgetsTheOldOne(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start domain.Session
		event domain.Event
		want  int
	}{
		{"an ended session resumed", knownPID(endedAt(20)), hookFrom(0, sessionStart(30, "resume")), 0},
		{"a prompt in a parked session", parkedAt20(), hookFrom(0, hook(30, "UserPromptSubmit")), 0},
		{"a prompt in a failed session", failedAt20(), hookFrom(0, hook(30, "UserPromptSubmit")), 0},
		{"a session that nothing has seen end, resumed", knownPID(working()), hookFrom(0, sessionStart(30, "resume")), pid},
		{"a session that nothing has seen end, begun anew", knownPID(working()), hookFrom(0, sessionStart(30, "startup")), pid},
		{"a compaction, in the same process", knownPID(working()), hookFrom(0, sessionStart(30, "compact")), pid},
		{"an ended session resumed, its new process named", knownPID(endedAt(20)), hookFrom(newPID, sessionStart(30, "resume")), newPID},
		{"a prompt in a failed session, its new process named", failedAt20(), hookFrom(newPID, hook(30, "UserPromptSubmit")), newPID},
		{"a hook that shows nothing running", failedAt20(), hookFrom(0, hook(30, "Stop")), pid},
		{"a poll that parks an ended session", knownPID(endedAt(20)), background(30, "done"), pid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if s := domain.Apply(tc.start, tc.event); s.PID != tc.want {
				t.Errorf("process %d in state %v, exited %t; want %d", s.PID, s.State, s.Exited, tc.want)
			}
		})
	}
}

// Its record can be removed, and then no poll lists it.
// Claude Code can list a process before the hook of its start has run, and still
// list it as it ends.
func TestSession_AStartThatNamesNoProcessKeepsTheOneListed(t *testing.T) {
	s := applyAll(fresh(), poll(10, "idle"), hookFrom(0, sessionStart(11, "startup")), hookFrom(0, sessionEnd(12, "prompt_input_exit")),
		poll(13, "idle"))

	if got, want := outcomeOf(s), wantEnded(12, "prompt_input_exit"); !got.equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSession_AnAbsenceChangesNothingOnceExited(t *testing.T) {
	for name, start := range map[string]domain.Session{
		"failed": failedAt20(),
		"parked": parkedAt20(),
		"ended":  endedAt(20),
	} {
		t.Run(name, func(t *testing.T) {
			if s := domain.Apply(start, absent(3600)); s != start {
				t.Errorf("missing from a poll, it became\n%+v\nwant it as it was\n%+v", s, start)
			}
		})
	}

	t.Run("a failed one that ran until then is lost", func(t *testing.T) {
		s := applyAll(fresh(), liveBackground(20, "failed", "idle"), absent(3600))
		if s.State != domain.StateEnded || !s.Lost || !s.EndedAt.Equal(at(3600)) {
			t.Errorf("state %v, lost %t, ended at %s; want it ended and lost at 1h0m0s", s.State, s.Lost, sinceT0(s.EndedAt))
		}
	})
}

// presumedAt20 is a background session that failed at 20 s, as it is after a
// restart: whether its process lives on is not known.
func presumedAt20() domain.Session {
	s := knownPID(sessionIn(domain.StateError, 20))
	s.Kind = domain.KindBackground
	return s.PresumeExited()
}

func TestSession_APresumedExitIsSettledByWhatShowsTheProcess(t *testing.T) {
	if s := presumedAt20(); !s.Exited || !s.ExitPresumed() {
		t.Fatalf("exited %t, presumed %t; want both to begin with", s.Exited, s.ExitPresumed())
	}
	for _, tc := range []struct {
		name       string
		event      domain.Event
		wantExited bool
		wantState  domain.State
	}{
		{"listed as idle, with its process", liveBackground(60, "working", "idle"), false, domain.StateError},
		{"listed as failed, with its process", liveBackground(60, "failed", "idle"), false, domain.StateError},
		{"listed as busy, with its process", liveBackground(60, "working", "busy"), false, domain.StateWorking},
		{"listed with its process under another account", pollOnB(liveBackground(60, "working", "idle")), false, domain.StateError},
		{"a hook that names its process", hook(60, "Stop"), false, domain.StateError},
		{"a prompt that names no process", hookFrom(0, hook(60, "UserPromptSubmit")), false, domain.StateWorking},
		{"listed as failed, without a process", background(60, "failed"), true, domain.StateError},
		{"listed as finished, without a process", background(60, "done"), true, domain.StateParked},
		{"listed as stopped", background(60, "stopped"), true, domain.StateEnded},
		{"no longer listed", absent(60), true, domain.StateError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := domain.Apply(presumedAt20(), tc.event)
			if s.ExitPresumed() || s.Exited != tc.wantExited || s.State != tc.wantState || s.Lost {
				t.Errorf("presumed %t, exited %t, state %v, lost %t; want it settled, exited %t, %v and not lost",
					s.ExitPresumed(), s.Exited, s.State, s.Lost, tc.wantExited, tc.wantState)
			}
			if s.State == domain.StateError && !s.StateAt.Equal(at(20)) {
				t.Errorf("failed at %s, want 20s as before", sinceT0(s.StateAt))
			}
		})
	}
}

func TestSession_APresumedExitStandsWhenNothingShowsTheProcess(t *testing.T) {
	otherAccounts := absent(60)
	otherAccounts.Dir = dirB
	for name, events := range map[string][]domain.Event{
		"missing, soon after a status line":       {status(50), absent(60)},
		"missing from another account":            {otherAccounts},
		"its old record listed in another":        {pollOnB(background(60, "failed"))},
		"listed without a process or a state":     {background(60, "")},
		"listed by a poll older than its failure": {liveBackground(10, "working", "idle")},
		"missing from a poll older than that":     {absent(10)},
		"a status line":                           {status(60)},
		"a hook that shows nothing running":       {hookFrom(0, hook(60, "Stop"))},
	} {
		t.Run(name, func(t *testing.T) {
			s := applyAll(presumedAt20(), events...)
			if !s.ExitPresumed() || !s.Exited || s.State != domain.StateError || !s.StateAt.Equal(at(20)) {
				t.Errorf("presumed %t, exited %t, %v since %s; want it failed since 20s and presumed exited as before",
					s.ExitPresumed(), s.Exited, s.State, sinceT0(s.StateAt))
			}
		})
	}
}
