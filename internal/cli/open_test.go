package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

// serverStartWait is how long open waits for a server it started to answer.
const serverStartWait = 3 * time.Second

// openFixture is a loadline open run against the server of a machine,
// both with the files Loadline keeps in LOADLINE_HOME, configured for a
// Chromium-family browser, given by its path, in an app window.
type openFixture struct {
	*daemontest.Machine
	t      *testing.T
	opens  *daemontest.Opens
	spawns *spawner
	// browser is the path of the configured browser. A browser given by its
	// path is opened as it is, whichever browsers are installed here.
	browser string
}

func newOpenFixture(t *testing.T) *openFixture {
	t.Helper()
	f := &openFixture{
		Machine: daemontest.New(t, cli.SealedPlatform, cli.Version),
		t:       t,
		opens:   &daemontest.Opens{},
		spawns:  &spawner{},
		browser: filepath.Join(t.TempDir(), "Chromium", "chrome.exe"),
	}
	f.Paths = loadlineHome(t)
	f.configureBrowser(f.browser, "")
	return f
}

// configureBrowser writes a config that has the fixture's server open the
// dashboard in browser, in an app window, with the keys in more besides.
func (f *openFixture) configureBrowser(program, more string) {
	f.t.Helper()
	f.WriteConfig(fmt.Sprintf(`{"port":%d,"browser":%q,"appWindow":true%s}`, f.Port, program, more))
}

// inOwnProfile is the configured browser, opening the dashboard in its own
// profile.
func (f *openFixture) inOwnProfile() browser.Browser {
	return browser.Browser{Pref: f.browser, AppWindow: true, ProfileDir: f.Paths.BrowserProfileDir}
}

func (f *openFixture) options(spawn func(string, ...string) error) cli.OpenOptions {
	return cli.OpenOptions{
		Paths:    f.Paths,
		Home:     f.Home,
		Platform: cli.SealedPlatform,
		Exe:      testExe,
		Spawn: func(exe string, args ...string) error {
			if err := f.spawns.spawn(exe, args...); err != nil {
				return err
			}
			return spawn(exe, args...)
		},
		Open: f.opens.Open,
	}
}

type openResult struct {
	code           int
	stdout, stderr string
}

func runOpen(ctx context.Context, o cli.OpenOptions) openResult {
	var stdout, stderr bytes.Buffer
	code := cli.OpenDashboard(ctx, o, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr})
	return openResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// assertOpenedSignedIn checks that want was opened once, at a login URL
// that signs it in to the server.
func (f *openFixture) assertOpenedSignedIn(t *testing.T, want browser.Browser) {
	t.Helper()
	urls, browsers := f.opens.Opened()
	if len(urls) != 1 {
		t.Fatalf("opened %q, want the dashboard opened once", urls)
	}
	if !strings.HasPrefix(urls[0], wire.BaseURL(f.Port)+"/login?code=") {
		t.Fatalf("opened %q, want the server's login URL", urls[0])
	}
	if browsers[0] != want {
		t.Errorf("opened in %+v, want %+v", browsers[0], want)
	}
	daemontest.SignIn(t, urls[0])
}

func TestOpen_StartsServerWhenDown(t *testing.T) {
	f := newOpenFixture(t)
	start := func(string, ...string) error {
		f.Start()
		return nil
	}

	got := runOpen(t.Context(), f.options(start))

	if got.code != 0 || got.stdout != "" || got.stderr != "" {
		t.Fatalf("open = %d, stdout %q, stderr %q; want 0 and nothing written", got.code, got.stdout, got.stderr)
	}
	// --no-open, so that the server does not open a second window.
	if want := []string{testExe + " serve --no-open"}; !slices.Equal(f.spawns.started(), want) {
		t.Errorf("open started %q, want %q", f.spawns.started(), want)
	}
	f.assertOpenedSignedIn(t, f.inOwnProfile())
}

func TestOpen_UsesTheRunningServer(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("open = %d, stderr %q; want 0", got.code, got.stderr)
	}
	if started := f.spawns.started(); len(started) != 0 {
		t.Errorf("open started %q with a server running, want nothing started", started)
	}
	f.assertOpenedSignedIn(t, f.inOwnProfile())
}

