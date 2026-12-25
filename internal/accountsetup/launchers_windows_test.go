package accountsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// cmdHomeName and shHomeName name a home directory with what a shell could act
// on in a path.
const (
	cmdHomeName = "hé & co %OS% ^ (x64)"
	shHomeName  = "hé & co $HOME `x` it's (x64)"
)

// systemEnv is what programs need of the environment on this system.
func systemEnv() []string {
	env := []string{"PATHEXT=.COM;.EXE;.BAT;.CMD", "OS=Windows_NT", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	for _, name := range []string{"SYSTEMROOT", "COMSPEC", "TEMP", "TMP"} {
		env = append(env, name+"="+os.Getenv(name))
	}
	return env
}

func gitPrograms() string { return filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin") }

func systemPath() []string {
	return []string{filepath.Join(os.Getenv("SYSTEMROOT"), "System32"), gitPrograms()}
}

// withoutWindow keeps cmd from opening a window where the tests run without a
// console.
func withoutWindow(cmd *exec.Cmd) *exec.Cmd {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow, cmd.SysProcAttr.CreationFlags = true, windows.CREATE_NO_WINDOW
	return cmd
}

// shell runs the script at path in the bash of Git for Windows. The one on PATH
// can be the one that starts Linux.
func shell(t *testing.T, path string) *exec.Cmd {
	t.Helper()
	bash := filepath.Join(gitPrograms(), "bash.exe")
	if _, err := os.Stat(bash); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("there is no Git Bash in CI: %v", err)
		}
		t.Skipf("there is no Git Bash: %v", err)
	}
	return withoutWindow(exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", path)) //nolint:gosec // G204: a shell of this computer, with a script of the test's own
}

// prompt runs line as cmd.exe does when somebody types it.
func prompt(t *testing.T, line string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "cmd.exe")) //nolint:gosec // G204: the system's own cmd.exe
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /v:off /s /c "` + line + `"`}
	return withoutWindow(cmd)
}

// directCall is the line that calls claude as the launcher claude-b does.
const directCall = `set "CLAUDE_CONFIG_DIR=%` + directDir + `%"&& "%` + directClaude + `%" --settings "%` + directSettings + `%" `

func TestLaunchers_CmdPassesOnWhatADirectCallDoes(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), cmdHomeName), "b")
	workDir := filepath.Join(t.TempDir(), "w & é (x)")
	folderAt(t, workDir)
	for _, tt := range []struct {
		name, line string
		args       []string
		code       uint32
	}{
		{"nothing", ``, nil, 0},
		{"a prompt", `-p "fix it"`, []string{"-p", "fix it"}, 7},
		{"in quotes, what cmd.exe acts on", `"a & b | c" "<x>" "^" "50%"`, []string{"a & b | c", "<x>", "^", "50%"}, 1},
		{"nothing in quotes, and letters beyond ASCII", `"" é "é ü"`, []string{"", "é", "é ü"}, 0xffffffff},
		{"what a program could split or change", `"say \"hi\"" C:\x\ /x a=b,c;d !OS! (a)`, []string{`say "hi"`, `C:\x\`, "/x", "a=b,c;d", "!OS!", "(a)"}, 0xc0000005},
		{"settings of the user's own", `--settings other.json`, []string{"--settings", "other.json"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			launched := run(t, l, prompt(t, "claude-b "+tt.line), workDir, tt.code)
			direct := run(t, l, prompt(t, directCall+tt.line), workDir, tt.code)

			wantAsDirect(t, launched, direct)
			wantOnAccount(t, l, launched, tt.args, tt.code)
		})
	}
}

// cutOff is a program of the test's own that part of an argument names.
const cutOff = "loadline-cut-off"

// cmd.exe reads the arguments of a batch file once more where the file passes
// them on with %*. So an argument that is safe on the line that somebody types
// can still end there, and the rest of it runs as a command. No batch file can
// prevent that. These are the limits as they are.
func TestLaunchers_CmdReadsArgumentsOnceMore(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), "home"), "work")
	fileAt(t, filepath.Join(l.Bin, cutOff+".cmd"), `@echo ran> "%`+cutOffVar+`%"`+"\n")
	claude, launcher := filepath.Join(l.Bin, "claude.exe"), filepath.Join(l.Bin, "claude-work.cmd")
	program := func(path string, args ...string) *exec.Cmd {
		return withoutWindow(exec.CommandContext(t.Context(), path, args...)) //nolint:gosec // G204: files of the test's own
	}
	for _, tt := range []struct {
		name string
		// typed is what stands after the command at a prompt. Without it,
		// another program starts the launcher with the arguments in direct.
		typed string
		// direct are the arguments that claude gets without a launcher, and
		// launched those that it gets through it.
		direct, launched []string
		cutOff           bool
	}{
		{"typed, an & after a caret", `a^&` + cutOff, []string{"a&" + cutOff}, []string{"a"}, true},
		{"typed, a | after a caret", `a^|` + cutOff, []string{"a|" + cutOff}, []string{"a"}, true},
		{"typed, two carets", `a^^b`, []string{"a^b"}, []string{"ab"}, false},
		{"typed, an & after a quote in the text", `"\" ^& ` + cutOff + ` x"`, []string{`" & ` + cutOff + " x"}, []string{`" `}, true},
		{"from a program, an &", "", []string{"a&" + cutOff}, []string{"a"}, true},
		{"from a program, an & after a quote in the text", "", []string{`say "a & ` + cutOff + ` x"`}, []string{`say "a`}, true},
		{"from a program, a variable", "", []string{"%OS%"}, []string{"Windows_NT"}, false},
		{"from a program, a caret", "", []string{"a^b"}, []string{"ab"}, false},
		{"from a program, a second line", "", []string{"two\nlines"}, []string{"two"}, false},
		{"from a program, an & in quotes", "", []string{"a & " + cutOff}, []string{"a & " + cutOff}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			through, without := program(launcher, tt.direct...), program(claude, tt.direct...)
			lead := []string(nil)
			if tt.typed != "" {
				through, without = prompt(t, "claude-work "+tt.typed), prompt(t, directCall+tt.typed)
				lead = []string{"--settings", filepath.Join(l.Main, settingsName)}
			}
			if direct := run(t, l, without, l.Home, 0); !slices.Equal(direct.Args, append(lead, tt.direct...)) || direct.cutOff {
				t.Errorf("without the launcher claude got %q, and the rest ran: %v; want %q and false", direct.Args, direct.cutOff, tt.direct)
			}
			launched := run(t, l, through, l.Home, 0)
			if want := append([]string{"--settings", filepath.Join(l.Main, settingsName)}, tt.launched...); !slices.Equal(launched.Args, want) || launched.cutOff != tt.cutOff {
				t.Errorf("through the launcher claude got %q, and the rest ran: %v; want %q and %v", launched.Args, launched.cutOff, want, tt.cutOff)
			}
		})
	}
}

