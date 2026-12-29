package browser

import (
	"os"
	"path/filepath"
	"testing"
)

// linkAt makes link lead to target, which need not exist.
func linkAt(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("make the link %s to %s: %v", link, target, err)
	}
}

// folderAt makes the folder path, with those above it.
func folderAt(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("make the folder %s: %v", path, err)
	}
}

// assertRefused checks that err says that program, a snap, cannot use the
// dashboard's profile, and what to set.
func assertRefused(t *testing.T, err error, program string) {
	t.Helper()
	want := program + " is a snap, and Snap keeps it out of the folder the dashboard's profile is in; " +
		"set browserProfile to default to leave out this warning"
	if err == nil || err.Error() != want {
		t.Errorf("profileRefusal = %v, want %q", err, want)
	}
}

// Snap goes by where a folder really is, whichever links lead there.
func TestProfileRefusal_WhereTheProfileIs(t *testing.T) {
	const home = "home"
	for _, tc := range []struct {
		name string
		// folder is there before the test, and so is link, when there is one,
		// which leads to it. They, home and profile are paths in one folder.
		folder, link  string
		home, profile string
		refused       bool
	}{
		{name: "hidden in the home directory", folder: "home/.local/state/loadline/browser", home: home, profile: "home/.local/state/loadline/browser", refused: true},
		{name: "in the home directory", folder: "home/loadline/browser", home: home, profile: "home/loadline/browser"},
		{name: "in the home directory and not there yet", folder: "home", home: home, profile: "home/loadline/browser"},
		{name: "hidden and not there yet", folder: "home", home: home, profile: "home/.local/state/loadline/browser", refused: true},
		{name: "outside the home directory", folder: "loadline/browser", home: home, profile: "loadline/browser", refused: true},
		{name: "behind a link to a hidden folder", folder: "home/.loadline", link: "home/loadline", home: home, profile: "home/loadline/browser", refused: true},
		{name: "behind a hidden link to a folder that is not", folder: "home/loadline", link: "home/.loadline", home: home, profile: "home/.loadline/browser"},
		{name: "behind a link that leads out of the home directory", folder: "disk", link: "home/data", home: home, profile: "home/data/loadline/browser", refused: true},
		{name: "in a home directory that is a link", folder: "disk/example", link: home, home: home, profile: "home/loadline/browser"},
		{name: "in what the home directory links to", folder: "disk/example", link: home, home: home, profile: "disk/example/loadline/browser"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			top := t.TempDir()
			at := func(path string) string { return filepath.Join(top, filepath.FromSlash(path)) }
			folderAt(t, at(tc.folder))
			if tc.link != "" {
				folderAt(t, filepath.Dir(at(tc.link)))
				linkAt(t, at(tc.link), at(tc.folder))
			}
			t.Setenv("HOME", at(tc.home))
			browser := filepath.Join(t.TempDir(), "browser")
			linkAt(t, browser, "/snap/bin/example")

			err := profileRefusal(Browser{Pref: browser, AppWindow: true}, at(tc.profile))

			if tc.refused {
				assertRefused(t, err, browser)
				return
			}
			if err != nil {
				t.Errorf("profileRefusal = %v, want none", err)
			}
		})
	}
}

// Without a home directory to judge by, the profile counts as out of reach: the
// dashboard then opens at least.
func TestProfileRefusal_WithoutAnAbsoluteHomeDirectory(t *testing.T) {
	for name, home := range map[string]string{"none": "", "a relative one": "home"} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			t.Chdir(top)
			t.Setenv("HOME", home)
			profile := filepath.Join(top, "home", "loadline", "browser")
			folderAt(t, profile)
			browser := filepath.Join(t.TempDir(), "browser")
			linkAt(t, browser, "/snap/bin/example")

			assertRefused(t, profileRefusal(Browser{Pref: browser, AppWindow: true}, profile), browser)
		})
	}
}

// A browser that is found by its name is judged as one given by its path.
func TestProfileRefusal_ABrowserFoundByItsName(t *testing.T) {
	bin := t.TempDir()
	program := filepath.Join(bin, "google-chrome")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatalf("make a program to find: %v", err)
	}
	t.Setenv("PATH", bin)
	b := Browser{Pref: "chrome", AppWindow: true}
	profile := filepath.Join(t.TempDir(), "browser")

	if err := profileRefusal(b, profile); err != nil {
		t.Errorf("profileRefusal = %v, want none for a browser that is no snap", err)
	}

	before := snapFolders
	t.Cleanup(func() { snapFolders = before })
	snapFolders = []string{bin}
	assertRefused(t, profileRefusal(b, profile), program)
}

// The refusal is printed on a terminal.
func TestProfileRefusal_ShowsAControlCharacterInThePath(t *testing.T) {
	dir := t.TempDir()
	browser := filepath.Join(dir, "a\x1bb")
	linkAt(t, browser, "/snap/bin/example")

	err := profileRefusal(Browser{Pref: browser, AppWindow: true}, filepath.Join(t.TempDir(), "browser"))

	assertRefused(t, err, filepath.Join(dir, `a\x1bb`))
}
