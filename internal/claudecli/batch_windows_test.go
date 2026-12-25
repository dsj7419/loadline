package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/domain"
)

// writeBatch writes a batch file that runs command as name in dir, which it
// creates.
func writeBatch(t *testing.T, dir, name, command string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "@echo off\r\n" + command + "\r\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// writeHelperShim makes claude.cmd in dir, which hands its arguments on to the
// test binary in the given helper mode, as npm's claude.cmd does to claude, and
// returns its path.
func writeHelperShim(t *testing.T, dir, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperExeEnv, exe)
	t.Setenv(helperModeEnv, mode)
	writeBatch(t, dir, "claude.cmd", `"%`+helperExeEnv+`%" %*`)
	return filepath.Join(dir, "claude.cmd")
}

// plant writes a batch file that nothing may run, and fails the test if
// anything did.
func plant(t *testing.T, dir, name string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran.txt")
	writeBatch(t, dir, name, `>"`+marker+`" echo with %*`)
	t.Cleanup(func() {
		if ran, err := os.ReadFile(marker); err == nil {
			t.Errorf("%s ran, %s", filepath.Join(dir, name), strings.TrimSpace(string(ran)))
		}
	})
}

// waysToName are the values of claudePath that lead to the claude.cmd in dir,
// a folder on PATH.
func waysToName(dir string) map[string]string {
	return map[string]string{
		"no claudePath":                     "",
		"a name":                            "claude",
		"an absolute path":                  filepath.Join(dir, "claude.cmd"),
		"an absolute path, no extension":    filepath.Join(dir, "claude"),
		"an absolute path, forward slashes": filepath.ToSlash(filepath.Join(dir, "claude.cmd")),
		// Windows drops the dot, and cmd.exe does not.
		"an absolute path, a dot after it": filepath.Join(dir, "claude.cmd."),
	}
}

// npm leaves claude, a shell script that Windows cannot run, beside
// claude.cmd, so the path a user copies may have no extension.
func TestExec_RunFindsTheExtensionOfAnAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	shim := writeShim(t, dir)
	script := strings.TrimSuffix(shim, ".cmd")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho wrong\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	out, err := Exec{Path: script, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

	want := "args=agents dir=" + string(account)
	if got := strings.TrimSpace(string(out)); got != want || err != nil {
		t.Errorf("Run = %q, %v; want %q", got, err, want)
	}
}

// cmd.exe, which runs a batch file, reads the command line by rules of its own.
// It can take the file's path to end at any of these characters, run what the
// first part names, and after an & run the rest as a command, whose path then
// begins in the working folder. In each folder claude.cmd runs, or is refused.
func TestExec_RunRunsABatchFileInItsFolderOrRefusesIt(t *testing.T) {
	for _, tc := range []struct {
		name, folder string
		// refused is the character that the refusal names, if there is one.
		refused string
	}{
		{name: "nothing unusual", folder: "loadline-cut"},
		{name: "a blank", folder: "loadline-cut loadline-planted"},
		{name: "brackets", folder: "loadline-cut(loadline-planted)"},
		{name: "a comma", folder: "loadline-cut,loadline-planted"},
		{name: "a semicolon", folder: "loadline-cut;loadline-planted"},
		{name: "an equals sign", folder: "loadline-cut=loadline-planted"},
		{name: "a no-break space", folder: "loadline-cut\u00a0loadline-planted"},
		{name: "a blank and an at sign", folder: "loadline-cut loadline@planted"},
		{name: "an apostrophe", folder: "loadline-cut'loadline-planted"},
		{name: "an exclamation mark", folder: "loadline-cut!loadline-planted"},
		{name: "a variable between exclamation marks", folder: "loadline-cut!OS!loadline-planted"},
		{name: "an ampersand", folder: "loadline-cut&loadline-planted", refused: "&"},
		{name: "a blank and an ampersand", folder: "loadline-cut loadline&loadline-planted", refused: "&"},
		{name: "a caret", folder: "loadline-cut^loadline-planted", refused: "^"},
		{name: "a percent sign", folder: "loadline-cut%loadline-planted", refused: "%"},
		{name: "a variable between percent signs", folder: "loadline-cut%OS%loadline-planted", refused: "%"},
	} {
		dir := filepath.Join(t.TempDir(), tc.folder, "npm")
		for name, path := range waysToName(dir) {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				work := t.TempDir()
				shimIn(t, dir)
				plant(t, filepath.Dir(filepath.Dir(dir)), "loadline-cut.cmd")
				plant(t, filepath.Join(work, "loadline-planted", "npm"), "claude.cmd")
				plant(t, work, "loadline-planted.cmd")
				t.Chdir(work)
				// Quotes keep a semicolon in the folder's name from ending the entry.
				t.Setenv("PATH", `"`+dir+`"`)
				lookup{}.set(t)

				out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents", "--json", "--all")

				if tc.refused == "" {
					want := "args=agents --json --all dir=" + string(account)
					if got := strings.TrimSpace(string(out)); got != want || err != nil {
						t.Errorf("claude.cmd printed %q, %v; want %q", got, err, want)
					}
					return
				}
				want := filepath.Join(dir, "claude.cmd") + " is a batch file, and cmd.exe would act on the '" + tc.refused + "' in its path; " +
					"set claudePath in the Loadline config to claude's own claude.exe, or have claude in a folder without that character"
				if out != nil || !errors.Is(err, batchfile.ErrUnsafe) || err.Error() != want {
					t.Errorf("Run = %q, %v\nwant no output and %s", out, err, want)
				}
			})
		}
	}
}

