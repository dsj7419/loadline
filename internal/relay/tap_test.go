package relay_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/relay"
	"github.com/dsj7419/loadline/internal/token"
)

// statusInput is a status-line payload with every field Loadline reads and
// some it must not forward.
func statusInput(t *testing.T) string {
	t.Helper()
	return marshal(t, map[string]any{
		"session_id":      "s1",
		"session_name":    "demo",
		"transcript_path": filepath.Join("home", canary+".jsonl"),
		"cwd":             filepath.Join("projects", "demo"),
		"model":           map[string]any{"id": "claude-opus-5-5", "display_name": "Opus 5.5"},
		"workspace":       map[string]any{"current_dir": canary, "project_dir": filepath.Join("projects", "demo")},
		"output_style":    map[string]any{"name": canary},
		"context_window":  map[string]any{"used_percentage": 42.4, "context_window_size": 1000000},
		"rate_limits": map[string]any{
			"seven_day": map[string]any{"used_percentage": 97.6, "resets_at": 1800000000},
		},
	})
}

func (f *fixture) tap(input string, mode relay.TapMode) (code int, stdout string) {
	var out bytes.Buffer
	code = relay.RunTap(f.t.Context(), strings.NewReader(input), &out, f.env(), f.paths, f.cfg, mode)
	return code, out.String()
}

func TestRunTap_EchoesAndForwardsTheAllowlist(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	srv := f.serve()
	input := statusInput(t)

	code, stdout := f.tap(input, relay.TapMode{})

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if stdout != input {
		t.Errorf("stdout = %q, want the input unchanged", stdout)
	}
	posts := srv.received()
	if len(posts) != 1 || posts[0].path != "/ingest/status" {
		t.Fatalf("server received %+v, want one post to /ingest/status", posts)
	}
	assertNoContent(t, posts[0].raw)
	f.assertEnvelope(t, posts[0].envelope, protocol.KindStatus)
	fields := payloadFields(t, posts[0].envelope)
	if _, ok := fields["transcript_path"]; ok {
		t.Error("payload carries transcript_path, which is not allowlisted")
	}
	events := srv.sink.applied()
	if len(events) != 1 {
		t.Fatalf("server applied %d events, want 1", len(events))
	}
	status, ok := events[0].(domain.Status)
	if !ok || status.Session != "s1" || status.Metrics.Model != "Opus 5.5" || status.Limits.SevenDay == nil {
		t.Errorf("server applied %#v, want s1's status with its model and weekly limit", events[0])
	}
	if started := f.spawns.started(); len(started) != 0 {
		t.Errorf("started %v, want nothing", started)
	}
}

// echoPipe is the tap's output as the status line has it: a pipe, read as
// it is written.
type echoPipe struct {
	writer *os.File
	// read is closed once the pipe has been read to its end, at readAt.
	read   chan struct{}
	readAt time.Time
	got    bytes.Buffer
}

func newEchoPipe(t *testing.T) *echoPipe {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	p := &echoPipe{writer: writer, read: make(chan struct{})}
	go func() {
		defer close(p.read)
		_, _ = io.Copy(&p.got, reader) // ends when the tap closes its output
		p.readAt = time.Now()
	}()
	t.Cleanup(func() {
		p.echo()
		_ = reader.Close()
	})
	return p
}

// closed reports whether the tap has closed its output, which completes
// its echo. It neither reads nor writes the pipe, so it can be asked while
// the tap runs, and the answer does not wait on the reader.
func (p *echoPipe) closed() bool {
	conn, err := p.writer.SyscallConn()
	return err == nil && conn.Control(func(uintptr) {}) != nil
}

// echo returns everything the tap wrote. It closes the output first, as
// the tap should have, so that a tap that left it open cannot hold the read.
func (p *echoPipe) echo() string {
	_ = p.writer.Close()
	<-p.read
	return p.got.String()
}

// echoCeiling bounds how long the echo may take here. It is no budget, which
// BenchmarkRunTap_Echo measures: it is far above any loaded machine's echo, and
// far below the 30 s post window. It catches an echo held up for 5 s or more,
// such as one that waits out the post window; the order of the echo and the
// requests catches shorter holds.
const echoCeiling = 5 * time.Second

