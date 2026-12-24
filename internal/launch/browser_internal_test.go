package launch

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// foundAt finds each browser named in paths, and no other.
func foundAt(paths map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		path, ok := paths[name]
		return path, ok
	}
}

// everyBrowserAt has each browser Loadline knows by name installed.
var everyBrowserAt = map[string]string{
	"brave": "/opt/brave", "chrome": "/opt/chrome", "edge": "/opt/edge", "firefox": "/opt/firefox",
}

func TestResolve(t *testing.T) {
	chromiumPath := filepath.Join(t.TempDir(), "Chromium", "chrome.exe")
	firefoxPath := filepath.Join(t.TempDir(), "Mozilla Firefox", "FireFox.EXE")
	batchPath := filepath.Join(t.TempDir(), "launchers", "Brave.Cmd")
	for _, tc := range []struct {
		name, pref  string
		installed   map[string]string
		wantProgram string
		wantKind    browserKind
	}{
		{name: "brave", pref: "brave", installed: everyBrowserAt, wantProgram: "/opt/brave", wantKind: chromiumKind},
		{name: "chrome", pref: "chrome", installed: everyBrowserAt, wantProgram: "/opt/chrome", wantKind: chromiumKind},
		{name: "edge", pref: "edge", installed: everyBrowserAt, wantProgram: "/opt/edge", wantKind: chromiumKind},
		{name: "a name in another case", pref: "Edge", installed: everyBrowserAt, wantProgram: "/opt/edge", wantKind: chromiumKind},
		{name: "firefox", pref: "firefox", installed: everyBrowserAt, wantProgram: "/opt/firefox", wantKind: firefoxKind},
		{name: "a Chromium path", pref: chromiumPath, wantProgram: chromiumPath, wantKind: chromiumKind},
		{name: "a firefox path", pref: firefoxPath, wantProgram: firefoxPath, wantKind: firefoxKind},
		{name: "a batch file's path", pref: batchPath, wantProgram: batchPath, wantKind: batchFileKind},
		{name: "a batch file's path with a dot after it", pref: batchPath + ".", wantProgram: batchPath + ".", wantKind: batchFileKind},
		{name: "a batch file's path with blanks and dots after it", pref: batchPath + " . ", wantProgram: batchPath + " . ", wantKind: batchFileKind},
		{
			name: "a Chromium browser installed as a batch file", pref: "brave",
			installed: map[string]string{"brave": "/opt/brave.BAT"}, wantProgram: "/opt/brave.BAT", wantKind: batchFileKind,
		},
		{
			// Firefox takes the URL alone, so a batch file has nothing to
			// leave out for it.
			name: "firefox installed as a batch file", pref: "firefox",
			installed: map[string]string{"firefox": "/opt/firefox.cmd"}, wantProgram: "/opt/firefox.cmd", wantKind: firefoxKind,
		},
		{name: "auto", pref: "auto", installed: everyBrowserAt, wantKind: systemDefault},
		{name: "a missing Chromium browser", pref: "brave", installed: map[string]string{"firefox": "/opt/firefox"}, wantKind: systemDefault},
		{name: "a missing firefox", pref: "firefox", installed: map[string]string{"brave": "/opt/brave"}, wantKind: systemDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			find := func(name string) (string, bool) {
				if filepath.IsAbs(tc.pref) || tc.pref == "auto" {
					t.Errorf("resolving %q looked for %q, want no search", tc.pref, name)
				}
				return foundAt(tc.installed)(name)
			}

			program, kind := resolve(Browser{Pref: tc.pref, AppWindow: true}, find)

			if program != tc.wantProgram || kind != tc.wantKind {
				t.Errorf("resolve(%q) = %q, %v; want %q, %v", tc.pref, program, kind, tc.wantProgram, tc.wantKind)
			}
		})
	}
}

