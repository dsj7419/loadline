package tracker_test

import (
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// liveFailure is the entry of a background session that failed while its
// process lives on.
func liveFailure(sec int, id domain.SessionID) domain.Poll {
	p := backgroundRecord(sec, id, "failed", at(-3600))
	p.PID, p.Status = pidA, "idle"
	return p
}

// needsYouSince returns when the sessions alerted for waiting on the user
// began to, in the order of v's alerts.
func needsYouSince(v tracker.View) []time.Time {
	var since []time.Time
	for _, a := range v.Alerts {
		if a.Kind == domain.AlertNeedsYou {
			since = append(since, a.Since)
		}
	}
	return since
}

// The day counts from the failure, whatever the session did after it.
func TestTracker_AFailedSessionWithNoProcessExpiresADayAfterItFailed(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	pollAt := func(d time.Duration) []domain.SessionID {
		sec := int(d / time.Second)
		h.clock.Set(at(sec))
		h.tr.ApplyPoll(dirA, at(sec), []domain.Poll{backgroundRecord(sec, s1, "failed", at(-3600)), liveFailure(sec, s2)})
		return sessionIDs(h.tr.Snapshot())
	}

	pollAt(0)
	h.clock.Set(at(3600))
	h.tr.Apply(statusLine(3600, s1))
	if got := h.session(s1); !got.LastActivityAt.Equal(at(3600)) || !got.StateAt.Equal(at(0)) {
		t.Fatalf("last active at %s, failed at %s; want a status line an hour after it failed", got.LastActivityAt, got.StateAt)
	}
	if got := pollAt(24*time.Hour - time.Second); !slices.Equal(got, []domain.SessionID{s1, s2}) {
		t.Fatalf("just under a day after they failed: sessions %v, want both", got)
	}
	if got := pollAt(24 * time.Hour); !slices.Equal(got, []domain.SessionID{s2}) {
		t.Fatalf("a day after they failed: sessions %v, want only s2, whose process lives", got)
	}
	if got := pollAt(24*time.Hour + 5*time.Second); !slices.Equal(got, []domain.SessionID{s2}) {
		t.Errorf("after the next poll: sessions %v, want only s2: s1 must not come back", got)
	}
}

// The day counts from the failure, not from when the process went.
func TestTracker_AFailedSessionWhoseProcessGoesLaterExpiresAsOfItsFailure(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	const day = 24 * 3600
	h.tr.ApplyPoll(dirA, at(0), []domain.Poll{liveFailure(0, s1)})
	h.clock.Set(at(day + 60))
	h.tr.ApplyPoll(dirA, at(day+60), []domain.Poll{liveFailure(day+60, s1)})
	if got := h.session(s1); got.Exited || got.PID != pidA {
		t.Fatalf("exited %t, pid %d; want it running in process %d", got.Exited, got.PID, pidA)
	}

	h.clock.Set(at(day + 65))
	h.tr.ApplyPoll(dirA, at(day+65), []domain.Poll{backgroundRecord(day+65, s1, "failed", at(-3600))})
	if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 {
		t.Errorf("sessions %v, want none: it failed over a day ago and has no process", got)
	}
}

func TestTracker_ARestoredFailedBackgroundSessionHasExited(t *testing.T) {
	background := func(s domain.Session) domain.Session {
		s.Kind = domain.KindBackground
		return s
	}
	for _, tc := range []struct {
		name    string
		session domain.Session
		want    bool
	}{
		{"a failed background session", background(restoredSession(s1, domain.StateError, at(-60))), true},
		{"a parked session", background(restoredSession(s1, domain.StateParked, at(-60))), true},
		{"an ended session", restoredSession(s1, domain.StateEnded, at(-60)), true},
		{"a failed turn in a terminal", restoredSession(s1, domain.StateError, at(-60)), false},
		{"a background session at work", background(restoredSession(s1, domain.StateWorking, at(-60))), false},
		{"an idle session", restoredSession(s1, domain.StateIdle, at(-60)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{tc.session}})

			wantPID := pidA
			if tc.want {
				wantPID = 0
			}
			if got := h.session(s1); got.Exited != tc.want || got.PID != wantPID {
				t.Errorf("exited %t, pid %d; want %t and %d", got.Exited, got.PID, tc.want, wantPID)
			}
		})
	}
}