// The status line shows the echo, so it must not wait for the server: the
// tap's output is complete, and closed, before any request reaches the
// server, a health check as much as its post. The tap still waits for the
// server's answer, which comes only after a hold, so that a tap that did
// not wait for it would return first.
func TestRunTap_EchoesBeforeForwarding(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	out := newEchoPipe(t)
	srv := f.serve(func(s *ingestServer) {
		s.echoComplete = out.closed
		s.hold = 500 * time.Millisecond
	})
	input := statusInput(t)
	start := time.Now()

	code := relay.RunTap(t.Context(), strings.NewReader(input), out.writer, f.env(), f.paths, f.cfg, relay.TapMode{})

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if echo := out.echo(); echo != input {
		t.Errorf("echoed %q, want the input", echo)
	}
	if took := out.readAt.Sub(start); took >= echoCeiling {
		t.Errorf("the echo was complete after %v, want it well within %v", took, echoCeiling)
	}
	for _, request := range srv.arrived() {
		if !request.afterEcho {
			t.Errorf("a request to %s reached the server before the tap closed its output, want the echo complete first", request.path)
		}
	}
	posts := srv.received()
	if len(posts) != 1 {
		t.Fatalf("server received %d posts, want 1", len(posts))
	}
	if !posts[0].answered {
		t.Error("the tap returned before the server answered its post, want it to wait for the answer")
	}
}

// heldWriter is an output the status line has not read yet: a write to it
// waits until the test releases it.
type heldWriter struct {
	release chan struct{}
	got     bytes.Buffer
}

func (w *heldWriter) Write(p []byte) (int, error) {
	<-w.release
	return w.got.Write(p)
}

// The forward waits for the echo even when the status line is slow to take
// it: no request at all reaches the server while the tap's output waits to
// be read, and the post follows once it has been. The tap runs in a
// synctest bubble, so the test waits until the tap can go no further, not
// for a while. A forward started alongside the echo has reached the server
// by then.
func TestRunTap_ForwardsNothingWhileTheEchoIsBlocked(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	// The server stays outside the bubble, because its goroutines wait on
	// the network, which no goroutine in the bubble can end. It closes each
	// connection after its answer, so that none of the tap's outlives the
	// bubble.
	srv := f.serve(func(s *ingestServer) { s.noKeepAlive = true })
	input := statusInput(t)

	synctest.Test(t, func(t *testing.T) {
		out := &heldWriter{release: make(chan struct{})}
		exit := make(chan int)
		go func() {
			exit <- relay.RunTap(t.Context(), strings.NewReader(input), out, f.env(), f.paths, f.cfg, relay.TapMode{})
		}()

		synctest.Wait()
		if requests := srv.arrived(); len(requests) != 0 {
			t.Errorf("server received %+v while the echo waited to be read, want nothing", requests)
		}
		close(out.release)
		if code := <-exit; code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
		if echo := out.got.String(); echo != input {
			t.Errorf("echoed %q, want the input", echo)
		}
		if posts := srv.received(); len(posts) != 1 {
			t.Errorf("server received %d posts once the echo was read, want 1", len(posts))
		}
	})
}

// The bound here is the test's own, long enough for the post to reach the
// server on a loaded machine; TestRunTap_CapsItsPostAt100ms pins the tap's.
//
// The server times the wait, so the tap's work around it, which a loaded
// machine can slow without bound, does not count. The whole tap takes at least
// the wait and the server's start, which load can only lengthen, and is
// otherwise timed only against a hang. The server's start, after the post, is
// slow enough here to take the tap as a whole past the bound and its margin.
func TestRunTap_GivesUpOnAHungServer(t *testing.T) {
	const deadline = 400 * time.Millisecond
	relay.SetTapSendTimeout(t, deadline)
	f := newFixture(t)
	f.spawns.delay = 200 * time.Millisecond
	out := newEchoPipe(t)
	// The answer comes, but long after the tap should have given up on it.
	srv := f.serve(func(s *ingestServer) { s.hold = 2 * deadlinetest.Limit(deadline) })
	input := statusInput(t)
	start := time.Now()

	code := relay.RunTap(t.Context(), strings.NewReader(input), out.writer, f.env(), f.paths, f.cfg, relay.TapMode{})

	took := time.Since(start)
	if least := deadline + f.spawns.delay; took < least {
		t.Errorf("the tap returned after %v, want no sooner than its %v post and the %v start: %v",
			took, deadline, f.spawns.delay, least)
	}
	if hang := 10 * deadline; took >= hang {
		t.Errorf("the tap returned after %v, want it well within %v", took, hang)
	}
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if echo := out.echo(); echo != input {
		t.Errorf("echoed %q, want the input", echo)
	}
	if posts := srv.received(); len(posts) != 1 {
		t.Errorf("server received %d posts, want 1", len(posts))
	}
	if started := f.spawns.started(); !slices.Equal(started, []string{testExe + " serve"}) {
		t.Errorf("started %v, want [%s serve]", started, testExe)
	}
	held := srv.heldFor("/ingest/status")
	if len(held) != 1 {
		t.Fatalf("the tap gave up on %d posts while the server held them, want 1", len(held))
	}
	deadlinetest.AssertHeldFor(t, "the post", held[0], deadline)
}

