package config_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/token"
)

func TestDefaultPaths_LoadlineHomeHoldsEverything(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline-home")
	t.Setenv("LOADLINE_HOME", home)

	got, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}

	want := config.Paths{
		DataDir:           home,
		ConfigFile:        filepath.Join(home, "config.json"),
		TokenFile:         filepath.Join(home, "token"),
		SpoolDir:          filepath.Join(home, "spool"),
		DBFile:            filepath.Join(home, "loadline.db"),
		BrowserProfileDir: filepath.Join(home, "browser"),
		ServerLock:        filepath.Join(home, "server.lock"),
	}
	if got != want {
		t.Errorf("DefaultPaths() = %+v, want %+v", got, want)
	}
}

// The dashboard's browser profile is private only because the data
// directory is, wherever that is.
func TestPaths_KeepTheBrowserProfileInTheDataDirectory(t *testing.T) {
	for name, home := range map[string]string{
		"the platform's location": "",
		"LOADLINE_HOME":           filepath.Join(t.TempDir(), "loadline-home"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", home)
			for _, variable := range []string{"LOCALAPPDATA", "APPDATA", "HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
				t.Setenv(variable, t.TempDir())
			}

			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatalf("DefaultPaths: %v", err)
			}

			if want := filepath.Join(paths.DataDir, "browser"); paths.BrowserProfileDir != want {
				t.Errorf("BrowserProfileDir = %q, want %q", paths.BrowserProfileDir, want)
			}
			if home != "" && paths.DataDir != home {
				t.Errorf("DataDir = %q, want LOADLINE_HOME, %q", paths.DataDir, home)
			}
		})
	}
}

func TestDefaultPaths_LoadlineHomeIsCleaned(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home+string(filepath.Separator)+"a"+string(filepath.Separator)+"..")

	got, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	if got.DataDir != home {
		t.Errorf("DataDir = %q, want %q", got.DataDir, home)
	}
}

func TestDefaultPaths_RelativeLoadlineHomeIsRejected(t *testing.T) {
	for _, home := range []string{filepath.Join("relative", "home"), "x "} {
		t.Setenv("LOADLINE_HOME", home)

		_, err := config.DefaultPaths()
		if err == nil {
			t.Fatalf("DefaultPaths accepted the relative LOADLINE_HOME %q", home)
		}
		if want := fmt.Sprintf("LOADLINE_HOME must be an absolute path, got %q", home); err.Error() != want {
			t.Errorf("DefaultPaths = %q, want %q", err, want)
		}
	}
}

// The XDG specification has a relative value ignored, so then HOME is the cause.
func TestDefaultPaths_RelativePlatformLocationIsRejected(t *testing.T) {
	relative := map[string]string{"HOME": "home"}
	if runtime.GOOS == "windows" {
		relative = map[string]string{"LOCALAPPDATA": "Local", "APPDATA": `\Roaming`}
	}
	for variable, value := range relative {
		t.Run(variable, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", "")
			t.Setenv("XDG_STATE_HOME", "state")
			t.Setenv("XDG_CONFIG_HOME", "config")
			t.Setenv(variable, value)

			paths, err := config.DefaultPaths()

			want := fmt.Sprintf("%s must be an absolute path, got %q", variable, value)
			if paths != (config.Paths{}) || err == nil || err.Error() != want {
				t.Errorf("DefaultPaths = %+v, %v; want the error %s", paths, err, want)
			}
		})
	}
}