func TestTakesProfile(t *testing.T) {
	chromiumPath := filepath.Join(t.TempDir(), "Chromium", "chrome.exe")
	firefoxPath := filepath.Join(t.TempDir(), "Mozilla Firefox", "firefox.exe")
	batchPath := filepath.Join(t.TempDir(), "launchers", "Brave.CMD")
	batPath := filepath.Join(t.TempDir(), "launchers", "browser.bat")
	for _, tc := range []struct {
		name      string
		browser   Browser
		installed map[string]string
		want      bool
	}{
		{name: "a brave app window", browser: Browser{Pref: "brave", AppWindow: true}, installed: everyBrowserAt, want: true},
		{name: "a chrome app window", browser: Browser{Pref: "chrome", AppWindow: true}, installed: everyBrowserAt, want: true},
		{name: "an edge app window", browser: Browser{Pref: "edge", AppWindow: true}, installed: everyBrowserAt, want: true},
		{name: "an app window by path", browser: Browser{Pref: chromiumPath, AppWindow: true}, want: true},
		{name: "a batch file's app window", browser: Browser{Pref: batchPath, AppWindow: true}},
		{name: "a .bat file's app window", browser: Browser{Pref: batPath, AppWindow: true}},
		{
			name:      "an app window of a browser installed as a batch file",
			browser:   Browser{Pref: "brave", AppWindow: true},
			installed: map[string]string{"brave": "/opt/brave.cmd"},
		},
		{name: "a brave tab", browser: Browser{Pref: "brave"}, installed: everyBrowserAt},
		{name: "a tab by path", browser: Browser{Pref: chromiumPath}},
		{name: "firefox", browser: Browser{Pref: "firefox", AppWindow: true}, installed: everyBrowserAt},
		{name: "firefox by path", browser: Browser{Pref: firefoxPath, AppWindow: true}},
		{name: "auto", browser: Browser{Pref: "auto", AppWindow: true}, installed: everyBrowserAt},
		{name: "a missing brave", browser: Browser{Pref: "brave", AppWindow: true}, installed: map[string]string{"edge": "/opt/edge"}},
		{name: "an unknown browser", browser: Browser{Pref: "opera", AppWindow: true}, installed: everyBrowserAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := takesProfile(tc.browser, foundAt(tc.installed)); got != tc.want {
				t.Errorf("takesProfile(%+v) = %v, want %v", tc.browser, got, tc.want)
			}
		})
	}
}

// Whoever asks TakesProfile before opening must get the answer Command acts
// on: a profile folder made for a window that ignores it is one too many,
// and a window started in one that was never made private is worse. The
// flags that keep extensions out go with that profile and nowhere else: in
// the browser's default profile they would start the user's own browser,
// when it is not running yet, with every extension of theirs turned off.
func TestTakesProfile_AgreesWithCommand(t *testing.T) {
	prefs := []string{
		"auto", "brave", "Chrome", "edge", "firefox",
		filepath.Join(t.TempDir(), "Chromium", "chrome.exe"),
		filepath.Join(t.TempDir(), "Mozilla Firefox", "firefox.exe"),
		filepath.Join(t.TempDir(), "launchers", "browser.cmd"),
		filepath.Join(t.TempDir(), "launchers", "BROWSER.BAT"),
	}
	installs := map[string]map[string]string{
		"everything installed":       everyBrowserAt,
		"nothing installed":          {},
		"only edge":                  {"edge": "/opt/edge"},
		"brave installed as a .cmd":  {"brave": "/opt/brave.cmd", "edge": "/opt/edge"},
		"chrome installed as a .bat": {"chrome": "/opt/Chrome.Bat"},
	}
	for setup, installed := range installs {
		for _, pref := range prefs {
			for _, appWindow := range []bool{true, false} {
				b := Browser{Pref: pref, AppWindow: appWindow, ProfileDir: filepath.Join(t.TempDir(), "browser")}

				_, args, err := Command("http://127.0.0.1:8289/", b, foundAt(installed))
				if err != nil {
					t.Fatalf("Command(%+v) with %s: %v", b, setup, err)
				}

				inProfile := slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--user-data-dir=") })
				if takes := takesProfile(b, foundAt(installed)); takes != inProfile {
					t.Errorf("with %s, takesProfile(%+v) = %v, but Command gives %q", setup, b, takes, args)
				}
				for _, flag := range []string{"--disable-extensions", "--disable-default-apps"} {
					if slices.Contains(args, flag) != inProfile {
						t.Errorf("with %s, Command(%+v) gives %q, want %s only with the dashboard's own profile", setup, b, args, flag)
					}
				}
			}
		}
	}
}

