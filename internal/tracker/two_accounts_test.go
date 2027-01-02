package tracker_test

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// tenths is n tenths of a second after t0.
func tenths(n int) time.Time { return t0.Add(time.Duration(n) * time.Second / 10) }

// step is an event of s1 at a tenth of a second.
type step struct {
	tenth int
	event domain.Event
}

func hookAt(tenth int, name string, change ...func(*domain.Hook)) step {
	h := domain.Hook{At: tenths(tenth), Dir: dirA, Session: s1, PID: pidA, Name: name}
	for _, apply := range change {
		apply(&h)
	}
	return step{tenth, h}
}

func lineAt(tenth int, change ...func(*domain.Status)) step {
	st := domain.Status{At: tenths(tenth), Dir: dirA, Session: s1, PID: pidA, Limits: domain.Limits{ObservedAt: tenths(tenth)}}
	for _, apply := range change {
		apply(&st)
	}
	return step{tenth, st}
}

func onB(h *domain.Hook)       { h.Dir, h.PID = dirB, pidB }
func inBash(h *domain.Hook)    { h.ToolName = "Bash" }
func lineOnB(s *domain.Status) { s.Dir, s.PID = dirB, pidB }

func source(name string) func(*domain.Hook) { return func(h *domain.Hook) { h.Source = name } }
func telling(kind string) func(*domain.Hook) {
	return func(h *domain.Hook) { h.NotificationType = kind }
}

// process is one that runs s1 on an account, from started to ended, in tenths of
// a second. It idles until the first of does.
type process struct {
	dir            domain.ConfigDir
	pid            int
	started, ended int
	does           []spell
}

// spell is what a process does from a tenth of a second on, as its list says it.
type spell struct {
	from               int
	status, waitingFor string
}

func works(from int) spell  { return spell{from, "busy", ""} }
func idles(from int) spell  { return spell{from, "idle", ""} }
func allows(from int) spell { return spell{from, "waiting", "permission prompt"} }

// list is what claude agents lists on the process's account at tenth. A
// background session leaves a record there, one in a terminal none.
func (p process) list(kind domain.Kind, tenth int) []domain.Poll {
	gone := tenth >= p.ended
	if tenth < p.started || gone && kind == domain.KindInteractive {
		return nil
	}
	entry := domain.Poll{
		At: tenths(tenth), Dir: p.dir, Session: s1, Kind: kind,
		PID: p.pid, Status: "idle", StartedAt: tenths(p.started),
	}
	for _, does := range p.does {
		if tenth >= does.from {
			entry.Status, entry.WaitingFor = does.status, does.waitingFor
		}
	}
	if kind == domain.KindBackground {
		entry.BgState = map[string]string{"busy": "working", "idle": "done", "waiting": "blocked"}[entry.Status]
	}
	if gone {
		entry.PID, entry.Status = 0, ""
	}
	return []domain.Poll{entry}
}

// shownOn says what the page shows of s1: its account, state and alert.
func shownOn(t *testing.T, v tracker.View) string {
	t.Helper()
	s, ok := findSession(v, s1)
	if !ok || len(v.Sessions) != 1 {
		t.Fatalf("%d sessions are shown, want s1 alone", len(v.Sessions))
	}
	shown := fmt.Sprintf("%v on %s", s.State, map[domain.ConfigDir]string{dirA: "A", dirB: "B"}[s.Dir])
	for _, since := range needsYouSince(v) {
		shown += fmt.Sprintf(", alert since %.1f", since.Sub(t0).Seconds())
	}
	return shown
}