// The history does not say whether a failed session's process lives on. The
// first poll does.
func TestTracker_ARestoredFailedSessionRunsOnceAPollShowsItsProcess(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	failed := restoredSession(s1, domain.StateError, at(-60))
	failed.Kind = domain.KindBackground
	h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

	h.tr.ApplyPoll(dirA, at(0), []domain.Poll{liveFailure(0, s1)})

	if got := h.session(s1); got.Exited || got.PID != pidA || !got.StateAt.Equal(at(-60)) {
		t.Errorf("exited %t, pid %d, failed at %s; want it running in process %d, and failed at %s as before",
			got.Exited, got.PID, got.StateAt, pidA, at(-60))
	}
}

// A session that failed over a day ago is in no view after a restart, whatever
// the polls find without its process: one can miss a session that lives, or
// list its old record. It is as it was once a poll shows its process.
func TestTracker_ARestoredOldFailureIsHiddenUntilItsProcessShows(t *testing.T) {
	failed := restoredSession(s1, domain.StateError, at(-25*hour))
	failed.Kind = domain.KindBackground
	record := func(bgState string) domain.Poll { return backgroundRecord(5, s1, bgState, failed.StartedAt) }
	elsewhere := record("failed")
	elsewhere.Dir = dirB

	for _, tc := range []struct {
		name string
		poll func(*tracker.Tracker)
	}{
		{"no poll succeeds", func(*tracker.Tracker) {}},
		{"another account's poll", func(tr *tracker.Tracker) { tr.ApplyPoll(dirB, at(5), nil) }},
		{"another account lists its old record", func(tr *tracker.Tracker) { tr.ApplyPoll(dirB, at(5), []domain.Poll{elsewhere}) }},
		{"its record has no process", func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), []domain.Poll{record("failed")}) }},
		{"it finished since", func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), []domain.Poll{record("done")}) }},
		{"it was stopped since", func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), []domain.Poll{record("stopped")}) }},
		{"its record is gone", func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})
			assertHidden := func(when string) {
				t.Helper()
				if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 || h.tr.HasLive() || h.tr.HasOpenIn(dirA) {
					t.Errorf("%s: sessions %v, live %t, open in its account %t; want none and neither", when, got, h.tr.HasLive(), h.tr.HasOpenIn(dirA))
				}
			}
			assertHidden("restored")

			h.clock.Set(at(5))
			tc.poll(h.tr)
			assertHidden("after that")
			if recorded, _, _, _ := h.rec.recorded(); len(recorded) != 0 {
				t.Errorf("recorded %+v, want its row left as it is, to age out of the history", recorded)
			}

			h.clock.Set(at(10))
			h.tr.ApplyPoll(dirA, at(10), []domain.Poll{liveFailure(10, s1)})
			got := h.session(s1)
			if got.State != domain.StateError || got.Exited || got.PID != pidA || !h.tr.HasLive() || !h.tr.HasOpenIn(dirA) {
				t.Errorf("listed with its process: %v, exited %t, pid %d; want it failed, live and in process %d", got.State, got.Exited, got.PID, pidA)
			}
			if !got.StateAt.Equal(failed.StateAt) || !got.StartedAt.Equal(failed.StartedAt) {
				t.Errorf("listed with its process: failed at %s, started at %s; want %s and %s, as it was",
					got.StateAt, got.StartedAt, failed.StateAt, failed.StartedAt)
			}
		})
	}
}

// A failure of the last day is in the view, so what became of it since is news.
func TestTracker_ARestoredRecentFailureTakesWhatItsRecordSays(t *testing.T) {
	for bgState, want := range map[string]domain.State{"done": domain.StateParked, "stopped": domain.StateEnded} {
		t.Run(bgState, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			failed := restoredSession(s1, domain.StateError, at(-hour))
			failed.Kind = domain.KindBackground
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

			h.clock.Set(at(5))
			h.tr.ApplyPoll(dirA, at(5), []domain.Poll{backgroundRecord(5, s1, bgState, failed.StartedAt)})

			if got := h.session(s1); got.State != want || !got.StateAt.Equal(at(5)) || !got.Exited {
				t.Errorf("%v since %s, exited %t; want %v since %s, and exited", got.State, got.StateAt, got.Exited, want, at(5))
			}
		})
	}
}

