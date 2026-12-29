package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/browser"
)

// snapBrowser is the path of a link to a snap that is not installed.
func snapBrowser(t *testing.T) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "browser")
	if err := os.Symlink("/snap/bin/example", link); err != nil {
		t.Fatalf("make a link to a snap: %v", err)
	}
	return link
}

// snapRefusal is what open says of a snap at path that cannot use the
// dashboard's profile.
func snapRefusal(path string) string {
	return "opening the dashboard in the browser's default profile: " + path +
		" is a snap, and Snap keeps it out of the folder the dashboard's profile is in; " +
		"set browserProfile to default to leave out this warning"
}

// The data directory of these tests is outside the home directory, where Snap
// lets no browser in.
func TestOpen_ASnapThatCannotUseTheProfileOpensInTheNormalOne(t *testing.T) {
	f := newOpenFixture(t)
	program := snapBrowser(t)
	f.configureBrowser(program, "")
	f.start()

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	assertWarnedOnce(t, got, snapRefusal(program))
	f.assertOpenedSignedIn(t, browser.Browser{Pref: program, AppWindow: true})
	assertNoProfile(t, f.paths.BrowserProfileDir)
}

func TestOpen_ASnapThatCanUseTheProfileOpensInIt(t *testing.T) {
	f := newOpenFixture(t)
	program := snapBrowser(t)
	f.configureBrowser(program, "")
	f.start()
	t.Setenv("HOME", filepath.Dir(f.paths.DataDir))

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("open = %d, stderr %q; want 0 and no warning", got.code, got.stderr)
	}
	f.assertOpenedSignedIn(t, browser.Browser{Pref: program, AppWindow: true, ProfileDir: f.paths.BrowserProfileDir})
	assertPrivateProfile(t, f.paths.BrowserProfileDir)
}

// Neither a tab nor a window in the default profile, as the config asks for
// it, would use the dashboard's own.
func TestOpen_ASnapThatNeedsNoProfileSaysNothing(t *testing.T) {
	for _, tc := range []struct {
		name, keys string
		appWindow  bool
	}{
		{name: "by browserProfile", keys: `"appWindow":true,"browserProfile":"default"`, appWindow: true},
		{name: "in a tab", keys: `"appWindow":false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOpenFixture(t)
			program := snapBrowser(t)
			f.writeConfig(fmt.Sprintf(`{"port":%d,"browser":%q,%s}`, f.port, program, tc.keys))
			f.start()

			got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

			if got.code != 0 || got.stderr != "" {
				t.Fatalf("open = %d, stderr %q; want 0 and no warning", got.code, got.stderr)
			}
			f.assertOpenedSignedIn(t, browser.Browser{Pref: program, AppWindow: tc.appWindow})
			assertNoProfile(t, f.paths.BrowserProfileDir)
		})
	}
}

// An earlier version may have made a profile for the browser. It is the
// user's to delete.
func TestOpen_ASnapThatCannotUseTheProfileLeavesAnEarlierOneAlone(t *testing.T) {
	f := newOpenFixture(t)
	program := snapBrowser(t)
	f.configureBrowser(program, "")
	f.start()
	plantProfileNotMadePrivate(t, f.paths.BrowserProfileDir)
	kept := filepath.Join(f.paths.BrowserProfileDir, "Local State")
	if err := os.WriteFile(kept, []byte("{}"), 0o600); err != nil {
		t.Fatalf("plant a file in the profile: %v", err)
	}

	got := runOpen(t.Context(), f.options(func(string, ...string) error { return nil }))

	assertWarnedOnce(t, got, snapRefusal(program))
	f.assertOpenedSignedIn(t, browser.Browser{Pref: program, AppWindow: true})
	if data, err := os.ReadFile(kept); err != nil || string(data) != "{}" {
		t.Errorf("the profile's file holds %q, %v; want it as it was", data, err)
	}
	if info, err := os.Stat(f.paths.BrowserProfileDir); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("Stat(%s) = %v, %v; want its permissions as they were", f.paths.BrowserProfileDir, info, err)
	}
}