// A session is resumed on account B while its first process stays open on
// account A, idle, and then asks for a permission. The hooks and status lines
// come as Claude Code 2.1.358 sends them, up to the first process's
// idle_prompt. The lists come half a second after a hook, and every five
// seconds. A process that is killed sends no end.
func TestTracker_ASessionInTwoAccountsIsShownWhereItWaitsAndAlertsOnce(t *testing.T) {
	onA := process{dir: dirA, pid: pidA, started: 0, ended: 1300}
	onAccountB := process{dir: dirB, pid: pidB, started: 79, ended: 1100, does: []spell{allows(82), idles(1000)}}
	steps := []step{
		hookAt(0, "SessionStart", source("startup")),
		hookAt(2, "UserPromptSubmit"), lineAt(2),
		hookAt(3, "Stop"), lineAt(6),
		hookAt(80, "SessionStart", source("resume"), onB),
		hookAt(81, "UserPromptSubmit", onB), lineAt(81, lineOnB),
		hookAt(82, "PreToolUse", inBash, onB), hookAt(82, "PermissionRequest", inBash, onB),
		hookAt(144, "Notification", telling("permission_prompt"), onB),
		hookAt(603, "Notification", telling("idle_prompt")),
		lineAt(700),
		hookAt(1000, "PostToolUse", inBash, onB), hookAt(1001, "Stop", onB),
	}
	ends := []step{hookAt(1100, "SessionEnd", onB), hookAt(1300, "SessionEnd")}
	untilAnswered := []string{
		"0.0: starting on A", "0.2: working on A", "0.3: idle on A",
		"8.0: starting on B", "8.1: working on B", "8.2: needs_you on B",
		"28.2: needs_you on B, alert since 8.2",
	}

	for name, tc := range map[string]struct {
		kind  domain.Kind
		steps []step
		then  []string
	}{
		"in the background": {
			domain.KindBackground, slices.Concat(steps, ends),
			[]string{"100.5: idle on B", "110.0: idle on A", "130.0: ended on A", "130.5: parked on A"},
		},
		"in the background, with no end heard": {
			domain.KindBackground, steps,
			[]string{"100.5: idle on B", "110.5: idle on A", "130.5: parked on A"},
		},
		"in a terminal": {
			domain.KindInteractive, slices.Concat(steps, ends),
			[]string{"100.1: idle on B", "110.0: idle on A", "130.0: ended on A"},
		},
		"in a terminal, with no end heard": {
			domain.KindInteractive, steps,
			[]string{"100.1: idle on B", "110.5: idle on A", "130.5: ended on A"},
		},
	} {
		for order, processes := range map[string][]process{"A listed first": {onA, onAccountB}, "B listed first": {onAccountB, onA}} {
			t.Run(name+", "+order, func(t *testing.T) {
				if got, want := played(t, tc.kind, processes, tc.steps), slices.Concat(untilAnswered, tc.then); !slices.Equal(got, want) {
					t.Errorf("the page shows\n%q\nwant\n%q", got, want)
				}
			})
		}
	}
}

// played returns each change of what the page shows of s1 while steps come in
// and the lists of both processes are taken, with its time in seconds.
func played(t *testing.T, kind domain.Kind, processes []process, steps []step) []string {
	t.Helper()
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	var seen []string
	last, nextList := "", 5
	for tenth := range 1400 {
		h.clock.Set(tenths(tenth))
		for ; len(steps) > 0 && steps[0].tenth == tenth; steps = steps[1:] {
			h.tr.Apply(steps[0].event)
			nextList = min(nextList, tenth+5)
		}
		if tenth == nextList {
			for _, p := range processes {
				h.tr.ApplyPoll(p.dir, tenths(tenth), p.list(kind, tenth))
			}
			nextList += 50
		}
		if shown := shownOn(t, h.tr.Snapshot()); shown != last {
			seen, last = append(seen, fmt.Sprintf("%.1f: %s", float64(tenth)/10, shown)), shown
		}
	}
	return seen
}

// turn is the hooks of a turn that starts at from and ends at to.
func turn(from, to int, change ...func(*domain.Hook)) []step {
	return []step{hookAt(from, "UserPromptSubmit", change...), hookAt(to, "Stop", change...)}
}

// asking is the hooks of a permission that a process asks for at tenth.
func asking(tenth int, change ...func(*domain.Hook)) []step {
	change = append(change, inBash)
	return []step{hookAt(tenth, "PreToolUse", change...), hookAt(tenth, "PermissionRequest", change...)}
}

// late is steps whose hooks reach the server by as many tenths of a second late.
func late(by int, steps []step) []step {
	for i := range steps {
		steps[i].tenth += by
	}
	return steps
}

