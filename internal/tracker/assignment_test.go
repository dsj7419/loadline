package tracker_test

import (
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/projectmap"
	"github.com/dsj7419/loadline/internal/tracker"
)

// acme is the pattern that assigns a client's projects, as the user wrote it,
// and harborAPI and tideTables are two of them. elsewhere is a folder that no
// pattern of the tests matches.
var (
	acme       = onThisSystem("/srv/acme/**", "D:/work/acme/**")
	harborAPI  = onThisSystem("/srv/acme/harbor-api", `D:\work\acme\harbor-api`)
	tideTables = onThisSystem("/srv/acme/tide-tables", `D:\work\acme\tide-tables`)
	elsewhere  = onThisSystem("/srv/notes", `D:\work\notes`)
)

// onThisSystem returns the spelling of a path for the system the tests run
// on: a path without a drive is not absolute on Windows, and belongs to none.
func onThisSystem(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// mainAndB are the names the config gives dirA and dirB.
var mainAndB = map[domain.ConfigDir]domain.AccountConfig{dirA: {Label: "Main"}, dirB: {Label: "B"}}

// assigning returns a map with one entry, which assigns the folders pattern
// matches to account.
func assigning(t *testing.T, pattern string, account domain.ConfigDir) *projectmap.Map {
	t.Helper()
	return projectMap(t, projectmap.Entry{Path: pattern, Pattern: pattern, Account: account})
}

func projectMap(t *testing.T, entries ...projectmap.Entry) *projectmap.Map {
	t.Helper()
	m, err := projectmap.New(entries)
	if err != nil {
		t.Fatalf("projectmap.New(%+v): %v", entries, err)
	}
	return m
}

// inFolder is st, reported from a session of dir's account in project.
func inFolder(st domain.Status, dir domain.ConfigDir, project string) domain.Status {
	st.Dir, st.ProjectDir = dir, project
	return st
}

// assignment is what the view says of the account a session's folder belongs
// to.
type assignment struct {
	account, by string
	mismatch    bool
}

func assignmentOf(s tracker.SessionView) assignment {
	return assignment{account: s.AssignedAccount, by: s.AssignedBy, mismatch: s.Mismatch}
}

func (h *harness) assertAssigned(when string, id domain.SessionID, want assignment) {
	h.t.Helper()
	if got := assignmentOf(h.session(id)); got != want {
		h.t.Errorf("%s: session %s shows %+v, want %+v", when, id, got, want)
	}
}

func TestView_PurposeOnAccounts(t *testing.T) {
	accounts := map[domain.ConfigDir]domain.AccountConfig{dirA: {Purpose: "Client work"}, dirC: {Purpose: "Nightly jobs"}}
	h := newHarness(t, tracker.Config{Accounts: accounts})
	// The tracker reads its config under its own lock, so it keeps a copy.
	accounts[dirA] = domain.AccountConfig{Purpose: "changed later"}
	h.tr.AddAccounts([]domain.ConfigDir{dirA, dirB, dirC})

	for dir, want := range map[domain.ConfigDir]string{dirA: "Client work", dirB: "", dirC: "Nightly jobs"} {
		if got := h.account(dir).Purpose; got != want {
			t.Errorf("account %s shows the purpose %q, want %q", dir, got, want)
		}
	}
}

func TestView_AssignmentOnSessions(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirA)})
	h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))
	h.tr.Apply(inFolder(statusLine(0, s2), dirB, harborAPI))
	h.tr.Apply(inFolder(statusLine(0, s3), dirB, elsewhere))

	matched, mismatched := assignment{account: "Main", by: acme}, assignment{account: "Main", by: acme, mismatch: true}
	h.assertAssigned("in the assigned account", s1, matched)
	h.assertAssigned("in another account", s2, mismatched)
	h.assertAssigned("in a folder of no account", s3, assignment{})

	h.tr.Apply(onDir(sessionEnd(1, s2, "logout"), dirB))
	if got := h.session(s2).State; got != domain.StateEnded {
		t.Fatalf("the session is %v, want ended", got)
	}
	h.assertAssigned("once it has ended", s2, mismatched)
}

func TestView_WithoutAProjectMapNoSessionIsAssigned(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB})
	h.tr.Apply(inFolder(statusLine(0, s1), dirB, harborAPI))
	h.assertAssigned("without a map", s1, assignment{})
}