// The refusal of a batch file sends the user to claude's own program, which no
// cmd.exe is needed for.
func TestExec_RunRunsAProgramInAnyFolder(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "loadline-cut&loadline-planted")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dir, "loadline-helper.exe")
	if err := os.WriteFile(copied, program, 0o700); err != nil { //nolint:gosec // G703: a file of the test's own
		t.Fatal(err)
	}
	t.Setenv(helperModeEnv, "echo")
	args := []string{"agents", "a&loadline-planted", `"`}

	out, err := Exec{Path: copied, DefaultDir: defaultDir}.Run(context.Background(), account, args...)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var echo helperEcho
	if err := json.Unmarshal(out, &echo); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if !slices.Equal(echo.Args, args) {
		t.Errorf("claude got %q, want %q", echo.Args, args)
	}
}

// recorder notes the arguments a Client runs claude with.
type recorder struct{ commands [][]string }

func (r *recorder) Run(_ context.Context, _ domain.ConfigDir, args ...string) ([]byte, error) {
	r.commands = append(r.commands, args)
	return []byte("{}"), nil
}

// A claude.cmd made by hand may take its arguments by number, where quotes
// around one would show. Every command Loadline runs arrives without.
func TestExec_RunHandsABatchFileEachOfLoadlinesCommands(t *testing.T) {
	var r recorder
	client := Client{R: &r}
	_, _ = client.Agents(context.Background(), account, time.Time{})
	_, _ = client.AuthStatus(context.Background(), account)
	// The doctor's own, which reads the version without a Client.
	_, _ = r.Run(context.Background(), account, "--version")
	if len(r.commands) != 3 {
		t.Fatalf("the commands are %q, want those of Agents, AuthStatus and the doctor", r.commands)
	}

	for _, args := range r.commands {
		dir := t.TempDir()
		var checks strings.Builder
		for i, arg := range args {
			checks.WriteString(`if "%` + string(rune('1'+i)) + `"=="` + arg + `" `)
		}
		writeBatch(t, dir, "claude.cmd", checks.String()+"echo as typed")

		out, err := Exec{Path: filepath.Join(dir, "claude.cmd"), DefaultDir: defaultDir}.Run(context.Background(), account, args...)

		if got := strings.TrimSpace(string(out)); got != "as typed" || err != nil {
			t.Errorf("%q: claude.cmd printed %q, %v; want each argument as it is typed", args, got, err)
		}
	}
}

