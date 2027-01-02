package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

func runStatus(t *testing.T) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.RunStatus(t.Context(), console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// statusFixture is a server whose Loadline home is LOADLINE_HOME, as the
// status command finds it.
func statusFixture(t *testing.T, accounts string) *daemontest.Machine {
	t.Helper()
	t.Setenv("LOADLINE_HOME", t.TempDir())
	f := daemontest.New(t, cli.SealedPlatform, cli.Version)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	f.Paths = paths
	f.WriteConfig(fmt.Sprintf(`{"port":%d,"accounts":%s}`, f.Port, accounts))
	return f
}

func TestStatus_PrintsOneRowPerSessionAndPerAccountWithout(t *testing.T) {
	f := statusFixture(t, `[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-b","label":"B"},`+
		`{"configDir":"~/.claude-work","label":"Work"}]`)
	f.Claude.SetAgents(f.DefaultDir(), `[{"sessionId":"s1","kind":"interactive","pid":101,"status":"waiting",`+
		`"waitingFor":"permission prompt","name":"copper-lantern","cwd":"/p","startedAt":1795299000000}]`)
	f.Start()
	waittest.For(t, "the poll of s1", func() bool {
		s, ok := daemontest.SessionByID(f.Snapshot(), "s1")
		return ok && s.State == domain.StateNeedsYou
	})

	resets := time.Date(2026, time.November, 23, 9, 0, 0, 0, time.Local)
	f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, f.DefaultDir(), t0, fmt.Sprintf(
		`{"session_id":"s1","model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"},`+
			`"context_window":{"used_percentage":31},"rate_limits":{"seven_day":{"used_percentage":93,"resets_at":%d}}}`,
		resets.Unix())))
	f.Hook(f.DefaultDir(), "s2", "SessionStart")
	f.Hook(f.DefaultDir(), "s2", "SessionEnd")
	f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, f.Dir(".claude-work"), t0,
		`{"session_id":"aaaaaaaa-0000-4000-8000-000000000003","model":{"id":"claude-sonnet-5-5","display_name":"Sonnet 5.5"},`+
			`"context_window":{"used_percentage":8}}`))

	got := runStatus(t)

	want := "" +
		"ACCOUNT  WEEK  RESETS     SESSION         STATE      MODEL       CTX\n" +
		"Main     93%   Mon 09:00  copper-lantern  needs_you  Opus 5.5    31%\n" +
		"B        -     -          -               -          -           -\n" +
		"Work     -     -          aaaaaaaa        idle       Sonnet 5.5  8%\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("status = %d, stderr %q, stdout:\n%s\nwant 0 and:\n%s", got.code, got.stderr, got.stdout, want)
	}
}

func TestStatus_PrintsLineSeparatorsAsSpaces(t *testing.T) {
	f := statusFixture(t, `[{"configDir":"~/.claude","label":"Main"}]`)
	f.Claude.SetAgents(f.DefaultDir(), `[{"sessionId":"s1","kind":"interactive","pid":101,"status":"waiting",`+
		`"waitingFor":"permission prompt","name":"copper\u2028lantern\u2029two","cwd":"/p","startedAt":1795299000000}]`)
	f.Start()
	waittest.For(t, "the poll of s1", func() bool {
		_, ok := daemontest.SessionByID(f.Snapshot(), "s1")
		return ok
	})

	got := runStatus(t)

	want := "" +
		"ACCOUNT  WEEK  RESETS  SESSION             STATE      MODEL  CTX\n" +
		"Main     -     -       copper lantern two  needs_you  -      -\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("status = %d, stderr %q, stdout:\n%+q\nwant 0 and:\n%+q", got.code, got.stderr, got.stdout, want)
	}
}

// The table of a demo looks like one of the user's own accounts. A script that
// reads it from stdout gets nothing else there.
func TestStatus_SaysThatADemoIsMadeUp(t *testing.T) {
	port := porttest.Free(t)
	serveHome(t, port)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- cli.RunServe(ctx, []string{"--demo", "--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, cli.SealedPlatform)
	}()
	waitServing(t, "the demo to answer", serverclient.Client{BaseURL: wire.BaseURL(port)})

	got := runStatus(t)
	var terminal bytes.Buffer
	cli.RunStatus(t.Context(), console.IO{In: strings.NewReader(""), Out: &terminal, Err: &terminal}, cli.SealedPlatform)
	cancel()
	waittest.Receive(t, "the demo to end", done)

	want := fmt.Sprintf("Note: a demo has port %d, so the accounts and sessions shown are made up; run loadline stop to end it.\n", port)
	if got.code != 0 || got.stderr != want || !strings.HasPrefix(got.stdout, "ACCOUNT ") {
		t.Errorf("status = %d, stderr %q, stdout:\n%s\nwant 0, %q and the table", got.code, got.stderr, got.stdout, want)
	}
	if !strings.HasPrefix(terminal.String(), want+"ACCOUNT ") {
		t.Errorf("a terminal shows:\n%s\nwant %q before the table", terminal.String(), want)
	}
}

func TestStatus_NotRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	contents := fmt.Sprintf(`{"port":%d}`, porttest.Free(t))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	got := runStatus(t)

	if got.code != 1 || got.stderr != "loadline is not running\n" || got.stdout != "" {
		t.Errorf("status = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, "loadline is not running\n")
	}
}

// pastAHooksWait is how long a slow server here takes to answer: longer than
// the 150 ms a hook gives one.
const pastAHooksWait = 300 * time.Millisecond

// statusHome is a Loadline home whose config names a free port, and that
// port.
func statusHome(t *testing.T) int {
	t.Helper()
	port := porttest.Free(t)
	writeConfigPort(t, loadlineHome(t).DataDir, port)
	return port
}

// A server on a busy computer runs, however long it takes to say so. The
// limit is long here, so that a loaded machine cannot make the answer miss
// it; TestServe_GivesWhatHoldsItsPortTwoSecondsToAnswer, in package daemon,
// pins the commands' own.
func TestStatus_GivesASlowServerTimeToAnswer(t *testing.T) {
	cli.SetServerHealthTimeout(t, waittest.HangBound)
	port := statusHome(t)
	servertest.ServeOn(t, port, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			time.Sleep(pastAHooksWait)
			_, _ = io.WriteString(w, `{"app":"loadline"}`)
			return
		}
		_, _ = io.WriteString(w, `{"accounts":[{"label":"Main"}]}`)
	})

	got := runStatus(t)

	want := "" +
		"ACCOUNT  WEEK  RESETS  SESSION  STATE  MODEL  CTX\n" +
		"Main     -     -       -        -      -      -\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("status = %d, stderr %q, stdout:\n%s\nwant 0 and:\n%s", got.code, got.stderr, got.stdout, want)
	}
}