// The map can name an account of which nothing has been seen: no session, no
// probe, no poll. A session's folder is assigned to it all the same, under the
// name the config gives it, and it is not listed for that.
func TestView_AssignedAccountNotSeenYetHasItsConfiguredName(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirB)})
	h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))

	h.assertAssigned("before the account is seen", s1, assignment{account: "B", by: acme, mismatch: true})
	if got := h.tr.KnownDirs(); !slices.Equal(got, []domain.ConfigDir{dirA}) {
		t.Errorf("known accounts %v, want %s alone", got, dirA)
	}
}

// A session names the account it is assigned to as that account's own card
// does, whatever the name comes from.
func TestView_AssignedAccountIsNamedAsInTheAccountList(t *testing.T) {
	h := newHarness(t, tracker.Config{Projects: assigning(t, acme, dirB)})
	h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))
	h.tr.SetAccount(domain.Account{Dir: dirB, Email: "other@example.com"})

	if got := h.account(dirB).Label; got != "other" {
		t.Fatalf("the account is listed as %q, want the name in its email", got)
	}
	h.assertAssigned("once the account has an email", s1, assignment{account: "other", by: acme, mismatch: true})
}

// Two accounts can go by one name: here the config gives dirB the one that
// dirA has from its email. A session runs in another account than its folder's
// all the same.
func TestView_AMismatchIsBetweenAccountsNotTheirNames(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: map[domain.ConfigDir]domain.AccountConfig{dirB: {Label: "dev"}}, Projects: assigning(t, acme, dirB)})
	h.tr.SetAccount(domain.Account{Dir: dirA, Email: "dev@example.com"})
	h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))

	if got := h.session(s1).Account; got != "dev" {
		t.Fatalf("the session runs in %q, want the name in the account's email", got)
	}
	h.assertAssigned("in the other account of that name", s1, assignment{account: "dev", by: acme, mismatch: true})
}

// A view shows what the map answered when the session got its folder, and does
// not ask again: it is built several times a second, with the tracker locked.
// Asking allocates, so a view that did would allocate more with a map than
// without one.
func TestView_DoesNotAskTheMapAgain(t *testing.T) {
	const sessions = 100
	allocations := func(projects *projectmap.Map) float64 {
		h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: projects})
		for i := range sessions {
			h.tr.Apply(inFolder(statusLine(0, domain.SessionID(fmt.Sprintf("s%d", i))), dirA, harborAPI))
		}
		return testing.AllocsPerRun(10, func() { h.tr.Snapshot() })
	}

	without, with := allocations(nil), allocations(assigning(t, acme, dirA))
	if with >= without+sessions {
		t.Errorf("a view of %d sessions allocates %v times with a project map and %v times without, want no more for each session", sessions, with, without)
	}
}

// A session shows the account that starting in its folder would choose: both
// ask one map, start with the folder as the system names it and the view with
// the folder as Claude Code reports it. Through a link, both ask about the
// folder it leads to first.
func TestView_AssignmentAgreesWithStart(t *testing.T) {
	type folder struct {
		name     string
		start    string // as the system names the folder
		reported []string
		want     string // the label of its account
	}
	entries := []projectmap.Entry{
		{Path: "~/work/**", Pattern: "/srv/acme/work/**", Account: dirA},
		{Path: "~/work/*/vendor", Pattern: "/srv/acme/work/*/vendor", Account: dirB},
	}
	folders := []folder{
		{
			name: "a project", start: "/srv/acme/work/x", want: "Main",
			reported: []string{"/srv/acme/work/x", "/srv/acme/work/x/", "/srv/acme//work/x", "/srv/acme/work/./x"},
		},
		{name: "a more exact pattern", start: "/srv/acme/work/x/vendor", want: "B", reported: []string{"/srv/acme/work/x/vendor/"}},
		{name: "the folder of the pattern", start: "/srv/acme/work", want: "Main", reported: []string{"/srv/acme/work/"}},
		{name: "a longer name", start: "/srv/acme/workshop", reported: []string{"/srv/acme/workshop", "/srv/acme/workshop/"}},
		{name: "another letter case", start: "/srv/acme/Work/x", reported: []string{"/srv/acme/Work/x"}},
	}
	if runtime.GOOS == "windows" {
		entries = []projectmap.Entry{
			{Path: "D:/work/**", Pattern: "D:/work/**", Account: dirA},
			{Path: "D:/work/*/vendor", Pattern: "D:/work/*/vendor", Account: dirB},
			{Path: "//files/shared/**", Pattern: "//files/shared/**", Account: dirB},
		}
		folders = []folder{
			{
				name: "a project", start: `D:\Work\x`, want: "Main",
				reported: []string{"d:/work/x/", `D:\WORK\x`, `D:\Work\x`, `d:\work\x`, "D:/work/x"},
			},
			{name: "a more exact pattern", start: `D:\Work\x\Vendor`, want: "B", reported: []string{"d:/work/x/vendor/", `D:\WORK\X\VENDOR`}},
			{name: "the folder of the pattern", start: `D:\Work`, want: "Main", reported: []string{"d:/work/", `D:\WORK`}},
			{name: "a longer name", start: `D:\workshop`, reported: []string{`D:\workshop`, "d:/workshop/"}},
			{name: "a share", start: `\\files\shared\x`, want: "B", reported: []string{`\\FILES\Shared\x`, "//files/shared/x/"}},
			{name: "another drive", start: `E:\work\x`, reported: []string{`E:\work\x`, "e:/work/x/"}},
		}
	}
	m := projectMap(t, entries...)

	for _, f := range folders {
		t.Run(f.name, func(t *testing.T) {
			var atStart assignment
			if match, found := m.Resolve(f.start); found {
				atStart = assignment{account: mainAndB[match.Account].Label, by: match.Path, mismatch: match.Account != dirB}
			}
			if atStart.account != f.want {
				t.Fatalf("starting in %q chooses %q, want %q", f.start, atStart.account, f.want)
			}
			for _, reported := range f.reported {
				h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: m})
				h.tr.Apply(inFolder(statusLine(0, s1), dirB, reported))
				h.assertAssigned("reported as "+reported, s1, atStart)
				if got := h.session(s1).Project; got != reported {
					t.Errorf("the session's project is %q, want it as reported, %q", got, reported)
				}
			}
		})
	}
	for _, link := range links {
		t.Run(link.name, func(t *testing.T) { testAgreementThrough(t, link) })
	}
}

