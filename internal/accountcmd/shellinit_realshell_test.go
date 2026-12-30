package accountcmd_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// requiredShellsVar lists, with commas, the shells that must be here.
const requiredShellsVar = "LOADLINE_REQUIRE_SHELLS"

const (
	// strict has a shell stop at whatever may be a mistake.
	strict = "set -euo pipefail"
	// piped is text that claude gets on its standard input, from the file of
	// that name in the working folder.
	piped      = "fix é\nand 'this'"
	printPiped = `printf '%s' "$(<piped)"`
)

// realShell is a shell that the function claude is tried in. None of them
// reads a profile.
type realShell struct {
	name string
	// flags come before the script's path.
	flags []string
}

// profileLine is what the user adds to the profile.
func (s realShell) profileLine() string {
	return `eval "$(loadline shell-init ` + s.name + `)"`
}

// alias returns the lines that make claude an alias of value.
func (s realShell) alias(value string) []string {
	lines := []string{"alias claude='" + value + "'"}
	if s.name == "bash" {
		// As it is in a shell that someone types in.
		lines = append([]string{"shopt -s expand_aliases"}, lines...)
	}
	return lines
}

// inEachShell runs test in each shell that is here, on a computer of its own.
func inEachShell(t *testing.T, test func(s *shellFixture)) {
	t.Helper()
	for _, shell := range []realShell{
		{name: "bash", flags: []string{"--noprofile", "--norc"}},
		{name: "zsh", flags: []string{"-f"}},
	} {
		t.Run(shell.name, func(t *testing.T) {
			exe, err := findShell(shell.name)
			if err != nil {
				missingShell(t, shell, err)
			}
			f := newStartFixture(t)
			f.sealShells()
			// The path holds what a shell could act on.
			bin := f.folder("it's $(x) é‘")
			s := &shellFixture{startFixture: f, realShell: shell, exe: exe, loadline: loadlineIn(t, bin)}
			f.env["PATH"] += string(os.PathListSeparator) + bin
			f.write(filepath.Join(f.none, "piped"), piped)
			f.write(filepath.Join(f.work, "piped"), piped)
			test(s)
		})
	}
}

// missingShell ends the test in a shell that is not here.
func missingShell(t *testing.T, shell realShell, err error) {
	t.Helper()
	if slices.Contains(strings.Split(os.Getenv(requiredShellsVar), ","), shell.name) {
		t.Fatalf("%s requires %s: %v", requiredShellsVar, shell.name, err)
	}
	if shell.name == "zsh" {
		skiptest.OnlyOn(t, "darwin", "no other system comes with zsh")
	}
	skiptest.OutsideCI(t, "there is no %s: %v", shell.name, err)
}

// sealShells gives the shells folders of the fixture's own for all that they
// keep.
func (f *startFixture) sealShells() {
	f.t.Helper()
	f.env["XDG_CONFIG_HOME"] = f.folder("home", ".config")
	f.env["APPDATA"], f.env["LOCALAPPDATA"] = f.folder("home", "AppData", "Roaming"), f.folder("home", "AppData", "Local")
}

// loadlineIn puts the test binary in the folder dir under loadline's name, and
// returns its path.
func loadlineIn(t *testing.T, dir string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "loadline"+filepath.Ext(claudeStandIn(t)))
	if os.Link(exe, path) == nil {
		return path
	}
	// The temporary folder can be on another drive.
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, binary, 0o700); err != nil { //nolint:gosec // G703: a file of the test's own
		t.Fatal(err)
	}
	return path
}

// shellFixture is a startFixture with a shell on it, and a loadline on PATH
// behind the stand-in for claude.
type shellFixture struct {
	*startFixture
	realShell
	exe, loadline string
}

// session runs lines as a script in the folder dir. One of them runs claude,
// once.
func (s *shellFixture) session(dir string, lines ...string) started {
	s.t.Helper()
	script := filepath.Join(s.t.TempDir(), "session")
	s.write(script, strings.Join(lines, "\n")+"\n")
	cmd := exec.CommandContext(s.t.Context(), s.exe, append(slices.Clone(s.flags), script)...) //nolint:gosec // G204: a shell of this computer
	withoutWindow(cmd)
	return s.run(cmd, asLoadline, dir)
}

// reportTo is a line that has the next claude write its report to path.
func reportTo(path string) string {
	return fmt.Sprintf("export %s='%s'", fakeclaude.ReportVar, path)
}

