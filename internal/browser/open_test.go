package browser_test

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/launch/launchtest"
)

func TestOpen_StartsTheBrowserWithTheURLAsOneArgument(t *testing.T) {
	c := launchtest.Expect(t, false)

	if err := c.Started(nil, browser.Open(dashboardURL, browser.Browser{Pref: exetest.Path(t), AppWindow: true})); err != nil {
		t.Fatalf("Open: %v", err)
	}

	report := c.Read(t)
	if want := []string{"--app=" + dashboardURL}; !slices.Equal(report.Args, want) {
		t.Errorf("the browser got arguments %q, want %q", report.Args, want)
	}
	launchtest.AssertInHome(t, report)
	if report.Hidden {
		t.Error("the browser was told to start hidden, want its window shown")
	}
	// On Windows a browser is a windowed program, which uses no console, so
	// whether it shares one says nothing; on Unix it leads a session of its
	// own, so that closing the terminal that ran loadline open spares it.
	if runtime.GOOS != "windows" && !report.Detached {
		t.Error("the browser shares its caller's session, want one of its own")
	}
}

// The profile folder, like the URL, reaches a browser executable's own
// argument list as one argument, with no shell in between: a space, a quote
// and an ampersand, what cmd, PowerShell and sh expand or escape
// (% $ ! ^ `), and letters outside ASCII, arrive as they were.
func TestOpen_StartsTheBrowserWithTheProfileAsOneArgument(t *testing.T) {
	for name, profile := range map[string]string{
		"a space, a quote and an ampersand": filepath.Join(t.TempDir(), "John Smith", "O'Brien & Sons", "browser"),
		"what shells expand or escape":      filepath.Join(t.TempDir(), "100% $HOME !x ^y `z", "browser"),
		"letters outside ASCII":             filepath.Join(t.TempDir(), "Zoë 東京", "browser"),
	} {
		t.Run(name, func(t *testing.T) {
			c := launchtest.Expect(t, false)

			if err := c.Started(nil, browser.Open(dashboardURL, browser.Browser{Pref: exetest.Path(t), AppWindow: true, ProfileDir: profile})); err != nil {
				t.Fatalf("Open: %v", err)
			}

			report := c.Read(t)
			if want := inDashboardProfile(profile, dashboardURL); !slices.Equal(report.Args, want) {
				t.Errorf("the browser got arguments %q, want %q", report.Args, want)
			}
		})
	}
}

func TestOpen_RefusesAnUnknownBrowser(t *testing.T) {
	if err := browser.Open(dashboardURL, browser.Browser{Pref: "opera"}); err == nil {
		t.Error("Open with an unknown browser succeeded, want an error")
	}
}