// A path that is not absolute says nothing of where the session runs, and must
// not be read as one below the folder the server was started in.
func TestView_ARelativeFolderBelongsToNoAccount(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, onThisSystem("/**", "?:/**"), dirA)})
	h.tr.Apply(inFolder(statusLine(0, s1), dirB, "harbor-api"))
	h.tr.Apply(inFolder(statusLine(0, s2), dirB, elsewhere))

	h.assertAssigned("in a relative folder", s1, assignment{})
	if got := h.session(s2).AssignedAccount; got != "Main" {
		t.Errorf("an absolute folder is assigned to %q, want Main", got)
	}
}

func TestTracker_RestoredSessionsAreAssigned(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirA)})
	matched, mismatched := restoredSession(s1, domain.StateIdle, at(-60)), restoredSession(s2, domain.StateEnded, at(-60))
	mismatched.Dir, mismatched.EndedAt = dirB, at(-60)
	unassigned := restoredSession(s3, domain.StateIdle, at(-60))
	matched.ProjectDir, mismatched.ProjectDir, unassigned.ProjectDir = harborAPI, tideTables, elsewhere

	h.tr.Restore(tracker.Restored{Sessions: []domain.Session{matched, mismatched, unassigned}})

	h.assertAssigned("restored in the assigned account", s1, assignment{account: "Main", by: acme})
	h.assertAssigned("restored in another account", s2, assignment{account: "Main", by: acme, mismatch: true})
	h.assertAssigned("restored in a folder of no account", s3, assignment{})

	h.tr.Apply(inFolder(statusLine(0, s3), dirA, harborAPI))
	h.assertAssigned("restored, then moved to an assigned folder", s3, assignment{account: "Main", by: acme})
}

func TestTracker_AssignmentFollowsAResumeOnAnotherAccount(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirA)})
	matched, mismatched := assignment{account: "Main", by: acme}, assignment{account: "Main", by: acme, mismatch: true}
	resume := func(sec int, dir domain.ConfigDir) domain.Hook {
		h := onDir(hook(sec, s1, "SessionStart"), dir)
		h.Source = "resume"
		return h
	}
	h.tr.Apply(inFolder(statusLine(0, s1), dirA, harborAPI))
	h.assertAssigned("before the resume", s1, matched)

	h.tr.Apply(inProcessB(resume(1, dirB)))
	h.assertAssigned("resumed in another account", s1, mismatched)

	h.tr.Apply(resume(2, dirA))
	h.assertAssigned("resumed in the assigned account", s1, matched)
}