// An argument that cmd.exe would act on is refused too, and not repeated. No
// other folder helps there.
func TestExec_RunRefusesAnArgumentCmdExeWouldActOn(t *testing.T) {
	dir := t.TempDir()
	plant(t, dir, "claude.cmd")
	file := filepath.Join(dir, "claude.cmd")
	for number, args := range map[string][]string{"1": {"a&loadline-planted", "mcp"}, "2": {"mcp", "a&loadline-planted"}} {
		out, err := Exec{Path: file, DefaultDir: defaultDir}.Run(context.Background(), account, args...)

		want := file + " is a batch file, and cmd.exe would act on the '&' in argument " + number + "; " +
			"set claudePath in the Loadline config to claude's own claude.exe"
		if out != nil || !errors.Is(err, batchfile.ErrUnsafe) || err.Error() != want {
			t.Errorf("Run = %q, %v\nwant no output and %s", out, err, want)
		}
	}
}

// cmd.exe opens no path that begins with \\?\. The ? is in no folder's name,
// so it is the prefix that has to go, from wherever the path was read.
func TestExec_RunSaysToDropThePrefixCmdExeCannotRead(t *testing.T) {
	dir := t.TempDir()
	plant(t, dir, "claude.cmd")
	t.Chdir(t.TempDir())
	t.Setenv("PATH", `\\?\`+dir)
	lookup{}.set(t)
	file := `\\?\` + filepath.Join(dir, "claude.cmd")
	want := file + " is a batch file, and cmd.exe would act on the '?' in its path; " +
		`write that path without the \\?\ in front, in claudePath in the Loadline config or in the PATH entry that leads there`

	for _, path := range []string{"", "claude", file, filepath.ToSlash(file)} {
		out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

		if out != nil || !errors.Is(err, batchfile.ErrUnsafe) || err.Error() != want {
			t.Errorf("claudePath %q: Run = %q, %v\nwant no output and %s", path, out, err, want)
		}
	}
}

// On a share, \\?\UNC\ stands for the two backslashes before the server's name.
// Without the \\?\ alone, the path would no longer be absolute.
func TestExec_RunSaysHowToWriteAPathOnAShareForCmdExe(t *testing.T) {
	for _, path := range []string{`\\?\UNC\srv\acme\claude.cmd`, `\\?\unc\srv\acme\claude.cmd`, "//?/UNC/srv/acme/claude.cmd"} {
		out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

		want := filepath.FromSlash(path) + " is a batch file, and cmd.exe would act on the '?' in its path; " +
			`begin that path with \\ and the server's name in place of the \\?\UNC\, in claudePath in the Loadline config or in the PATH entry that leads there`
		if out != nil || !errors.Is(err, batchfile.ErrUnsafe) || err.Error() != want {
			t.Errorf("claudePath %q: Run = %q, %v\nwant no output and %s", path, out, err, want)
		}
	}
}

// cmd.exe would run claude.cmd.bat for a claude.cmd that is gone.
func TestExec_RunReportsAMissingBatchFile(t *testing.T) {
	dir := t.TempDir()
	plant(t, dir, "claude.cmd.bat")

	out, err := Exec{Path: filepath.Join(dir, "claude.cmd"), DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

	if out != nil || !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), "claude agents: ") {
		t.Errorf("Run = %q, %v; want no output and an error of claude agents that wraps fs.ErrNotExist", out, err)
	}
}

// Locate reads PATH as Go does. cmd.exe reads some of these values otherwise,
// and must not look the name up by its own reading.
func TestExec_RunReadsPATHAsLocateDoes(t *testing.T) {
	work, dir := t.TempDir(), t.TempDir()
	plant(t, filepath.Join(work, "loadline-bin"), "claude.cmd")
	t.Chdir(work)
	shim := writeShim(t, dir)
	for name, first := range map[string]string{
		"an empty entry":                        "",
		"a blank":                               " ",
		"a relative entry after a blank":        " loadline-bin",
		"a relative entry after a tab":          "\tloadline-bin",
		"a relative entry after a comma":        ",loadline-bin",
		"a relative entry after an equals sign": "=loadline-bin",
	} {
		for _, path := range []string{"", "claude"} {
			t.Run(name+", claudePath "+path, func(t *testing.T) {
				t.Setenv("PATH", pathOf(first, dir))
				lookup{}.set(t)

				if located, err := Locate(path); located != shim || err != nil {
					t.Fatalf("Locate = %q, %v; want %q", located, err, shim)
				}
				out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

				want := "args=agents dir=" + string(account)
				if got := strings.TrimSpace(string(out)); got != want || err != nil {
					t.Errorf("claude.cmd printed %q, %v; want %q", got, err, want)
				}
			})
		}
	}
}