// Quotes do not keep cmd.exe from acting on these characters, so neither the
// path of a batch file nor any of its arguments may hold one.
func TestCheckBatch(t *testing.T) {
	const (
		program = `C:\Program Files (x86)\Example\browser.cmd`
		openURL = "--app=http://127.0.0.1:1/login?code=0123456789abcdef"
	)
	for _, tc := range []struct {
		name string
		char rune
	}{
		{name: "a double quote", char: '"'},
		{name: "a percent sign", char: '%'},
		{name: "an exclamation mark", char: '!'},
		{name: "an ampersand", char: '&'},
		{name: "a pipe", char: '|'},
		{name: "a less-than sign", char: '<'},
		{name: "a greater-than sign", char: '>'},
		{name: "a caret", char: '^'},
		{name: "a carriage return", char: '\r'},
		{name: "a line feed", char: '\n'},
		{name: "a NUL", char: 0},
	} {
		unsafe := "a" + string(tc.char) + "b"
		for _, place := range []struct {
			name, program string
			args          []string
			want          int
		}{
			{name: "in the first argument", program: program, args: []string{unsafe, openURL}, want: 0},
			{name: "in a later argument", program: program, args: []string{openURL, unsafe}, want: 1},
			{name: "in the path", program: `C:\` + unsafe + `\browser.cmd`, args: []string{openURL}, want: -1},
		} {
			t.Run(tc.name+" "+place.name, func(t *testing.T) {
				err := checkBatch(place.program, place.args)

				want := BatchArgError{Program: place.program, Arg: place.want, Char: tc.char}
				var refused *BatchArgError
				if !errors.As(err, &refused) || *refused != want {
					t.Fatalf("checkBatch(%q, %q) = %#v, want %#v", place.program, place.args, err, want)
				}
				if !errors.Is(err, ErrUnsafeBatchArgument) {
					t.Errorf("errors.Is(%v, ErrUnsafeBatchArgument) = false, want true", err)
				}
			})
		}
	}

	t.Run("a login URL and a path with blanks and brackets are taken", func(t *testing.T) {
		if err := checkBatch(program, []string{openURL}); err != nil {
			t.Errorf("checkBatch(%q, %q) = %v, want no error", program, openURL, err)
		}
	})
}

// Go puts a program's path in quotes only for a blank or a tab in it. Without
// them, cmd.exe takes the program's name to end at any of these characters,
// and runs what C:\Tools names for C:\Tools(x64)\browser.cmd. With them, or
// in an argument, it reads each as it is.
func TestCheckBatch_WhatEndsAPathWithoutQuotes(t *testing.T) {
	const url = "http://127.0.0.1:1/login?code=0123456789abcdef"
	for _, char := range "(,;=\u0085\u00a0\u1680\u180e\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000" {
		t.Run(fmt.Sprintf("%U", char), func(t *testing.T) {
			bare := `C:\Tools` + string(char) + `x\browser.cmd`
			assertRefusal(t, checkBatch(bare, []string{url}), BatchArgError{Program: bare, Arg: -1, Char: char})

			for _, taken := range []struct{ program, arg string }{
				{program: `C:\My Tools` + string(char) + `x\browser.cmd`, arg: url},
				{program: `C:\Tools\browser.cmd`, arg: url + string(char)},
				{program: `C:\My Tools\browser.cmd`, arg: url + string(char)},
			} {
				if err := checkBatch(taken.program, []string{taken.arg}); err != nil {
					t.Errorf("checkBatch(%q, %q) = %v, want no error", taken.program, taken.arg, err)
				}
			}
		})
	}
}

// cmd.exe takes the quotes off a path that holds an @, or that an argument in
// quotes of its own follows, and then takes the program's name to end at the
// path's first blank. A path without quotes loses none.
func TestCheckBatch_WhatTakesTheQuotesOffAPath(t *testing.T) {
	const (
		bare   = `C:\Tools\browser.cmd`
		quoted = `C:\My Tools\browser.cmd`
		url    = "http://127.0.0.1:1/login?code=0123456789abcdef"
	)
	for _, tc := range []struct {
		name, program string
		args          []string
		// want is the refusal, or nil when the batch file is taken.
		want *BatchArgError
	}{
		{name: "an at sign in a path with a blank", program: `C:\My Tools@home\browser.cmd`, args: []string{url}, want: &BatchArgError{Arg: -1, Char: '@'}},
		{name: "an at sign in a path with a tab", program: "C:\\My\tTools@home\\browser.cmd", args: []string{url}, want: &BatchArgError{Arg: -1, Char: '@'}},
		{name: "an at sign in a path without a blank", program: `C:\Tools@home\browser.cmd`, args: []string{url}},
		{name: "an at sign in an argument", program: quoted, args: []string{url + "@"}},
		{name: "a blank in an argument after a path with one", program: quoted, args: []string{url, url + " x"}, want: &BatchArgError{Arg: 1, Char: ' '}},
		{name: "a tab in an argument after a path with a blank", program: quoted, args: []string{url + "\tx"}, want: &BatchArgError{Arg: 0, Char: '\t'}},
		{name: "a blank and a tab in arguments after a path without a blank", program: bare, args: []string{url + " x", url + "\tx"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBatch(tc.program, tc.args)

			if tc.want == nil {
				if err != nil {
					t.Errorf("checkBatch(%q, %q) = %v, want no error", tc.program, tc.args, err)
				}
				return
			}
			want := *tc.want
			want.Program = tc.program
			assertRefusal(t, err, want)
		})
	}
}

// cmd.exe opens no path that begins with \\?\, the only kind that holds a
// question mark, and after a blank in one it runs what the text before the
// blank names. In an argument it reads one as it is, and the login URL has
// one.
func TestCheckBatch_AQuestionMark(t *testing.T) {
	const url = "http://127.0.0.1:1/login?code=0123456789abcdef"
	for _, path := range []string{`C:\Tools\browser.cmd`, `C:\My Tools\browser.cmd`} {
		t.Run(path, func(t *testing.T) {
			extended := `\\?\` + path
			assertRefusal(t, checkBatch(extended, []string{url}), BatchArgError{Program: extended, Arg: -1, Char: '?'})

			if err := checkBatch(path, []string{url}); err != nil {
				t.Errorf("checkBatch(%q, %q) = %v, want no error", path, url, err)
			}
		})
	}
}

// assertRefusal checks that err is the refusal want.
func assertRefusal(t *testing.T, err error, want BatchArgError) {
	t.Helper()
	var refused *BatchArgError
	if !errors.As(err, &refused) || *refused != want {
		t.Errorf("the refusal is %#v, want %#v", err, want)
	}
}

// Only Windows runs a batch file through cmd.exe: elsewhere a program is run
// as it is, whatever its name and its path.
func TestCommand_RefusesABatchFileOnWindowsAlone(t *testing.T) {
	const url = "http://127.0.0.1:1/login?code=0123456789abcdef"
	path := filepath.Join(t.TempDir(), "a&b", "browser.cmd")
	browser := Browser{Pref: path, AppWindow: true}
	for goos, refuses := range map[string]bool{"windows": true, "linux": false, "darwin": false} {
		t.Run(goos, func(t *testing.T) {
			name, args, err := commandOn(goos, url, browser, foundAt(nil))

			if refuses {
				assertRefusal(t, err, BatchArgError{Program: path, Arg: -1, Char: '&'})
				return
			}
			if want := []string{"--app=" + url}; err != nil || name != path || !slices.Equal(args, want) {
				t.Errorf("commandOn(%q) = %q %q, %v; want %q %q", goos, name, args, err, path, want)
			}
		})
	}
	t.Run("this system", func(t *testing.T) {
		_, _, err := Command(url, browser, foundAt(nil))

		if refused, want := errors.Is(err, ErrUnsafeBatchArgument), runtime.GOOS == "windows"; refused != want {
			t.Errorf("Command on %s gave %v: refused = %v, want %v", runtime.GOOS, err, refused, want)
		}
	})
}

// cmd.exe looks for a batch file under the very text it is given, and Windows
// under that text without the dots at its end. So Command starts a batch file
// by the name that both find, and leaves every other program's name as it is.
func TestCommand_NamesABatchFileAsWindowsReadsIt(t *testing.T) {
	const url = "http://127.0.0.1:1/login?code=0123456789abcdef"
	dir := filepath.Join(t.TempDir(), "My Tools")
	for _, tc := range []struct{ goos, typed, started string }{
		{goos: "windows", typed: "browser.cmd.", started: "browser.cmd"},
		{goos: "windows", typed: "chrome.exe.", started: "chrome.exe."},
		{goos: "windows", typed: "firefox.exe", started: "firefox.exe"},
		{goos: "linux", typed: "browser.cmd.", started: "browser.cmd."},
		{goos: "darwin", typed: "browser.cmd.", started: "browser.cmd."},
	} {
		t.Run(tc.goos+" "+tc.typed, func(t *testing.T) {
			name, _, err := commandOn(tc.goos, url, Browser{Pref: filepath.Join(dir, tc.typed)}, foundAt(nil))

			if want := filepath.Join(dir, tc.started); err != nil || name != want {
				t.Errorf("commandOn(%q) starts %q, %v; want %q", tc.goos, name, err, want)
			}
		})
	}
}

// The refusal is printed on a terminal and written to the log. It says where
// the character is without the argument, which holds the login code, and
// names one that does not show by its code point.
func TestBatchArgError_SaysWhereTheCharacterIsAndWhatToDo(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  BatchArgError
		want string
	}{
		{
			name: "in the path", err: BatchArgError{Program: `C:\a&b\browser.cmd`, Arg: -1, Char: '&'},
			want: `C:\a&b\browser.cmd is a batch file, and cmd.exe would act on the '&' in its path; set browser to the browser's own program`,
		},
		{
			name: "in the first argument", err: BatchArgError{Program: `C:\Example\browser.cmd`, Arg: 0, Char: '%'},
			want: `C:\Example\browser.cmd is a batch file, and cmd.exe would act on the '%' in argument 1; set browser to the browser's own program`,
		},
		{
			name: "a line feed in the path", err: BatchArgError{Program: "C:\\a\nb\\browser.cmd", Arg: -1, Char: '\n'},
			want: `C:\a\nb\browser.cmd is a batch file, and cmd.exe would act on the character U+000A in its path; set browser to the browser's own program`,
		},
		{
			name: "a no-break space in the path", err: BatchArgError{Program: "C:\\a\u00a0b\\browser.cmd", Arg: -1, Char: '\u00a0'},
			want: "C:\\a\u00a0b\\browser.cmd is a batch file, and cmd.exe would act on the character U+00A0 in its path; set browser to the browser's own program",
		},
		{
			name: "a blank in the second argument", err: BatchArgError{Program: `C:\a b\browser.cmd`, Arg: 1, Char: ' '},
			want: `C:\a b\browser.cmd is a batch file, and cmd.exe would act on the blank in argument 2; set browser to the browser's own program`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}
