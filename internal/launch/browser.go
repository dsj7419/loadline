package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dsj7419/loadline/internal/termtext"
)

// The browsers a config can name.
const (
	autoBrowser = "auto"
	brave       = "brave"
	chrome      = "chrome"
	edge        = "edge"
	firefox     = "firefox"
)

// chromium are the Chromium-family browsers, which take --app= and
// --user-data-dir=.
var chromium = []string{brave, chrome, edge}

// Browser says which browser opens the dashboard, and how.
type Browser struct {
	// Pref is "auto" for the system's default browser, "brave", "chrome",
	// "edge" or "firefox", in any case, or the absolute path of a browser
	// executable or of a batch file that starts one.
	Pref string
	// AppWindow opens the dashboard in a Chromium app window, which has no
	// tabs or address bar. Firefox, by name or by a path to its firefox
	// executable, and the system default ignore it; any other path given
	// with it must be a Chromium-family browser's, or a batch file's that
	// starts one.
	AppWindow bool
	// ProfileDir is a profile folder of the dashboard's own, which a
	// Chromium app window opens in; empty means the browser's default
	// profile. A batch file ignores it (batchFileKind).
	ProfileDir string
}

// browserKind is how the program that opens the dashboard takes its URL.
type browserKind int

const (
	// systemDefault is the system's opener, which hands the URL to the
	// default browser.
	systemDefault browserKind = iota
	// chromiumKind is a Chromium-family browser, which can open an app
	// window in a profile folder of its own.
	chromiumKind
	// batchFileKind is a batch file, taken to start a Chromium-family
	// browser as any path but Firefox's is. Windows runs it through cmd.exe,
	// which reads its command line again and acts on an & or ^ that Go
	// quotes only in an argument that also holds a blank. So it gets no
	// profile folder, whose path may hold either: it opens the dashboard as
	// it did before the dashboard had a profile of its own. cmd.exe also
	// expands a %NAME%, inside quotes too, and can take the program's name to
	// end early. So on Windows Command itself refuses a batch file whose path
	// or arguments hold a character cmd.exe would act on (checkBatch), rather
	// than rely on its callers for a URL that holds none.
	batchFileKind
	// firefoxKind is Firefox, which has no app window.
	firefoxKind
)

// Command returns the program and arguments that open url in b. find
// returns where the named browser is installed, or false when it is not; a
// browser that is not installed gives way to the system default. The URL,
// and the profile folder, are each always a single argument. An executable
// gets them as they are, with no shell in between to act on the & in the
// URL; a batch file, which Windows runs through cmd.exe, gets no profile
// folder (batchFileKind). On Windows it is named as the file that runs
// (fileRun), and gives a BatchArgError when cmd.exe would act on a character
// in that path or in the URL (checkBatch).
func Command(url string, b Browser, find func(name string) (string, bool)) (name string, args []string, err error) {
	return commandOn(runtime.GOOS, url, b, find)
}

// commandOn is Command on the system that goos names.
func commandOn(goos, url string, b Browser, find func(name string) (string, bool)) (name string, args []string, err error) {
	if !known(b.Pref) {
		return "", nil, fmt.Errorf("browser %q is not one of %q, %q, %q, %q or %q, nor an absolute path",
			b.Pref, autoBrowser, brave, chrome, edge, firefox)
	}
	name, kind := resolve(b, find)
	switch kind {
	case chromiumKind:
		args = chromiumArgs(url, b)
	case batchFileKind:
		args = chromiumArgs(url, Browser{AppWindow: b.AppWindow})
	case firefoxKind:
		args = []string{url}
	default:
		name, args = autoCommand(url)
	}
	if goos != "windows" {
		return name, args, nil
	}
	// Only Windows runs a batch file through cmd.exe. The file that runs
	// decides, not the kind: a browser taken for Firefox, or the system's
	// opener, can be a batch file too. It is started by that file's own name,
	// since cmd.exe does not find it under every name that Windows does, such
	// as browser.cmd with a dot after it, and could then run another file.
	if file := fileRun(name); isBatchFile(file) {
		if err := checkBatch(file, args); err != nil {
			return "", nil, err
		}
		name = file
	}
	return name, args, nil
}

// TakesProfile reports whether Open starts b, with the browsers installed
// here, as a Chromium app window: the one window that opens in ProfileDir.
// It answers as Command decides, so that a caller makes a profile folder
// ready only for a browser that opens in it.
func TakesProfile(b Browser) bool {
	return takesProfile(b, installed)
}

// takesProfile is TakesProfile, with find saying where each browser is
// installed.
func takesProfile(b Browser, find func(name string) (string, bool)) bool {
	_, kind := resolve(b, find)
	return kind == chromiumKind && b.AppWindow
}

// known reports whether pref names a browser Command can open: "auto", one
// it knows by name, in any case, or an absolute path.
func known(pref string) bool {
	name := strings.ToLower(pref)
	return filepath.IsAbs(pref) || name == autoBrowser || name == firefox || slices.Contains(chromium, name)
}