// powershell runs line in PowerShell 7.
func powershell(t *testing.T, line string) *exec.Cmd {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh.exe")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("there is no PowerShell 7 in CI: %v", err)
		}
		t.Skipf("there is no PowerShell 7: %v", err)
	}
	return withoutWindow(exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-Command", line+"; exit $LASTEXITCODE")) //nolint:gosec // G204: PowerShell is from PATH, with a line of the test's own
}

// In quotes, the name of a batch file on PATH does not tell the file where it
// is: its %~dp0 is the working folder. The same goes for the $0 of a script that
// bash is given by its name.
func TestLaunchers_StartNoClaudeOfTheWorkingFolder(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), "home"), "b")
	inBash := func(line string) func(*testing.T) *exec.Cmd {
		return func(t *testing.T) *exec.Cmd {
			t.Helper()
			path := filepath.Join(t.TempDir(), "session")
			fileAt(t, path, line+"\n")
			return shell(t, path)
		}
	}
	for name, start := range map[string]func(*testing.T) *exec.Cmd{
		"cmd":            func(t *testing.T) *exec.Cmd { t.Helper(); return prompt(t, `claude-b x`) },
		"cmd, in quotes": func(t *testing.T) *exec.Cmd { t.Helper(); return prompt(t, `"claude-b" x`) },
		"PowerShell":     func(t *testing.T) *exec.Cmd { t.Helper(); return powershell(t, `claude-b x`) },
		"Git Bash":       inBash(`claude-b x`),
		// BASH is the path of the bash that runs the line.
		"Git Bash, bash claude-b": inBash(`"$BASH" claude-b x`),
	} {
		t.Run(name, func(t *testing.T) {
			wantInstalled(t, l, run(t, l, start(t), withPlantedClaude(t), 7))
		})
	}
}

