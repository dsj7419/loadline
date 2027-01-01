package daemon_test

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/waittest"
)

// openDelay is how long a starting server gives an open dashboard to
// reconnect before it opens one.
const openDelay = 3 * time.Second

var boot = time.Date(2026, time.November, 21, 8, 0, 0, 0, time.UTC)

// opening lets the server open the dashboard, into opens, on a machine that
// booted at bootedAt.
func opening(opens *daemontest.Opens, bootedAt time.Time) func(*daemon.Options) {
	return func(o *daemon.Options) {
		o.NoOpen = false
		o.Open = opens.Open
		o.BootTime = func() (time.Time, error) { return bootedAt, nil }
	}
}

// passOpenDelay waits until the server has started its wait to open the
// dashboard, and lets that time pass.
func (f *serveFixture) passOpenDelay() {
	f.t.Helper()
	f.WaitArmed(openDelay)
	f.Clock.Advance(openDelay)
}

func (f *serveFixture) waitLog(want string) {
	f.t.Helper()
	waittest.For(f.t, "the log to say "+want, func() bool { return strings.Contains(f.LogText(), want) })
}

func (f *serveFixture) stampPath() string { return filepath.Join(f.Paths.DataDir, "opened.stamp") }

func (f *serveFixture) writeStamp(bootedAt time.Time) {
	f.t.Helper()
	if err := os.MkdirAll(f.Paths.DataDir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.stampPath(), []byte(strconv.FormatInt(bootedAt.Unix(), 10)+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// stamp returns what the stamp says, or "" when there is none.
func (f *serveFixture) stamp() string {
	f.t.Helper()
	data, err := os.ReadFile(f.stampPath())
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		f.t.Fatalf("read the stamp: %v", err)
	}
	return string(data)
}

func TestServe_AutoOpenSkippedWhenClientReconnects(t *testing.T) {
	t.Run("a dashboard reconnects within 3 s", func(t *testing.T) {
		f := newServeFixture(t)
		opens := &daemontest.Opens{}
		f.Start(opening(opens, boot))
		stream := f.get("/api/events")
		defer func() { _ = stream.Body.Close() }()
		if line, err := bufio.NewReader(stream.Body).ReadString('\n'); err != nil || line != "event: server\n" {
			t.Fatalf("stream began %q, %v; want the server's version", line, err)
		}

		f.passOpenDelay()

		f.waitLog(`msg="dashboard not opened" reason="a dashboard is connected"`)
		if urls, _ := opens.Opened(); len(urls) != 0 {
			t.Errorf("the server opened %q with a dashboard connected, want nothing opened", urls)
		}
	})

	t.Run("no dashboard connects", func(t *testing.T) {
		f := newServeFixture(t)
		program := f.chromiumAppWindow()
		opens := &daemontest.Opens{}
		r := f.Start(opening(opens, boot))

		f.passOpenDelay()

		waittest.For(t, "the dashboard to open", func() bool { return opens.Count() > 0 })
		urls, browsers := opens.Opened()
		if !strings.HasPrefix(urls[0], f.url("/login?code=")) {
			t.Fatalf("the server opened %q, want its login URL", urls[0])
		}
		daemontest.SignIn(t, urls[0])
		if want := (browser.Browser{Pref: program, AppWindow: true, ProfileDir: f.Paths.BrowserProfileDir}); browsers[0] != want {
			t.Errorf("the server opened %+v, want the configured %+v", browsers[0], want)
		}
		r.Stop(t)
		if n := opens.Count(); n != 1 {
			t.Errorf("the server opened the dashboard %d times, want once", n)
		}
		code := strings.TrimPrefix(urls[0], f.url("/login?code="))
		if log := f.LogText(); !strings.Contains(log, `msg="dashboard opened"`) || strings.Contains(log, code) {
			t.Errorf("the log should note the open and never hold its login code:\n%s", log)
		}
	})
}

// chromiumAppWindow configures the server to open the dashboard in a
// Chromium-family browser given by its path, which is opened as it is
// whichever browsers are installed here, in an app window, and returns
// the browser's path.
func (f *serveFixture) chromiumAppWindow() string {
	f.t.Helper()
	program := filepath.Join(f.t.TempDir(), "Chromium", "chrome.exe")
	f.WriteConfig(fmt.Sprintf(`{"browser":%q,"appWindow":true}`, program))
	return program
}

func TestServe_AutoOpenUsesTheDashboardProfile(t *testing.T) {
	f := newServeFixture(t)
	program := f.chromiumAppWindow()
	opens := &daemontest.Opens{}
	r := f.Start(opening(opens, boot))

	f.passOpenDelay()

	waittest.For(t, "the dashboard to open", func() bool { return opens.Count() > 0 })
	r.Stop(t)
	_, browsers := opens.Opened()
	if want := (browser.Browser{Pref: program, AppWindow: true, ProfileDir: f.Paths.BrowserProfileDir}); browsers[0] != want {
		t.Errorf("the server opened %+v, want %+v", browsers[0], want)
	}
	if private, err := fsperm.DirPrivate(f.Paths.BrowserProfileDir); err != nil || !private {
		t.Errorf("the dashboard's profile: private %v, %v; want a private folder", private, err)
	}
}

// The profile is made as the dashboard opens, so a server that opens none,
// as one that loadline open or install starts, makes none.
func TestServe_NoOpenMakesNoProfile(t *testing.T) {
	f := newServeFixture(t)
	f.chromiumAppWindow()

	f.Start().Stop(t)

	if _, err := os.Lstat(f.Paths.BrowserProfileDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat(%s) = %v, want no profile made", f.Paths.BrowserProfileDir, err)
	}
}

// A profile that the server cannot use by the time it opens the dashboard
// never keeps it from opening: it opens in the browser's default profile,
// and the log says once why.
func TestServe_AutoOpenFallsBackToTheDefaultProfileWhenTheProfileIsRefused(t *testing.T) {
	f := newServeFixture(t)
	program := f.chromiumAppWindow()
	opens := &daemontest.Opens{}
	r := f.Start(opening(opens, boot))
	// Once the server has started, which refuses such a profile, and before
	// it opens the dashboard.
	if err := os.Mkdir(f.Paths.BrowserProfileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Past whatever the umask took off.
	if err := os.Chmod(f.Paths.BrowserProfileDir, 0o755); err != nil {
		t.Fatal(err)
	}

	f.passOpenDelay()

	waittest.For(t, "the dashboard to open", func() bool { return opens.Count() > 0 })
	r.Stop(t)
	_, browsers := opens.Opened()
	if want := (browser.Browser{Pref: program, AppWindow: true}); browsers[0] != want {
		t.Errorf("the server opened %+v, want %+v", browsers[0], want)
	}
	const refusal = "is not private, so the dashboard's browser profile there cannot be trusted"
	warnings := 0
	for line := range strings.Lines(f.LogText()) {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "default profile") && strings.Contains(line, refusal) {
			warnings++
		}
	}
	if warnings != 1 || strings.Count(f.LogText(), refusal) != 1 {
		t.Errorf("log:\n%s\nwant one warning that the dashboard opens in the default profile because the profile %s", f.LogText(), refusal)
	}
}

func TestServe_OpensOncePerBoot(t *testing.T) {
	f := newServeFixture(t)
	opens := &daemontest.Opens{}
	first := f.Start(opening(opens, boot))
	f.passOpenDelay()
	waittest.For(t, "the first start to open the dashboard", func() bool { return opens.Count() == 1 })
	first.Stop(t)
	if got, want := f.stamp(), strconv.FormatInt(boot.Unix(), 10)+"\n"; got != want {
		t.Errorf("stamp = %q, want the boot time %q", got, want)
	}

	// The same boot, as a boot time derived from the uptime may read it.
	second := f.Start(opening(opens, boot.Add(30*time.Second)))
	f.passOpenDelay()
	f.waitLog(`msg="dashboard not opened" reason="opened earlier this boot"`)
	second.Stop(t)
	if n := opens.Count(); n != 1 {
		t.Errorf("a second start in the same boot opened the dashboard; opens = %d, want 1", n)
	}

	f.Start(opening(opens, boot.Add(24*time.Hour)))
	f.passOpenDelay()
	waittest.For(t, "the first start after a reboot to open the dashboard", func() bool { return opens.Count() == 2 })
}

func TestServe_AFailedOpenLeavesNoStamp(t *testing.T) {
	f := newServeFixture(t)
	opens := &daemontest.Opens{Fail: errors.New("no browser here")}
	r := f.Start(opening(opens, boot))

	f.passOpenDelay()

	f.waitLog(`msg="open the dashboard failed" err="no browser here"`)
	r.Stop(t)
	if got := f.stamp(); got != "" {
		t.Errorf("stamp = %q after a failed open, want none, so that the next start tries again", got)
	}
}

func TestServe_OpensWhenTheBootTimeIsUnknown(t *testing.T) {
	f := newServeFixture(t)
	f.writeStamp(boot)
	opens := &daemontest.Opens{}
	r := f.Start(opening(opens, boot), func(o *daemon.Options) {
		o.BootTime = func() (time.Time, error) { return time.Time{}, errors.New("no uptime") }
	})

	f.passOpenDelay()

	waittest.For(t, "the dashboard to open", func() bool { return opens.Count() == 1 })
	r.Stop(t)
	if got, want := f.stamp(), strconv.FormatInt(boot.Unix(), 10)+"\n"; got != want {
		t.Errorf("stamp = %q, want it left as it was, %q", got, want)
	}
}

func TestServe_DemoOpensAndLeavesTheStampAlone(t *testing.T) {
	f := newServeFixture(t)
	f.writeStamp(boot)
	opens := &daemontest.Opens{}
	// The same boot: a demo that went by the stamp would not open, and one
	// that wrote it would record this reading.
	r := f.Start(opening(opens, boot.Add(30*time.Second)), func(o *daemon.Options) { o.Demo = true })

	f.passOpenDelay()

	waittest.For(t, "the demo to open", func() bool { return opens.Count() == 1 })
	urls, _ := opens.Opened()
	daemontest.SignIn(t, urls[0])
	r.Stop(t)
	if got, want := f.stamp(), strconv.FormatInt(boot.Unix(), 10)+"\n"; got != want {
		t.Errorf("stamp = %q after the demo opened, want the real server's %q", got, want)
	}
}