// One shown after a restart is hidden once its failure is a day old, whether or
// not a poll has settled that its process is gone.
func TestTracker_ARestoredFailureIsHiddenOnceItIsADayOld(t *testing.T) {
	for name, polls := range map[string]func(*tracker.Tracker){
		"no poll":              func(*tracker.Tracker) {},
		"a poll that lacks it": func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			failed := restoredSession(s1, domain.StateError, at(-23*hour))
			failed.Kind = domain.KindBackground
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})
			polls(h.tr)

			h.clock.Set(at(hour - 1))
			if live, got := h.tr.HasLive(), h.session(s1); !live || !got.Exited {
				t.Errorf("a second short of a day: live %t, exited %t; want it shown as exited, and live", live, got.Exited)
			}
			h.clock.Set(at(hour))
			if live, got := h.tr.HasLive(), sessionIDs(h.tr.Snapshot()); live || len(got) != 0 {
				t.Errorf("a day after it failed: live %t, sessions %v; want neither", live, got)
			}
		})
	}
}

// An end that shows the session lived until then is news, though its process
// goes with it.
func TestTracker_AHiddenSessionThatEndsIsShownAsEnded(t *testing.T) {
	failed := restoredSession(s1, domain.StateError, at(-25*hour))
	failed.Kind = domain.KindBackground
	unnamed := sessionEnd(5, s1, "prompt_input_exit")
	unnamed.PID = 0
	stopped := liveFailure(5, s1)
	stopped.BgState = "stopped"

	for name, end := range map[string]func(*tracker.Tracker){
		"by its hook":                      func(tr *tracker.Tracker) { tr.Apply(sessionEnd(5, s1, "prompt_input_exit")) },
		"by a hook that names no process":  func(tr *tracker.Tracker) { tr.Apply(unnamed) },
		"stopped, its process still there": func(tr *tracker.Tracker) { tr.ApplyPoll(dirA, at(5), []domain.Poll{stopped}) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

			h.clock.Set(at(5))
			end(h.tr)

			got := h.session(s1)
			if got.State != domain.StateEnded || !got.StateAt.Equal(at(5)) || got.Lost || !got.StartedAt.Equal(failed.StartedAt) {
				t.Errorf("%v since %s, lost %t, started at %s; want ended since %s, and started at %s as before",
					got.State, got.StateAt, got.Lost, got.StartedAt, at(5), failed.StartedAt)
			}
		})
	}
}

func TestTracker_AHiddenSessionThatGoesOnIsShownWithoutItsProcess(t *testing.T) {
	for bgState, want := range map[string]domain.State{"working": domain.StateWorking, "blocked": domain.StateNeedsYou} {
		t.Run(bgState, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			failed := restoredSession(s1, domain.StateError, at(-25*hour))
			failed.Kind = domain.KindBackground
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

			h.clock.Set(at(5))
			h.tr.ApplyPoll(dirA, at(5), []domain.Poll{backgroundRecord(5, s1, bgState, failed.StartedAt)})

			if got := h.session(s1); got.State != want || got.Exited || !got.StartedAt.Equal(failed.StartedAt) {
				t.Errorf("%v, exited %t, started at %s; want %v, and started at %s as before", got.State, got.Exited, got.StartedAt, want, failed.StartedAt)
			}
		})
	}
}

func TestTracker_ASessionThatIsShownAgainHasItsFolderAssigned(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirB)})
	failed := restoredSession(s1, domain.StateError, at(-25*hour))
	failed.Kind, failed.ProjectDir = domain.KindBackground, harborAPI
	h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

	h.clock.Set(at(5))
	h.tr.ApplyPoll(dirA, at(5), []domain.Poll{liveFailure(5, s1)})

	h.assertAssigned("shown again", s1, assignment{account: "B", by: acme, mismatch: true})
}

// The step moves the failure back as well, so it stays a day and an hour ago
// and the next poll is news of the session.
func TestTracker_ClockSetBackLeavesAPresumedExitToTheNextPoll(t *testing.T) {
	for name, tc := range map[string]struct {
		poll domain.Poll
		want []domain.SessionID
	}{
		"its process lives on": {liveFailure(5, s1), []domain.SessionID{s1}},
		"its process has gone": {backgroundRecord(5, s1, "failed", at(-30*hour)), nil},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newSteppingHarness(t)
			h.clock.Set(at(2 * hour))
			failed := restoredSession(s1, domain.StateError, at(-23*hour))
			failed.Kind = domain.KindBackground
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

			h.clock.Set(at(5))
			if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 {
				t.Fatalf("after the step: sessions %v, want it hidden still", got)
			}
			h.tr.ApplyPoll(dirA, at(5), []domain.Poll{tc.poll})

			v := h.tr.Snapshot()
			if got := sessionIDs(v); !slices.Equal(got, tc.want) {
				t.Fatalf("sessions %v, want %v", got, tc.want)
			}
			if len(tc.want) > 0 && (v.Sessions[0].Exited || v.Sessions[0].State != domain.StateError || !v.Sessions[0].StateAt.Equal(at(-25*hour+5))) {
				t.Errorf("exited %t, %v since %s; want it running, and failed as before", v.Sessions[0].Exited, v.Sessions[0].State, v.Sessions[0].StateAt)
			}
		})
	}
}

