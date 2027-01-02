package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/accounts"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/tracker"
)

const (
	nothing = `[]`
	busy    = `[{"sessionId":"s1","kind":"interactive","pid":4242,"status":"busy","cwd":"/work"}]`
	blocked = `[{"sessionId":"s1","kind":"background","state":"blocked","cwd":"/work"}]`
)

// oneFolder is a claude that lists the same sessions by each path.
type oneFolder struct {
	mu     sync.Mutex
	agents string
	// takes is how long a list takes.
	takes time.Duration
	// fails has every run fail.
	fails atomic.Bool
	// hangs, when set, has every run hang until it is closed, as a look at a
	// folder can whose drive is away.
	hangs atomic.Pointer[chan struct{}]
	// ran is how often claude ran for each path, and probed how often of those
	// it was asked for the sign-in.
	ran, probed map[domain.ConfigDir]int
}

func (c *oneFolder) Run(_ context.Context, dir domain.ConfigDir, args ...string) ([]byte, error) {
	if back := c.hangs.Load(); back != nil {
		<-*back
	}
	if c.fails.Load() {
		return nil, errors.New("claude fails")
	}
	c.mu.Lock()
	c.ran[dir]++
	isProbe := args[0] != "agents"
	if isProbe {
		c.probed[dir]++
	}
	agents, takes := c.agents, c.takes
	c.mu.Unlock()
	if isProbe {
		return []byte(`{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com"}`), nil
	}
	time.Sleep(takes)
	return []byte(agents), nil
}

func (c *oneFolder) lists(agents string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agents = agents
}

func (c *oneFolder) ranFor(dir domain.ConfigDir) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ran[dir]
}

func (c *oneFolder) probedFor(dir domain.ConfigDir) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.probed[dir]
}

// slowLink is a server for the account work, whose folder a link leads to as
// well.
type slowLink struct {
	*instance
	t          *testing.T
	work, link domain.ConfigDir
	// late is for how long from the start a look at the link takes too long.
	late   time.Duration
	claude *oneFolder
	// slept is how far the clock has gone ahead while the PC slept.
	slept atomic.Int64
}

func (f *slowLink) now() time.Time { return time.Now().Add(time.Duration(f.slept.Load())) }

// withSlowLink calls run in a bubble, once the server is ready. edit, when set,
// is called before the server runs.
func withSlowLink(t *testing.T, edit, run func(*slowLink)) {
	t.Helper()
	skiptest.NotOn(t, "darwin", "each path to a folder can have a sign-in of its own there")
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		f := &slowLink{
			t: t, work: config.ResolveConfigDir(filepath.Join(dir, "work"), dir), link: config.ResolveConfigDir(filepath.Join(dir, "link"), dir),
			late:   2 * time.Second,
			claude: &oneFolder{agents: nothing, ran: make(map[domain.ConfigDir]int), probed: make(map[domain.ConfigDir]int)},
		}
		if err := os.Mkdir(string(f.work), 0o700); err != nil {
			t.Fatal(err)
		}
		fspermtest.LinkFolder(t, string(f.link), string(f.work))
		ready := make(chan struct{})
		o := Options{
			Paths: config.Paths{DataDir: dir, SpoolDir: filepath.Join(dir, "spool"), DBFile: filepath.Join(dir, "loadline.db")},
			Home:  filepath.Join(dir, "home"), NoOpen: true, Runner: f.claude, Clock: f.now,
			Ready: func(string) {
				time.Sleep(2 * folderLookTimeout) // A late look has ended by then.
				close(ready)
			},
		}
		cfg := config.Defaults()
		cfg.Accounts = []config.AccountSetting{{ConfigDir: string(f.work)}}
		cfg.IdleExitMinutes = 0
		f.instance = newInstance(t.Context(), o, cfg, nil, 40001, []byte(strings.Repeat("ab", 32)), slog.New(slog.DiscardHandler))
		begun := time.Now()
		f.keys.look = func(dir domain.ConfigDir) (fspath.FileID, bool) {
			if dir == f.link && time.Since(begun) < f.late {
				time.Sleep(2 * folderLookTimeout)
			}
			return config.AccountFolder(dir)
		}
		if edit != nil {
			edit(f)
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		returned := make(chan error, 1)
		go func() {
			returned <- f.run(ctx, &connListener{conns: make(chan net.Conn), closed: make(chan struct{})})
		}()
		<-ready

		run(f)

		stop()
		if err := awaitStop(t, returned); err != nil {
			t.Error(err)
		}
	})
}