// resolve decides which program opens the dashboard for b, and how it takes
// the URL. The program is the one locate finds; a Chromium-family one is a
// batch file when the file it runs is one, whether b gives its path or find
// finds it.
func resolve(b Browser, find func(name string) (string, bool)) (program string, kind browserKind) {
	program, kind = locate(b, find)
	if kind == chromiumKind && isBatchFile(fileRun(program)) {
		return program, batchFileKind
	}
	return program, kind
}

// fileRun returns the file that exec.Command runs for program on Windows,
// read as Windows reads a path (asWindowsReads). An absolute path that ends
// in an extension PATHEXT names is that file, whether or not it exists. Any
// other program is the one exec.LookPath finds, which adds each extension of
// PATHEXT in turn, so that alone it would take chrome.exe.cmd for a missing
// chrome.exe. A program that is not found stays as it is named.
func fileRun(program string) string {
	if filepath.IsAbs(program) && endsInPathExt(program) {
		return asWindowsReads(program)
	}
	if found, err := exec.LookPath(program); err == nil {
		program = found
	}
	return asWindowsReads(program)
}

// endsInPathExt reports whether path ends in an extension that PATHEXT names,
// in any case and with or without its dot there, or in one of os/exec's own
// when PATHEXT is not set. It reads path and PATHEXT as os/exec does.
func endsInPathExt(path string) bool {
	pathext := os.Getenv("PATHEXT")
	if pathext == "" {
		pathext = ".com;.exe;.bat;.cmd"
	}
	return slices.ContainsFunc(strings.Split(pathext, ";"), func(ext string) bool {
		return ext != "" && strings.EqualFold("."+strings.TrimPrefix(ext, "."), filepath.Ext(path))
	})
}

// asWindowsReads returns path as Windows reads it before it opens a file:
// with its "." and ".." folders resolved and the dots and blanks at its end
// dropped. Dropping them can leave a separator at the end, as it does of
// browser.cmd\... and of browser.cmd\. with a blank after it, which only a
// second pass takes off, so it repeats both until nothing changes.
// Where Windows would stop sooner, the name it reads ends in a separator and
// is no file it can run; taking more there can only find a batch file where
// Windows runs none, and Command then starts the one that was meant.
func asWindowsReads(path string) string {
	for {
		read := strings.TrimRight(filepath.Clean(path), ". ")
		if read == path {
			return read
		}
		path = read
	}
}

// isBatchFile reports whether path names a batch file, which Windows runs
// through cmd.exe: one whose name ends in .cmd or .bat, in any case.
func isBatchFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cmd" || ext == ".bat"
}

// cmdActsOn reports whether cmd.exe can act on char anywhere in a batch
// file's command line, in quotes too: it is a quote, an operator or the
// caret, the % or ! that expands a variable, or a line end or NUL, which can
// end the line.
func cmdActsOn(char rune) bool {
	return strings.ContainsRune("\"%!&|<>^\r\n\x00", char)
}

// endsBareName reports whether cmd.exe takes the name of a program that is
// not in quotes to end at char. U+180E is a blank to cmd.exe, but no longer
// to Unicode.
func endsBareName(char rune) bool {
	return strings.ContainsRune("(,;=\u180e", char) || unicode.IsSpace(char)
}

// isQuoteBlank reports whether Go puts a path or an argument that holds char
// in quotes, as syscall.EscapeArg does for a blank or a tab alone.
func isQuoteBlank(char rune) bool {
	return char == ' ' || char == '\t'
}

// ErrUnsafeBatchArgument is what errors.Is finds in every BatchArgError.
var ErrUnsafeBatchArgument = errors.New("cmd.exe would act on a batch file's path or argument")

// BatchArgError is the refusal to start a batch file whose path or argument
// holds a character that cmd.exe would act on there (checkBatch). Its text
// never quotes the argument, which holds the dashboard's login code.
type BatchArgError struct {
	// Program is the batch file, as Command would have named it.
	Program string
	// Arg is the index of the argument that holds Char, from 0, or -1 when
	// the path of Program does. The text counts arguments from 1.
	Arg int
	// Char is the first such character.
	Char rune
}

func (e *BatchArgError) Error() string {
	place := "its path"
	if e.Arg >= 0 {
		place = fmt.Sprintf("argument %d", e.Arg+1)
	}
	return fmt.Sprintf("%s is a batch file, and cmd.exe would act on the %s in %s; set browser to the browser's own program",
		termtext.Escape(e.Program), charName(e.Char), place)
}

// charName names char in a sentence: in quotes, or in words when quotes
// would show nothing between them, or an escape.
func charName(char rune) string {
	switch {
	case char == ' ':
		return "blank"
	case unicode.IsPrint(char):
		return strconv.QuoteRune(char)
	default:
		return fmt.Sprintf("character %U", char)
	}
}

// Is reports whether target is ErrUnsafeBatchArgument.
func (e *BatchArgError) Is(target error) bool {
	return target == ErrUnsafeBatchArgument
}