// npm's claude.cmd runs node by its name when node.exe is not beside it. What
// a batch file calls is found by the entries of PATH that are absolute, as
// claude itself is, and never through the working folder.
func TestExec_RunKeepsWhatABatchFileCallsOutOfTheWorkingFolder(t *testing.T) {
	work, npm := t.TempDir(), t.TempDir()
	tools := filepath.Join(t.TempDir(), "loadline;tools")
	plant(t, work, "loadline-helper.cmd")
	plant(t, filepath.Join(work, "loadline-bin"), "loadline-helper.cmd")
	writeBatch(t, npm, "claude.cmd", "call loadline-helper")
	writeBatch(t, tools, "loadline-helper.cmd", "echo from PATH")
	t.Chdir(work)
	// Quotes keep the semicolon in the folder's name from ending the entry.
	quoted := `"` + tools + `"`
	for entries, value := range map[string]string{
		"absolute entries":                      pathOf(npm, quoted),
		"an empty entry first":                  pathOf("", npm, quoted),
		"a relative entry first, after a blank": pathOf(" loadline-bin", npm, quoted),
		"a relative entry between":              pathOf(npm, "loadline-bin", quoted),
		"a relative entry in quotes between":    pathOf(npm, `"loadline-bin"`, quoted),
		"the working folder between":            pathOf(npm, ".", quoted),
		"a relative entry with a drive between": pathOf(npm, filepath.VolumeName(work)+"loadline-bin", quoted),
	} {
		for name, path := range waysToName(npm) {
			t.Run(entries+", "+name, func(t *testing.T) {
				t.Setenv("PATH", value)
				lookup{}.set(t)

				out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

				if got := strings.TrimSpace(string(out)); got != "from PATH" || err != nil {
					t.Errorf("claude.cmd's helper printed %q, %v; want %q", got, err, "from PATH")
				}
			})
		}
	}
}

// cmd.exe passes over the current folder whichever it is, so a batch file that
// goes to its own has to say that it means a program there.
func TestExec_RunLetsABatchFileCallAProgramOfItsOwnFolder(t *testing.T) {
	dir := t.TempDir()
	writeBatch(t, dir, "claude.cmd", "cd /d \"%~dp0\"\r\ncall .\\loadline-helper")
	writeBatch(t, dir, "loadline-helper.cmd", "echo from its own folder")
	t.Chdir(t.TempDir())
	lookup{}.set(t)

	out, err := Exec{Path: filepath.Join(dir, "claude.cmd"), DefaultDir: defaultDir}.Run(context.Background(), account, "agents")

	if got, want := strings.TrimSpace(string(out)), "from its own folder"; got != want || err != nil {
		t.Errorf("claude.cmd's helper printed %q, %v; want %q", got, err, want)
	}
}

// A program gets PATH as it is: no cmd.exe looks anything up for it.
func TestExec_RunHandsAProgramPATHAsItIs(t *testing.T) {
	t.Setenv(helperStdoutEnv, "PATH")
	e := helperExec(t, "printenv")
	path := pathOf("loadline-bin", "", t.TempDir())
	t.Setenv("PATH", path)

	out, err := e.Run(context.Background(), account, "agents")

	if string(out) != path || err != nil {
		t.Errorf("claude got PATH %q, %v; want %q", out, err, path)
	}
}

