// Package e2e_test runs the whole server in-process, fed the way Claude Code
// feeds it: hooks, status lines and OpenTelemetry posted to its routes, and
// `claude agents` and `claude auth status` answered by a stand-in claude.
package e2e_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// The run is sealed: claude on PATH is a stand-in that fails the run, and
// the home directory, Claude Code's config dir and Loadline's files are
// temporary, so that a server that loses its fake claude reaches neither the
// user's claude nor the user's account.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	root, err := hermetictest.PrivateTemp("loadline-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	unsealedEnv = os.Environ()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}
	tempRoot = root
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		code = sealed.Finish(code)
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}

// tempRoot is the private temporary folder TestMain makes, which the
// servers the tests run trust, with every folder above it.
var tempRoot string

// unsealedEnv is the test binary's environment as it was before TestMain
// sealed it, with the user's own home.
var unsealedEnv []string

const (
	// s1 is the session of the model call in the OpenTelemetry fixture.
	s1 domain.SessionID = "00000000-0000-4000-8000-000000000001"
	s2 domain.SessionID = "bbbbbbbb-0000-4000-8000-000000000002"

	otlpFixture = "../otlp/testdata/api_request.json"
)

// fixtureCallAt is when the fixture's model call was made.
var fixtureCallAt = time.Unix(0, 1795299794980000000)

// hangBound is how long any wait in these tests lasts before the run is
// taken to have hung. It decides nothing: each wait ends as soon as what it
// waits for holds, and a loaded machine with the race detector on can take
// seconds to start the server, open the history and restore it.
const hangBound = 30 * time.Second

// newMachine returns a machine whose clock starts a minute after the fixture's
// model call.
func newMachine(t *testing.T) *daemontest.Machine {
	t.Helper()
	m := daemontest.New(t, config.Platform{TrustFrom: tempRoot}, cli.Version)
	m.Clock = clocktest.New(fixtureCallAt.Add(time.Minute))
	return m
}

// onWallClock has a server run its deferred work on wall-clock timers.
func onWallClock(o *daemon.Options) { o.Ticker = nil }

func postLogs(t *testing.T, m *daemontest.Machine, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, wire.BaseURL(m.Port)+"/v1/logs", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Loadline-Token", string(m.Token()))
	resp, err := m.HTTP.Do(req)
	if err != nil {
		t.Fatalf("post logs: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post logs: status %d", resp.StatusCode)
	}
}

func needsYouAlerts(v tracker.View, id domain.SessionID) int {
	n := 0
	for _, a := range v.Alerts {
		if a.Kind == domain.AlertNeedsYou && a.Session == id {
			n++
		}
	}
	return n
}

// watched describes what the waits of the end-to-end test watch in v: each
// session's state and account, and the email account A shows. A wait that
// times out names only what it waited for; this tells which of the poll of
// dirA, the poll of dirB and the probe of account A never landed.
func watched(v tracker.View, dirA domain.ConfigDir) string {
	describe := func(id domain.SessionID) string {
		s, ok := daemontest.SessionByID(v, id)
		if !ok {
			return "absent"
		}
		return fmt.Sprintf("%s under %s", s.State, s.Dir)
	}
	email := "absent"
	if a, ok := daemontest.AccountByDir(v, dirA); ok {
		email = fmt.Sprintf("%q", a.Email)
	}
	return fmt.Sprintf("s1 %s, s2 %s, account A's email %s", describe(s1), describe(s2), email)
}