func TestRunTap_CapsItsPostAt100ms(t *testing.T) {
	if got := relay.TapSendTimeout(); got != 100*time.Millisecond {
		t.Errorf("the tap's post is bounded by %v, want 100ms", got)
	}
}

func TestRunTap_EnsureStampRateLimitsSpawn(t *testing.T) {
	f := newFixture(t)
	f.token()
	f.serverDown()
	stamp := filepath.Join(f.paths.DataDir, "ensure.stamp")
	steps := []struct {
		advance time.Duration
		spawns  int
	}{
		{advance: 0, spawns: 1},                // no stamp yet
		{advance: 0, spawns: 1},                // stamped at this very time
		{advance: 10 * time.Second, spawns: 1}, // stamped 10 s ago
		{advance: 20 * time.Second, spawns: 1}, // stamped 30 s ago
		{advance: time.Second, spawns: 2},      // stamped 31 s ago
		{advance: time.Second, spawns: 2},      // stamped again just now
	}
	for i, step := range steps {
		f.clock.Advance(step.advance)

		code, stdout := f.tap(statusInput(t), relay.TapMode{})

		if code != 0 || stdout != statusInput(t) {
			t.Errorf("step %d: tap = %d, %q; want 0 and the echo", i, code, stdout)
		}
		if got := len(f.spawns.started()); got != step.spawns {
			t.Errorf("step %d: %d spawns so far, want %d", i, got, step.spawns)
		}
	}
	if started := f.spawns.started(); started[0] != testExe+" serve" {
		t.Errorf("started %v, want %s serve", started, testExe)
	}
	info, err := os.Stat(stamp)
	if err != nil {
		t.Fatalf("stat stamp: %v", err)
	}
	if want := t0.Add(31 * time.Second); !info.ModTime().Equal(want) {
		t.Errorf("stamp time = %v, want the last spawn's %v", info.ModTime(), want)
	}
}

// A clock that has since stepped back leaves one.
func TestRunTap_StampFromTheFutureIsStale(t *testing.T) {
	f := newFixture(t)
	f.token()
	f.serverDown()
	stamp := filepath.Join(f.paths.DataDir, "ensure.stamp")
	if err := os.WriteFile(stamp, nil, 0o600); err != nil {
		t.Fatalf("write stamp: %v", err)
	}
	if err := os.Chtimes(stamp, t0.Add(time.Hour), t0.Add(time.Hour)); err != nil {
		t.Fatalf("set stamp time: %v", err)
	}

	f.tap(statusInput(t), relay.TapMode{})

	if got := len(f.spawns.started()); got != 1 {
		t.Errorf("%d spawns, want 1", got)
	}
}

func TestRunTap_NeverSpools(t *testing.T) {
	f := newFixture(t)
	f.token()
	f.serverDown()

	f.tap(statusInput(t), relay.TapMode{})

	if spooled := f.spooled(); len(spooled) != 0 {
		t.Errorf("spooled %d status events, want none", len(spooled))
	}
}

// paddedInput is a status-line payload of a little over size bytes.
func paddedInput(size int) string {
	return `{"session_id":"s1","pad":"` + strings.Repeat("p", size) + `"}`
}

func TestRunTap_UnforwardableInputIsStillEchoed(t *testing.T) {
	inputs := map[string]string{
		"empty":      "",
		"not JSON":   "status " + canary,
		"no session": `{"model":{"display_name":"Opus 5.5"}}`,
		"over 1 MiB": paddedInput(1 << 20),
	}
	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			srv := f.serve()

			code, stdout := f.tap(input, relay.TapMode{})

			if code != 0 || stdout != input {
				t.Errorf("tap = %d with %d bytes out, want 0 and the %d byte input", code, len(stdout), len(input))
			}
			if posts := srv.received(); len(posts) != 0 {
				t.Errorf("server received %d posts, want none", len(posts))
			}
			if started := f.spawns.started(); len(started) != 0 {
				t.Errorf("started %v, want nothing", started)
			}
		})
	}
}

