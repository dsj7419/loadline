package tracker_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathkey"
	"github.com/dsj7419/loadline/internal/projectmap"
	"github.com/dsj7419/loadline/internal/tracker"
)

// These tests run in synctest bubbles: synctest.Wait returns once every
// look-up of a physical path has ended or waits for its answer, and a bubble
// that a goroutine outlives fails its test.

// shortcut is a folder outside acme that stands for another folder: a symbolic
// link, or on Windows a subst drive.
var shortcut = onThisSystem("/mnt/shortcut", `Q:\`)

// heldLookups stands in for the system's look-up of physical paths. Each one
// waits until the test answers it.
type heldLookups struct {
	t       *testing.T
	mu      sync.Mutex
	folders []string
	answers map[string]chan physicalPath
}

type physicalPath struct {
	path string
	err  error
}

func newHeldLookups(t *testing.T) *heldLookups {
	t.Helper()
	return &heldLookups{t: t, answers: make(map[string]chan physicalPath)}
}

func (l *heldLookups) find(folder string) (string, error) {
	l.mu.Lock()
	l.folders = append(l.folders, folder)
	l.mu.Unlock()
	answer := <-l.of(folder)
	return answer.path, answer.err
}

func (l *heldLookups) of(folder string) chan physicalPath {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.answers[folder] == nil {
		l.answers[folder] = make(chan physicalPath)
	}
	return l.answers[folder]
}

// asked returns the folders looked up so far, sorted, one entry for each
// look-up.
func (l *heldLookups) asked() []string {
	synctest.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(slices.Values(l.folders))
}

// answer ends the look-up of folder that waits with path, and returns once the
// tracker has taken it in.
func (l *heldLookups) answer(folder, path string) {
	l.t.Helper()
	l.end(folder, physicalPath{path: path})
}

// fail ends the look-up of folder that waits with an error. The path it comes
// with is one of acme's, and must not count.
func (l *heldLookups) fail(folder string) {
	l.t.Helper()
	l.end(folder, physicalPath{path: tideTables, err: errors.New("the network path was not found")})
}

func (l *heldLookups) end(folder string, answer physicalPath) {
	l.t.Helper()
	synctest.Wait()
	select {
	case l.of(folder) <- answer:
	default:
		l.t.Fatalf("no look-up of %q waits for an answer", folder)
	}
	synctest.Wait()
}

// newLookupHarness is a harness whose tracker assigns acme's folders to Main,
// as entries say more, and looks physical paths up in the lookups returned.
func newLookupHarness(t *testing.T, entries ...projectmap.Entry) (*harness, *heldLookups) {
	t.Helper()
	lookups := newHeldLookups(t)
	entries = append([]projectmap.Entry{{Path: acme, Pattern: acme, Account: dirA}}, entries...)
	// A test whose tracker holds its lock for good must fail, not hang as it
	// closes the tracker.
	h := newUnclosedHarness(t, tracker.Config{
		Accounts: mainAndB, Alerts: defaultAlerts, Projects: projectMap(t, entries...), PhysicalPath: lookups.find,
	})
	return h, lookups
}

// A folder's physical path decides, and its reported path when the first
// belongs to no account, or is not known yet.
func TestTracker_ThePhysicalPathDecidesBeforeTheReportedOne(t *testing.T) {
	toB := projectmap.Entry{Path: shortcut, Pattern: shortcut, Account: dirB}
	byPhysical, byReported := assignment{account: "Main", by: acme}, assignment{account: "B", by: shortcut, mismatch: true}
	for _, tc := range []struct {
		name     string
		physical string
		want     assignment
	}{
		{name: "both belong to an account", physical: harborAPI, want: byPhysical},
		{name: "only the reported one does", physical: elsewhere, want: byReported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, lookups := newLookupHarness(t, toB)
				h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
				h.assertAssigned("before the answer", s1, byReported)

				lookups.answer(shortcut, tc.physical)
				h.assertAssigned("after it", s1, tc.want)

				h.tr.Apply(inFolder(statusLine(1, s1), dirA, shortcut))
				h.assertAssigned("after another status line", s1, tc.want)
				if got := lookups.asked(); !slices.Equal(got, []string{shortcut}) {
					t.Errorf("looked up %q, want %q once", got, shortcut)
				}
			})
		})
	}
}

// The look-up of a folder on a drive whose server is gone can hang for longer
// than any session waits. Whatever the tracker does goes on meanwhile, on the
// reported path, and asks for that folder no second time.
func TestTracker_ALookupThatHangsHoldsNothingUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		restored := restoredSession(s3, domain.StateIdle, at(-60))
		restored.ProjectDir = harborAPI
		h.tr.Restore(tracker.Restored{Sessions: []domain.Session{restored}})
		synctest.Wait()
		if tracker.Locked(h.tr) {
			t.Fatal("the tracker is locked while it looks a folder up")
		}
		views, unsubscribe := h.subscribe()
		defer unsubscribe()
		h.clock.Set(at(10))

		h.tr.Apply(inFolder(statusLine(10, s1), dirA, harborAPI))
		if s, ok := findSession(receive(t, views), s1); !ok || s.AssignedAccount != "Main" {
			t.Errorf("the view published shows session s1 %t, assigned to %q, want it by its reported path", ok, s.AssignedAccount)
		}
		for sec := 11; sec < 20; sec++ {
			h.tr.Apply(inFolder(statusLine(sec, s1), dirA, harborAPI))
			// The same folder, in another spelling.
			h.tr.Apply(inFolder(statusLine(sec, s2), dirB, onThisSystem("/srv/acme/harbor-api/", "d:/Work/ACME/harbor-api/")))
		}
		polled := busyPoll(20, "s4")
		polled.Cwd = harborAPI
		h.tr.ApplyPoll(dirA, at(20), []domain.Poll{polled, busyPoll(20, s1), busyPoll(20, s3)})

		matched, mismatched := assignment{account: "Main", by: acme}, assignment{account: "Main", by: acme, mismatch: true}
		for id, want := range map[domain.SessionID]assignment{s1: matched, s2: mismatched, s3: matched, "s4": matched} {
			h.assertAssigned("while the look-up hangs", id, want)
		}
		if got := lookups.asked(); !slices.Equal(got, []string{harborAPI}) {
			t.Errorf("looked up %q, want %q once for all its sessions", got, harborAPI)
		}

		// The stop waits for no look-up, and one that ends after it ends its
		// goroutine too, or the bubble would outlive this function.
		h.tr.Close()
		lookups.fail(harborAPI)
	})
}

func TestTracker_ALateAnswerIsForItsOwnFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		h.tr.Apply(inFolder(statusLine(1, s1), dirA, elsewhere))
		h.tr.Apply(inFolder(statusLine(0, s2), dirA, shortcut))
		h.tr.Apply(inFolder(statusLine(1, s2), dirA, elsewhere))
		h.tr.Apply(inFolder(statusLine(2, s2), dirA, shortcut))
		if got, want := lookups.asked(), slices.Sorted(slices.Values([]string{shortcut, elsewhere})); !slices.Equal(got, want) {
			t.Errorf("looked up %q, want each folder once: %q", got, want)
		}

		lookups.answer(shortcut, harborAPI)
		h.assertAssigned("moved to another folder before the answer", s1, assignment{})
		h.assertAssigned("moved there and back", s2, assignment{account: "Main", by: acme})

		lookups.answer(elsewhere, tideTables)
		h.assertAssigned("once its own folder is answered", s1, assignment{account: "Main", by: acme})
		h.assertAssigned("answered for a folder it has left", s2, assignment{account: "Main", by: acme})
	})
}

// A session can age out while its folder is looked up. The answer does not
// bring it back, and a later session in the folder has it looked up again.
func TestTracker_AnAnswerForASessionThatHasGoneChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		h.tr.Apply(sessionEnd(1, s1, "logout"))
		h.clock.Set(at(1).Add(24 * time.Hour))
		if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 {
			t.Fatalf("sessions %v a day after the end, want none", got)
		}

		views, unsubscribe := h.subscribe()
		defer unsubscribe()
		lookups.answer(shortcut, harborAPI)
		assertNoView(t, views)
		if got := sessionIDs(h.tr.Snapshot()); len(got) != 0 {
			t.Errorf("sessions %v after the answer, want none", got)
		}

		const later = 2 * 24 * 3600
		h.clock.Set(at(later))
		h.tr.Apply(inFolder(statusLine(later, s2), dirA, shortcut))
		if got := lookups.asked(); !slices.Equal(got, []string{shortcut, shortcut}) {
			t.Errorf("looked up %q, want %q again for a later session", got, shortcut)
		}
		lookups.answer(shortcut, harborAPI)
		h.assertAssigned("a later session", s2, assignment{account: "Main", by: acme})
	})
}

// A folder can be gone, or closed to the user. Its reported path counts then,
// and it is not looked up again with each status line.
func TestTracker_AFailedLookupLeavesTheReportedPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))
		h.tr.Apply(inFolder(statusLine(0, s2), dirA, shortcut))

		lookups.fail(harborAPI)
		lookups.fail(shortcut)
		h.tr.Apply(inFolder(statusLine(1, s1), dirA, harborAPI))
		h.tr.Apply(inFolder(statusLine(1, s2), dirA, shortcut))

		h.assertAssigned("a folder that belongs to an account as reported", s1, assignment{account: "Main", by: acme})
		h.assertAssigned("one that does not", s2, assignment{})
		if got, want := lookups.asked(), slices.Sorted(slices.Values([]string{harborAPI, shortcut})); !slices.Equal(got, want) {
			t.Errorf("looked up %q, want each folder once: %q", got, want)
		}

		// The drive can be back by the time another session starts there.
		h.tr.Apply(inFolder(statusLine(2, s3), dirA, shortcut))
		lookups.answer(shortcut, harborAPI)
		h.assertAssigned("a later session", s3, assignment{account: "Main", by: acme})
	})
}

func TestTracker_RestoredSessionsFollowThePhysicalPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		matched, mismatched := restoredSession(s1, domain.StateIdle, at(-60)), restoredSession(s2, domain.StateIdle, at(-60))
		mismatched.Dir = dirB
		matched.ProjectDir, mismatched.ProjectDir = shortcut, shortcut
		h.tr.Restore(tracker.Restored{Sessions: []domain.Session{matched, mismatched}})
		h.assertAssigned("before the answer", s1, assignment{})

		if got := lookups.asked(); !slices.Equal(got, []string{shortcut}) {
			t.Errorf("looked up %q, want %q once for both sessions", got, shortcut)
		}
		lookups.answer(shortcut, harborAPI)
		h.assertAssigned("restored in the assigned account", s1, assignment{account: "Main", by: acme})
		h.assertAssigned("restored in another account", s2, assignment{account: "Main", by: acme, mismatch: true})
	})
}

// The history holds the sessions of many days, and the view shows only those of
// the last one. Were each folder looked up, one drive whose server is gone
// would hold a look-up for each folder used on it in all that time.
func TestTracker_ARestoreLooksUpOnlyTheFoldersShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		var sessions []domain.Session
		restore := func(id domain.SessionID, state domain.State, lastSeenAt time.Time, folder string) *domain.Session {
			s := restoredSession(id, state, lastSeenAt)
			s.ProjectDir = folder
			if state == domain.StateEnded {
				s.EndedAt = lastSeenAt
			}
			sessions = append(sessions, s)
			return &sessions[len(sessions)-1]
		}
		const day = 24 * 3600
		restore("ended-long-ago", domain.StateEnded, at(-2*day), harborAPI+"-1")
		restore("parked-long-ago", domain.StateParked, at(-20*day), harborAPI+"-2")
		restore("ended-today", domain.StateEnded, at(-3600), shortcut)
		restore("idle", domain.StateIdle, at(-2*day), harborAPI)
		// A session that /clear replaced has no row of its own.
		restore("cleared", domain.StateEnded, at(-7200), harborAPI+"-3").EndReason = "clear"
		restore("successor", domain.StateIdle, at(-60), tideTables).StartedAt = at(-7200)

		h.tr.Restore(tracker.Restored{Sessions: sessions})

		if got, want := sessionIDs(h.tr.Snapshot()), 3; len(got) != want {
			t.Fatalf("the view shows %v, want %d sessions", got, want)
		}
		folders := []string{shortcut, harborAPI, tideTables}
		if got, want := lookups.asked(), slices.Sorted(slices.Values(folders)); !slices.Equal(got, want) {
			t.Errorf("looked up %q, want only %q", got, want)
		}
		for _, folder := range lookups.asked() {
			lookups.answer(folder, folder)
		}
		h.assertAssigned("a session that stays shown", "idle", assignment{account: "Main", by: acme})
	})
}

// By the time a session is resumed, its drive can be back, or its drive letter
// another folder's. So what was found out for its former process does not
// count for the new one, whichever signal shows it first.
func TestTracker_AResumedSessionHasItsFolderLookedUpAgain(t *testing.T) {
	resume := inProcessB(hook(10, s1, "SessionStart"))
	resume.Source = "resume"
	poll := busyPoll(10, s1)
	poll.PID = pidB
	ended := []domain.Event{sessionEnd(5, s1, "logout")}
	blocked := backgroundRecord(5, s1, "blocked", at(-60))

	for _, tc := range []struct {
		name   string
		before []domain.Event
		by     domain.Event
	}{
		{name: "resumed after its end", before: ended, by: resume},
		{name: "resumed after its end, seen by the poll", before: ended, by: poll},
		{name: "resumed while its former process has left no end", by: resume},
		{name: "in a new process after it was blocked without one", before: []domain.Event{blocked}, by: poll},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, lookups := newLookupHarness(t, projectmap.Entry{Path: elsewhere, Pattern: elsewhere, Account: dirB})
				h.clock.Set(at(20))
				h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
				lookups.answer(shortcut, harborAPI)
				h.assertAssigned("before", s1, assignment{account: "Main", by: acme})
				for _, e := range tc.before {
					h.tr.Apply(e)
				}

				h.tr.Apply(tc.by)
				h.tr.Apply(inFolder(statusLine(11, s1), dirA, shortcut))
				h.assertAssigned("until the new answer", s1, assignment{})
				lookups.answer(shortcut, elsewhere)
				h.assertAssigned("after it", s1, assignment{account: "B", by: elsewhere, mismatch: true})

				if got := lookups.asked(); !slices.Equal(got, []string{shortcut, shortcut}) {
					t.Errorf("looked up %q, want %q twice", got, shortcut)
				}
			})
		})
	}
}

// The server can start before the drive is there.
func TestTracker_AResumedSessionOutlivesAFailedLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		ended := restoredSession(s1, domain.StateEnded, at(-3600))
		ended.EndedAt, ended.ProjectDir = ended.StateAt, shortcut
		h.tr.Restore(tracker.Restored{Sessions: []domain.Session{ended}})
		lookups.fail(shortcut)
		h.assertAssigned("before", s1, assignment{})

		resume := inProcessB(hook(0, s1, "SessionStart"))
		resume.Source = "resume"
		h.tr.Apply(resume)
		lookups.answer(shortcut, harborAPI)
		h.assertAssigned("resumed", s1, assignment{account: "Main", by: acme})
	})
}

// A session under way stays where it was started, whatever happens in it.
func TestTracker_ARunningSessionHasItsFolderLookedUpOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.clock.Set(at(60))
		start := hook(0, s1, "SessionStart")
		start.Source = "startup"
		h.tr.Apply(start)
		h.tr.Apply(inFolder(statusLine(1, s1), dirA, shortcut))
		lookups.answer(shortcut, harborAPI)

		compacted, ofSubagent := hook(4, s1, "SessionStart"), hook(5, s1, "SessionStart")
		compacted.Source = "compact"
		ofSubagent.Source, ofSubagent.AgentID = "startup", "a1"
		openTwice := busyPoll(8, s1)
		openTwice.PID = pidB
		for _, e := range []domain.Event{
			hook(2, s1, "UserPromptSubmit"), hook(3, s1, "PreCompact"), compacted, ofSubagent,
			hook(6, s1, "Stop"), busyPoll(7, s1), openTwice, inFolder(statusLine(8, s1), dirA, shortcut),
		} {
			h.tr.Apply(e)
		}
		h.tr.ApplyPoll(dirA, at(9), []domain.Poll{busyPoll(9, s1)})

		if got := lookups.asked(); !slices.Equal(got, []string{shortcut}) {
			t.Errorf("looked up %q, want %q once", got, shortcut)
		}
		h.assertAssigned("under way", s1, assignment{account: "Main", by: acme})
	})
}

// Polls can miss a session that has been idle for a while, and find it again
// later. It has been in one process all the time, and what is found out about
// its folder meanwhile, as when its drive has gone, is not about it.
func TestTracker_ASessionLostAndFoundInItsProcessKeepsItsAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		h.tr.Apply(hook(0, s1, "UserPromptSubmit"))
		lookups.answer(shortcut, harborAPI)

		for sec := 60; sec < 160; sec += 20 {
			h.loseAndFind(sec, busyPoll(sec+5, s1))
			h.assertAssigned("found again", s1, assignment{account: "Main", by: acme})
		}
		if got := lookups.asked(); !slices.Equal(got, []string{shortcut}) {
			t.Errorf("looked up %q, want %q once", got, shortcut)
		}
	})
}

// A session that no hook and no poll has named the process of can be found in
// the one it started in or in another. Its folder is looked up again that once,
// so that a resumed session does not keep an old answer.
func TestTracker_ASessionFoundInAProcessNotKnownBeforeIsLookedUpOnceMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		lookups.answer(shortcut, elsewhere)

		h.loseAndFind(60, busyPoll(65, s1))
		lookups.answer(shortcut, harborAPI)
		h.loseAndFind(120, busyPoll(125, s1))

		h.assertAssigned("found twice", s1, assignment{account: "Main", by: acme})
		if got := lookups.asked(); !slices.Equal(got, []string{shortcut, shortcut}) {
			t.Errorf("looked up %q, want %q twice", got, shortcut)
		}
	})
}

// A poll can say that a background session which had finished has failed. It
// names no process then, so none has begun, whether one was known before or
// not.
func TestTracker_ASessionThatFailedWithoutAProcessKeepsItsAnswer(t *testing.T) {
	for name, pid := range map[string]int{"its former process is known": pidA, "no process was ever known": 0} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, lookups := newLookupHarness(t)
				parked := restoredSession(s1, domain.StateParked, at(-60))
				parked.PID, parked.ProjectDir = pid, shortcut
				h.tr.Restore(tracker.Restored{Sessions: []domain.Session{parked}})
				lookups.answer(shortcut, harborAPI)

				h.tr.ApplyPoll(dirA, at(0), []domain.Poll{backgroundRecord(0, s1, "failed", at(-3600))})
				if got := h.session(s1).State; got != domain.StateError {
					t.Fatalf("the session is %v, want it failed", got)
				}
				if got := lookups.asked(); !slices.Equal(got, []string{shortcut}) {
					t.Errorf("looked up %q, want %q once", got, shortcut)
				}
				h.assertAssigned("failed", s1, assignment{account: "Main", by: acme})
			})
		})
	}
}

// loseAndFind has a poll at sec miss s1 for so long that it counts as ended,
// and a later one list it as found says.
func (h *harness) loseAndFind(sec int, found domain.Poll) {
	h.t.Helper()
	h.clock.Set(at(sec))
	h.tr.ApplyPoll(dirA, at(sec), nil)
	if got := h.session(s1); got.State != domain.StateEnded || !got.Lost {
		h.t.Fatalf("missed by a poll, the session is %v, lost %t; want it ended and lost", got.State, got.Lost)
	}
	h.clock.Set(found.At)
	h.tr.ApplyPoll(dirA, found.At, []domain.Poll{found})
	if got := h.session(s1).State; got != domain.StateWorking {
		h.t.Fatalf("listed again, the session is %v, want it working", got)
	}
}

// A drive letter can be given to another folder. A session that is under way
// stays where it was started, so what is found for a later one is not its.
func TestTracker_AnAnswerIsKeptWithItsSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		lookups.answer(shortcut, harborAPI)

		h.tr.Apply(inFolder(statusLine(1, s2), dirA, shortcut))
		lookups.answer(shortcut, elsewhere)

		h.assertAssigned("the first session", s1, assignment{account: "Main", by: acme})
		h.assertAssigned("the later one", s2, assignment{})
	})
}

func TestTracker_AnAnswerIsPublishedWhenItChangesTheView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		synctest.Wait()
		views, unsubscribe := h.subscribe()
		defer unsubscribe()

		h.clock.Set(at(1))
		lookups.answer(shortcut, harborAPI)
		if s, _ := findSession(receive(t, views), s1); s.AssignedAccount != "Main" {
			t.Errorf("the view published shows the session assigned to %q, want Main", s.AssignedAccount)
		}

		// Most folders are where they are reported.
		h.clock.Set(at(2))
		h.tr.Apply(inFolder(statusLine(2, s1), dirA, tideTables))
		receive(t, views)
		synctest.Wait()
		h.clock.Set(at(3))
		lookups.answer(tideTables, tideTables)
		assertNoView(t, views)
		if got := h.ticker.pending(); len(got) != 0 {
			t.Errorf("timers %v are pending after an answer that changes nothing, want none", got)
		}
	})
}

// Two patterns can assign folders to one account. An answer that changes only
// which of them counts is news as well.
func TestTracker_AnAnswerThatChangesOnlyThePatternIsPublished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t, projectmap.Entry{Path: shortcut, Pattern: shortcut, Account: dirA})
		h.tr.Apply(inFolder(statusLine(0, s1), dirA, shortcut))
		h.assertAssigned("before the answer", s1, assignment{account: "Main", by: shortcut})
		views, unsubscribe := h.subscribe()
		defer unsubscribe()

		h.clock.Set(at(1))
		lookups.answer(shortcut, harborAPI)
		s, _ := findSession(receive(t, views), s1)
		if got, want := assignmentOf(s), (assignment{account: "Main", by: acme}); got != want {
			t.Errorf("the view published shows %+v, want %+v", got, want)
		}
	})
}

// The path of a folder that is not absolute would be looked up below the
// folder the server was started in.
func TestTracker_LooksUpNoRelativeFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, lookups := newLookupHarness(t)
		h.tr.Apply(hook(0, s1, "SessionStart"))
		h.tr.Apply(inFolder(statusLine(0, s2), dirA, "harbor-api"))
		if got := lookups.asked(); len(got) != 0 {
			t.Errorf("looked up %q, want nothing", got)
		}
	})
}

// linkTo makes a directory link named shortcut in top to the folder folder,
// and returns the link's path.
func linkTo(t *testing.T, folder, top string) string {
	t.Helper()
	path := filepath.Join(top, "shortcut")
	fspermtest.LinkFolder(t, path, folder)
	return path
}

// link is a way to a folder other than its own path, as the system has it.
type link struct {
	name string
	// to makes the link, in the folder top if it takes a place in one, and
	// returns its path.
	to func(t *testing.T, folder, top string) string
}

// testAgreementThrough compares the account a session shows with the one that
// starting in its folder through link chooses. The two agree when the pattern
// names the folder itself, whichever path Claude Code reports, and when the
// link is what it reports. They do not when only the pattern names the link:
// nothing then says that the session came through it, as with a junction, for
// which Claude Code reports the folder. So a pattern should name the folder.
//
// The link is real, and so is the working folder that the start asks the system
// about.
func testAgreementThrough(t *testing.T, link link) {
	t.Helper()
	top, err := fspath.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(top, "acme", "harbor-api")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	linked := link.to(t, folder, top)

	for _, tc := range []struct {
		name, pattern, reported string
		unassigned              bool
	}{
		{name: "the pattern names the folder", pattern: filepath.Join(top, "acme", "**"), reported: linked},
		{name: "the pattern names the link", pattern: linked, reported: linked},
		{name: "the pattern names the folder, which is reported", pattern: filepath.Join(top, "acme", "**"), reported: folder},
		{name: "the pattern names the link, the folder is reported", pattern: linked, reported: folder, unassigned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := assigning(t, tc.pattern, dirA)
			if match, found := m.ResolveFirst(workFolders(t, linked)...); !found || match.Account != dirA {
				t.Fatalf("starting in %q chooses %+v, %t; want %s", linked, match, found, dirA)
			}
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: m, PhysicalPath: fspath.FinalPath})
				h.tr.Apply(inFolder(statusLine(0, s1), dirB, tc.reported))
				synctest.Wait()
				want := assignment{account: "Main", by: tc.pattern, mismatch: true}
				if tc.unassigned {
					want = assignment{}
				}
				h.assertAssigned("reported as "+tc.reported, s1, want)
			})
		})
	}
}

// Claude Code reports a folder in a home directory that is a link by its real
// path. A pattern in the home directory assigns it, however it names that
// directory, and one that names it by its real path assigns a folder that is
// reported by the link.
func TestTracker_AFolderInAHomeThatIsALink(t *testing.T) {
	for _, link := range links {
		t.Run(link.name, func(t *testing.T) {
			top, err := fspath.FinalPath(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(top, "really")
			folder := filepath.Join(home, "work", "harbor-api")
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			linked := link.to(t, home, top)
			cfg := config.Defaults()
			cfg.Accounts = []config.AccountSetting{{ConfigDir: "~/.claude", Label: "Main"}}
			dir := cfg.Accounts[0].Dir(linked)

			for _, pattern := range []string{"~/work/**", filepath.Join(linked, "work"), filepath.Join(home, "work")} {
				cfg.Projects = []config.ProjectSetting{{Path: pattern, Account: "Main"}}
				m, err := cfg.ProjectMap(linked)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Test(t, func(t *testing.T) {
					h := newHarness(t, tracker.Config{Accounts: map[domain.ConfigDir]domain.AccountConfig{dir: {Label: "Main"}}, Projects: m, PhysicalPath: fspath.FinalPath})
					h.tr.Apply(inFolder(statusLine(0, s1), dir, folder))
					h.tr.Apply(inFolder(statusLine(0, s2), dir, filepath.Join(linked, "work", "harbor-api")))
					synctest.Wait()
					want := assignment{account: "Main", by: pattern}
					h.assertAssigned("reported by its real path", s1, want)
					h.assertAssigned("reported by the path through the link", s2, want)
				})
			}
		})
	}
}

// workFolders starts the test in linked and returns the working folder as
// starting a session there asks about it: its physical path, then the path the
// system gives for it.
func workFolders(t *testing.T, linked string) []string {
	t.Helper()
	t.Chdir(linked)
	logical, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	physical, err := fspath.FinalPath(logical)
	if err != nil {
		t.Fatal(err)
	}
	if pathkey.Key(logical) != pathkey.Key(linked) || pathkey.Key(physical) == pathkey.Key(linked) {
		t.Fatalf("the working folder is %q, and really %q; want %q, and another path", logical, physical, linked)
	}
	return []string{physical, logical}
}