// Each line is run without Loadline and through it, and claude is given the
// same.
func TestShellInit_WrapperIsTransparentOutsideMappedFolders(t *testing.T) {
	rows := []struct {
		line  string
		args  []string
		stdin string
	}{
		{line: "claude"},
		{line: "claude -p 'a b'", args: []string{"-p", "a b"}},
		{line: `claude 'a"b' 'c\' d`, args: []string{`a"b`, `c\`, "d"}},
		{line: "claude '' x ''", args: []string{"", "x", ""}},
		{line: "claude a -- -x", args: []string{"a", "--", "-x"}},
		{line: "claude --help", args: []string{"--help"}},
		{line: "claude é", args: []string{"é"}},
		{line: "claude '*' '~'", args: []string{"*", "~"}},
		{line: "claude 'Bash(git *)' '$HOME' '%PATH%'", args: []string{"Bash(git *)", "$HOME", "%PATH%"}},
		{line: "claude --setting-sources user,project -d --model=opus", args: []string{"--setting-sources", "user,project", "-d", "--model=opus"}},
		{line: printPiped + " | claude -p", args: []string{"-p"}, stdin: piped},
		{line: "claude -p <piped", args: []string{"-p"}, stdin: piped},
	}
	inEachShell(t, func(s *shellFixture) {
		s.env[fakeclaude.ReadStdinVar] = "1"
		reports := s.t.TempDir()
		direct := func(i int) string { return filepath.Join(reports, "direct-"+strconv.Itoa(i)) }
		wrapped := func(i int) string { return filepath.Join(reports, "wrapped-"+strconv.Itoa(i)) }
		var lines []string
		for i, row := range rows {
			lines = append(lines, reportTo(direct(i)), row.line)
		}
		lines = append(lines, s.profileLine())
		for i, row := range rows {
			lines = append(lines, reportTo(wrapped(i)), row.line)
		}

		if got := s.session(s.none, lines...); got.result != (result{}) {
			s.t.Fatalf("the shell ended with %d, printed %q and said\n%s", got.code, got.stdout, got.stderr)
		}

		for i, row := range rows {
			want := fakeclaude.ReadReport(s.t, direct(i))
			if !slices.Equal(want.Args, row.args) || want.Stdin != row.stdin {
				s.t.Errorf("%s: without Loadline claude was given %q and read %q, want %q and %q", row.line, want.Args, want.Stdin, row.args, row.stdin)
			}
			got := fakeclaude.ReadReport(s.t, wrapped(i))
			// That claude is another process, which start counted.
			want.PID, want.Starts = got.PID, "1"
			if !reflect.DeepEqual(got, want) {
				s.t.Errorf("%s: claude was given\n%+v, want\n%+v", row.line, got, want)
			}
		}
	})
}

// What claude prints can be any bytes, and goes into files and other programs.
func TestShellInit_OutputPassesThroughAsItIs(t *testing.T) {
	const printed = "é\n\na\r\n\x00\tno line end"
	inEachShell(t, func(s *shellFixture) {
		output := filepath.Join(s.t.TempDir(), "output")
		s.write(output, printed)
		s.env[fakeclaude.StdoutFileVar] = output
		for _, tc := range []struct{ name, first, starts string }{
			{name: "without Loadline"},
			{name: "through Loadline", first: s.profileLine(), starts: "1"},
		} {
			dir := s.t.TempDir()
			file, pipe := filepath.Join(dir, "file"), filepath.Join(dir, "pipe")
			got := s.session(s.none, tc.first,
				reportTo(file+".report"), "claude > '"+file+"'",
				reportTo(pipe+".report"), "claude | /bin/cat > '"+pipe+"'")
			if got.result != (result{}) {
				s.t.Fatalf("%s: the shell ended with %d, printed %q and said %q", tc.name, got.code, got.stdout, got.stderr)
			}

			for _, path := range []string{file, pipe} {
				if starts := fakeclaude.ReadReport(s.t, path+".report").Starts; starts != tc.starts {
					s.t.Errorf("%s: LOADLINE_STARTS is %q, want %q", tc.name, starts, tc.starts)
				}
				if text := s.read(path); text != printed {
					s.t.Errorf("%s: the %s got %q, want %q", tc.name, filepath.Base(path), text, printed)
				}
			}
		}
	})
}

func TestShellInit_WrapperRunsTheAssignedAccount(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		got := s.session(s.work, s.profileLine(), "claude -p 'fix it'")

		checkRan(s.t, got, s.on(".claude-work", s.work, "-p", "fix it"), "loadline: account Work (Client work)\n")
	})
}

func TestShellInit_PipedInputReachesClaude(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		s.env[fakeclaude.ReadStdinVar] = "1"
		want := s.on(".claude-work", s.work, "-p")
		want.Stdin = piped

		checkRan(s.t, s.session(s.work, s.profileLine(), printPiped+" | claude -p"), want, "loadline: account Work (Client work)\n")
	})
}

// Each of these has the shell look claude up again, and find the function.
func TestShellInit_AnAliasThatLeadsToTheFunctionGetsNoNotice(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		aliases := map[string][]string{
			"claude":              {"y"},
			`\claude --x`:         {"--x", "y"},
			" claude --x":         {"--x", "y"},
			"claude --x":          {"--x", "y"},
			"A=1 claude":          {"y"},
			"A=1 B_2= claude --x": {"--x", "y"},
		}
		if s.name == "zsh" {
			// Words of zsh's own, which run what comes after them.
			aliases["noglob claude --x"], aliases["nocorrect claude --x"] = []string{"--x", "y"}, []string{"--x", "y"}
		}
		for value, args := range aliases {
			lines := append(s.alias(value), strict, s.profileLine(), "claude y")

			checkRan(s.t, s.session(s.none, lines...), plain(s.none, args...), "")
		}
	})
}

// Any other alias can go past the function, and with it past the account that
// the folder is assigned to.
func TestShellInit_SaysWhenAnAliasCanGoPastTheFunction(t *testing.T) {
	notice := func(value string) string {
		return "loadline: the alias claude='" + value + "' can go past Loadline, and claude then runs without the account of its folder; delete that alias\n"
	}
	inEachShell(t, func(s *shellFixture) {
		standIn := strings.ReplaceAll(filepath.ToSlash(claudeStandIn(s.t)), " ", `\ `)
		for _, value := range []string{standIn + " --x", "command claude --x", "A=1 command claude --x"} {
			want := plain(s.work, "--x", "y")
			want.Starts = ""
			lines := append(s.alias(value), strict, s.profileLine(), "claude y")

			checkRan(s.t, s.session(s.work, lines...), want, notice(value))
		}

		for _, value := range []string{"claude-b --x", `\claude-b`, "A=1 claude-b", "env A=1 claude", "./a=b claude", "A=1;claude-b claude"} {
			lines := append(s.alias(value), strict, s.profileLine(), "echo 'went on'")
			if got := s.session(s.work, lines...); got.result != (result{stdout: "went on\n", stderr: notice(value)}) {
				s.t.Errorf("with an alias of %s the shell ended with %d, printed %q and said %q, want it to go on after\n%s", value, got.code, got.stdout, got.stderr, notice(value))
			}
		}
	})
}

func TestShellInit_NoArgumentsUnderSetU(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		checkRan(s.t, s.session(s.none, strict, s.profileLine(), "claude"), plain(s.none), "")
	})
}

// What comes after a claude that failed can be a git push.
func TestShellInit_ExitCodePassesThrough(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		for code, want := range map[string]string{"0": "went on\n0\n", "3": "stopped\n3\n"} {
			s.env[fakeclaude.ExitVar] = code
			for name, first := range map[string]string{"without Loadline": "", "through Loadline": s.profileLine()} {
				reports := s.t.TempDir()
				lines := []string{first}
				for i, line := range []string{"claude && echo 'went on'", "claude || echo 'stopped'", `claude; echo "$?"`} {
					lines = append(lines, reportTo(filepath.Join(reports, strconv.Itoa(i))), line)
				}

				if got := s.session(s.none, lines...); got.result != (result{stdout: want}) {
					s.t.Errorf("%s, after a claude that ends with %s, the shell ended with %d, printed %q and said %q, want %q", name, code, got.code, got.stdout, got.stderr, want)
				}
			}
		}
	})
}

// It is plain claude then, on the account that the shell is set to.
func TestShellInit_FallsBackToClaudeWhenLoadlineIsGone(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		team := filepath.Join(s.home, ".claude-team")
		s.env["CLAUDE_CONFIG_DIR"], s.env[fakeclaude.ReadStdinVar] = team, "1"
		// The user removes loadline and keeps a shell in which it was there.
		script := s.run(exec.CommandContext(s.t.Context(), s.loadline, "shell-init", s.name), asLoadline, s.none) //nolint:gosec // G204: the running test binary
		s.remove(s.loadline)
		notice := "loadline: not found at " + filepath.ToSlash(s.loadline) + "; running claude without it, on the account your shell is set to\n"
		want := plain(s.work, "-p", "a b")
		want.ConfigDir, want.ConfigDirSet, want.Starts = team, true, ""

		checkRan(s.t, s.session(s.work, strict, script.stdout, "claude -p 'a b'"), want, notice)

		want.Stdin = piped
		checkRan(s.t, s.session(s.work, strict, script.stdout, printPiped+" | claude -p 'a b'"), want, notice)

		s.env[fakeclaude.ExitVar] = "3"
		if got := s.session(s.work, script.stdout, "claude && echo 'went on'"); got.claude == nil || got.code != 3 || got.stdout != "" {
			s.t.Errorf("after a claude that ended with 3 the shell ended with %d, printed %q and said %q, want 3 and nothing on stdout", got.code, got.stdout, got.stderr)
		}
	})
}

// The function calls no claude itself while loadline is there, so only a
// program of that name can lead back to it. Then start is what ends it.
func TestShellInit_AClaudeThatLeadsBackToStartIsRefused(t *testing.T) {
	inEachShell(t, func(s *shellFixture) {
		calls := filepath.Join(s.root, "calls")
		claude := s.claudeThatStarts(s.folder("wrapper"), calls)
		s.env["PATH"] = filepath.Dir(claude) + string(os.PathListSeparator) + filepath.Dir(s.loadline)

		checkRefused(s.t, s.session(s.none, s.profileLine(), "claude -p x"), 126, "loadline: "+s.leadsBack()+"\n")

		if got := strings.Count(s.read(calls), "\n"); got != 10 {
			s.t.Errorf("claude ran %d times, want 10", got)
		}
	})
}