// Windows drops a blank at the end of a path, but keeps it before a name that
// is joined to the path, and those are two folders.
func TestDefaultPaths_LoadlineHomeIsTheFolderItsFilesAreIn(t *testing.T) {
	type row struct{ name, home, want string }
	rows := []row{
		{"blank at the end", "/srv/acme/x ", "/srv/acme/x "},
		{"blank and separator", "/srv/acme/x /", "/srv/acme/x "},
		{"dots and blank", "/srv/acme/x.. ", "/srv/acme/x.. "},
	}
	if runtime.GOOS == "windows" {
		rows = []row{
			{"blank at the end", `D:\work\x `, `D:\work\x`},
			{"dot", `D:\work\x.`, `D:\work\x`},
			{"two dots", `D:\work\x..`, `D:\work\x`},
			{"dot and blank", `D:\work\x. `, `D:\work\x`},
			{"blank and dot", `D:\work\x .`, `D:\work\x`},
			{"blank and separator", `D:\work\x \`, `D:\work\x`},
			{"dot, blank and separator", `D:\work\x. \`, `D:\work\x`},
			{"blank before a dot segment", `D:\work\x \. \`, `D:\work\x`},
			{"extended-length path", `\\?\D:\work\x `, `\\?\D:\work\x`},
			{"blank on a folder above", `D:\work \x`, `D:\work \x`},
			{"dot and blank on a folder above", `D:\work. \x`, `D:\work. \x`},
			{"dot on a folder above", `D:\work.\x`, `D:\work\x`},
		}
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", tc.home)

			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatalf("DefaultPaths: %v", err)
			}

			if paths.DataDir != tc.want {
				t.Errorf("DataDir = %q, want %q", paths.DataDir, tc.want)
			}
			fields := reflect.ValueOf(paths)
			for i := range fields.NumField() {
				name, path := fields.Type().Field(i).Name, fields.Field(i).String()
				if name != "DataDir" && filepath.Dir(path) != tc.want {
					t.Errorf("%s = %q, want it in %q", name, path, tc.want)
				}
				if abs, err := filepath.Abs(path); err != nil || abs != path {
					t.Errorf("filepath.Abs(%s) = %q, %v; want it left as it is, %q", name, abs, err, path)
				}
			}
		})
	}
}

func TestDefaultPaths_CreatesNothing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "not-created")
	t.Setenv("LOADLINE_HOME", home)

	if _, err := config.DefaultPaths(); err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("DefaultPaths touched %s (stat error: %v), want it left alone", home, err)
	}
}

// The paths of one folder that the command and the polls can meet are tried
// where they run claude. Here is what must not pass for one.
func TestSameConfigDir(t *testing.T) {
	top := t.TempDir()
	usual, work, gone := makeFolder(t, top, ".claude"), makeFolder(t, top, ".claude-work"), filepath.Join(top, "gone")
	linked := filepath.Join(top, "linked")
	fspermtest.LinkFolder(t, linked, usual)
	key := func(path string) domain.ConfigDir { return config.ResolveConfigDir(path, top) }

	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{usual, usual, true},
		{linked, usual, true},
		{usual, linked, true},
		{linked, work, false},
		{work, usual, false},
		{gone, gone, true},
		{gone, usual, false},
		{usual, gone, false},
		{gone, filepath.Join(top, "gone too"), false},
	} {
		if got := config.SameConfigDir(key(tc.a), key(tc.b)); got != tc.want {
			t.Errorf("SameConfigDir(%q, %q) = %t, want %t", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSameConfigDir_GoesByTheKeysAloneWhereAFolderCannotBeLookedAt(t *testing.T) {
	top := t.TempDir()
	hidden, linked := makeFolder(t, top, "holder", "hidden"), filepath.Join(top, "linked")
	fspermtest.LinkFolder(t, linked, hidden)
	hideFolder(t, hidden)
	key := func(path string) domain.ConfigDir { return config.ResolveConfigDir(path, top) }

	if !config.SameConfigDir(key(hidden), key(hidden)) || config.SameConfigDir(key(linked), key(hidden)) {
		t.Error("SameConfigDir goes by more than the keys")
	}
}

func TestResolveConfigDir_EmptyEnvUsesDotClaudeUnderHome(t *testing.T) {
	home := t.TempDir()

	got := config.ResolveConfigDir("", home)

	if want := filepath.Join(home, ".claude"); !sameDir(got, want) {
		t.Errorf("ResolveConfigDir(\"\", home) = %q, want %q", got, want)
	}
}

func TestResolveConfigDir_AbsoluteEnvWins(t *testing.T) {
	home := t.TempDir()
	env := filepath.Join(t.TempDir(), "elsewhere", ".claude-b")

	got := config.ResolveConfigDir(env, home)

	if !sameDir(got, env) {
		t.Errorf("ResolveConfigDir(%q, home) = %q, want the env value", env, got)
	}
}

func TestResolveConfigDir_RelativeEnvIsMadeAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	got := config.ResolveConfigDir(filepath.Join("accounts", "b"), t.TempDir())

	if want := filepath.Join(cwd, "accounts", "b"); !sameDir(got, want) {
		t.Errorf("ResolveConfigDir(relative) = %q, want %q", got, want)
	}
}

func TestResolveConfigDir_TildeIsNotExpanded(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	got := config.ResolveConfigDir(filepath.Join("~", ".claude"), t.TempDir())

	if want := filepath.Join(cwd, "~", ".claude"); !sameDir(got, want) {
		t.Errorf("ResolveConfigDir(~/.claude) = %q, want the literal %q", got, want)
	}
}

func TestResolveConfigDir_TrailingSeparatorAndDotSegmentsAreRemoved(t *testing.T) {
	root := t.TempDir()
	sep := string(filepath.Separator)
	want := filepath.Join(root, ".claude-b")

	for name, env := range map[string]string{
		"trailing separator": want + sep,
		"dot segments":       root + sep + "x" + sep + ".." + sep + ".claude-b" + sep + "." + sep,
		"doubled separator":  root + sep + sep + ".claude-b",
	} {
		t.Run(name, func(t *testing.T) {
			if got := config.ResolveConfigDir(env, t.TempDir()); !sameDir(got, want) {
				t.Errorf("ResolveConfigDir(%q) = %q, want %q", env, got, want)
			}
		})
	}
}

func TestResolveConfigDir_WindowsSpellingsOfOneDirShareAKey(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive keys apply to Windows paths only")
	}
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

func TestResolveConfigDir_CaseIsPreservedOutsideWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows paths are case-folded")
	}
	root := t.TempDir()

	upper := config.ResolveConfigDir(filepath.Join(root, "Claude-B"), root)
	lower := config.ResolveConfigDir(filepath.Join(root, "claude-b"), root)

	if upper == lower {
		t.Errorf("directories differing only by case share the key %q", upper)
	}
}

// The history is stored under these keys, so an account whose key came out one
// byte different would lose its past.
func TestResolveConfigDir_KeysNeverChange(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	type row struct{ name, home, env, want string }
	rows := []row{
		{name: "trailing separator", env: "/srv/Acme/.claude-b/", want: "/srv/Acme/.claude-b"},
		{name: "backslash is part of a name", env: `/srv/Acme\B/.claude`, want: `/srv/Acme\B/.claude`},
		{name: "doubled separators", env: "//srv//Acme///.claude", want: "/srv/Acme/.claude"},
		{name: "dot segments", env: "/srv/./Acme/x/../.claude/.", want: "/srv/Acme/.claude"},
		{name: "dot segments above the root", env: "/../../srv/Acme", want: "/srv/Acme"},
		{name: "longer in lower case", env: "/srv/\u023ACME", want: "/srv/\u023ACME"},
		{name: "shorter in lower case", env: "/srv/\u0130ZM\u0130R", want: "/srv/\u0130ZM\u0130R"},
		{name: "root", env: "/", want: "/"},
		{name: "relative", env: "./Accounts//x/../B/", want: cwd + "/Accounts/B"},
		{name: "current directory", env: ".", want: cwd},
		{name: "empty", home: "/srv/Acme/", want: "/srv/Acme/.claude"},
		{name: "empty, with no home", want: cwd + "/.claude"},
	}
	if runtime.GOOS == "windows" {
		lowerCwd := strings.ToLower(cwd)
		rows = []row{
			{name: "trailing separator", env: `D:\Work\Acme\.claude-b\`, want: `d:\work\acme\.claude-b`},
			{name: "mixed separators", env: `D:/Work\Acme//.Claude-B/`, want: `d:\work\acme\.claude-b`},
			{name: "dot segments", env: `D:\Work\.\Acme\x\..\.claude\.`, want: `d:\work\acme\.claude`},
			{name: "dot segments above the root", env: `D:\..\..\Work`, want: `d:\work`},
			{name: "trailing dot", env: `D:\Work\Acme.`, want: `d:\work\acme`},
			{name: "trailing blank", env: `D:\Work\Acme `, want: `d:\work\acme`},
			{name: "trailing dots and blanks", env: `D:\Work\Acme. .`, want: `d:\work\acme`},
			{name: "trailing dot on a folder above", env: `D:\Work.\Acme`, want: `d:\work\acme`},
			{name: "longer in lower case", env: "D:\\Work\\\u023ACME", want: "d:\\work\\\u2C65cme"},
			{name: "shorter in lower case", env: "D:\\Work\\\u0130ZM\u0130R", want: `d:\work\izmir`},
			{name: "folds to another letter only when compared", env: "D:\\Work\\\u017Fite", want: "d:\\work\\\u017Fite"},
			{name: "share", env: `\\Files\Shared\Acme\`, want: `\\files\shared\acme`},
			{name: "share, forward slashes", env: `//Files/Shared/x/../Acme`, want: `\\files\shared\acme`},
			{name: "root of a share", env: `\\Files\Shared`, want: `\\files\shared`},
			{name: "root of a share, trailing separator", env: `\\Files\Shared\`, want: `\\files\shared\`},
			{name: "extended-length path", env: `\\?\D:\Work\Acme\`, want: `\\?\d:\work\acme`},
			{name: "drive root", env: `D:\`, want: `d:\`},
			{name: "drive root, forward slash", env: `D:/`, want: `d:\`},
			{name: "relative", env: `.\Accounts//x\../B/`, want: lowerCwd + `\accounts\b`},
			{name: "current directory", env: ".", want: lowerCwd},
			{name: "empty", home: `D:/Users/Example/`, want: `d:\users\example\.claude`},
			{name: "empty, with no home", want: lowerCwd + `\.claude`},
		}
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			if got := config.ResolveConfigDir(tc.env, tc.home); string(got) != tc.want {
				t.Errorf("ResolveConfigDir(%q, %q) = %q, want %q", tc.env, tc.home, got, tc.want)
			}
		})
	}
}

func TestResolveConfigDir_CleansARelativePathWhenTheWorkingDirectoryIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps a program's working directory from being removed")
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if cwd, err := os.Getwd(); err == nil {
		t.Skipf("the system still names the removed working directory, %s", cwd)
	}

	got := config.ResolveConfigDir("./Accounts//x/../B/", "/srv/acme")

	if want := domain.ConfigDir("Accounts/B"); got != want {
		t.Errorf("ResolveConfigDir(relative) = %q, want %q", got, want)
	}
}