// What cmd.exe makes of a comment decides which ones do not count. The line
// after the comment sets a variable, and so do some comments.
func TestSameLauncher_LeavesOutOnlyWhatCmdIgnores(t *testing.T) {
	const batch = "@echo off\nset NEXT=\nset WITHIN=\nCOMMENT\nset NEXT=ran\necho next %NEXT%, within %WITHIN%.\n"
	without := strings.Replace(batch, "COMMENT\n", "", 1)
	const ignored = "next ran, within .\r\n"
	for _, tt := range []struct {
		comment string
		// said is what the file prints, or "" where cmd.exe loses its way in the
		// file. Then only that it does counts.
		said string
		same bool
	}{
		{"rem x", ignored, true},
		{"REM", ignored, true},
		{" \tRem\tx", ignored, true},
		{"rem x\r", ignored, true},
		{":: x", ignored, true},

		{"rem ^", "next , within .\r\n", false},
		{"rem x^", "next , within .\r\n", false},
		{"rem x^\r", "next , within .\r\n", false},
		{":: x ^", "next , within .\r\n", false},
		{"::^", "next , within .\r\n", false},
		// Only a caret right behind the first word after rem takes the next
		// line. To tell these apart is not worth a mistake.
		{"rem x ^", ignored, false},
		{"rem x y^", ignored, false},
		{":: mine >&", "next , within .\r\n", false},
		{":: mine <&", "next , within .\r\n", false},
		{"rem >&", "next , within .\r\n", false},
		// cmd.exe ignores these. But it does act on the characters elsewhere in a
		// comment, as above.
		{"rem mine >&", ignored, false},
		{"rem & set WITHIN=ran", ignored, false},
		{"rem x & set WITHIN=ran", ignored, false},
		{"rem x | set WITHIN=ran", ignored, false},
		{"::& set WITHIN=ran", ignored, false},
		{"rem. x & set WITHIN=ran", "next ran, within ran.\r\n", false},
		{"rem/ x & set WITHIN=ran", "next ran, within ran.\r\n", false},
		{"rem x\x1aset WITHIN=ran", "next ran, within ran.\r\n", false},
		{"rem 100%~x", "", false},
		{"rem x\x00set WITHIN=ran", "", false},
		{"rem /? >nul & set WITHIN=ran", "next ran, within ran.\r\n", false},
		{"rem x " + strings.Repeat("y ", 4093) + "y & echo ran", "", false},
	} {
		t.Run(strings.ReplaceAll(tt.comment[:min(len(tt.comment), 40)], "/", " slash"), func(t *testing.T) {
			content := strings.Replace(batch, "COMMENT", tt.comment, 1)
			path := filepath.Join(t.TempDir(), "comment.cmd")
			fileAt(t, path, content)
			cmd := prompt(t, `"`+path+`"`)
			cmd.Env = systemEnv()
			said, err := cmd.Output()
			switch {
			case tt.said == "" && err == nil && string(said) == ignored:
				t.Errorf("cmd.exe printed %q, as without the comment; want an error or something else", said)
			case tt.said != "" && (err != nil || string(said) != tt.said):
				t.Errorf("cmd.exe printed %q, %v; want %q", said, err, tt.said)
			}
			if got := SameLauncher(CmdLauncher, []byte(content), []byte(without)); got != tt.same {
				t.Errorf("SameLauncher = %v; want %v", got, tt.same)
			}
		})
	}
}

// One comment more can start claude on another account, or say something of its
// own. No such file is the same.
func TestSameLauncher_LeavesOutNoCommentThatChangesTheCall(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), "home"), "b")
	launcher := goldenLaunchers(t, l)[0]
	const (
		first  = "@echo off"
		set    = `set "CLAUDE_CONFIG_DIR=`
		claude = `"%USERPROFILE%\.local`
	)
	other := filepath.Join(l.Home, ".claude-other")
	for _, tt := range []struct {
		name string
		// comment gets a line of its own before the one that begins with before.
		before, comment, line string
		// folder is the account's that claude starts on, or "" for the main one.
		folder string
		// says is whether the file prints something.
		says, same bool
	}{
		{"an ordinary one", set, "rem mine", "claude-b x", l.Folder, false, true},
		{"help, and a command after it", claude, `rem /? >nul & set "CLAUDE_CONFIG_DIR="`, "claude-b x", "", false, false},
		{"the beginning of a redirection at the end", set, ":: mine >&", "claude-b x", other, false, false},
		{"an argument that ends with a caret", set, "rem %1", "claude-b x^^", other, false, false},
		{"letters of two bytes in a Japanese code page", set, "rem 設定", "chcp 932>nul&& claude-b x", other, true, false},
		{"a letter beyond ASCII in the code page of UTF-8", set, "rem compté", "chcp 65001>nul&& claude-b x", l.Folder, true, false},
		{"one before the first line", first, "rem mine", "claude-b x", l.Folder, true, false},
		{"a very long one", set, "rem x " + strings.Repeat("y ", 4093) + "y & echo ran", "claude-b x", l.Folder, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			content := strings.Replace(string(launcher.Content), "\n"+tt.before, "\n"+tt.comment+"\n"+tt.before, 1)
			if tt.before == first {
				content = tt.comment + "\n" + content
			}
			if err := os.WriteFile(launcher.Path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			got := run(t, l, prompt(t, tt.line), l.Home, 0)

			folder := ""
			for _, entry := range got.Env {
				if value, ok := strings.CutPrefix(entry, "CLAUDE_CONFIG_DIR="); ok {
					folder = value
				}
			}
			if folder != tt.folder || (got.output != "") != tt.says {
				t.Errorf("claude started on %q, and the file said %q; want %q and something: %v", folder, got.output, tt.folder, tt.says)
			}
			if same := SameLauncher(CmdLauncher, []byte(content), launcher.Content); same != tt.same {
				t.Errorf("SameLauncher = %v; want %v", same, tt.same)
			}
		})
	}
}