// The clock was set back while no server ran, so the failure is still to come.
// A poll says nothing of the session until then, and nothing is lost.
func TestTracker_ARestoredFailureAheadOfTheClockIsKept(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	failed := restoredSession(s1, domain.StateError, at(hour))
	failed.Kind = domain.KindBackground
	h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})

	for _, tc := range []struct {
		sec        int
		wantExited bool
	}{{5, true}, {hour + 5, false}} {
		h.clock.Set(at(tc.sec))
		h.tr.ApplyPoll(dirA, at(tc.sec), []domain.Poll{liveFailure(tc.sec, s1)})
		if got := h.session(s1); got.State != domain.StateError || !got.StateAt.Equal(at(hour)) || got.Exited != tc.wantExited {
			t.Errorf("at %d s: %v since %s, exited %t; want it failed since %s, exited %t",
				tc.sec, got.State, got.StateAt, got.Exited, at(hour), tc.wantExited)
		}
	}
}

// Claude Code can drop the record of a session, which is then in no poll.
func TestTracker_AFinishedSessionWhoseRecordGoesLeavesADayAfterItFinished(t *testing.T) {
	for bgState, want := range map[string]domain.State{"done": domain.StateParked, "failed": domain.StateError} {
		t.Run(bgState, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			h.tr.ApplyPoll(dirA, at(0), []domain.Poll{backgroundRecord(0, s1, bgState, at(-hour))})

			h.clock.Set(at(20 * hour))
			h.tr.ApplyPoll(dirA, at(20*hour), nil)
			if got := h.session(s1); got.State != want || got.Lost || !got.StateAt.Equal(at(0)) {
				t.Errorf("its record gone: %v since %s, lost %t; want %v since %s", got.State, got.StateAt, got.Lost, want, at(0))
			}

			h.clock.Set(at(24 * hour))
			if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 {
				t.Errorf("a day after it finished: sessions %v, want none", got)
			}
		})
	}
}

func TestTracker_ASessionResumedByAHookThatNamesNoProcessShowsNone(t *testing.T) {
	h := newHarness(t, tracker.Config{})
	h.tr.Apply(hook(0, s1, "SessionStart"))
	h.tr.Apply(sessionEnd(5, s1, "prompt_input_exit"))

	resume := hook(10, s1, "SessionStart")
	resume.PID, resume.Source = 0, "resume"
	h.tr.Apply(resume)
	if got := h.session(s1); got.Exited || got.PID != 0 {
		t.Errorf("resumed: exited %t, pid %d; want it running in a process that is not known", got.Exited, got.PID)
	}

	h.tr.ApplyPoll(dirA, at(15), []domain.Poll{busyPoll(15, s1)})
	if got := h.session(s1); got.Exited || got.PID != pidA {
		t.Errorf("listed: exited %t, pid %d; want it running in process %d", got.Exited, got.PID, pidA)
	}
}

