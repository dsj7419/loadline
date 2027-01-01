package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

const twoSignIns = "each path to a folder can have a sign-in of its own there"

// listAccounts makes the folders names, in the home directory, the accounts of
// the config. The dashboard has a card for each from the start.
func (f *serveFixture) listAccounts(names ...string) []domain.ConfigDir {
	f.t.Helper()
	var dirs []domain.ConfigDir
	var entries []string
	for _, name := range names {
		dirs = append(dirs, f.Dir(name))
		entries = append(entries, fmt.Sprintf(`{"configDir":"~/%s"}`, name))
	}
	f.WriteConfig(`{"accounts":[` + strings.Join(entries, ",") + `]}`)
	return dirs
}

// link has ~/a-link lead to dir, wherever it led before.
func (f *serveFixture) link(dir domain.ConfigDir) domain.ConfigDir {
	f.t.Helper()
	path := filepath.Join(f.Home, "a-link")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	fspermtest.LinkFolder(f.t, path, string(dir))
	return f.Dir("a-link")
}

func accountDirs(v tracker.View) []domain.ConfigDir {
	var dirs []domain.ConfigDir
	for _, a := range v.Accounts {
		dirs = append(dirs, a.Dir)
	}
	return dirs
}

func (f *serveFixture) assertAccounts(when string, want ...domain.ConfigDir) {
	f.t.Helper()
	if got := accountDirs(f.Snapshot()); !slices.Equal(got, want) {
		f.t.Fatalf("%s: accounts %v, want %v", when, got, want)
	}
}

func (f *serveFixture) assertSessionOn(when string, id domain.SessionID, want domain.ConfigDir) {
	f.t.Helper()
	if s, ok := daemontest.SessionByID(f.Snapshot(), id); !ok || s.Dir != want {
		f.t.Errorf("%s: session %s listed %t on %s, want it on %s", when, id, ok, s.Dir, want)
	}
}

func TestServe_AFolderReachedByTwoPathsIsOneAccount(t *testing.T) {
	skiptest.NotOn(t, "darwin", twoSignIns)
	for name, tt := range map[string]struct {
		folder string
		// listed are the accounts, the last of them by one path to folder, and
		// other is the other path.
		listed []string
		other  string
	}{
		"a link to a listed folder": {folder: ".claude-work", listed: []string{".claude", ".claude-work"}, other: "a-link"},
		"the main one, by a link":   {folder: ".claude", listed: []string{"a-link"}, other: ".claude"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			f.MakeDirs(f.Dir(tt.folder))
			f.link(f.Dir(tt.folder))
			accounts, other := f.listAccounts(tt.listed...), f.Dir(tt.other)
			listed := accounts[len(accounts)-1]
			for _, dir := range []domain.ConfigDir{listed, other} {
				f.Claude.SetAgents(dir, `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/work"}]`)
			}
			f.spool(f.Envelope(protocol.KindHook, other, t0, `{"session_id":"s0","hook_event_name":"SessionStart"}`))

			f.Start()
			waittest.For(t, "the spooled hook", func() bool {
				_, ok := daemontest.SessionByID(f.Snapshot(), "s0")
				return ok
			})
			f.assertAccounts("after a spooled hook", accounts...)
			f.assertSessionOn("after a spooled hook", "s0", listed)

			f.Hook(other, "s1", "UserPromptSubmit")
			f.assertAccounts("after a hook", accounts...)
			f.assertSessionOn("after a hook", "s1", listed)

			f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, other, t0, `{"session_id":"s1","rate_limits":{"seven_day":{"used_percentage":40}}}`))
			daemon.SendCall(t, f.Client(), "s1", t0)
			f.assertAccounts("after a status line", accounts...)
			if a, _ := daemontest.AccountByDir(f.Snapshot(), listed); a.SevenDay == nil || a.SevenDay.UsedPct != 40 || a.SpendMonthUSD != 1.5 {
				t.Errorf("the account is %+v, want 40%% of its week and $1.50 used", a)
			}

			polls := f.callsFor(listed, daemontest.AgentsCommand)
			f.passDebounce(len(accounts))
			waittest.For(t, "the polls that the hook asked for", func() bool { return f.callsFor(listed, daemontest.AgentsCommand) > polls })
			f.assertSessionOn("after the polls", "s1", listed)
			if polled := f.dirsCalled(daemontest.AgentsCommand); slices.Contains(polled, other) {
				t.Errorf("claude was asked for the sessions of %v, want %s left out", polled, other)
			}
		})
	}
}

func TestServe_EachPathToAFolderIsAnAccountOnMacOS(t *testing.T) {
	skiptest.OnlyOn(t, "darwin", "elsewhere the sign-in is in the folder")
	f := newServeFixture(t)
	f.listAccounts(".claude")
	link := f.link(f.DefaultDir())
	f.Start()

	f.Hook(link, "s1", "UserPromptSubmit")

	f.assertAccounts("after a hook", f.DefaultDir(), link)
	f.assertSessionOn("after a hook", "s1", link)
}