// What came is a whole status, so only the failed read says that more was to come.
func TestRunTap_DoesNotForwardAnInputThatBreaksOff(t *testing.T) {
	short, long := statusInput(t), paddedInput(1<<20)
	for name, tt := range map[string]struct {
		mode          relay.TapMode
		input, stdout string
		code          int
	}{
		"echo":                           {input: short, stdout: short, code: 1},
		"echo, over 1 MiB":               {input: long, stdout: long, code: 1},
		"--print":                        {mode: relay.TapMode{Print: true}, input: short, stdout: "\n", code: 1},
		"--run":                          {mode: relay.TapMode{Run: runCommand("", 0)}, input: short, stdout: runPrefix + short},
		"--run, over 1 MiB":              {mode: relay.TapMode{Run: runCommand("", 0)}, input: long, stdout: runPrefix + long},
		"--run, whose command fails too": {mode: relay.TapMode{Run: runCommand("", 3)}, input: short, stdout: runPrefix + short, code: 3},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			srv := f.serve()
			in := io.MultiReader(strings.NewReader(tt.input), iotest.ErrReader(errors.New("read failed")))
			var stdout bytes.Buffer

			code := relay.RunTap(t.Context(), in, &stdout, f.env(), f.paths, f.cfg, tt.mode)

			if code != tt.code || stdout.String() != tt.stdout {
				t.Errorf("tap = %d, %.500q; want %d, %.500q", code, stdout.String(), tt.code, tt.stdout)
			}
			if posts := srv.received(); len(posts) != 0 {
				t.Errorf("server received %d posts, want none", len(posts))
			}
			if started := f.spawns.started(); len(started) != 0 {
				t.Errorf("started %v, want nothing", started)
			}
		})
	}
}

// brokenWriter is an output that fails for a reason other than its reader
// having gone: it is closed.
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestRunTap_BrokenStdoutStillForwards(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	srv := f.serve()

	code := relay.RunTap(t.Context(), strings.NewReader(statusInput(t)), brokenWriter{}, f.env(), f.paths, f.cfg, relay.TapMode{})

	if code != 1 {
		t.Errorf("exit code = %d, want 1 for an echo that failed", code)
	}
	if posts := srv.received(); len(posts) != 1 {
		t.Errorf("server received %d posts, want 1", len(posts))
	}
}

// Under pipefail an exit code of the tap's own would replace the command's. The
// echo and --print write to the output alike.
func TestRunTap_ClosedStdoutPipe(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	for name, mode := range map[string]relay.TapMode{"echo": {}, "--print": {Print: true}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			srv := f.serve()
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe: %v", err)
			}
			if err := reader.Close(); err != nil {
				t.Fatalf("close reader: %v", err)
			}
			done := make(chan int, 1)

			go func() {
				done <- relay.RunTap(t.Context(), strings.NewReader(statusInput(t)), writer, f.env(), f.paths, f.cfg, mode)
			}()

			select {
			case code := <-done:
				if code != 0 {
					t.Errorf("exit code = %d, want 0 for an output whose reader has gone", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("tap hung on a closed stdout")
			}
			if posts := srv.received(); len(posts) != 1 {
				t.Errorf("server received %d posts, want 1", len(posts))
			}
		})
	}
}