// Windows spells the name Path, and a program can start Loadline with another
// spelling. A name that only holds it is another variable's.
func TestBatchEnv(t *testing.T) {
	path := pathOf("loadline-bin", `C:\loadline-a`, "", `"C:\loadline;b"`, `C:\loadline-c`)
	env := []string{"Path=" + path, "PATHEXT=.CMD;x", "MY_PATH=" + path, `=C:=C:\work`, "EMPTY="}

	got := batchEnv(env)

	want := []string{
		"Path=" + pathOf(`C:\loadline-a`, `"C:\loadline;b"`, `C:\loadline-c`), "PATHEXT=.CMD;x", "MY_PATH=" + path, `=C:=C:\work`, "EMPTY=",
		"NoDefaultCurrentDirectoryInExePath=1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("batchEnv(%q) =\n%q, want\n%q", env, got, want)
	}
	if env[0] != "Path="+path {
		t.Errorf("batchEnv changed what it was given to %q", env)
	}
}

// Loadline polls every few seconds, and each time a window would flash.
func TestNewCommand_HasNoWindow(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{exe, writeShim(t, t.TempDir())} {
		cmd, err := newCommand(context.Background(), path, []string{"agents"}, os.Environ())
		if err != nil {
			t.Fatal(err)
		}
		if attr := cmd.SysProcAttr; !attr.HideWindow || attr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
			t.Errorf("%s starts with HideWindow %v and the flags %#x, want no window", filepath.Base(path), attr.HideWindow, attr.CreationFlags)
		}
	}
}

// What bounds a claude that is a program bounds one that cmd.exe runs.
func TestExec_RunBoundsABatchFileAsAnyClaude(t *testing.T) {
	batch := func(t *testing.T, mode string) Exec {
		t.Helper()
		return Exec{Path: writeHelperShim(t, t.TempDir(), mode), DefaultDir: defaultDir, Timeout: helperPatience}
	}

	t.Run("the exit code and both outputs", func(t *testing.T) {
		t.Setenv(helperStdoutEnv, `{"loggedIn":false}`)
		t.Setenv(helperStderrEnv, "not logged in\n")
		t.Setenv(helperExitEnv, "1")

		out, err := batch(t, "print").Run(context.Background(), account, "auth", "status", "--json")

		var exit exitCoder
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("err = %v, want an error carrying exit code 1", err)
		}
		const want = "claude auth status --json: exit status 1: not logged in"
		if string(out) != `{"loggedIn":false}` || err.Error() != want {
			t.Errorf("Run = %q, %q; want what claude printed and %q", out, err, want)
		}
	})

	t.Run("the time limit", func(t *testing.T) {
		e := batch(t, "hang")
		e.Timeout = 300 * time.Millisecond

		if out, err := e.Run(context.Background(), account, "agents"); out != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Run = %q, %v; want no output and context.DeadlineExceeded", out, err)
		}
	})

	t.Run("the cap on the output", func(t *testing.T) {
		t.Setenv(helperBytesEnv, "4194305") // one more than four MiB
		t.Setenv(helperExitEnv, "hang")

		out, err := batch(t, "flood").Run(context.Background(), account, "agents")

		if out != nil || err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("Run = %d bytes, %v; want none and an error saying the output exceeds the cap", len(out), err)
		}
	})
}

// Loadline starts cmd.exe, and not the batch file. One that cmd.exe would never
// get to run is found out before that.
func TestExec_RunSaysThatABatchFileDidNotStart(t *testing.T) {
	dir := t.TempDir()
	plant(t, dir, "claude.cmd")
	for _, tt := range []struct {
		file, arg string
		want      error
	}{
		{"claude.cmd", "a&loadline-planted", batchfile.ErrUnsafe},
		{"claude.cmd", strings.Repeat("a", 8192), syscall.E2BIG},
		{"missing.cmd", "agents", fs.ErrNotExist},
	} {
		_, err := Exec{Path: filepath.Join(dir, tt.file), DefaultDir: defaultDir}.RunWithInput(context.Background(), account, oneMiB, tt.arg)

		if !errors.Is(err, ErrNotStarted) || !errors.Is(err, tt.want) {
			t.Errorf("RunWithInput of %s with %.20s = %.200v; want both ErrNotStarted and %v", tt.file, tt.arg, err, tt.want)
		}
	}
}