// A question that waits is shown once the other process has nothing to do, and
// is still the same one: an alert with another time would notify again.
func TestTracker_AQuestionInEitherProcessIsShownAndAlertsOnce(t *testing.T) {
	startA, resumeB := hookAt(0, "SessionStart", source("startup")), hookAt(200, "SessionStart", source("resume"), onB)
	inHelper := func(h *domain.Hook) { h.AgentID = "agent-1" }
	untilB := []string{"starting on A", "idle on A", "starting on B", "working on B", "needs_you on B"}
	const alertOnB = "needs_you on B, alert since 25.0"
	for name, tc := range map[string]struct {
		a, b  process
		steps []step
		want  []string
	}{
		"the user goes on in the old one, twice": {
			process{does: []spell{works(500), idles(600), works(900), idles(1000)}},
			process{started: 199, does: []spell{works(202), allows(250)}},
			slices.Concat([]step{startA, resumeB, hookAt(202, "UserPromptSubmit", onB)}, asking(250, onB), turn(500, 600), turn(900, 1000)),
			append(slices.Clip(untilB), alertOnB, "working on A", alertOnB, "working on A", alertOnB),
		},
		"the user goes on in the old one, and closes it": {
			process{does: []spell{works(500)}, ended: 650},
			process{started: 199, does: []spell{works(202), allows(250)}},
			slices.Concat([]step{startA, resumeB, hookAt(202, "UserPromptSubmit", onB)}, asking(250, onB),
				[]step{hookAt(500, "UserPromptSubmit"), hookAt(650, "SessionEnd")}),
			append(slices.Clip(untilB), alertOnB, "working on A", alertOnB),
		},
		"a helper of the old one answers before the alert is due": {
			process{does: []spell{works(2), idles(6), works(405), idles(456)}},
			process{started: 199, does: []spell{works(202), allows(250)}},
			slices.Concat([]step{startA}, turn(2, 6), []step{resumeB, hookAt(202, "UserPromptSubmit", onB)}, asking(250, onB),
				[]step{hookAt(404, "SubagentStop", inHelper)}, turn(405, 456)),
			[]string{"starting on A", "working on A", "idle on A", "starting on B", "working on B", "needs_you on B", "working on A", alertOnB},
		},
		"both ask, and the newer question is answered": {
			process{does: []spell{works(50), allows(100)}},
			process{started: 400, does: []spell{works(500), allows(600), works(800), idles(900)}},
			slices.Concat([]step{startA, hookAt(50, "UserPromptSubmit")}, asking(100),
				[]step{hookAt(401, "SessionStart", source("resume"), onB), hookAt(500, "UserPromptSubmit", onB)}, asking(600, onB),
				[]step{hookAt(800, "PostToolUse", inBash, onB), hookAt(900, "Stop", onB)}),
			[]string{
				"starting on A", "idle on A", "working on A", "needs_you on A", "needs_you on A, alert since 10.0",
				"starting on B", "needs_you on A, alert since 10.0", "working on B", "needs_you on B", "needs_you on B, alert since 60.0",
				"working on B", "needs_you on A, alert since 10.0",
			},
		},
		"no hook tells of it": {
			process{does: []spell{{300, "waiting", "dialog open"}}},
			process{started: 199, does: []spell{works(201), idles(600)}},
			slices.Concat([]step{startA, resumeB}, turn(201, 600, onB)),
			[]string{"starting on A", "idle on A", "starting on B", "working on B", "needs_you on A, alert since 30.5"},
		},
		"its hooks come after a list of the old one": {
			process{does: []spell{works(210), idles(220)}},
			process{started: 199, does: []spell{works(272), allows(273)}},
			slices.Concat([]step{startA, resumeB}, turn(210, 220), late(4, append([]step{hookAt(272, "UserPromptSubmit", onB)}, asking(273, onB)...))),
			[]string{"starting on A", "idle on A", "starting on B", "idle on B", "working on A", "idle on A", "needs_you on B", "needs_you on B, alert since 27.5"},
		},
	} {
		tc.a.dir, tc.a.pid, tc.b.dir, tc.b.pid = dirA, pidA, dirB, pidB
		tc.a.ended, tc.b.ended = cmp.Or(tc.a.ended, never), never
		for _, kind := range []domain.Kind{domain.KindInteractive, domain.KindBackground} {
			for order, processes := range map[string][]process{"A listed first": {tc.a, tc.b}, "B listed first": {tc.b, tc.a}} {
				t.Run(fmt.Sprintf("%s, %v, %s", name, kind, order), func(t *testing.T) {
					got := played(t, kind, processes, tc.steps)
					for i, shown := range got {
						_, got[i], _ = strings.Cut(shown, ": ")
					}
					if !slices.Equal(got, tc.want) {
						t.Errorf("the page shows\n%q\nwant\n%q", got, tc.want)
					}
				})
			}
		}
	}
}