func TestOpen_OpensTheDashboardInItsOwnProfile(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("open = %d, stderr %q; want 0", got.code, got.stderr)
	}
	profile := filepath.Join(os.Getenv("LOADLINE_HOME"), "browser")
	f.assertOpenedSignedIn(t, browser.Browser{Pref: f.browser, AppWindow: true, ProfileDir: profile})
	assertPrivateProfile(t, profile)
}

func TestOpen_UsesTheDefaultProfileWhenTheConfigSaysSo(t *testing.T) {
	f := newOpenFixture(t)
	f.configureBrowser(f.browser, `,"browserProfile":"default"`)
	f.Start()

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("open = %d, stderr %q; want 0", got.code, got.stderr)
	}
	f.assertOpenedSignedIn(t, browser.Browser{Pref: f.browser, AppWindow: true})
	assertNoProfile(t, f.Paths.BrowserProfileDir)
}

// Firefox has no app window, so it opens the dashboard in the profile it
// runs, and the dashboard's own would be a folder for nothing. Whether
// Firefox is installed here or not, which gives way to the system default,
// no profile is made.
func TestOpen_MakesNoProfileForFirefox(t *testing.T) {
	for name, program := range map[string]string{
		"by name": "firefox",
		"by path": filepath.Join(t.TempDir(), "Mozilla Firefox", "firefox.exe"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			f.configureBrowser(program, "")
			f.Start()

			got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

			if got.code != 0 || got.stderr != "" {
				t.Fatalf("open = %d, stderr %q; want 0", got.code, got.stderr)
			}
			f.assertOpenedSignedIn(t, browser.Browser{Pref: program, AppWindow: true})
			assertNoProfile(t, f.Paths.BrowserProfileDir)
		})
	}
}

// A profile Loadline cannot use never keeps the dashboard from opening, and
// open says once why.
func TestOpen_FallsBackToTheDefaultProfileWhenTheProfileIsRefused(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()
	plantProfileNotMadePrivate(t, f.Paths.BrowserProfileDir)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	assertWarnedOnce(t, got, f.Paths.BrowserProfileDir+" is not private, so the dashboard's browser profile there cannot be trusted")
	f.assertOpenedSignedIn(t, browser.Browser{Pref: f.browser, AppWindow: true})
}

// The browser keeps the dashboard's sign-in in its profile, which is in the
// data directory, so a data directory that Loadline refuses gets no
// profile, even where the profile would pass by itself.
func TestOpen_FallsBackToTheDefaultProfileWhenTheDataDirectoryIsRefused(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()
	if err := os.WriteFile(filepath.Join(f.Paths.DataDir, "notes.txt"), nil, 0o600); err != nil {
		t.Fatalf("plant a file that is not Loadline's: %v", err)
	}

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	assertWarnedOnce(t, got, f.Paths.DataDir+" holds notes.txt, which is not Loadline's")
	f.assertOpenedSignedIn(t, browser.Browser{Pref: f.browser, AppWindow: true})
	assertNoProfile(t, f.Paths.BrowserProfileDir)
}

// assertWarnedOnce checks that open succeeded, and said in one line that
// the dashboard opens in the browser's default profile, and why.
func assertWarnedOnce(t *testing.T, got openResult, why string) {
	t.Helper()
	if got.code != 0 || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stderr, "default profile") ||
		strings.Count(got.stderr, why) != 1 {
		t.Errorf("open = %d, stderr %q; want 0, and one line that says the dashboard opens in the default profile because %q",
			got.code, got.stderr, why)
	}
}

// plantProfileNotMadePrivate puts a folder that Loadline did not make
// private, as one copied or restored from elsewhere is, where the
// dashboard's profile goes.
func plantProfileNotMadePrivate(t *testing.T, profile string) {
	t.Helper()
	if err := os.Mkdir(profile, 0o755); err != nil {
		t.Fatalf("plant the profile: %v", err)
	}
	// Past whatever the umask took off. On Windows the folder inherits the
	// data directory's list instead of having one of its own.
	if err := os.Chmod(profile, 0o755); err != nil {
		t.Fatalf("open the profile to others: %v", err)
	}
}

// assertPrivateProfile checks that the dashboard's profile is there, and
// private as Loadline makes it.
func assertPrivateProfile(t *testing.T, profile string) {
	t.Helper()
	if private, err := fsperm.DirPrivate(profile); err != nil || !private {
		t.Errorf("the dashboard's profile %s: private %v, %v; want a private folder", profile, private, err)
	}
}