// prompt is the event of a session that begins to work, by the link.
func (f *slowLink) prompt(session string) protocol.Envelope {
	return protocol.Envelope{
		V: protocol.SchemaVersion, ID: fmt.Sprintf("%016x", time.Now().UnixNano()), Kind: protocol.KindHook, At: f.now(),
		ConfigDir: string(f.link), Payload: json.RawMessage(fmt.Sprintf(`{"session_id":%q,"hook_event_name":"UserPromptSubmit"}`, session)),
	}
}

// take has the server take an event in, as one that a hook sends.
func (f *slowLink) take(env protocol.Envelope) {
	f.t.Helper()
	if err := f.srv.ApplySpooledHook(env); err != nil {
		f.t.Fatal(err)
	}
	f.poller.Kick()
}

// s1 returns the session s1.
func (f *slowLink) s1() tracker.SessionView {
	f.t.Helper()
	sessions := f.tracker.Snapshot().Sessions
	i := slices.IndexFunc(sessions, func(s tracker.SessionView) bool { return s.ID == "s1" })
	if i < 0 {
		f.t.Fatalf("no s1 among %+v", sessions)
	}
	return sessions[i]
}

// assertS1 fails the test unless s1 is on dir, in state.
func (f *slowLink) assertS1(when string, dir domain.ConfigDir, state domain.State) {
	f.t.Helper()
	if s := f.s1(); s.Dir != dir || s.State != state {
		f.t.Errorf("%s: s1 is %v on %s, want it %v on %s", when, s.State, s.Dir, state, dir)
	}
}

// takeAway takes the folder out of reach, as a drive that goes away does, until
// putBack is called.
func (f *slowLink) takeAway() (putBack func()) {
	f.t.Helper()
	aside := string(f.work) + "-aside"
	if err := os.Rename(string(f.work), aside); err != nil {
		f.t.Fatal(err)
	}
	fspermtest.LinkAway(f.t, string(f.work))
	return func() {
		f.t.Helper()
		if err := os.Remove(string(f.work)); err != nil {
			f.t.Fatal(err)
		}
		if err := os.Rename(aside, string(f.work)); err != nil {
			f.t.Fatal(err)
		}
	}
}

// beginS1 has s1 begin by the link, which gets a card, as two looks at it are
// late.
func (f *slowLink) beginS1() {
	f.t.Helper()
	f.take(f.prompt("s1"))
	time.Sleep(f.late)
	if s := f.s1(); s.Dir != f.link {
		f.t.Fatalf("s1 is on %s, want it on the link's own card at first", s.Dir)
	}
}