// The user closes a window that waits, and resumes the session on another account
// before the last list of the first one is in. Only one window is open at a time.
func TestTracker_AClosedWindowThatWaitedRaisesNoAlertInTheNext(t *testing.T) {
	onA := process{dir: dirA, pid: pidA, does: []spell{allows(350)}, ended: 400}
	onAccountB := process{dir: dirB, pid: pidB, started: 409, ended: never}
	start := hookAt(410, "SessionStart", source("resume"), onB)
	for name, steps := range map[string][]step{
		"it starts": {start},
		"it draws its status line before it starts": {lineAt(409, lineOnB), start},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			opened := append([]step{hookAt(0, "SessionStart", source("startup")), hookAt(340, "UserPromptSubmit")}, append(asking(350), lineAt(395))...)
			for _, s := range slices.Concat(opened, []step{hookAt(400, "SessionEnd")}, steps) {
				h.clock.Set(tenths(s.tenth))
				h.tr.Apply(s.event)
			}
			h.clock.Set(tenths(412))
			h.tr.ApplyPoll(dirA, tenths(398), onA.list(domain.KindInteractive, 398))

			var seen []string
			for tenth := 420; tenth <= 820; tenth += 50 {
				h.clock.Set(tenths(tenth))
				h.tr.ApplyPoll(dirA, tenths(tenth), onA.list(domain.KindInteractive, tenth))
				h.tr.ApplyPoll(dirB, tenths(tenth), onAccountB.list(domain.KindInteractive, tenth))
				seen = append(seen, shownOn(t, h.tr.Snapshot()))
			}
			if got := slices.Compact(seen); !slices.Equal(got, []string{"idle on B"}) {
				t.Errorf("the page shows %q, want it idle on B throughout", got)
			}
		})
	}
}

// inTwoAccounts is a tracker with s1 idle in a process on account A, and since
// second 20 at work in another one on account B.
func inTwoAccounts(t *testing.T, accounts ...domain.Account) *harness {
	t.Helper()
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	for _, a := range accounts {
		h.tr.SetAccount(a)
	}
	h.tr.Apply(hookAt(0, "SessionStart", source("startup")).event)
	h.tr.Apply(hookAt(200, "SessionStart", source("resume"), onB).event)
	h.tr.Apply(hookAt(201, "UserPromptSubmit", onB).event)
	h.listBoth(21)
	return h
}

// never is the end of a process that outlives the test.
const never = 1 << 30

// listBoth lists s1 on both accounts, with the processes of inTwoAccounts.
func (h *harness) listBoth(sec int) {
	h.clock.Set(at(sec))
	h.tr.ApplyPoll(dirA, at(sec), process{dir: dirA, pid: pidA, ended: never}.list(domain.KindInteractive, sec*10))
	working := process{dir: dirB, pid: pidB, started: 199, ended: never}.list(domain.KindInteractive, sec*10)
	working[0].Status = "busy"
	h.tr.ApplyPoll(dirB, at(sec), working)
}