func TestRunTap_PrintMode(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	tests := []struct {
		name, input, want string
	}{
		{name: "everything", input: statusInput(t), want: "Opus 5.5 · ctx 42% · 7d 98%\n"},
		{
			name:  "no rate limits",
			input: `{"session_id":"s1","model":{"display_name":"Opus 5.5"},"context_window":{"used_percentage":42}}`,
			want:  "Opus 5.5 · ctx 42%\n",
		},
		{
			name:  "a window without usage",
			input: `{"session_id":"s1","model":{"display_name":"Opus 5.5"},"rate_limits":{"seven_day":{"used_percentage":null}}}`,
			want:  "Opus 5.5\n",
		},
		{
			name:  "a name that acts on the line",
			input: `{"session_id":"s1","model":{"display_name":"Opus\r\n5.5\u001b[2J\u2028👩\u200d💻\u202e"}}`,
			want:  "Opus  5.5 [2J 👩\u200d💻\n",
		},
		{name: "an ID that does, in place of a name", input: `{"session_id":"s1","model":{"id":"claude\nopus"}}`, want: "claude opus\n"},
		{
			name:  "a name with nothing to show",
			input: `{"session_id":"s1","model":{"display_name":"\u202e"},"rate_limits":{"seven_day":{"used_percentage":12.4}}}`,
			want:  "7d 12%\n",
		},
		{name: "only usage", input: `{"session_id":"s1","rate_limits":{"seven_day":{"used_percentage":12.4}}}`, want: "7d 12%\n"},
		{
			name: "just above nothing and just short of the limit",
			input: `{"session_id":"s1","context_window":{"used_percentage":0.4},` +
				`"rate_limits":{"seven_day":{"used_percentage":99.6}}}`,
			want: "ctx <1% · 7d >99%\n",
		},
		{
			name:  "a context window not measured yet",
			input: `{"session_id":"s1","model":{"display_name":"Opus 5.5"},"context_window":{"used_percentage":null}}`,
			want:  "Opus 5.5\n",
		},
		{name: "nothing known", input: `{"session_id":"s1"}`, want: "\n"},
		{name: "not JSON", input: "status " + canary, want: "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			srv := f.serve()

			code, stdout := f.tap(tt.input, relay.TapMode{Print: true})

			if code != 0 || stdout != tt.want {
				t.Errorf("tap --print = %d, %q; want 0, %q", code, stdout, tt.want)
			}
			wantPosts := 1
			if tt.name == "not JSON" {
				wantPosts = 0
			}
			if posts := srv.received(); len(posts) != wantPosts {
				t.Errorf("server received %d posts, want %d", len(posts), wantPosts)
			}
		})
	}
}

// runPrefix is what runCommand's command prints before its stdin.
const runPrefix = `say "hi" it's `

// runCommand returns a status line command for this platform that prints
// runPrefix, which holds both kinds of quote, then its stdin, then stderr on
// its standard error, and exits with code.
func runCommand(stderr string, code int) string {
	if runtime.GOOS == "windows" {
		return `$in = [Console]::In.ReadToEnd(); [Console]::Out.Write('say "hi" it''s ' + $in); ` +
			`[Console]::Error.Write('` + stderr + `'); exit ` + strconv.Itoa(code)
	}
	return `printf '%s' "say \"hi\" it's "; cat; printf '%s' '` + stderr + `' >&2; exit ` + strconv.Itoa(code)
}

func TestRunTap_RunPipesStdinThroughTheCommand(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	srv := f.serve()
	command := runCommand("warned", 3)
	input := statusInput(t)
	var stdout, stderr bytes.Buffer

	code := relay.RunTap(t.Context(), strings.NewReader(input), &stdout, f.env(), f.paths, f.cfg,
		relay.TapMode{Run: command, Stderr: &stderr})

	if code != 3 {
		t.Errorf("exit code = %d, want the command's 3", code)
	}
	if want := runPrefix + input; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if stderr.String() != "warned" {
		t.Errorf("stderr = %q, want the command's %q", stderr.String(), "warned")
	}
	if posts := srv.received(); len(posts) != 1 {
		t.Errorf("server received %d posts, want 1", len(posts))
	}
}

// A command without an exit code of its own counts as failed, and standard error says
// what became of it. The input is more than a pipe holds while nobody reads it.
func TestRunTap_RunReturnsWhatBecameOfTheCommand(t *testing.T) {
	relay.SetTapSendTimeout(t, postWindow)
	type run struct {
		command string
		noShell bool
		code    int
	}
	runs := map[string]run{
		"it reads no input": {command: "exit 0"},
		"it does not start": {command: "exit 0", noShell: true, code: 1},
	}
	if runtime.GOOS != "windows" {
		runs["a signal ends it"] = run{command: "kill -KILL $$", code: 1}
	}
	for name, tt := range runs {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			srv := f.serve()
			if tt.noShell {
				t.Setenv("PATH", "")
			}
			var stderr bytes.Buffer

			code, _ := f.tap(paddedInput(1<<19), relay.TapMode{Run: tt.command, Stderr: &stderr})

			if said := strings.HasPrefix(stderr.String(), "loadline tap: run the status line: "); code != tt.code || said != (tt.code != 0) {
				t.Errorf("tap = %d, stderr %q; want %d, and the reason only for a failure", code, stderr.String(), tt.code)
			}
			if posts := srv.received(); len(posts) != 1 {
				t.Errorf("server received %d posts, want 1", len(posts))
			}
		})
	}
}