// checkBatch returns a BatchArgError when cmd.exe would act on a character
// in the path of the batch file program, or in one of args. program is the
// name the file is started by, not one that was typed for it (fileRun).
//
// Some characters matter only by how Go writes the command line. A path with
// no blank gets no quotes, and cmd.exe ends the program's name at the first
// character of endsBareName: C:\Tools(x64)\browser.cmd runs C:\Tools. A path
// with a blank gets quotes, but cmd.exe takes them off when it finds an @
// between them or more quotes after them, as an argument with a blank has,
// and then ends the name at the path's blank. Go quotes an empty argument
// too, which holds no character to refuse: the callers pass none.
//
// A question mark matters in the path alone. No file's name holds one, so it
// is that of a \\?\ path, which cmd.exe cannot open: it runs nothing or, with
// a blank in the path, what the text before the blank names.
func checkBatch(program string, args []string) error {
	quoted := strings.ContainsFunc(program, isQuoteBlank)
	char, found := firstRune(program, func(char rune) bool {
		if quoted {
			return cmdActsOn(char) || char == '?' || char == '@'
		}
		return cmdActsOn(char) || char == '?' || endsBareName(char)
	})
	if found {
		return &BatchArgError{Program: program, Arg: -1, Char: char}
	}
	for i, arg := range args {
		char, found := firstRune(arg, func(char rune) bool {
			return cmdActsOn(char) || quoted && isQuoteBlank(char)
		})
		if found {
			return &BatchArgError{Program: program, Arg: i, Char: char}
		}
	}
	return nil
}

// firstRune returns the first character of text that match takes, and false
// when it takes none.
func firstRune(text string, match func(rune) bool) (char rune, found bool) {
	for _, char := range text {
		if match(char) {
			return char, true
		}
	}
	return 0, false
}

// locate finds the program that opens the dashboard for b. A path is used
// as it is: Firefox's, as a portable or Scoop install has it, and otherwise
// a Chromium-family browser's. A browser named is the one find finds
// installed. "auto", and a named browser that is not installed, give the
// system default, which has no program of its own here.
func locate(b Browser, find func(name string) (string, bool)) (program string, kind browserKind) {
	if filepath.IsAbs(b.Pref) {
		if isFirefox(b.Pref) {
			return b.Pref, firefoxKind
		}
		return b.Pref, chromiumKind
	}
	name := strings.ToLower(b.Pref)
	switch {
	case name == firefox:
		kind = firefoxKind
	case slices.Contains(chromium, name):
		kind = chromiumKind
	default:
		return "", systemDefault
	}
	path, ok := find(name)
	if !ok {
		return "", systemDefault
	}
	return path, kind
}

// isFirefox reports whether path names a firefox executable, as a portable
// or Scoop install does: Firefox has no app mode, and AppWindow is on by
// default.
func isFirefox(path string) bool {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe") == firefox
}

// chromiumArgs are the arguments that open url in a Chromium-family
// browser: in an app window, in b.ProfileDir with extensions kept out when it
// is set, or in a tab of the browser as it runs.
func chromiumArgs(url string, b Browser) []string {
	switch {
	case b.AppWindow && b.ProfileDir != "":
		// A profile folder the browser has not used yet is a new profile,
		// which would first show the browser's welcome page and ask to make
		// it the default browser. It would also take in the browser's
		// default apps and the extensions installed machine-wide, which
		// Chromium loads even with --disable-extensions: --disable-default-apps
		// keeps those out, and --disable-extensions any other. The browser's
		// built-in components still run, and so does an extension that an
		// organization installs by policy.
		return []string{
			"--user-data-dir=" + b.ProfileDir,
			"--no-first-run",
			"--no-default-browser-check",
			"--disable-extensions",
			"--disable-default-apps",
			"--app=" + url,
		}
	case b.AppWindow:
		// The browser's default profile keeps the user's own extensions: a
		// browser this starts with them turned off would keep them off for
		// all of the user's browsing until it exits.
		return []string{"--app=" + url}
	default:
		return []string{url}
	}
}

// Open opens url in b, as Command says, and returns once the browser has
// started. The browser runs in the home directory, with none of the
// caller's standard streams.
func Open(url string, b Browser) error {
	_, err := openBrowser(url, b)
	return err
}

// openBrowser is Open, and also returns a channel that is closed once the
// browser has exited and been reaped, which a caller that must not outlive
// it can wait for.
func openBrowser(url string, b Browser) (reaped <-chan struct{}, err error) {
	name, args, err := Command(url, b, installed)
	if err != nil {
		return nil, err
	}
	cmd, err := browserCommand(name, args...)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	// Most launchers hand the URL to a running browser and exit at once.
	// Waiting for them here, rather than releasing them, reaps them as they
	// exit, so that on Unix none lingers as a zombie for as long as the
	// server runs.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	return done, nil
}

// browserCommand is the command Open runs.
func browserCommand(name string, args ...string) (*exec.Cmd, error) {
	return homeCommand(browserAttr(), name, args...)
}

// firstInstalled returns the first of candidates that is an executable:
// each is a path to check or, without a directory, a command to look up on
// PATH.
func firstInstalled(candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, true
		}
	}
	return "", false
}
