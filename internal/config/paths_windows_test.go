//go:build windows

package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/token"
)

func TestDefaultPaths_Windows(t *testing.T) {
	local := filepath.Join(t.TempDir(), "Local")
	roaming := filepath.Join(t.TempDir(), "Roaming")
	t.Setenv("LOADLINE_HOME", "")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)

	got, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}

	dataDir := filepath.Join(local, "loadline")
	want := config.Paths{
		DataDir:           dataDir,
		ConfigFile:        filepath.Join(roaming, "loadline", "config.json"),
		TokenFile:         filepath.Join(dataDir, "token"),
		SpoolDir:          filepath.Join(dataDir, "spool"),
		DBFile:            filepath.Join(dataDir, "loadline.db"),
		BrowserProfileDir: filepath.Join(dataDir, "browser"),
		ServerLock:        filepath.Join(dataDir, "server.lock"),
	}
	if got != want {
		t.Errorf("DefaultPaths() = %+v, want %+v", got, want)
	}
}

func TestDefaultPaths_WindowsNeedsAppDataVariables(t *testing.T) {
	for _, missing := range []string{"LOCALAPPDATA", "APPDATA"} {
		t.Run(missing, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", "")
			t.Setenv("LOCALAPPDATA", t.TempDir())
			t.Setenv("APPDATA", t.TempDir())
			t.Setenv(missing, "")

			if _, err := config.DefaultPaths(); err == nil {
				t.Errorf("DefaultPaths succeeded with %s unset", missing)
			}
		})
	}
}

func TestResolveConfigDir_WindowsSpellingsOfOneDirShareAKey(t *testing.T) {
	const want = domain.ConfigDir(`c:\users\x\.claude-b`)

	for _, env := range []string{
		`C:\Users\X\.claude-b\`,
		`c:/users/x/.claude-b`,
		`C:/Users/X/.claude-b/`,
		`c:\USERS\x\..\X\.Claude-B`,
	} {
		if got := config.ResolveConfigDir(env, `C:\Users\X`); got != want {
			t.Errorf("ResolveConfigDir(%q) = %q, want %q", env, got, want)
		}
	}
}

// Before a separator, filepath.Abs drops a single dot, but neither a blank nor
// two dots. File calls keep even that dot in a path that begins with \\?\.
func TestDefaultPaths_WindowsLocationsAreSpelledAsTheyAreChecked(t *testing.T) {
	for _, tc := range []struct{ folder, want string }{
		{`D:\Users\example\AppData`, `D:\Users\example\AppData\loadline`},
		{`\\server\share`, `\\server\share\loadline`},
		{`D:\work.`, `D:\work\loadline`},
		{`\\?\D:\work.`, `\\?\D:\work\loadline`},
		{`D:\work `, `D:\work \loadline`},
		{`D:\work..`, `D:\work..\loadline`},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", "")
			t.Setenv("LOCALAPPDATA", tc.folder)
			t.Setenv("APPDATA", tc.folder)

			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatalf("DefaultPaths: %v", err)
			}

			if paths.DataDir != tc.want || filepath.Dir(paths.ConfigFile) != tc.want {
				t.Errorf("DataDir = %q, ConfigFile = %q; want both in %q", paths.DataDir, paths.ConfigFile, tc.want)
			}
			if abs, err := filepath.Abs(paths.DataDir); err != nil || abs != paths.DataDir {
				t.Errorf("filepath.Abs(DataDir) = %q, %v; want it left as it is, %q", abs, err, paths.DataDir)
			}
		})
	}
}

// Windows takes a blank at the end of a path for part of the name only when the
// path begins with \\?\.
func TestDefaultPaths_WindowsTokenIsInTheFolderThatIsChecked(t *testing.T) {
	top := pathtest.PrivateTop(t)
	home := filepath.Join(top, "loadline-home")
	beside := `\\?\` + home + " "
	if err := os.Mkdir(beside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(beside+`\note.txt`, []byte("someone's own"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOADLINE_HOME", home+" ")

	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	if _, err := token.Ensure(paths.TokenFile); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if problem, err := datadir.Check(paths.DataDir, top); problem != "" || err != nil {
		t.Errorf("Check = %q, %v; want the data directory in order", problem, err)
	}
	if _, err := token.Read(filepath.Join(home, "token")); err != nil {
		t.Errorf("the folder that was checked has no token: %v", err)
	}
	held, err := os.ReadDir(beside)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0].Name() != "note.txt" {
		t.Errorf("the folder beside it holds %v, want note.txt alone", held)
	}
	if note, err := os.ReadFile(beside + `\note.txt`); err != nil || string(note) != "someone's own" {
		t.Errorf("note.txt holds %q, %v; want it untouched", note, err)
	}
}

// hideFolder keeps the user from looking at folder until the test ends.
func hideFolder(t *testing.T, folder string) {
	t.Helper()
	_ = fspermtest.Hide(t, folder)
}

// Windows drops a blank at the end of a path, so it takes the path of the folder
// "acct " for that of "acct".
func TestSameConfigDir_TellsAFolderWhoseNameEndsInABlankFromTheOneBesideIt(t *testing.T) {
	top := t.TempDir()
	beside, blank := makeFolder(t, top, "acct"), `\\?\`+filepath.Join(top, "acct ")
	if err := os.Mkdir(blank, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(blank); err != nil {
			t.Error(err)
		}
	})
	first, second := filepath.Join(top, "first"), filepath.Join(top, "second")
	fspermtest.Junction(t, first, blank)
	fspermtest.Junction(t, second, blank)
	key := func(path string) domain.ConfigDir { return config.ResolveConfigDir(path, top) }

	if config.SameConfigDir(key(first), key(beside)) {
		t.Error("SameConfigDir takes the two folders for one")
	}
	if !config.SameConfigDir(key(first), key(second)) {
		t.Error("SameConfigDir takes two links to one folder for links to two")
	}
}