func tapThroughCLI(t *testing.T, input string, args ...string) (code int, stdout, stderr string, srv *ingestServer) {
	t.Helper()
	relay.SetTapSendTimeout(t, postWindow)
	f := newFixture(t)
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	f.paths.TokenFile = filepath.Join(home, "token")
	srv = f.serve()
	writeConfig(t, filepath.Join(home, "config.json"), map[string]any{"port": f.cfg.Port})
	var out, errOut bytes.Buffer
	code = cli.Run(context.Background(), append([]string{"tap"}, args...), console.IO{
		In: strings.NewReader(input), Out: &out, Err: &errOut,
	}, sealedPlatform)
	return code, out.String(), errOut.String(), srv
}

func TestTap_RunAndRunB64TakeQuotesThroughTheCommandLine(t *testing.T) {
	command := runCommand("", 0)
	input := statusInput(t)
	for name, args := range map[string][]string{
		"--run":     {"--run", command},
		"--run=":    {"--run=" + command},
		"--run-b64": {"--run-b64", base64.RawURLEncoding.EncodeToString([]byte(command))},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr, srv := tapThroughCLI(t, input, args...)

			if code != 0 || stdout != runPrefix+input || stderr != "" {
				t.Errorf("tap %s = %d, %q, %q; want 0, %q and no stderr", name, code, stdout, stderr, runPrefix+input)
			}
			if posts := srv.received(); len(posts) != 1 {
				t.Errorf("server received %d posts, want 1", len(posts))
			}
		})
	}
}

// Windows PowerShell 5.1 splits an argument holding unescaped double quotes
// into several; --run joins them back with single spaces.
func TestTap_RunJoinsSplitArguments(t *testing.T) {
	parts := []string{"printf", "'%s|%s'", "joined", "parts"}
	want := "joined|parts"
	if runtime.GOOS == "windows" {
		parts = []string{"[Console]::Out.Write('joined'", "+", "'|'", "+", "'parts')"}
	}

	code, stdout, stderr, _ := tapThroughCLI(t, statusInput(t), append([]string{"--run"}, parts...)...)

	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("tap --run %v = %d, %q, %q; want 0, %q and no stderr", parts, code, stdout, stderr, want)
	}
}

func TestTap_InvalidRunB64EchoesAndForwards(t *testing.T) {
	input := statusInput(t)
	for _, value := range []string{"not base64!", "cHJpbnRm=", "", base64.RawURLEncoding.EncodeToString([]byte{0xff, 0xfe})} {
		t.Run(value, func(t *testing.T) {
			code, stdout, _, srv := tapThroughCLI(t, input, "--run-b64", value)

			if code != 0 || stdout != input {
				t.Errorf("tap --run-b64 %q = %d, %q; want 0 and the input echoed", value, code, stdout)
			}
			if posts := srv.received(); len(posts) != 1 {
				t.Errorf("server received %d posts, want 1", len(posts))
			}
		})
	}
}

func TestTap_PrintThroughTheCommandLine(t *testing.T) {
	code, stdout, _, _ := tapThroughCLI(t, statusInput(t), "--print")

	if code != 0 || stdout != "Opus 5.5 · ctx 42% · 7d 98%\n" {
		t.Errorf("tap --print = %d, %q; want 0 and the summary", code, stdout)
	}
}

// failingReader fails the test that reads it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Error("read stdin, want it left alone")
	return 0, io.EOF
}

// An install by a newer version can have written them.
func TestTap_BadOptionsStillPassTheInputThrough(t *testing.T) {
	input := statusInput(t)
	for _, args := range [][]string{
		{"--bogus"},
		{"stray"},
		{"--print", "extra"},
		{"--run"},
		{"--run", " "},
		{"--run-b64"},
		{"--run-b64", "a", "b"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr, srv := tapThroughCLI(t, input, args...)

			if code != 0 || stdout != input {
				t.Errorf("tap %q = %d, stdout %q; want 0 and the input unchanged", args, code, stdout)
			}
			if !strings.HasPrefix(stderr, "loadline tap: ") || strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
				t.Errorf("stderr %q, want one line saying what was wrong", stderr)
			}
			if posts := srv.received(); len(posts) != 1 {
				t.Errorf("server received %d posts, want 1", len(posts))
			}
		})
	}
}