func TestStatus_OnlyZeroReads0PercentAndOnlyFull100(t *testing.T) {
	port := statusHome(t)
	servertest.ServeOn(t, port, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = io.WriteString(w, `{"app":"loadline"}`)
			return
		}
		_, _ = io.WriteString(w, `{"accounts":[{"dir":"a","label":"Main","sevenDay":{"usedPct":99.9}},`+
			`{"dir":"b","label":"B","sevenDay":{"usedPct":0.4}},{"dir":"c","label":"C","sevenDay":{"usedPct":0}}],`+
			`"sessions":[{"dir":"a","name":"copper-lantern","state":"idle","contextPct":0.4},`+
			`{"dir":"b","name":"tidewater","state":"idle","contextPct":99.9}]}`)
	})

	got := runStatus(t)

	want := "" +
		"ACCOUNT  WEEK  RESETS  SESSION         STATE  MODEL  CTX\n" +
		"Main     >99%  -       copper-lantern  idle   -      <1%\n" +
		"B        <1%   -       tidewater       idle   -      >99%\n" +
		"C        0%    -       -               -      -      -\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("status = %d, stderr %q, stdout:\n%s\nwant 0 and:\n%s", got.code, got.stderr, got.stdout, want)
	}
}

func TestStatus_SaysWhenWhatHasThePortDoesNotAnswer(t *testing.T) {
	cli.SetServerHealthTimeout(t, pastAHooksWait)
	port := statusHome(t)
	porttest.Listen(t, port)

	got := runStatus(t)

	if want := "loadline: " + silentPort(port, pastAHooksWait) + "\n"; got.code != 1 || got.stderr != want || got.stdout != "" {
		t.Errorf("status = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, want)
	}
}

// silentPort is what the commands say of a port whose holder has not
// answered within waited.
func silentPort(port int, waited time.Duration) string {
	return fmt.Sprintf("port %d is in use, but what has it did not answer within %v: it may be a Loadline server that is busy, "+
		"or another program; try again in a moment, or run loadline doctor", port, waited)
}

// unclearPort is what the commands say of a port that no connection came
// about to within waited.
func unclearPort(port int, waited time.Duration) string {
	return fmt.Sprintf("cannot tell whether a Loadline server runs on port %d: no connection to it came about within %v; "+
		"try again in a moment, or run loadline doctor", port, waited)
}

func TestStatus_SaysWhenItCannotTellWhetherAServerRuns(t *testing.T) {
	cli.SetServerHealthTimeout(t, time.Millisecond)
	cli.ConnectNever(t)
	port := statusHome(t)

	got := runStatus(t)

	if want := "loadline: " + unclearPort(port, time.Millisecond) + "\n"; got.code != 1 || got.stderr != want || got.stdout != "" {
		t.Errorf("status = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, want)
	}
}

func TestStatus_NamesAnotherProgramOnThePort(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"it answers": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"app":"something-else"}`)
		},
		"it hangs up each time": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetServerHealthTimeout(t, waittest.HangBound)
			port := statusHome(t)
			servertest.ServeOn(t, port, answer)

			got := runStatus(t)

			if want := fmt.Sprintf("loadline: port %d is in use by another program\n", port); got.code != 1 || got.stderr != want || got.stdout != "" {
				t.Errorf("status = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, want)
			}
		})
	}
}

func TestStatus_SaysNothingOfAServerItDidNotWaitFor(t *testing.T) {
	port := statusHome(t)
	porttest.Listen(t, port)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer

	code := cli.RunStatus(ctx, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

	if code != 1 || !strings.Contains(stderr.String(), context.Canceled.Error()) || strings.Contains(stderr.String(), "did not answer") {
		t.Errorf("status = %d, stderr %q; want 1, and that it was canceled alone", code, stderr.String())
	}
}