func TestTracker_AssignmentFollowsAChangedProjectDir(t *testing.T) {
	notes := onThisSystem("/srv/notes/**", "D:/work/notes/**")
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: projectMap(
		t,
		projectmap.Entry{Path: acme, Pattern: acme, Account: dirA},
		projectmap.Entry{Path: notes, Pattern: notes, Account: dirB},
	)})
	inAcme, inNotes := assignment{account: "Main", by: acme}, assignment{account: "B", by: notes, mismatch: true}

	h.tr.Apply(hook(0, s1, "SessionStart"))
	h.assertAssigned("before its folder is known", s1, assignment{})

	poll := busyPoll(1, s1)
	poll.Cwd = harborAPI
	h.tr.ApplyPoll(dirA, at(1), []domain.Poll{poll})
	h.assertAssigned("once a poll says where it runs", s1, inAcme)

	h.tr.Apply(inFolder(statusLine(2, s1), dirA, elsewhere))
	h.assertAssigned("moved to a folder of another account", s1, inNotes)

	h.tr.Apply(statusLine(3, s1))
	h.assertAssigned("after a status line without a folder", s1, inNotes)

	h.tr.Apply(inFolder(statusLine(4, s1), dirA, onThisSystem("/srv/scratch", `D:\scratch`)))
	h.assertAssigned("moved to a folder of no account", s1, assignment{})

	h.tr.Apply(inFolder(statusLine(5, s1), dirA, tideTables))
	h.assertAssigned("moved back to an assigned folder", s1, inAcme)
}

// twoMismatchedSessions has two sessions run in dirB, in folders that the
// project map, if there is one, assigns to dirA. One waits for the user.
func twoMismatchedSessions(t *testing.T, projects *projectmap.Map) *harness {
	t.Helper()
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Alerts: defaultAlerts, Projects: projects})
	h.tr.AddAccounts([]domain.ConfigDir{dirA, dirB})
	h.tr.Apply(inFolder(statusLine(0, s1), dirB, harborAPI))
	h.tr.Apply(inFolder(statusLine(1, s2), dirB, tideTables))
	h.tr.Apply(inFolder(statusLine(2, s3), dirA, elsewhere))
	h.tr.Apply(onDir(hook(3, s1, "PermissionRequest"), dirB))
	h.clock.Set(at(60))
	return h
}

func TestTracker_AssignmentRaisesNoAlert(t *testing.T) {
	h := twoMismatchedSessions(t, assigning(t, acme, dirA))
	if !h.session(s1).Mismatch || !h.session(s2).Mismatch {
		t.Fatal("the sessions are not shown in another account than their folders'")
	}
	var alerts []domain.AlertKind
	for _, a := range h.tr.Snapshot().Alerts {
		alerts = append(alerts, a.Kind)
	}
	if want := []domain.AlertKind{domain.AlertNeedsYou}; !slices.Equal(alerts, want) {
		t.Errorf("alerts %v, want %v alone, for the session that waits for the user", alerts, want)
	}
}

// Which account a folder belongs to is a fact beside the rest of the view, and
// nothing else in it depends on that: the accounts, the order of the sessions,
// the alerts and the totals are those of a tracker without a map, and so is
// what the history is given to keep.
func TestView_AssignmentChangesNothingElse(t *testing.T) {
	without, with := twoMismatchedSessions(t, nil), twoMismatchedSessions(t, assigning(t, acme, dirA))

	view, assigned := with.tr.Snapshot(), 0
	for i := range view.Sessions {
		s := &view.Sessions[i]
		if s.AssignedAccount != "" {
			assigned++
		}
		s.AssignedAccount, s.AssignedBy, s.Mismatch = "", "", false
	}
	if assigned != 2 {
		t.Fatalf("%d sessions are assigned an account, want 2", assigned)
	}
	if want := without.tr.Snapshot(); !reflect.DeepEqual(view, want) {
		t.Errorf("with a project map, and its own fields left out, the view is\n%+v\nwant\n%+v", view, want)
	}

	sessions, accounts, _, _ := with.rec.recorded()
	wantSessions, wantAccounts, _, _ := without.rec.recorded()
	if !reflect.DeepEqual(sessions, wantSessions) || !reflect.DeepEqual(accounts, wantAccounts) {
		t.Errorf("recorded sessions %+v and accounts %+v, want %+v and %+v", sessions, accounts, wantSessions, wantAccounts)
	}
}

// The clock being set back moves a session's times and leaves its folder.
func TestTracker_AssignmentOutlastsTheClockBeingSetBack(t *testing.T) {
	h := newHarness(t, tracker.Config{Accounts: mainAndB, Projects: assigning(t, acme, dirA)})
	h.tr.Apply(inFolder(statusLine(0, s1), dirB, harborAPI))
	h.clock.Set(t0.Add(-time.Hour))
	h.assertAssigned("an hour earlier", s1, assignment{account: "Main", by: acme, mismatch: true})
}