func TestE2E_HookStatusOTLPAndPollProduceView(t *testing.T) {
	m := newMachine(t)
	dirA, dirB := m.DefaultDir(), m.Dir(".claude-b")
	// Claude Code has run under both accounts, so their config dirs exist.
	m.MakeDirs(dirB)
	logs, err := os.ReadFile(otlpFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	// 1. The server, polling a claude that lists nothing yet. That first
	// answer may be applied after the feeds below, and then changes nothing:
	// s1 is too new for an absence to end it.
	m.Start(onWallClock)
	daemontest.WaitFor(t, "the first poll", func() bool {
		return slices.Contains(m.Claude.Calls(), daemontest.Call{Dir: dirA, Command: daemontest.AgentsCommand})
	})

	// 2. What the session's process reports from now on: s1 waits on a
	// permission prompt and s2 is busy.
	m.Claude.SetAgents(dirA, `[{"sessionId":"`+string(s1)+`","kind":"interactive","pid":4242,"status":"waiting",`+
		`"waitingFor":"permission prompt","cwd":"/work/demo","startedAt":1795299700000}]`)
	m.Claude.SetAgents(dirB, `[{"sessionId":"`+string(s2)+`","kind":"interactive","pid":4343,"status":"busy",`+
		`"cwd":"/work/other","startedAt":1795299700000}]`)

	// 3. The feeds, stamped a second before the polls that follow them. A hook
	// has the accounts polled that the server knows by then, so it goes only
	// once the server shows s2 under its account: dirB is then polled as well
	// as dirA.
	fedAt := m.Clock.Now()
	m.Clock.Advance(time.Second)
	// What the waits below last saw goes to the log if the test fails, since
	// a wait that times out says nothing of the state.
	var lastSeen string
	defer func() {
		if t.Failed() && lastSeen != "" {
			t.Logf("the last wait saw %s", lastSeen)
		}
	}()
	m.Send(wire.StatusPath, m.Envelope(protocol.KindStatus, dirB, fedAt,
		`{"session_id":"`+string(s2)+`","model":{"id":"claude-sonnet-5-5","display_name":"Sonnet 5.5"}}`))
	daemontest.WaitFor(t, "s2's status line", func() bool {
		snapshot := m.Snapshot()
		lastSeen = watched(snapshot, dirA)
		s, ok := daemontest.SessionByID(snapshot, s2)
		return ok && s.Dir == dirB
	})
	m.Send(wire.HookPath, m.Envelope(protocol.KindHook, dirA, fedAt,
		`{"session_id":"`+string(s1)+`","hook_event_name":"SessionStart","source":"startup","cwd":"/work/demo"}`))
	m.Send(wire.StatusPath, m.Envelope(protocol.KindStatus, dirA, fedAt,
		`{"session_id":"`+string(s1)+`","model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"},`+
			`"context_window":{"used_percentage":31},"rate_limits":{"seven_day":{"used_percentage":42,"resets_at":1795400000}}}`))
	postLogs(t, m, logs)

	// 4. The hook asked for polls, which find s1 waiting and s2 busy. Each
	// account's answer is applied as it comes, and the prober asks
	// who account A is on its own schedule, with the model call's email
	// standing in until then, so one snapshot must show all three.
	var v tracker.View
	daemontest.WaitFor(t, "s1 to need the user, s2 to work and account A's probed email", func() bool {
		v = m.Snapshot()
		lastSeen = watched(v, dirA)
		first, firstOK := daemontest.SessionByID(v, s1)
		second, secondOK := daemontest.SessionByID(v, s2)
		a, aOK := daemontest.AccountByDir(v, dirA)
		return firstOK && first.State == domain.StateNeedsYou &&
			secondOK && second.State == domain.StateWorking &&
			aOK && a.Email == "dev@example.com"
	})
	if len(v.Accounts) != 2 || v.Accounts[0].Dir != dirA || v.Accounts[1].Dir != dirB {
		t.Errorf("accounts %+v, want %s and %s", v.Accounts, dirA, dirB)
	}
	if a, _ := daemontest.AccountByDir(v, dirA); a.SevenDay == nil || a.SevenDay.UsedPct != 42 {
		t.Errorf("account A = %+v, want its status line's week", a)
	}
	first, _ := daemontest.SessionByID(v, s1)
	if first.WaitReason != "permission prompt" || first.Model != "Opus 5.5" || first.ContextPct != 31 {
		t.Errorf("s1 = %+v, want it waiting on a permission prompt, on Opus 5.5 at 31%% context", first)
	}
	if second, _ := daemontest.SessionByID(v, s2); second.Dir != dirB {
		t.Errorf("s2 = %+v, want it under %s", second, dirB)
	}
	if len(v.Models) == 0 || v.Models[0].Requests == 0 || v.Models[0].CostUSD <= 0 || len(first.Models) == 0 {
		t.Errorf("models %+v, s1's %+v; want the fixture's model call counted", v.Models, first.Models)
	}
	if n := needsYouAlerts(v, s1); n != 0 {
		t.Errorf("%d needs-you alerts for s1 at once, want none before 20 s", n)
	}

	// 5. Once s1 has waited past 20 s, it alerts. A snapshot evaluates the
	// alerts at the clock's time, and a poll that comes meanwhile finds s1
	// still waiting, which keeps when its wait began.
	m.Clock.Advance(19 * time.Second)
	if n := needsYouAlerts(m.Snapshot(), s1); n != 0 {
		t.Errorf("%d needs-you alerts after 19 s, want none", n)
	}
	m.Clock.Advance(2 * time.Second)
	if n := needsYouAlerts(m.Snapshot(), s1); n != 1 {
		t.Errorf("%d needs-you alerts after 21 s, want 1", n)
	}
}