// A poll that misses a session is nothing the session did, so what came
// before the loss dates its last activity.
func TestTracker_ARestoredLostSessionWasLastActiveBeforeItsLoss(t *testing.T) {
	lost := restoredSession(s1, domain.StateEnded, at(-600))
	lost.EndedAt, lost.EndReason, lost.Lost = at(-600), "lost", true
	lost.StartedAt, lost.LastSeenAt, lost.LastStatusAt = at(-9000), at(-3000), time.Time{}
	loss := domain.Transition{At: at(-600), State: domain.StateEnded, Reason: "lost"}
	resumed := []domain.Transition{
		{At: at(-8000), State: domain.StateWorking},
		{At: at(-7000), State: domain.StateEnded, Reason: "logout"},
		{At: at(-6000), State: domain.StateIdle},
		loss,
	}

	for _, tc := range []struct {
		name         string
		timeline     []domain.Transition
		lastStatusAt time.Time
		want         time.Time
	}{
		{"its last change of state", resumed, time.Time{}, at(-6000)},
		{"a status line after that", resumed, at(-5000), at(-5000)},
		{"a status line before that", resumed, at(-6500), at(-6000)},
		{"no change of state is kept", nil, time.Time{}, at(-9000)},
		{"only the loss is kept", []domain.Transition{loss}, time.Time{}, at(-9000)},
		{"only the loss and a status line", []domain.Transition{loss}, at(-5000), at(-5000)},
		// A clock set back leaves the times before it in the timeline.
		{"a change dated after it was last seen", []domain.Transition{{At: at(-100), State: domain.StateIdle}, loss}, time.Time{}, at(-3000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{})
			lost := lost
			lost.LastStatusAt = tc.lastStatusAt
			h.tr.Restore(tracker.Restored{
				Sessions:  []domain.Session{lost},
				Timelines: map[domain.SessionID][]domain.Transition{s1: tc.timeline},
			})
			if got := h.session(s1); !got.LastActivityAt.Equal(tc.want) || !got.Lost {
				t.Errorf("last active at %s, lost %t; want %s, and lost", got.LastActivityAt, got.Lost, tc.want)
			}
		})
	}
}

// Not every Claude Code says which process its hooks come from. A session
// that such hooks bring back waits on the user like any other, and is to say
// so even while no poll succeeds, which would name its process.
func TestTracker_ASessionResumedByHooksThatNameNoProcessAlertsWithoutAPoll(t *testing.T) {
	for name, before := range map[string]func(*harness){
		"after it ended": func(h *harness) { h.tr.Apply(sessionEnd(0, s1, "prompt_input_exit")) },
		"after it was parked": func(h *harness) {
			h.tr.ApplyPoll(dirA, at(0), []domain.Poll{backgroundRecord(0, s1, "done", at(-3600))})
		},
		"after it failed": func(h *harness) {
			h.tr.ApplyPoll(dirA, at(0), []domain.Poll{backgroundRecord(0, s1, "failed", at(-3600))})
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			before(h)
			if !h.session(s1).Exited {
				t.Fatal("the session has not exited to begin with")
			}
			resumeWithoutPID(h)

			h.clock.Set(at(32))
			if got := needsYouSince(h.tr.Snapshot()); !slices.Equal(got, []time.Time{at(12)}) {
				t.Errorf("alerts for waiting since %v, want one since %s", got, at(12))
			}
		})
	}
}

// resumeWithoutPID resumes s1 at 10 s and has it ask for permission at 12 s,
// by hooks that name no process.
func resumeWithoutPID(h *harness) {
	h.t.Helper()
	for _, e := range []struct {
		sec  int
		name string
	}{{10, "SessionStart"}, {11, "UserPromptSubmit"}, {12, "PermissionRequest"}} {
		unnamed := hook(e.sec, s1, e.name)
		unnamed.PID = 0
		h.clock.Set(at(e.sec))
		h.tr.Apply(unnamed)
	}
}

// A poll newer than those hooks that lists only the record of the earlier run
// is the newest word on the session.
func TestTracker_AnOldRecordListedAfterAResume(t *testing.T) {
	t.Run("in a terminal, it says nothing and the alert comes", func(t *testing.T) {
		h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
		h.tr.Apply(sessionEnd(0, s1, "prompt_input_exit"))
		resumeWithoutPID(h)

		record := busyPoll(15, s1)
		record.PID, record.Status = 0, ""
		h.clock.Set(at(15))
		h.tr.ApplyPoll(dirA, at(15), []domain.Poll{record})

		h.clock.Set(at(32))
		if got := needsYouSince(h.tr.Snapshot()); !slices.Equal(got, []time.Time{at(12)}) {
			t.Errorf("alerts for waiting since %v, want one since %s", got, at(12))
		}
	})

	// The session is shown as parked until a poll lists its process, and
	// alerts once it has been seen waiting for as long as any other.
	t.Run("in the background, it silences the session until its process is listed", func(t *testing.T) {
		h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
		h.tr.ApplyPoll(dirA, at(0), []domain.Poll{backgroundRecord(0, s1, "done", at(-3600))})
		resumeWithoutPID(h)

		h.clock.Set(at(15))
		h.tr.ApplyPoll(dirA, at(15), []domain.Poll{backgroundRecord(15, s1, "done", at(-3600))})
		if got := h.session(s1); got.State != domain.StateParked || !got.Exited {
			t.Fatalf("listed by its old record: %v, exited %t; want it parked and exited", got.State, got.Exited)
		}

		live := busyPoll(20, s1)
		live.Kind, live.Status, live.WaitingFor = domain.KindBackground, "waiting", "permission prompt"
		h.clock.Set(at(20))
		h.tr.ApplyPoll(dirA, at(20), []domain.Poll{backgroundRecord(20, s1, "done", at(-3600)), live})
		if got := h.session(s1); got.State != domain.StateNeedsYou || got.Exited || got.PID != pidA {
			t.Fatalf("listed with its process: %v, exited %t, pid %d; want needs_you in process %d", got.State, got.Exited, got.PID, pidA)
		}
		h.clock.Set(at(39))
		if got := needsYouSince(h.tr.Snapshot()); len(got) != 0 {
			t.Errorf("alerts for waiting since %v, want none 19 s after it was seen waiting", got)
		}
		h.clock.Set(at(40))
		if got := needsYouSince(h.tr.Snapshot()); !slices.Equal(got, []time.Time{at(20)}) {
			t.Errorf("alerts for waiting since %v, want one since %s", got, at(20))
		}
	})
}