// A call carries the email of the account that made it, when that is signed in.
func TestTracker_ACallCountsForTheAccountWhoseEmailItCarries(t *testing.T) {
	const first, second, third = "first@example.com", "second@example.com", "third@example.com"
	for name, tc := range map[string]struct {
		emailA, emailB, emailC, call string
		want                         domain.ConfigDir
		// emailThen is what account B has once the call is in.
		emailThen string
	}{
		"of the account that the session is on": {first, second, third, second, dirB, second},
		"of another account":                    {first, second, third, first, dirA, second},
		"of none":                               {first, second, third, "", dirB, second},
		"of none, as another account":           {"", second, third, "", dirB, second},
		"of an account not known":               {first, second, third, "fourth@example.com", dirB, second},
		"of both accounts":                      {first, first, third, first, dirB, first},
		"of two other accounts":                 {first, second, first, first, dirB, second},
		"of two other accounts, that of the session's not known": {first, "", first, first, dirB, ""},
		"of another account, that of the session's not known":    {first, "", third, first, dirA, ""},
		"that only the session's account can have":               {first, "", third, second, dirB, second},
		"that another account can have":                          {"", "", third, first, dirB, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := inTwoAccounts(t, domain.Account{Dir: dirA, Email: tc.emailA}, domain.Account{Dir: dirB, Email: tc.emailB}, domain.Account{Dir: dirC, Email: tc.emailC})
			call := request(at(22), s1, "Opus 5.5", 0.5)
			call.Email = tc.call

			h.tr.RecordAPI(call)

			for _, dir := range []domain.ConfigDir{dirA, dirB, dirC} {
				want := 0.0
				if dir == tc.want {
					want = 0.5
				}
				if got := h.account(dir).SpendMonthUSD; !near(got, want) {
					t.Errorf("%s has used $%v, want $%v", dir, got, want)
				}
			}
			if got := h.account(dirB).Email; got != tc.emailThen {
				t.Errorf("account B has the email %q, want %q", got, tc.emailThen)
			}
			if _, _, _, usage := h.rec.recorded(); len(usage) != 1 || usage[0].dir != tc.want {
				t.Errorf("the history got %+v, want the call on %s", usage, tc.want)
			}
		})
	}
}

// The export of a call can come seconds after it, when its process has ended.
func TestTracker_ALateCallCountsForTheAccountThatMadeIt(t *testing.T) {
	h := inTwoAccounts(t, domain.Account{Dir: dirA, Email: "first@example.com"}, domain.Account{Dir: dirB, Email: "second@example.com"})
	h.tr.Apply(hookAt(220, "SessionEnd").event)
	h.clock.Set(at(25))
	h.tr.ApplyPoll(dirA, at(25), nil)
	call := request(at(21), s1, "Opus 5.5", 0.5)
	call.Email = "first@example.com"

	h.tr.RecordAPI(call)

	if got := h.account(dirA).SpendMonthUSD; !near(got, 0.5) {
		t.Errorf("account A has used $%v, want $0.5", got)
	}
}

// The user closes the old window, and then the new one: nothing is left of the
// session, though a list had it on both accounts seconds ago.
func TestTracker_AProcessThatIsNoLongerListedTakesNothingOver(t *testing.T) {
	h := inTwoAccounts(t)
	h.clock.Set(at(25))
	h.tr.ApplyPoll(dirA, at(25), nil)
	h.tr.Apply(hookAt(260, "SessionEnd", onB).event)

	if got := h.session(s1); got.State != domain.StateEnded || got.Dir != dirB {
		t.Errorf("s1 is %v on %s, want it ended on %s", got.State, got.Dir, dirB)
	}
}

// The lists of account B fail for a day, and its process gives no sign, while
// that of account A is listed throughout.
func TestTracker_ASessionGivenUpOnOneAccountGoesOnInTheOther(t *testing.T) {
	const day = 86400
	h := inTwoAccounts(t)
	h.listBoth(22)
	h.clock.Set(at(22 + day))
	h.tr.ApplyPoll(dirA, at(22+day), process{dir: dirA, pid: pidA, ended: never}.list(domain.KindInteractive, (22+day)*10))
	if got := h.session(s1); got.Dir != dirB || got.State != domain.StateWorking {
		t.Fatalf("s1 is %v on %s, want it at work on %s until it is given up", got.State, got.Dir, dirB)
	}

	if !h.tr.Unheard(dirB) {
		t.Error("no session of account B is found a day after the last sign of it")
	}
	h.tr.GiveUp(dirB)

	if got := h.session(s1); got.Dir != dirA || got.State != domain.StateIdle {
		t.Errorf("s1 is %v on %s, want it idle on %s", got.State, got.Dir, dirA)
	}
	if h.tr.Unheard(dirB) {
		t.Error("a session of account B is found after all were given up")
	}
}

