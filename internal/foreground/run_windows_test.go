package foreground

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// skipOutsideCI skips the test for something this PC lacks. The runners of CI,
// which sets CI=true, have it, and there a skip would pass unseen, so there the
// test fails.
func skipOutsideCI(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") == "true" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// runClaude runs the program at path, which is or starts the stand-in for
// claude, with args and with env added to its environment. It returns the exit
// code and the stand-in's report.
func runClaude(t *testing.T, path string, args []string, env ...string) (int, fakeclaude.Report) {
	t.Helper()
	report := filepath.Join(t.TempDir(), "report")
	code, err := Run(path, args, claudeEnv(report, env...))
	if err != nil {
		t.Fatalf("Run(%q, %q): %v", path, args, err)
	}
	return code, fakeclaude.ReadReport(t, report)
}

// writeShim makes a batch file at path, and the folder it is in, that hands
// its arguments on to the program at claude, as npm's claude.cmd does.
func writeShim(t *testing.T, path, claude string) {
	t.Helper()
	writeBatch(t, path, `@"`+claude+`" %*`)
}

func writeBatch(t *testing.T, path, line string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(line+"\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// exitCodes are the exit codes Windows programs end with: 0xC000013A is that of
// one that Ctrl+C ended.
var exitCodes = []int{0, 1, 7, 255, 256, 0xC000013A}

func TestRun_PassesTheExitCode(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	shim := filepath.Join(t.TempDir(), "claude.cmd")
	writeShim(t, shim, claude)
	for _, path := range []string{claude, shim} {
		for _, want := range exitCodes {
			t.Run(fmt.Sprintf("%#x from %s", want, filepath.Base(path)), func(t *testing.T) {
				if got, _ := runClaude(t, path, nil, fmt.Sprintf("%s=%d", fakeclaude.ExitVar, want)); got != want {
					t.Errorf("Run gave exit code %#x, want %#x", got, want)
				}
			})
		}
	}
}

// No cmd.exe reads the arguments of an executable, so it takes any.
func TestRun_ArgumentsArriveVerbatim(t *testing.T) {
	args := []string{
		"-p", "fix the bug", "", " ", `a"&loadline-planted`, `"`, `a\"b`, `\`, `\\`, `C:\x\`, `C:\a b\`, "%PATH%", "!PATH!", "^", "a|b>c<d",
		"a\r\nb", "\t", "*", "'a'", "é", "\U0001f600", loneSurrogate, "a\u00a0b", "/?", "--",
	}

	_, got := runClaude(t, fakeclaude.Install(t, t.TempDir()), args)

	if !slices.Equal(got.Args, args) {
		t.Errorf("the program got the arguments\n%q, want\n%q", got.Args, args)
	}
}

// The environment is the whole of what the program gets, as on Unix. Windows
// programs cannot start without SYSTEMROOT, which os/exec adds.
func TestRun_TheEnvironmentIsTheOneGiven(t *testing.T) {
	t.Setenv("LOADLINE_ACCOUNT", "B")
	t.Setenv("CLAUDE_CONFIG_DIR", `D:\work\.claude`)
	report := filepath.Join(t.TempDir(), "report")

	_, err := Run(fakeclaude.Install(t, t.TempDir()), nil, []string{fakeclaude.ReportVar + "=" + report, `CLAUDE_CONFIG_DIR=D:\work\.claude-b`})
	if err != nil {
		t.Fatal(err)
	}

	got := fakeclaude.ReadReport(t, report)
	if got.ConfigDir != `D:\work\.claude-b` || got.OverrideSet {
		t.Errorf("the program got CLAUDE_CONFIG_DIR=%q, and LOADLINE_ACCOUNT %v; want only what Run was given", got.ConfigDir, got.OverrideSet)
	}
}

// With no environment given the program gets none, not this process's own.
func TestRun_NoEnvironmentIsAnEmptyOne(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	t.Setenv(fakeclaude.ReportVar, report)

	// Without the variable the copy is the sealed stand-in, which fails.
	code, err := Run(fakeclaude.Install(t, t.TempDir()), nil, nil)

	if err != nil || code != 1 {
		t.Errorf("Run gave exit code %d and %v, want the failure of the sealed stand-in for claude", code, err)
	}
	if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the program got this process's environment: %v", err)
	}
}

// loneSurrogate is half a character, which an argument on Windows can hold, as
// Go spells it.
const loneSurrogate = "a\xed\xa0\x80b"

// promptArgs are arguments that a batch file must get as they are: a prompt
// holds blanks, and any of the others.
var promptArgs = []string{
	"fix the bug", "(urgent)", "a,b;c=d", "é", `C:\x\`, "", `C:\a b\`, "why?", "a\tb", "a@b", "a\u00a0b", loneSurrogate, "/?", "fix it!", "a!OS!b",
}

// cmd.exe reads the command line of a batch file again, by rules of its own.
// From a folder with any of these names, it could take the program's name to
// end early and run what the first part names, which the stand-in here is.
func TestRun_ABatchFileGetsItsArguments(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	for _, tc := range []struct{ name, folder, standIn string }{
		{name: "nothing unusual", folder: "npm", standIn: "np.cmd"},
		{name: "a blank", folder: "Jane Doe", standIn: "Jane.cmd"},
		{name: "a bracket", folder: "Tools(x64)", standIn: "Tools.cmd"},
		{name: "a comma", folder: "a,b", standIn: "a.cmd"},
		{name: "a semicolon", folder: "a;b", standIn: "a.cmd"},
		{name: "an equals sign", folder: "a=b", standIn: "a.cmd"},
		{name: "a no-break space", folder: "a\u00a0b", standIn: "a.cmd"},
		{name: "an ideographic space", folder: "a\u3000b", standIn: "a.cmd"},
		{name: "a blank and an at sign", folder: "a b@c", standIn: "a.cmd"},
		{name: "a variable between exclamation marks", folder: "a!OS!b", standIn: "a.cmd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			shim, other := filepath.Join(dir, tc.folder, "claude.cmd"), filepath.Join(dir, "other.txt")
			writeShim(t, shim, claude)
			writeBatch(t, filepath.Join(dir, tc.standIn), `@>"`+other+`" echo %*`)
			// Each alone, where it is both first and last, and all together.
			lists := [][]string{nil, promptArgs}
			for _, arg := range promptArgs {
				lists = append(lists, []string{arg})
			}
			for _, args := range lists {
				if _, got := runClaude(t, shim, args); !slices.Equal(got.Args, args) {
					t.Errorf("the program got the arguments %q, want %q", got.Args, args)
				}
			}
			if ran, err := os.ReadFile(other); err == nil {
				t.Errorf("cmd.exe ran %s, with %q", tc.standIn, ran)
			}
		})
	}
}

// A batch file may also take its arguments by number. cmd.exe splits what is
// not in quotes at a comma, a semicolon, an equals sign or a vertical tab, not
// only at a blank. And the program takes a backslash before a quote, which the
// batch file can write around an argument, for a part of the text.
func TestRun_ABatchFileGetsEachArgumentByItsNumber(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "claude.cmd")
	writeBatch(t, shim, `@"`+fakeclaude.Install(t, t.TempDir())+`" "%~1" "%~2" "%~3"`)
	for _, args := range [][]string{
		{"a,b;c=d", "fix the bug", "(urgent)"},
		{`D:\work\`, `D:\my work\`, "hello"},
		{`\`, `D:\work\harbor-api`, `D:\work\\`},
		{"a\vb", "a\fb", "hello"},
	} {
		if _, got := runClaude(t, shim, args); !slices.Equal(got.Args, args) {
			t.Errorf("the program got the arguments %q, want %q", got.Args, args)
		}
	}
}

// Windows finds a file under more names than cmd.exe does. A batch file runs
// under all of them that Windows knows it by, or is refused.
func TestRun_ABatchFileHoweverItIsNamed(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	claude := fakeclaude.Install(t, t.TempDir())
	shim := filepath.Join(t.TempDir(), "Jane Doe", "claude.cmd")
	writeShim(t, shim, claude)
	for name, path := range map[string]string{
		"without its extension":    strings.TrimSuffix(shim, ".cmd"),
		"in upper case":            strings.ToUpper(shim),
		"with a dot after it":      shim + ".",
		"with a blank after it":    shim + " ",
		`with \. after it`:         shim + `\.`,
		`with a blank and \.`:      shim + ` \.`,
		`with a folder and ..`:     shim + `\sub\..`,
		"with forward slashes":     filepath.ToSlash(shim),
		`through \\.\`:             `\\.\` + shim,
		"by its folder's . folder": filepath.Dir(shim) + `\.\claude.cmd`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := runClaude(t, path, promptArgs); !slices.Equal(got.Args, promptArgs) {
				t.Errorf("the program got the arguments %q, want %q", got.Args, promptArgs)
			}
		})
	}
	t.Run(`through \\?\, which cmd.exe cannot open`, func(t *testing.T) {
		_, err := Run(`\\?\`+shim, promptArgs, os.Environ())

		assertRefusal(t, err, BatchError{Program: `\\?\` + shim, Arg: -1, Char: '?'})
	})
}

// Windows runs a batch file with the program that COMSPEC names, and a cmd.exe
// that is looked up can be anyone's. Another program need not read a command
// line as cmd.exe does, or be one the user wants to run.
func TestRun_ABatchFileRunsInTheSystemsOwnCmd(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "claude.cmd")
	writeShim(t, shim, fakeclaude.Install(t, t.TempDir()))
	root := os.Getenv("SystemRoot")
	planted := t.TempDir()
	plantProgram(t, filepath.Join(planted, "cmd.exe"))
	plantProgram(t, filepath.Join(planted, "System32", "cmd.exe"))
	for _, tc := range []struct {
		name string
		env  map[string]string
		dir  string
	}{
		{name: "in the working folder", dir: planted},
		{name: "first on PATH", env: map[string]string{"PATH": planted + ";" + os.Getenv("PATH")}},
		{name: "named by COMSPEC", env: map[string]string{"COMSPEC": filepath.Join(planted, "cmd.exe")}},
		{name: "under a false SystemRoot", env: map[string]string{"SystemRoot": planted, "windir": planted}},
	} {
		t.Run("another "+tc.name, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			if tc.dir != "" {
				t.Chdir(tc.dir)
			}

			_, got := runClaude(t, shim, promptArgs, "SystemRoot="+root, "windir="+root)

			if !slices.Equal(got.Args, promptArgs) {
				t.Errorf("the program got the arguments %q, want %q", got.Args, promptArgs)
			}
		})
	}
}

// plantProgram puts a program at path that prints a line and starts nothing. A
// copy of the test binary would not do: under a name other than claude's it
// runs all the tests, and so itself, again and again.
func plantProgram(t *testing.T, path string) {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(filepath.Join(system, "hostname.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, program, 0o700); err != nil { //nolint:gosec // G703: a file of the test's own
		t.Fatal(err)
	}
}

// forEachFolderWithNoDriveLetter runs test in the same folder by each kind of
// name that has no drive letter, and gives it the name Windows then has for
// it. The shares are those that Windows makes of its own drives, which a user
// at the PC can open.
func forEachFolderWithNoDriveLetter(t *testing.T, test func(t *testing.T, dir string)) {
	t.Helper()
	local := t.TempDir()
	share := `localhost\` + strings.Replace(local, ":", "$", 1)
	for _, tc := range []struct{ name, dir string }{
		{name: "on a share", dir: `\\` + share},
		{name: "on a share, with forward slashes", dir: "//" + filepath.ToSlash(share)},
		{name: `on a share, through \\?\`, dir: `\\?\UNC\` + share},
		{name: `on a drive, through \\?\`, dir: `\\?\` + local},
		{name: `on a drive, through \\.\`, dir: `\\.\` + local},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := os.Stat(tc.dir); err != nil && strings.Contains(tc.dir, "localhost") {
				skipOutsideCI(t, "cannot open this PC's own share: %v", err)
			}
			t.Chdir(tc.dir)
			test(t, filepath.FromSlash(tc.dir))
		})
	}
}

// The working folder is what claude works on, and what its account is chosen
// by. cmd.exe would run the batch file in the Windows folder instead, so it
// must not run at all.
func TestRun_ABatchFileIsRefusedInAFolderCmdCannotWorkIn(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "claude.cmd")
	writeShim(t, shim, fakeclaude.Install(t, t.TempDir()))
	forEachFolderWithNoDriveLetter(t, func(t *testing.T, dir string) {
		t.Helper()
		report := filepath.Join(t.TempDir(), "report")

		code, err := Run(shim, promptArgs, claudeEnv(report))

		if refused, ok := errors.AsType[*WorkDirError](err); !ok || refused.Dir != dir {
			t.Errorf("Run gave exit code %d and %v, want a WorkDirError for %s", code, err, dir)
		}
		if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("claude ran in %s", fakeclaude.ReadReport(t, report).WorkDir)
		}
	})
}

// No cmd.exe is between Loadline and an executable.
func TestRun_AnExecutableRunsInAnyFolder(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	forEachFolderWithNoDriveLetter(t, func(t *testing.T, dir string) {
		t.Helper()
		if _, got := runClaude(t, claude, nil); got.WorkDir != dir {
			t.Errorf("the program ran in %s, want %s", got.WorkDir, dir)
		}
	})
}

// A missing claude is what is wrong wherever it was to run.
func TestRun_AMissingBatchFileIsNamedBeforeTheFolderIs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "claude.cmd")
	t.Chdir(`\\?\` + t.TempDir())

	if code, err := Run(missing, nil, os.Environ()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Run gave exit code %d and %v, want an error that wraps fs.ErrNotExist", code, err)
	}
}

// A share that is mapped to a drive letter is a folder like any other. No test
// maps one, which would change the PC it runs on.
func TestCmdWorksIn(t *testing.T) {
	for dir, want := range map[string]bool{
		`C:\`:                              true,
		`C:\work\harbor-api`:               true,
		`Z:\harbor-api`:                    true,
		`\\srv\acme`:                       false,
		`\\srv\acme\harbor-api`:            false,
		`\\wsl.localhost\example\srv\acme`: false,
		`\\?\UNC\srv\acme\harbor-api`:      false,
		`\\.\UNC\srv\acme\harbor-api`:      false,
		`\\?\C:\work\harbor-api`:           false,
		`\\.\C:\work\harbor-api`:           false,
		`\\?\Volume{0-example}\harbor-api`: false,
	} {
		t.Run(dir, func(t *testing.T) {
			if got := cmdWorksIn(dir); got != want {
				t.Errorf("cmdWorksIn(%s) = %v, want %v", dir, got, want)
			}
		})
	}
}

// cmd.exe first runs whatever commands the registry's AutoRun value holds,
// which could print, or change the folder, unless it is told not to.
func TestRun_ABatchFileRunsWithoutTheRegistrysAutoRun(t *testing.T) {
	dir := t.TempDir()
	shim, line := filepath.Join(dir, "claude.cmd"), filepath.Join(dir, "line.txt")
	writeBatch(t, shim, `@>"`+line+`" echo %cmdcmdline%`)

	if code, err := Run(shim, nil, os.Environ()); err != nil || code != 0 {
		t.Fatalf("Run gave exit code %d and %v", code, err)
	}

	got, err := os.ReadFile(line)
	if err != nil {
		t.Fatal(err)
	}
	if before, _, found := strings.Cut(string(got), "/c "); !found || !strings.Contains(before, " /d ") {
		t.Errorf("cmd.exe ran with %q, want /d before /c", got)
	}
}

// cmd.exe takes a line of up to 8191 UTF-16 units. For a longer one it would
// print an error of its own and give exit code 1, which would pass for
// claude's.
func TestRun_ABatchFilesLineIsNoLongerThanCmdTakes(t *testing.T) {
	const longest = 8191
	dir := t.TempDir()
	shim := filepath.Join(dir, "a longer folder than the stand-in's", "claude.cmd")
	writeShim(t, shim, fakeclaude.Install(t, dir))
	// The emoji counts twice, as it does in UTF-16.
	around := len(`cmd.exe /d /v:off /s /c ""` + shim + `" "` + `""`)
	args := []string{strings.Repeat("a", longest-around-2) + "\U0001f600"}

	code, got := runClaude(t, shim, args)

	if code != 0 || !slices.Equal(got.Args, args) {
		t.Errorf("with the longest line, Run gave exit code %d and %d arguments, want them as given", code, len(got.Args))
	}
	args[0] += "a"
	if code, err := Run(shim, args, os.Environ()); !errors.Is(err, syscall.E2BIG) {
		t.Errorf("with a line one longer, Run gave exit code %d and %v, want an error that wraps %v", code, err, syscall.E2BIG)
	}
}

// A program that is missing is an error, even beside a batch file with its
// whole name and an extension more, which nobody named.
func TestRun_MissingProgramIsNotExist(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	for _, tc := range []struct{ name, beside string }{
		{name: "claude.exe"},
		{name: "claude.cmd"},
		{name: "claude"},
		{name: "claude.exe", beside: "claude.exe.cmd"},
		{name: "claude.cmd", beside: "claude.cmd.bat"},
		{name: "claude.cmd", beside: "claude.cmd.cmd"},
		{name: `gone\claude.exe`},
		{name: `gone\claude.cmd`},
	} {
		t.Run(tc.name+" beside "+tc.beside, func(t *testing.T) {
			dir := t.TempDir()
			ran := filepath.Join(dir, "ran.txt")
			if tc.beside != "" {
				writeBatch(t, filepath.Join(dir, tc.beside), `@>"`+ran+`" echo %*`)
			}

			code, err := Run(filepath.Join(dir, tc.name), promptArgs, os.Environ())

			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Run gave exit code %d and %v, want an error that wraps fs.ErrNotExist", code, err)
			}
			if args, err := os.ReadFile(ran); err == nil {
				t.Errorf("%s ran, with %q", tc.beside, args)
			}
		})
	}
}

// A program is started by a name that has one of the extensions in PATHEXT, or
// that gets one. This one would run if it were given to Windows.
func TestRun_AProgramWithoutAnExtensionIsNotExist(t *testing.T) {
	contents, err := os.ReadFile(testBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "harbor")
	if err := os.WriteFile(path, contents, 0o700); err != nil { //nolint:gosec // G703: a file of the test's own
		t.Fatal(err)
	}

	code, err := Run(path, nil, partOf(asEnder))

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Run gave exit code %d and %v, want an error that wraps fs.ErrNotExist", code, err)
	}
}

// Behind \\?\ Windows takes a path letter for letter. Read as any other, these
// name the program beside the file, or in the folder, that they do name.
func TestRun_APathThatWindowsTakesAsItIs(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	claude := `\\?\` + fakeclaude.Install(t, t.TempDir())
	if err := os.WriteFile(claude+".", []byte("no program"), 0o700); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"as it is": claude, "without its extension": strings.TrimSuffix(claude, ".exe")} {
		t.Run(name, func(t *testing.T) {
			if code, _ := runClaude(t, path, nil, fmt.Sprintf("%s=%d", fakeclaude.ExitVar, programExit)); code != programExit {
				t.Errorf("Run gave exit code %d, want %d", code, programExit)
			}
		})
	}
	for name, tc := range map[string]struct {
		path string
		want error
	}{
		"a file with a dot after its name": {path: claude + ".", want: windows.ERROR_BAD_EXE_FORMAT},
		"a folder that is called .":        {path: filepath.Dir(claude) + `\.\` + filepath.Base(claude), want: fs.ErrNotExist},
	} {
		t.Run(name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report")

			code, err := Run(tc.path, nil, claudeEnv(report))

			if !errors.Is(err, tc.want) {
				t.Errorf("Run gave exit code %d and %v, want an error that wraps %v", code, err, tc.want)
			}
			if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("claude ran: %v", err)
			}
		})
	}
}

func TestRun_AFolderIsPermission(t *testing.T) {
	for _, name := range []string{"claude.exe", "claude.cmd"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}

			code, err := Run(path, nil, os.Environ())

			if !errors.Is(err, fs.ErrPermission) {
				t.Errorf("Run gave exit code %d and %v, want an error that wraps fs.ErrPermission", code, err)
			}
		})
	}
}

// A file that is there but no program is neither missing nor forbidden.
func TestRun_AFileThatIsNoProgramIsAnotherError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.exe")
	if err := os.WriteFile(path, []byte("no program"), 0o700); err != nil {
		t.Fatal(err)
	}

	code, err := Run(path, nil, os.Environ())

	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		t.Errorf("Run gave exit code %d and %v, want an error that wraps neither fs.ErrNotExist nor fs.ErrPermission", code, err)
	}
}