// assertNoProfile checks that nothing was made where the dashboard's
// profile goes.
func assertNoProfile(t *testing.T, profile string) {
	t.Helper()
	if _, err := os.Lstat(profile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lstat(%s) = %v, want no profile made", profile, err)
	}
}

// answerAsLoadline serves a free port as a Loadline server answers there,
// but for the login code, which is code: a process that took Loadline's port
// first chooses what it answers. It returns the port.
func answerAsLoadline(t *testing.T, code string) int {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"app":"loadline","version":"0.1.1"}`)
	})
	mux.HandleFunc("POST /api/login-code", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"code": code})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return hermetictest.PortOf(t, server.Listener.Addr())
}

// A Loadline server mints a code of 32 lower-case hex digits, which escape to
// themselves. U+00AC then CESS_TOKEN% escapes to %C2%ACCESS_TOKEN%25, which
// spells a variable's name to the cmd.exe that runs a batch file.
func TestOpen_OpensNothingForALoginCodeNotOfLoadlinesForm(t *testing.T) {
	hex := strings.Repeat("0123456789abcdef", 2)
	for name, code := range map[string]string{
		"escapes that spell a variable's name": "\u00acCESS_TOKEN%",
		"a percent sign":                       hex[:31] + "%",
		"an ampersand":                         hex[:31] + "&",
		"a caret":                              hex[:31] + "^",
		"a double quote":                       hex[:31] + `"`,
		"a slash, just before 0":               hex[:31] + "/",
		"a colon, just after 9":                hex[:31] + ":",
		"a backtick, just before a":            hex[:31] + "`",
		"a g, just after f":                    hex[:31] + "g",
		"a hex digit too many":                 hex + "0",
		"a hex digit too few":                  hex[:31],
		"upper-case hex":                       strings.ToUpper(hex),
		"none":                                 "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			port := answerAsLoadline(t, code)
			hermetictest.WriteConfig(t, f.Paths.ConfigFile, fmt.Sprintf(`{"browser":%q,"appWindow":true}`, f.browser), port)

			got := runOpen(t.Context(), f.options(func(string, ...string) error {
				t.Error("open started a server while one answered on the port")
				return nil
			}))

			want := fmt.Sprintf("loadline: get a login code: the server on port %d did not answer as Loadline does, "+
				"so the dashboard was not opened; run loadline doctor to check the server\n", port)
			if got.code != 1 || got.stdout != "" || got.stderr != want {
				t.Errorf("open = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, want)
			}
			if urls, _ := f.opens.Opened(); len(urls) != 0 {
				t.Errorf("open opened %q, want nothing opened", urls)
			}
		})
	}
}

func TestOpen_TakesALoginCodeOfLoadlinesForm(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	f := newOpenFixture(t)
	port := answerAsLoadline(t, code)
	hermetictest.WriteConfig(t, f.Paths.ConfigFile, fmt.Sprintf(`{"browser":%q,"appWindow":true}`, f.browser), port)

	got := runOpen(t.Context(), f.options(func(string, ...string) error {
		t.Error("open started a server while one answered on the port")
		return nil
	}))

	if got.code != 0 || got.stdout != "" || got.stderr != "" {
		t.Fatalf("open = %d, stdout %q, stderr %q; want 0 and nothing written", got.code, got.stdout, got.stderr)
	}
	want := fmt.Sprintf("http://127.0.0.1:%d/login?code=%s", port, code)
	if urls, _ := f.opens.Opened(); !slices.Equal(urls, []string{want}) {
		t.Errorf("open opened %q, want %q", urls, want)
	}
}

func TestOpen_FailsWhenTheServerDoesNotAnswerWithin3s(t *testing.T) {
	f := newOpenFixture(t)
	o := f.options(func(string, ...string) error { return nil })
	o.After = f.Clock.AfterFunc
	done := make(chan openResult, 1)
	go func() { done <- runOpen(t.Context(), o) }()

	f.WaitArmed(serverStartWait)
	f.Clock.Advance(serverStartWait)

	var got openResult
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("open went on waiting after its 3 s")
	}
	if got.code != 1 || !strings.Contains(got.stderr, fmt.Sprintf("port %d", f.Port)) || !strings.Contains(got.stderr, "3s") ||
		strings.Count(got.stderr, "run loadline serve to see why") != 1 {
		t.Errorf("open = %d, stderr %q; want 1, the port and wait named, and what to run", got.code, got.stderr)
	}
	if n := f.opens.Count(); n != 0 {
		t.Errorf("open opened %d browsers without a server, want none", n)
	}
}