// keepS1 has the history know s1 at work on the link's card. The look at the
// link is late as the history is restored, and at no other time.
func (f *slowLink) keepS1() {
	f.t.Helper()
	s := domain.NewSession("s1", f.link, time.Now().Add(-time.Hour))
	s.State = domain.StateWorking
	kept := f.history.record()
	kept.AccountChanged(domain.Account{Dir: f.link}, nil)
	kept.SessionChanged(s)
	if err := kept.Close(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	f.late = time.Millisecond
}

func TestInstance_SessionsOnTheCardOfASlowLinkGoToItsAccount(t *testing.T) {
	for name, tt := range map[string]struct {
		fromHistory bool
		// spooled is whether an event by the link waits for the server.
		spooled bool
		agents  string
		// takes is how long claude takes to list them.
		takes time.Duration
		want  domain.State
	}{
		"killed at once":                 {agents: nothing, want: domain.StateEnded},
		"at work":                        {agents: busy, want: domain.StateWorking},
		"blocked, without a process":     {agents: blocked, want: domain.StateNeedsYou},
		"listed as the account is found": {agents: busy, takes: 3 * time.Second, want: domain.StateWorking},
		"from the history, killed since": {fromHistory: true, spooled: true, agents: nothing, want: domain.StateEnded},
		"from the history, at work":      {fromHistory: true, agents: busy, want: domain.StateWorking},
	} {
		t.Run(name, func(t *testing.T) {
			withSlowLink(t, func(f *slowLink) {
				f.claude.agents, f.claude.takes = tt.agents, tt.takes
				if tt.fromHistory {
					f.keepS1()
				}
				if tt.spooled {
					if err := f.spool.Put(f.prompt("s2")); err != nil {
						t.Fatal(err)
					}
				}
			}, func(f *slowLink) {
				if !tt.fromHistory {
					f.beginS1()
					f.take(f.prompt("s2"))
				}
				ran := f.claude.ranFor(f.link)
				time.Sleep(10 * time.Second)
				var on []domain.ConfigDir
				for range 120 {
					on = append(on, f.s1().Dir)
					time.Sleep(time.Second)
				}

				if on = slices.Compact(on); len(on) > 1 {
					t.Errorf("s1 was on %v, want it on %s all the time", on, f.work)
				}
				f.assertS1("two minutes later", f.work, tt.want)
				f.claude.lists(nothing) // That has the server poll seldom.
				time.Sleep(accounts.DefaultEvery)
				if got := f.claude.ranFor(f.link); got != ran {
					t.Errorf("claude ran %d more times for a link to an account, want none", got-ran)
				}
			})
		})
	}
}

func TestInstance_SessionsOnTheCardOfASlowLinkWhoseDriveIsAway(t *testing.T) {
	t.Run("are lost after a day", func(t *testing.T) {
		withSlowLink(t, func(f *slowLink) { f.poller.Fast = time.Minute }, func(f *slowLink) {
			f.beginS1()
			f.take(f.prompt("s2"))
			f.takeAway()

			time.Sleep(domain.UnheardAfter - time.Minute)
			f.assertS1("within a day", f.link, domain.StateWorking)
			time.Sleep(6 * time.Minute)
			f.assertS1("after a day", f.link, domain.StateEnded)
		})
	})

	t.Run("are its account's once it is back", func(t *testing.T) {
		withSlowLink(t, nil, func(f *slowLink) {
			f.beginS1()
			putBack := f.takeAway()
			time.Sleep(time.Hour)
			f.claude.lists(busy)
			probed := f.claude.probedFor(f.work)
			putBack()
			time.Sleep(time.Minute)
			f.assertS1("back", f.work, domain.StateWorking)
			if f.claude.probedFor(f.work) == probed {
				t.Error("nobody asked who is signed in to a folder that is back")
			}

			f.claude.lists(nothing)
			time.Sleep(time.Minute)
			f.assertS1("killed after that", f.work, domain.StateEnded)
		})
	})
}

// Whatever keeps an account from giving a list, its sessions end after a day, and
// are back with their next event. A server that nothing else uses can end too.
func TestInstance_SessionsOfAnAccountWithoutAListEndAfterADay(t *testing.T) {
	for name, silence := range map[string]func(*oneFolder) (end func()){
		"claude fails": func(c *oneFolder) func() {
			c.fails.Store(true)
			return func() {}
		},
		"a poll never comes back": func(c *oneFolder) func() {
			back := make(chan struct{})
			c.hangs.Store(&back)
			return func() { close(back) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			withSlowLink(t, func(f *slowLink) {
				f.late, f.poller.Fast = 0, time.Minute
				f.claude.agents = busy
			}, func(f *slowLink) {
				f.take(f.prompt("s1"))
				time.Sleep(time.Minute)
				f.assertS1("listed", f.work, domain.StateWorking)
				defer silence(f.claude)()

				time.Sleep(domain.UnheardAfter - 2*time.Minute)
				f.assertS1("within a day", f.work, domain.StateWorking)
				time.Sleep(7 * time.Minute)
				f.assertS1("after a day", f.work, domain.StateEnded)
				if f.tracker.HasLive() {
					t.Error("a session that was given up keeps the server running")
				}

				f.take(f.prompt("s1"))
				time.Sleep(time.Hour)
				f.assertS1("heard again", f.work, domain.StateWorking)
			})
		})
	}
}

// When a PC wakes up after days, every sign is old. The drive, or claude, has some
// minutes to be back, each time anew, also when it was away before the PC slept.
func TestInstance_SessionsOutliveALongSleep(t *testing.T) {
	withSlowLink(t, func(f *slowLink) {
		f.late = 0
		f.claude.agents = busy
	}, func(f *slowLink) {
		f.take(f.prompt("s1"))
		for _, awayBefore := range []time.Duration{0, 5 * time.Minute} {
			time.Sleep(time.Hour)
			f.claude.fails.Store(true)
			time.Sleep(awayBefore)
			f.slept.Add(int64(3 * 24 * time.Hour))
			time.Sleep(3 * time.Minute)
			f.assertS1(fmt.Sprintf("three minutes awake, without a list, nor for %v before", awayBefore), f.work, domain.StateWorking)
			f.claude.fails.Store(false)
		}

		time.Sleep(time.Hour)
		f.assertS1("listed again", f.work, domain.StateWorking)
		f.slept.Add(int64(3 * 24 * time.Hour))
		f.claude.fails.Store(true)
		time.Sleep(5 * time.Minute)
		f.assertS1("five minutes awake, without a list", f.work, domain.StateEnded)
	})
}

// An event that didn't find the account in time can be applied at any later one,
// also just after the card's sessions have gone.
func TestInstance_ASessionThatComesToALinksCardLaterGoesToo(t *testing.T) {
	withSlowLink(t, nil, func(f *slowLink) {
		f.beginS1()
		time.Sleep(time.Minute)
		f.assertS1("first", f.work, domain.StateEnded)

		f.tracker.Apply(domain.Hook{Session: "s1", Dir: f.link, At: time.Now(), Name: "SessionStart"})
		f.assertS1("after the event", f.link, domain.StateStarting)
		time.Sleep(time.Minute)
		f.assertS1("a minute later", f.work, domain.StateEnded)
	})
}

// The server asks for the sessions and the sign-in of ~/.claude from the start,
// and that can be such a link.
func TestInstance_ALinkThatWasSlowAtTheStartAloneIsNotAskedAgain(t *testing.T) {
	var polls atomic.Int64
	withSlowLink(t, func(f *slowLink) {
		f.poller.OnPoll = func(time.Time) { polls.Add(1) }
		f.claude.agents, f.late = busy, 0
		f.poller.Sink = pollSink{Tracker: f.tracker, start: []domain.ConfigDir{f.link, f.work}, dropped: f.dropped}
		f.prober.Observe(f.link)
	}, func(f *slowLink) {
		time.Sleep(time.Minute)
		f.assertS1("after a minute", f.work, domain.StateWorking)
		ran := f.claude.ranFor(f.link)
		f.claude.lists(nothing) // That has the server poll seldom.
		time.Sleep(accounts.DefaultEvery)
		if got := f.claude.ranFor(f.link); got != ran {
			t.Errorf("claude ran %d more times for a link to an account, want none", got-ran)
		}

		f.claude.fails.Store(true)
		time.Sleep(time.Second)
		polls.Store(0)
		time.Sleep(time.Hour)
		if got := polls.Load(); got != 0 {
			t.Errorf("%d polls count as done while claude fails, want none", got)
		}
	})
}