// The hook was spooled while the session ran, and comes in after its end.
func TestTracker_ALateHookFromBeforeTheEndChangesNothing(t *testing.T) {
	for _, pid := range []int{pidA, 0} {
		h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
		h.tr.Apply(hook(0, s1, "UserPromptSubmit"))
		h.tr.Apply(sessionEnd(10, s1, "prompt_input_exit"))

		late := hook(5, s1, "PermissionRequest")
		late.PID = pid
		h.clock.Set(at(60))
		h.tr.Apply(late)

		got := h.session(s1)
		if got.State != domain.StateEnded || !got.StateAt.Equal(at(10)) || !got.Exited || !got.LastActivityAt.Equal(at(10)) {
			t.Errorf("a late hook from process %d: %v since %s, exited %t, last active at %s; want ended since %s, exited and last active then",
				pid, got.State, got.StateAt, got.Exited, got.LastActivityAt, at(10))
		}
		if alerts := h.tr.Snapshot().Alerts; len(alerts) != 0 {
			t.Errorf("a late hook from process %d: alerts %+v, want none", pid, alerts)
		}
	}
}

// The history drops a loss that is older than it keeps.
func TestTracker_ALateEndOfALostSessionWithoutATimeline(t *testing.T) {
	lost := restoredSession(s1, domain.StateEnded, at(-60))
	lost.StateAt, lost.EndedAt, lost.EndReason, lost.Lost = at(-10), at(-10), "lost", true
	h := newHarness(t, tracker.Config{})
	h.tr.Restore(tracker.Restored{Sessions: []domain.Session{lost}})

	h.tr.Apply(sessionEnd(-50, s1, "logout"))

	want := []tracker.TransitionView{{At: at(-50), State: domain.StateEnded, Reason: "logout"}}
	if got := h.session(s1); got.Lost || !slices.Equal(got.Timeline, want) {
		t.Errorf("lost %t, timeline %+v; want it not lost, with %+v", got.Lost, got.Timeline, want)
	}
}

func TestTracker_ClockSetBackKeepsTheLastActivityInThePast(t *testing.T) {
	h, _ := newSteppingHarness(t)
	h.clock.Set(at(hour))
	h.tr.ApplyPoll(dirA, at(hour), []domain.Poll{backgroundRecord(hour, s1, "failed", at(-3600))})

	h.clock.Set(at(5))
	h.tr.ApplyPoll(dirA, at(5), []domain.Poll{backgroundRecord(5, s1, "failed", at(-3600))})
	if got := h.session(s1); !got.LastActivityAt.Equal(at(5)) || !got.Exited {
		t.Errorf("after the step it was last active at %s, exited %t; want %s, as it failed just then, and exited",
			got.LastActivityAt, got.Exited, at(5))
	}

	h.clock.Set(at(10))
	h.tr.Apply(hook(10, s1, "SessionStart"))
	if got := h.session(s1); !got.LastActivityAt.Equal(at(10)) || got.Exited {
		t.Errorf("resumed after the step, it was last active at %s, exited %t; want %s, and running",
			got.LastActivityAt, got.Exited, at(10))
	}
}