// answerHealthAfter serves the fixture's port as a Loadline server that calls
// wait before each health answer, and starts none of its own.
func (f *openFixture) answerHealthAfter(wait func(r *http.Request)) {
	f.t.Helper()
	servertest.ServeOn(f.t, f.Port, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			wait(r)
			_, _ = io.WriteString(w, `{"app":"loadline"}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":"0123456789abcdef0123456789abcdef"}`)
	})
}

// startsNone fails the test if open starts a server.
func startsNone(t *testing.T) func(string, ...string) error {
	t.Helper()
	return func(string, ...string) error {
		t.Error("open started a server, want none")
		return nil
	}
}

func TestOpen_GivesASlowServerTimeToAnswer(t *testing.T) {
	cli.SetServerHealthTimeout(t, waittest.HangBound)
	f := newOpenFixture(t)
	f.answerHealthAfter(func(*http.Request) { time.Sleep(pastAHooksWait) })

	got := runOpen(t.Context(), f.options(startsNone(t)))

	if got.code != 0 || got.stderr != "" || f.opens.Count() != 1 {
		t.Errorf("open = %d, stderr %q, and opened %d browsers; want 0 and one", got.code, got.stderr, f.opens.Count())
	}
}

// The server open starts gets as long for each answer: on a computer so slow
// that every answer takes longer than a hook would wait, asking again and
// again with a hook's limit would never hear one.
func TestOpen_GivesTheServerItStartedTimeToAnswer(t *testing.T) {
	cli.SetServerHealthTimeout(t, waittest.HangBound)
	f := newOpenFixture(t)
	o := f.options(func(string, ...string) error {
		f.answerHealthAfter(func(*http.Request) { time.Sleep(pastAHooksWait) })
		return nil
	})
	o.After = f.Clock.AfterFunc

	got := runOpen(t.Context(), o)

	if got.code != 0 || got.stderr != "" || f.opens.Count() != 1 {
		t.Errorf("open = %d, stderr %q, and opened %d browsers; want 0 and one", got.code, got.stderr, f.opens.Count())
	}
}

func TestOpen_WaitsForAServerThatDoesNotAnswerYet(t *testing.T) {
	cli.SetServerHealthTimeout(t, pastAHooksWait)
	f := newOpenFixture(t)
	var asked atomic.Int32
	f.answerHealthAfter(func(r *http.Request) {
		if asked.Add(1) == 1 {
			<-r.Context().Done()
		}
	})
	o := f.options(startsNone(t))
	o.After = f.Clock.AfterFunc
	done := make(chan openResult, 1)
	go func() { done <- runOpen(t.Context(), o) }()

	got := waittest.Receive(t, "open to take the server's second answer", done)
	if got.code != 0 || got.stderr != "" || f.opens.Count() != 1 {
		t.Errorf("open = %d, stderr %q, and opened %d browsers; want 0 and one", got.code, got.stderr, f.opens.Count())
	}
}

func TestOpen_StartsNothingWhileNothingAnswers(t *testing.T) {
	for name, tt := range map[string]struct {
		take func(t *testing.T, port int)
		// healthTimeout is how long open gives each question.
		healthTimeout time.Duration
		want          func(port int) string
	}{
		"what has the port says nothing": {
			take:          func(t *testing.T, port int) { t.Helper(); porttest.Listen(t, port) },
			healthTimeout: pastAHooksWait,
			want:          func(port int) string { return silentPort(port, pastAHooksWait+serverStartWait) },
		},
		"no connection comes about": {
			take:          func(t *testing.T, _ int) { t.Helper(); cli.ConnectNever(t) },
			healthTimeout: time.Millisecond,
			want:          func(port int) string { return unclearPort(port, time.Millisecond) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			cli.SetServerHealthTimeout(t, tt.healthTimeout)
			f := newOpenFixture(t)
			tt.take(t, f.Port)
			o := f.options(startsNone(t))
			o.After = f.Clock.AfterFunc
			done := make(chan openResult, 1)
			go func() { done <- runOpen(t.Context(), o) }()

			f.WaitArmed(serverStartWait)
			f.Clock.Advance(serverStartWait)

			got := waittest.Receive(t, "open to give up after its 3 s", done)
			want := "loadline: " + tt.want(f.Port) + "\n"
			if got.code != 1 || got.stderr != want || f.opens.Count() != 0 {
				t.Errorf("open = %d, stderr %q, and opened %d browsers; want 1, %q and none", got.code, got.stderr, f.opens.Count(), want)
			}
		})
	}
}