func TestTap_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := cli.Run(context.Background(), []string{"tap", "--help"}, console.IO{
		In: failingReader{t}, Out: &stdout, Err: &stderr,
	}, sealedPlatform)

	if code != 0 || !strings.Contains(stdout.String(), "--run-b64") || stderr.Len() != 0 {
		t.Errorf("tap --help = %d, %q, %q; want 0 and the usage on stdout", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "PowerShell 5.1") {
		t.Errorf("tap usage %q does not explain the PowerShell 5.1 limitation of --run", stdout.String())
	}
}

// BenchmarkRunTap measures one tap's own cost against a server that answers
// at once.
func BenchmarkRunTap(b *testing.B) {
	tap := newBenchTap(b)
	b.ReportAllocs()

	for b.Loop() {
		tap.run(b, io.Discard)
	}
}

// BenchmarkRunTap_Echo measures how long a status line waits for the tap's
// echo: from the start of the tap until its output is complete and closed,
// against a server that answers at once. The budget for Loadline's own
// work on anything Claude Code waits on is 30 ms at the 95th percentile;
// the benchmark reports the mean wait as echo-ms/op and the
// 95th percentile as echo-p95-ms. Go's clock on Windows steps every half
// millisecond or more, so there a wait within one step reads as 0.
func BenchmarkRunTap_Echo(b *testing.B) {
	tap := newBenchTap(b)
	var waits []time.Duration

	for b.Loop() {
		reader, writer, err := os.Pipe()
		if err != nil {
			b.Fatalf("pipe: %v", err)
		}
		read := make(chan time.Duration, 1)
		start := time.Now()
		go func() {
			_, _ = io.Copy(io.Discard, reader) // ends when the tap closes its output
			read <- time.Since(start)
		}()
		tap.run(b, writer)
		waits = append(waits, <-read)
		_ = reader.Close()
	}

	milliseconds := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	var total time.Duration
	for _, wait := range waits {
		total += wait
	}
	slices.Sort(waits)
	nearestRank95 := (len(waits)*95+99)/100 - 1
	b.ReportMetric(milliseconds(total)/float64(len(waits)), "echo-ms/op")
	b.ReportMetric(milliseconds(waits[nearestRank95]), "echo-p95-ms")
}

// benchTap is a tap's world in a benchmark: a server that answers at once,
// Loadline's directories with a token, and a status line's input.
type benchTap struct {
	env   relay.Env
	paths config.Paths
	cfg   config.Config
	input []byte
}

func newBenchTap(b *testing.B) benchTap {
	b.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "{}")
	}))
	b.Cleanup(ts.Close)
	dir := b.TempDir()
	paths := config.Paths{DataDir: dir, TokenFile: filepath.Join(dir, "token"), SpoolDir: filepath.Join(dir, "spool")}
	if _, err := token.Ensure(paths.TokenFile); err != nil {
		b.Fatalf("Ensure: %v", err)
	}
	cfg := config.Defaults()
	cfg.Port = hermetictest.PortOf(b, ts.Listener.Addr())
	home := filepath.Join(dir, "home")
	env := relay.Env{
		Getenv: func(string) string { return "" },
		Home:   home,
		Now:    time.Now,
		Exe:    testExe,
		Spawn: func(string, ...string) error {
			b.Error("the tap started the server, so a forward failed")
			return nil
		},
	}
	input := []byte(marshal(b, map[string]any{
		"session_id": "s1",
		"model":      map[string]any{"id": "claude-opus-5-5", "display_name": "Opus 5.5"},
		"rate_limits": map[string]any{
			"seven_day": map[string]any{"used_percentage": 97.6, "resets_at": 1800000000},
		},
	}))
	return benchTap{env: env, paths: paths, cfg: cfg, input: input}
}

// run runs the tap once, with out as its output.
func (bt benchTap) run(b *testing.B, out io.Writer) {
	b.Helper()
	if code := relay.RunTap(b.Context(), bytes.NewReader(bt.input), out, bt.env, bt.paths, bt.cfg, relay.TapMode{}); code != 0 {
		b.Fatalf("exit code = %d", code)
	}
}