// What one account uses never counts for another, whatever a link to it did
// before.
func TestServe_ALinkThatChangesLeadsToTheAccountItLeadsToNow(t *testing.T) {
	skiptest.NotOn(t, "darwin", twoSignIns)
	f := newServeFixture(t)
	work, other := f.Dir(".claude-work"), f.Dir(".claude-other")
	f.MakeDirs(work, other)
	f.listAccounts(".claude-work", ".claude-other")
	link := f.link(work)
	f.Start()
	f.Hook(link, "s1", "UserPromptSubmit")
	f.assertSessionOn("first", "s1", work)

	f.link(other)
	f.Hook(link, "s2", "UserPromptSubmit")
	daemon.SendCall(t, f.Client(), "s2", t0)

	f.assertSessionOn("led elsewhere", "s1", work)
	f.assertSessionOn("led elsewhere", "s2", other)
	for dir, want := range map[domain.ConfigDir]float64{work: 0, other: 1.5} {
		if a, _ := daemontest.AccountByDir(f.Snapshot(), dir); a.SpendMonthUSD != want {
			t.Errorf("%s has used $%v, want $%v", dir, a.SpendMonthUSD, want)
		}
	}

	if err := os.Remove(filepath.Join(f.Home, "a-link")); err != nil {
		t.Fatal(err)
	}
	f.Hook(link, "s2", "UserPromptSubmit")
	f.assertSessionOn("gone", "s2", other)
}

// Nobody lists these, and each link sorts before the folder that it leads to.
func TestServe_AnAccountThatNobodyListsIsKeptUnderThePathMetFirst(t *testing.T) {
	skiptest.NotOn(t, "darwin", twoSignIns)
	f := newServeFixture(t)
	main, work := f.DefaultDir(), f.Dir(".claude-work")
	f.MakeDirs(work)
	linkTo := func(name string, dir domain.ConfigDir) domain.ConfigDir {
		fspermtest.LinkFolder(t, filepath.Join(f.Home, name), string(dir))
		return f.Dir(name)
	}
	history := f.openHistory()
	daemon.Record(t, history, func(r tracker.Recorder) {
		for i, kept := range []struct {
			dir     domain.ConfigDir
			costUSD float64
		}{
			{linkTo(".a-main", main), 1},
			{main, 200},
			{work, 500},
			{linkTo(".a-work", work), 0.01},
		} {
			session := domain.SessionID(fmt.Sprintf("s%d", i))
			r.AccountChanged(domain.Account{Dir: kept.dir}, nil)
			r.SessionChanged(domain.NewSession(session, kept.dir, t0.Add(-time.Hour)))
			r.UsageRecorded(kept.dir, domain.APIRequest{At: t0.Add(-time.Hour), Session: session, Model: "claude-opus-5-5", CostUSD: kept.costUSD}, nil)
		}
	})
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}

	f.Start()

	f.assertAccounts("from the history", main, work)
	for dir, want := range map[domain.ConfigDir]float64{main: 200, work: 500} {
		if a, _ := daemontest.AccountByDir(f.Snapshot(), dir); a.SpendMonthUSD != want {
			t.Errorf("%s has used $%v, want $%v", dir, a.SpendMonthUSD, want)
		}
	}
}

// The path that the history has can have led to another account's folder when
// it was written, so its use is nobody's, and nothing of it is changed on disk.
func TestServe_AnAccountKeptUnderAnotherPathGivesWayToTheListedOne(t *testing.T) {
	skiptest.NotOn(t, "darwin", twoSignIns)
	f := newServeFixture(t)
	main, link := f.DefaultDir(), f.link(f.DefaultDir())
	f.keepAccountAndSession()
	f.listAccounts("a-link")

	r := f.Start()
	f.assertAccounts("listed by a link", link)
	f.assertSessionOn("listed by a link", "s1", link)
	if a, _ := daemontest.AccountByDir(f.Snapshot(), link); a.SpendMonthUSD != 0 {
		t.Errorf("the account has used $%v before, want nothing", a.SpendMonthUSD)
	}
	if s, _ := daemontest.SessionByID(f.Snapshot(), "s1"); len(s.Models) != 1 || s.Models[0].CostUSD != 0.25 {
		t.Errorf("session s1 has used %+v, want the $0.25 from before", s.Models)
	}
	r.Stop(t)

	f.WriteConfig(`{}`)
	f.Start()
	f.assertAccounts("taken out of the config", main)
	f.assertSessionOn("taken out of the config", "s1", main)
	if a, _ := daemontest.AccountByDir(f.Snapshot(), main); a.SpendMonthUSD != 0.25 {
		t.Errorf("the account has used $%v, want the $0.25 from before", a.SpendMonthUSD)
	}
}

func TestServe_AnUnusedPathToAFolderGivesWayToTheOneInUse(t *testing.T) {
	skiptest.NotOn(t, "darwin", twoSignIns)
	f := newServeFixture(t)
	main, work := f.listAccounts(".claude")[0], f.Dir(".claude-work")
	f.MakeDirs(work)
	link := f.link(work)
	history := f.openHistory()
	daemon.Record(t, history, func(r tracker.Recorder) {
		r.AccountChanged(domain.Account{Dir: link, Email: "link@example.com"}, nil)
		r.AccountChanged(domain.Account{Dir: work, Email: "work@example.com"}, nil)
		r.SessionChanged(domain.NewSession("s1", work, t0.Add(-time.Hour)))
	})
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}

	f.Start()

	f.assertAccounts("from the history", main, work)
	f.assertSessionOn("from the history", "s1", work)
	if a, _ := daemontest.AccountByDir(f.Snapshot(), work); a.Email != "work@example.com" {
		t.Errorf("the account is %+v, want it as it was kept under the path in use", a)
	}
}