func TestOpen_NamesAnotherProgramOnThePort(t *testing.T) {
	f := newOpenFixture(t)
	servertest.ServeOn(t, f.Port, http.NotFound)

	got := runOpen(t.Context(), f.options(startsNone(t)))

	if want := fmt.Sprintf("loadline: port %d is in use by another program\n", f.Port); got.code != 1 || got.stderr != want {
		t.Errorf("open = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
	}
}

func TestOpen_StartsNothingOnceInterrupted(t *testing.T) {
	f := newOpenFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	got := runOpen(ctx, f.options(startsNone(t)))

	if got.code != 1 || !strings.Contains(got.stderr, context.Canceled.Error()) || f.opens.Count() != 0 {
		t.Errorf("open = %d, stderr %q, and opened %d browsers; want 1, that it was canceled, and none", got.code, got.stderr, f.opens.Count())
	}
}

func TestOpen_InterruptedWhileItWaitsSaysForWhat(t *testing.T) {
	t.Run("for the server that it started", func(t *testing.T) {
		f := newOpenFixture(t)
		ctx, interrupt := context.WithCancel(t.Context())
		defer interrupt()

		got := runOpen(ctx, f.options(func(string, ...string) error {
			interrupt()
			return nil
		}))

		want := fmt.Sprintf("loadline: a server was started on port %d, but loadline open was interrupted before it answered; run loadline open again\n", f.Port)
		if got.code != 1 || got.stderr != want || f.opens.Count() != 0 {
			t.Errorf("open = %d, stderr %q, and opened %d browsers; want 1, %q and none", got.code, got.stderr, f.opens.Count(), want)
		}
	})
	t.Run("for what has the port already", func(t *testing.T) {
		cli.SetServerHealthTimeout(t, pastAHooksWait)
		f := newOpenFixture(t)
		porttest.Listen(t, f.Port)
		ctx, interrupt := context.WithCancel(t.Context())
		defer interrupt()
		o := f.options(startsNone(t))
		o.After = f.Clock.AfterFunc
		done := make(chan openResult, 1)
		go func() { done <- runOpen(ctx, o) }()

		f.WaitArmed(serverStartWait)
		interrupt()

		got := waittest.Receive(t, "open to end once interrupted", done)
		want := fmt.Sprintf("loadline: loadline open was interrupted while it waited for an answer on port %d, and started nothing; run loadline open again\n", f.Port)
		if got.code != 1 || got.stderr != want || f.opens.Count() != 0 {
			t.Errorf("open = %d, stderr %q, and opened %d browsers; want 1, %q and none", got.code, got.stderr, f.opens.Count(), want)
		}
	})
}

func TestOpen_FailsWhenTheServerCannotStart(t *testing.T) {
	f := newOpenFixture(t)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return errors.New("no such file") }))

	if got.code != 1 || !strings.Contains(got.stderr, "start the server: no such file") {
		t.Errorf("open = %d, stderr %q; want 1 and the failed start", got.code, got.stderr)
	}
	if n := f.opens.Count(); n != 0 {
		t.Errorf("open opened %d browsers without a server, want none", n)
	}
}

func TestOpen_ReportsABrowserThatFails(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()
	f.opens.Fail = errors.New(`browser "opera" is not known`)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got.code != 1 || !strings.Contains(got.stderr, `open the dashboard: browser "opera" is not known`) {
		t.Errorf("open = %d, stderr %q; want 1 and the browser's failure", got.code, got.stderr)
	}
}