// sameDir compares a resolved key with an expected path, folding case where
// the key does.
func sameDir(got domain.ConfigDir, want string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(string(got), want)
	}
	return string(got) == want
}

// What the layout puts in the data directory must be what the data
// directory's check takes for Loadline's own.
func TestDefaultPaths_TheDataDirectoryOwnsEveryFileTheLayoutPutsThere(t *testing.T) {
	t.Setenv("LOADLINE_HOME", filepath.Join(t.TempDir(), "loadline-home"))

	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}

	for _, path := range []string{paths.ConfigFile, paths.TokenFile, paths.SpoolDir, paths.DBFile, paths.BrowserProfileDir, paths.ServerLock} {
		if !datadir.Owns(filepath.Base(path)) {
			t.Errorf("datadir.Owns(%q) = false, want true", filepath.Base(path))
		}
	}
}

// The backup that an edit of the config file leaves is in the data directory
// too under LOADLINE_HOME. A hook that finds no token there yet still has to
// make one, and prepares the directory for it.
func TestEnsureToken_BesideABackupOfTheConfigFile(t *testing.T) {
	t.Setenv("LOADLINE_HOME", filepath.Join(t.TempDir(), "loadline-home"))
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, purpose := range []string{"Clients", "Example"} {
		held, err := os.ReadFile(paths.ConfigFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		account := config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Purpose: purpose}
		edited, _, err := config.AddAccount(held, account, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := jsonedit.Apply(t.Context(), paths.ConfigFile, held, edited, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if backups, err := filepath.Glob(paths.ConfigFile + ".loadline-*.bak"); err != nil || len(backups) != 1 {
		t.Fatalf("the edits left the backups %q, %v; want one, or the test proves nothing", backups, err)
	}

	if _, err := token.Ensure(paths.TokenFile); err != nil {
		t.Errorf("Ensure = %v, want a token made", err)
	}
}

func TestPaths_ConfigInDataDir(t *testing.T) {
	for name, tt := range map[string]struct {
		paths config.Paths
		want  bool
	}{
		"config inside the data directory": {
			config.Paths{DataDir: filepath.Join("srv", "loadline"), ConfigFile: filepath.Join("srv", "loadline", "config.json")}, true,
		},
		"config kept apart from it": {
			config.Paths{DataDir: filepath.Join("srv", "state"), ConfigFile: filepath.Join("srv", "etc", "config.json")}, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tt.paths.ConfigInDataDir(); got != tt.want {
				t.Errorf("ConfigInDataDir() = %t, want %t", got, tt.want)
			}
		})
	}
}