// What the process on account B has heard says nothing of account A, whose
// older reading the other process goes on reporting once it has taken over.
func TestTracker_AProcessThatTakesOverBringsNoFreshReading(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Alerts: defaultAlerts}, dirA, dirB)
	h.tr.RecordAPI(request(at(5), s3, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(6, s3, 100), 2000))
	h.tr.Apply(hookAt(200, "SessionStart", source("resume"), onB).event)
	h.tr.Apply(hookAt(201, "UserPromptSubmit", onB).event)
	h.listBoth(21)
	h.tr.RecordAPI(request(at(22), s1, "Opus 5.5", 0.1))
	h.tr.Apply(hookAt(230, "SessionEnd", onB).event)
	if got := h.session(s1); got.Dir != dirA {
		t.Fatalf("s1 is on %s, want it on %s", got.Dir, dirA)
	}

	if got := shownWeekly(h, fromProcess(withAPITime(weeklyFrom(24, s1, 97), 50_000), pidA)); got != 100 {
		t.Errorf("account A shown at %v%% of its week, want 100%%: the call was made on B", got)
	}
}

// The user goes back to the window on account A. Both processes live, so each
// one's API time goes on from what its last line reported.
func TestTracker_GoingBackToTheOtherProcessKeepsWhatItReported(t *testing.T) {
	h := newSubscribedHarness(t, tracker.Config{Alerts: defaultAlerts}, dirA, dirB)
	h.tr.RecordAPI(request(at(5), s3, "Opus 5.5", 0.1))
	shownWeekly(h, withAPITime(weeklyFrom(6, s3, 100), 2000))
	h.tr.Apply(hookAt(70, "SessionStart", source("startup")).event)
	h.tr.Apply(hookAt(200, "SessionStart", source("resume"), onB).event)
	h.tr.Apply(hookAt(201, "UserPromptSubmit", onB).event)
	shownWeekly(h, fromProcess(withAPITime(weeklyFrom(21, s1, 100), 1000), pidA))
	h.tr.Apply(hookAt(220, "UserPromptSubmit").event)
	if got := h.session(s1); got.Dir != dirA {
		t.Fatalf("s1 is on %s, want it on %s", got.Dir, dirA)
	}

	if got := shownWeekly(h, fromProcess(withAPITime(weeklyFrom(24, s1, 3), 2000), pidA)); got != 3 {
		t.Errorf("account A shown at %v%% of its week, want 3%%: its API time has grown", got)
	}
}

// A process that doesn't count still tells of its own account.
func TestTracker_AStatusLineBesideTheSessionTellsOfItsAccount(t *testing.T) {
	h := inTwoAccounts(t)

	got := shownWeekly(h, fromProcess(weeklyFrom(30, s1, 42), pidA))

	if s := h.session(s1); got != 42 || s.Dir != dirB {
		t.Errorf("account A shown at %v%% of its week, s1 on %s; want 42%%, and s1 on %s", got, s.Dir, dirB)
	}
}

// A server that starts again goes by the process that its history has, as long
// as that one has something to do or the other one has nothing either.
func TestTracker_ARestoredSessionStaysWithItsProcess(t *testing.T) {
	for name, tc := range map[string]struct {
		kept  domain.State
		other []spell
		want  string
	}{
		"it waits, and the other one idles": {domain.StateNeedsYou, nil, "needs_you on A, alert since -60.0"},
		"it idles, and the other one too":   {domain.StateIdle, nil, "idle on A"},
		"it idles, and the other one waits": {domain.StateIdle, []spell{allows(-700)}, "needs_you on B"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
			h.tr.Restore(tracker.Restored{Sessions: []domain.Session{restoredSession(s1, tc.kept, at(-60))}})
			other := process{dir: dirB, pid: pidB, started: -900, ended: never, does: tc.other}

			h.tr.ApplyPoll(dirB, at(0), other.list(domain.KindInteractive, 0))

			if got := shownOn(t, h.tr.Snapshot()); got != tc.want {
				t.Errorf("the page shows %q, want %q", got, tc.want)
			}
		})
	}
}