func TestOpen_RefusesAnInvalidConfig(t *testing.T) {
	f := newOpenFixture(t)
	writeAllFiles(t, map[string]string{f.Paths.ConfigFile: `{"browser":" "}`})

	got := runOpen(t.Context(), f.options(func(string, ...string) error {
		t.Error("open started a server with an invalid config")
		return nil
	}))

	if got.code != 1 || !strings.Contains(got.stderr, "browser") {
		t.Errorf("open = %d, stderr %q; want 1 and the config error", got.code, got.stderr)
	}
}

func TestRun_OpenTakesNoArguments(t *testing.T) {
	for _, args := range [][]string{{"open", "now"}, {"open", "--browser", "brave"}} {
		if got := run(t, args...); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "loadline open") {
			t.Errorf("%q = %d, stdout %q, stderr %q; want open's usage error", args, got.code, got.stdout, got.stderr)
		}
	}
}

func TestOpen_SaysThatTheServerWaitsForTheInstall(t *testing.T) {
	for name, tt := range daemontest.Starts {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			want, before := tt.Put(t, f.Paths, cli.Version)

			got := runOpen(t.Context(), f.options(func(string, ...string) error {
				f.Start()
				return nil
			}))

			if want == "" {
				if got != (openResult{}) || len(f.spawns.started()) != 1 {
					t.Errorf("open = %+v and started %q, want 0 without a word and one server", got, f.spawns.started())
				}
				return
			}
			if got != (openResult{code: 1, stderr: "loadline: " + want + "\n"}) {
				t.Errorf("open = %+v, want 1 and %q", got, want)
			}
			if urls, _ := f.opens.Opened(); len(f.spawns.started()) != 0 || len(urls) != 0 {
				t.Errorf("open started %q and opened %q, want neither", f.spawns.started(), urls)
			}
			if daemontest.HistoryFiles(t, f.Paths) != before {
				t.Error("open changed the history")
			}
		})
	}
}

func TestOpen_LeavesALockedDataDirectoryToTheServer(t *testing.T) {
	for name, tt := range map[string]struct {
		found   daemontest.Found
		refused bool
	}{
		"this version, with its history": {found: daemontest.Found{Installed: daemontest.InstallThis, History: daemontest.PutHistory}},
		"nothing":                        {},
		"another version, with an earlier one's history": {found: daemontest.Found{Installed: daemontest.InstallAnother, History: daemontest.PutOldHistory}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenFixture(t)
			f.Paths = daemontest.New(t, cli.SealedPlatform, cli.Version).Paths // whose config is apart from the data directory
			f.configureBrowser(f.browser, "")
			if err := os.MkdirAll(filepath.Join(f.Paths.DataDir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			_, before := tt.found.Put(t, f.Paths, cli.Version)
			lockOutOfAll(t, f.Paths)
			o := f.options(func(string, ...string) error {
				if tt.refused {
					if err := f.Launch().Returned(t); err == nil || err.Error() != daemontest.AnotherInstalled(cli.Version) {
						t.Errorf("Serve: %v, want %q", err, daemontest.AnotherInstalled(cli.Version))
					}
					return nil
				}
				f.Start()
				return nil
			})

			got := runOpen(t.Context(), o)

			want := openResult{}
			if tt.refused {
				want = openResult{code: 1, stderr: fmt.Sprintf(
					"loadline: the server started on port %d did not answer within %v; run loadline serve to see why\n", f.Port, serverStartWait)}
			}
			if got != want {
				t.Errorf("open = %+v, want %+v", got, want)
			}
			if tt.refused {
				if err := f.Launch().Returned(t); err == nil || err.Error() != daemontest.AnotherInstalled(cli.Version) {
					t.Errorf("loadline serve then says %v, want %q", err, daemontest.AnotherInstalled(cli.Version))
				}
				if daemontest.HistoryFiles(t, f.Paths) != before {
					t.Error("the server that open started changed the history")
				}
			}
		})
	}
}

// A server that runs already is as good as it was.
func TestOpen_OpensARunningServersDashboardThoughAnotherVersionIsInstalled(t *testing.T) {
	f := newOpenFixture(t)
	f.Start()
	daemontest.InstallAnother(t, f.Paths)

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got != (openResult{}) {
		t.Errorf("open = %+v, want 0 without a word", got)
	}
	f.assertOpenedSignedIn(t, f.inOwnProfile())
}
