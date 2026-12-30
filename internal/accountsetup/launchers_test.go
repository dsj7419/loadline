package accountsetup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// launcherFile is what the file name in testdata/launchers holds.
func launcherFile(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "launchers", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// launcherLayout is the layout of the account name with claude in the folder of
// the native install, on Windows or not.
func launcherLayout(t *testing.T, name string, windows bool) Layout {
	t.Helper()
	home := t.TempDir()
	l, err := NewLayout(home, name, filepath.Join(home, ".local", "bin"), windows)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// goldenLaunchers are the launchers of the account b in l as testdata has them.
func goldenLaunchers(t *testing.T, l Layout) []Launcher {
	t.Helper()
	script := Launcher{Kind: ShLauncher, Path: filepath.Join(l.Bin, "claude-b"), Mode: 0o755}
	if !l.Windows {
		script.Content = []byte(strings.NewReplacer("work", "b", "WORK", "B").Replace(launcherFile(t, "claude-work-unix.golden")))
		return []Launcher{script}
	}
	script.Content = []byte(launcherFile(t, "claude-b.golden"))
	batch := Launcher{Kind: CmdLauncher, Path: filepath.Join(l.Bin, "claude-b.cmd"), Content: []byte(launcherFile(t, "claude-b.cmd.golden")), Mode: 0o755}
	return []Launcher{batch, script}
}

func TestLaunchers_Golden(t *testing.T) {
	b := launcherLayout(t, "b", true)
	if got, want := Launchers(b), goldenLaunchers(t, b); !reflect.DeepEqual(got, want) {
		t.Errorf("on Windows, Launchers =\n%s\nwant\n%s", texts(got), texts(want))
	}
	work := launcherLayout(t, "work", false)
	want := []Launcher{{
		Kind: ShLauncher, Path: filepath.Join(work.Bin, "claude-work"), Content: []byte(launcherFile(t, "claude-work-unix.golden")), Mode: 0o755,
	}}
	if got := Launchers(work); !reflect.DeepEqual(got, want) {
		t.Errorf("elsewhere, Launchers =\n%s\nwant\n%s", texts(got), texts(want))
	}
}

// texts are the launchers as a person reads them.
func texts(launchers []Launcher) string {
	var all strings.Builder
	for _, l := range launchers {
		all.WriteString(l.Path + ", " + l.Mode.String() + ":\n" + string(l.Content))
	}
	return all.String()
}

func TestLaunchers_NoneWithoutTheNativeInstall(t *testing.T) {
	for _, windows := range []bool{true, false} {
		l := launcherLayout(t, "b", windows)
		if len(Launchers(l)) == 0 {
			t.Errorf("on Windows: %v. There are no launchers beside a claude in %s", windows, l.Bin)
		}
		l.Bin = ""
		if got := Launchers(l); len(got) != 0 {
			t.Errorf("on Windows: %v. Launchers =\n%s\nwant none without a folder for them", windows, texts(got))
		}
	}
}

// People already have launchers with these lines, or with the older line for
// claude, and Loadline leaves those as they are. A change here makes it warn of
// every one of them.
func TestLaunchers_RunTheseLinesAlone(t *testing.T) {
	want := map[string][]string{
		"claude-b.cmd": {
			`@echo off`,
			`setlocal`,
			`set "CLAUDE_CONFIG_DIR=%USERPROFILE%\.claude-b"`,
			`"%USERPROFILE%\.local\bin\claude.exe" --settings "%USERPROFILE%\.claude\settings.json" %*`,
			`exit /b %ERRORLEVEL%`,
		},
		"claude-b": {
			`#!/bin/sh`,
			`CLAUDE_CONFIG_DIR="$USERPROFILE\\.claude-b" exec "$USERPROFILE\\.local\\bin\\claude.exe" --settings "$USERPROFILE\\.claude\\settings.json" "$@"`,
		},
	}
	launchers := Launchers(launcherLayout(t, "b", true))
	if len(launchers) != len(want) {
		t.Fatalf("there are %d launchers; want %d", len(launchers), len(want))
	}
	for _, launcher := range launchers {
		name, content := filepath.Base(launcher.Path), string(launcher.Content)
		text, endsInOneNewline := strings.CutSuffix(content, "\n")
		if !endsInOneNewline || strings.HasSuffix(text, "\n") || strings.Contains(content, "\r") {
			t.Errorf("%s is %q; want lines that end in a line feed alone, and one at the end", name, content)
		}
		// A byte order mark would be a part of the first line. A letter beyond
		// ASCII would be another one in each code page.
		if strings.ContainsFunc(content, func(char rune) bool { return char > '~' }) {
			t.Errorf("%s is %q; want ASCII alone", name, content)
		}
		var run []string
		for i, line := range strings.Split(text, "\n") {
			comment := strings.HasPrefix(line, "rem ") || i > 0 && strings.HasPrefix(line, "# ")
			if !comment {
				run = append(run, line)
				continue
			}
			if harmless := strings.ReplaceAll(line, "%USERPROFILE%", ""); strings.ContainsAny(harmless, "^%&|<>") {
				t.Errorf("%s has the comment %q; want nothing in it that a shell acts on", name, line)
			}
		}
		if !slices.Equal(run, want[name]) {
			t.Errorf("%s runs\n%s\nwant\n%s", name, strings.Join(run, "\n"), strings.Join(want[name], "\n"))
		}
	}
}

// The name stands in both files without anything around it that would keep a
// shell from acting on it, so it must hold nothing to act on.
func TestLaunchers_NoNameCanEndALineAStringOrACommand(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	for char := rune(0); char <= 0x2fff; char++ {
		if 'a' <= char && char <= 'z' || '0' <= char && char <= '9' {
			continue
		}
		for _, name := range []string{string(char) + "b", "b" + string(char), "b" + string(char) + "b", "b\xff" + string(char)} {
			if _, err := NewLayout(home, name, bin, true); !errors.Is(err, ErrBadName) {
				t.Errorf("NewLayout of %q = %v; want ErrBadName", name, err)
			}
		}
	}
	for _, name := range []string{"a", "z9", "rem", "nul", "name", "upper", "abcdefghijklmnop", "q123456789012345"} {
		for _, windows := range []bool{true, false} {
			b, other := launcherLayout(t, "b", windows), launcherLayout(t, name, windows)
			var want []string
			for _, launcher := range goldenLaunchers(t, b) {
				want = append(want, filepath.Base(strings.ReplaceAll(launcher.Path, "claude-b", "claude-"+name)), strings.NewReplacer(
					"claude-b", "claude-"+name, "account B", "account "+strings.ToUpper(name), "remove b", "remove "+name,
				).Replace(string(launcher.Content)))
			}
			var got []string
			for _, launcher := range Launchers(other) {
				got = append(got, filepath.Base(launcher.Path), string(launcher.Content))
			}
			if !slices.Equal(got, want) {
				t.Errorf("the launchers of %s are %q; want %q", name, got, want)
			}
		}
	}
}

func TestSameLauncher(t *testing.T) {
	const (
		batch  = "@echo off\nrem ours\nsetlocal\nset \"DIR=one\"\nclaude.exe %*\n"
		script = "#!/bin/sh\n# ours\nDIR=\"one\" exec claude \"$@\"\n"
	)
	for _, tt := range []struct {
		name string
		kind LauncherKind
		// old in the launcher is new in the one that is there.
		old, new string
		same     bool
	}{
		{"nothing differs", CmdLauncher, "", "", true},
		{"another comment", CmdLauncher, "rem ours", "rem theirs", true},
		{"no comment", CmdLauncher, "rem ours\n", "", true},
		{"a comment more", CmdLauncher, "claude.exe", "rem\nREM mine\n  Rem\tmine\n:: mine\n::mine\nclaude.exe", true},
		{"a comment that ends as on Windows", CmdLauncher, "rem ours", "rem theirs\r\nrem\r", true},
		{"a comment with every kind of character that is harmless", CmdLauncher, "rem ours", "rem \t !\"#$'()*+,-./09:;=?@AZ[\\]_`az{}~", true},
		{"a comment that names the home directory", CmdLauncher, "rem ours", "rem %USERPROFILE%\\one and %USERPROFILE%", true},
		{"a comment of 1,000 characters", CmdLauncher, "rem ours", "rem " + strings.Repeat("x", 996) + "\r", true},
		{"lines that end as on Windows", CmdLauncher, "\n", "\r\n", false},
		{"an added command", CmdLauncher, "claude.exe", "call other\nclaude.exe", false},
		{"a command less", CmdLauncher, "setlocal\n", "", false},
		{"the commands in another order", CmdLauncher, "setlocal\nset \"DIR=one\"", "set \"DIR=one\"\nsetlocal", false},
		{"a changed path", CmdLauncher, "DIR=one", "DIR=two", false},
		{"another letter case", CmdLauncher, "DIR=one", "DIR=One", false},
		{"no line feed at the end", CmdLauncher, "%*\n", "%*", false},
		{"a byte order mark", CmdLauncher, "@echo off", "\ufeff@echo off", false},
		{"a comment that takes the next line", CmdLauncher, "rem ours", "rem^", false},
		{"a comment with a caret at the end", CmdLauncher, "rem ours\nsetlocal", "setlocal\nrem x ^", false},
		{"a comment with a caret within", CmdLauncher, "rem ours", ":: a^b", false},
		{"a command that begins like a comment", CmdLauncher, "rem ours", "remove", false},
		{"a comment with a dot, after which commands run", CmdLauncher, "rem ours", "rem. ours", false},
		{"a comment that no line of the shell's begins with", CmdLauncher, "rem ours", "# ours", false},
		{"a label", CmdLauncher, "rem ours", ":ours", false},
		{"a comment that is not shown", CmdLauncher, "rem ours", "@rem ours", false},
		{"a comment that stops cmd.exe", CmdLauncher, "rem ours", "rem 100%~x", false},
		{"a comment with a NUL", CmdLauncher, "rem ours", "rem x\x00call other", false},
		{"a comment with a Ctrl-Z", CmdLauncher, "rem ours", "rem x\x1acall other", false},
		{"a comment before the first line", CmdLauncher, "@echo off", "rem mine\n@echo off", false},
		{"a comment that asks for help", CmdLauncher, "rem ours", "rem /?", false},
		{"a comment that asks for help further on", CmdLauncher, "rem ours", "rem x /?", false},
		{"a comment with an &", CmdLauncher, "rem ours", "rem a & b", false},
		{"a comment with a |", CmdLauncher, "rem ours", "rem a | b", false},
		{"a comment with a <", CmdLauncher, "rem ours", "rem a < b", false},
		{"a comment with a >", CmdLauncher, "rem ours", "rem a > b", false},
		{"a comment with an argument", CmdLauncher, "rem ours", "rem %1", false},
		{"a comment with all arguments", CmdLauncher, "rem ours", "rem %*", false},
		{"a comment with another variable", CmdLauncher, "rem ours", "rem %USERPROFILE% %OS%", false},
		{"a comment with a % alone", CmdLauncher, "rem ours", "rem 100%", false},
		{"a comment with a letter beyond ASCII", CmdLauncher, "rem ours", "rem compté", false},
		{"a comment with a control character", CmdLauncher, "rem ours", "rem x\x1fy", false},
		{"a comment with a DEL", CmdLauncher, "rem ours", "rem x\x7f", false},
		{"a comment with a carriage return within", CmdLauncher, "rem ours", "rem x\ry", false},
		{"a comment of 1,001 characters", CmdLauncher, "rem ours", "rem " + strings.Repeat("x", 997), false},

		{"nothing differs", ShLauncher, "", "", true},
		{"another comment", ShLauncher, "# ours", "#theirs", true},
		{"no comment", ShLauncher, "# ours\n", "", true},
		{"a comment more", ShLauncher, "# ours", "# mine ^\n#\n# rem", true},
		{"a comment with letters beyond ASCII", ShLauncher, "# ours", "# compté", true},
		{"a comment with a NUL", ShLauncher, "# ours", "# a\x00b", false},
		{"lines that end as on Windows", ShLauncher, "\n", "\r\n", false},
		{"an added command", ShLauncher, "DIR=", "other\nDIR=", false},
		{"a changed path", ShLauncher, "one", "two", false},
		{"another shell", ShLauncher, "#!/bin/sh", "#!/bin/bash", false},
		{"no shell", ShLauncher, "#!/bin/sh\n", "", false},
		{"a comment before the shell", ShLauncher, "#!/bin/sh", "# mine\n#!/bin/sh", false},
		{"a comment of cmd.exe's", ShLauncher, "# ours", "rem ours", false},
	} {
		want := map[LauncherKind]string{CmdLauncher: batch, ShLauncher: script}[tt.kind]
		t.Run(map[LauncherKind]string{CmdLauncher: "cmd, ", ShLauncher: "sh, "}[tt.kind]+tt.name, func(t *testing.T) {
			existing := want
			if tt.old != "" {
				existing = strings.ReplaceAll(want, tt.old, tt.new)
				if existing == want {
					t.Fatalf("%q is not in %q", tt.old, want)
				}
			}
			if got := SameLauncher(tt.kind, []byte(existing), []byte(want)); got != tt.same {
				t.Errorf("SameLauncher of %q and %q = %v; want %v", existing, want, got, tt.same)
			}
			if got := SameLauncher(tt.kind, []byte(want), []byte(existing)); got != tt.same {
				t.Errorf("the other way round, SameLauncher = %v; want %v", got, tt.same)
			}
		})
	}
}

// Launchers that people made before look for claude beside themselves. That one
// form for each system is the same, and no other path is.
func TestSameLauncher_KnowsTheOlderClaudeLine(t *testing.T) {
	const fullCmd, fullGitBash, fullUnix = `"%USERPROFILE%\.local\bin\claude.exe"`, `"$USERPROFILE\\.local\\bin\\claude.exe"`, `"$HOME/.local/bin/claude"`
	const oldCmd, oldGitBash, oldUnix = `"%~dp0claude.exe"`, `"$(dirname "$0")/claude.exe"`, `"$(dirname "$0")/claude"`
	for _, tt := range []struct {
		golden string
		kind   LauncherKind
		full   string
		older  string
		others []string
	}{
		{"claude-b.cmd.golden", CmdLauncher, fullCmd, oldCmd, []string{
			`"%~dp0\claude.exe"`, `"%~dp0other\claude.exe"`, `"%~dp0claude.cmd"`, `%~dp0claude.exe`, `"claude.exe"`, `"%USERPROFILE%\bin\claude.exe"`,
			oldCmd + " " + oldCmd, oldGitBash, oldUnix,
		}},
		{"claude-b.golden", ShLauncher, fullGitBash, oldGitBash, []string{
			`"$(dirname "$0")/other/claude.exe"`, `"$(dirname $0)/claude.exe"`, `"./claude.exe"`, `"$USERPROFILE\\bin\\claude.exe"`, oldUnix, fullUnix, oldCmd,
		}},
		{"claude-work-unix.golden", ShLauncher, fullUnix, oldUnix, []string{
			`"$(dirname "$0")/other/claude"`, `"$(dirname $0)/claude"`, `"./claude"`, `"$HOME/bin/claude"`, oldGitBash, fullGitBash, oldCmd,
		}},
	} {
		want := launcherFile(t, tt.golden)
		if strings.Count(want, tt.full) != 1 {
			t.Fatalf("%s does not start claude once as %s", tt.golden, tt.full)
		}
		with := func(claude string) []byte { return []byte(strings.Replace(want, tt.full, claude, 1)) }
		if !SameLauncher(tt.kind, with(tt.older), []byte(want)) {
			t.Errorf("%s with %s is not the same", tt.golden, tt.older)
		}
		for _, other := range tt.others {
			if SameLauncher(tt.kind, with(other), []byte(want)) {
				t.Errorf("%s with %s is the same", tt.golden, other)
			}
		}
	}
}

// A launcher whose own comments counted as lines that run would keep people from
// changing them.
func TestSameLauncher_LeavesOutEveryCommentOfOurs(t *testing.T) {
	for name, kind := range map[string]LauncherKind{
		"claude-b.cmd.golden":           CmdLauncher,
		"claude-b.golden":               ShLauncher,
		"claude-work-unix.golden":       ShLauncher,
		"reference-shaped/claude-b.cmd": CmdLauncher,
		"reference-shaped/claude-b":     ShLauncher,
	} {
		content := launcherFile(t, name)
		mark := map[LauncherKind]string{CmdLauncher: "rem ", ShLauncher: "# "}[kind]
		all := strings.SplitAfter(content, "\n")
		run := slices.DeleteFunc(slices.Clone(all), func(line string) bool { return strings.HasPrefix(line, mark) })
		if len(run) == len(all) {
			t.Errorf("%s has no comment", name)
		}
		if !SameLauncher(kind, []byte(content), []byte(strings.Join(run, ""))) {
			t.Errorf("%s without its comments is not the same", name)
		}
	}
}

// A launcher that somebody made by hand counts when only its comments differ.
func TestPlan_AdoptsReferenceShapedLaunchers(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	l.Windows = true
	batch, script := filepath.Join(l.Bin, "claude-b.cmd"), filepath.Join(l.Bin, "claude-b")
	batchText, scriptText := launcherFile(t, "reference-shaped/claude-b.cmd"), launcherFile(t, "reference-shaped/claude-b")
	f.file(batch, batchText)
	f.file(script, scriptText)

	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing", setup)
	}

	f.file(batch, batchText+"call other\n")
	f.file(script, strings.Replace(scriptText, ".claude-b", ".claude-c", 1))
	want := Setup{Warnings: []string{otherContent(batch), otherContent(script)}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("with other lines that run, Plan = %+v; want %+v", setup, want)
	}
}

// otherContent is the warning of a file at path that is not Loadline's.
func otherContent(path string) string { return path + " exists with other content; leaving it alone" }

// Apply stops at the first step that fails. So the launchers come last, and none
// is there for an account whose folder is not set up.
func TestPlan_NewAccountGetsItsLaunchersLast(t *testing.T) {
	for _, windows := range []bool{true, false} {
		f, l := fakeHome(t)
		l.Windows = windows
		f.launchers(l)
		want := planFake(t, f, l)
		if last := len(want.Steps) - 1; last < 0 || want.Steps[last].Path != filepath.Join(l.Folder, "CLAUDE.md") {
			t.Fatalf("on Windows: %v. With its launchers there, Plan = %+v; want the account's own CLAUDE.md last", windows, want)
		}
		for _, launcher := range goldenLaunchers(t, l) {
			delete(f.entries, launcher.Path)
			want.Steps = append(want.Steps, Step{Op: WriteNew, Path: launcher.Path, Content: launcher.Content, Mode: 0o755})
		}

		if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
			t.Errorf("on Windows: %v. Plan =\n%+v\nwant\n%+v", windows, setup, want)
		}
	}
}

func TestPlan_WritesMissingLaunchersAndLeavesForeignOnes(t *testing.T) {
	for _, windows := range []bool{true, false} {
		f, l := fakeHome(t)
		f.share(l)
		l.Windows = windows
		launchers := goldenLaunchers(t, l)
		write := func(launcher Launcher) Step {
			return Step{Op: WriteNew, Path: launcher.Path, Content: launcher.Content, Mode: 0o755}
		}
		var all []Step
		for _, launcher := range launchers {
			delete(f.entries, launcher.Path)
			all = append(all, write(launcher))
		}
		if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{Steps: all}) {
			t.Errorf("on Windows: %v. Without launchers, Plan = %+v; want the steps %+v alone", windows, setup, all)
		}

		for i, launcher := range launchers {
			content := string(launcher.Content)
			others := slices.Delete(slices.Clone(all), i, i+1)
			for name, tt := range map[string]struct {
				put  func(path string)
				want string
				// unread says that Plan must not even open the file.
				unread bool
			}{
				"a file of the user's": {func(path string) { f.file(path, "mine\n") }, otherContent(launcher.Path), false},
				"an empty file":        {func(path string) { f.file(path, "") }, otherContent(launcher.Path), false},
				"a link to the same": {func(path string) {
					f.file(filepath.Join(l.Home, "kept"), content)
					f.link(path, filepath.Join(l.Home, "kept"))
				}, otherContent(launcher.Path), true},
				"a link that leads nowhere": {func(path string) { f.link(path, filepath.Join(l.Home, "gone")) }, otherContent(launcher.Path), true},
				"a folder":                  {func(path string) { f.folder(path) }, otherContent(launcher.Path), true},
				"the same in a cloud's keep": {func(path string) {
					f.file(path, content)
					f.change(path, func(e *fakeEntry) { e.Link, e.Reparse = true, fspath.CloudFile })
				}, otherContent(launcher.Path), true},
				"a file that the user may not read": {func(path string) {
					f.file(path, content)
					f.change(path, func(e *fakeEntry) { e.readErr = fs.ErrPermission })
				}, launcher.Path + " cannot be read (permission denied); leaving it alone", false},
				"a file that the user may not look at": {func(path string) {
					f.file(path, content)
					f.change(path, func(e *fakeEntry) { e.inspectErr = fs.ErrPermission })
				}, launcher.Path + " cannot be read (permission denied); leaving it alone", true},
			} {
				t.Run(filepath.Base(launcher.Path)+onSystem(windows)+", "+name, func(t *testing.T) {
					clear(f.read)
					tt.put(launcher.Path)
					defer delete(f.entries, launcher.Path)

					setup := planFake(t, f, l)

					want := Setup{Steps: others, Warnings: []string{tt.want}}
					if !slices.Equal(setup.Warnings, want.Warnings) || !slices.Equal(lines(setup.Steps), lines(want.Steps)) || setup.Conflicts != nil {
						t.Errorf("Plan = %+v; want %+v", setup, want)
					}
					if tt.unread && f.read[launcher.Path] {
						t.Errorf("Plan has read %s", launcher.Path)
					}
				})
			}
		}
	}
}

// onSystem tells in a test's name which system's launcher it is about.
func onSystem(windows bool) string {
	if windows {
		return " on Windows"
	}
	return " elsewhere"
}

func TestPlan_NotesThatThereAreNoLaunchersWithoutTheNativeInstall(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	l.Bin = ""
	// Without launchers nothing needs the shared settings.
	delete(f.entries, filepath.Join(l.Main, settingsName))

	want := Setup{Notes: []string{"No claude-b launchers: Claude Code's native install is not in ~/.local/bin. " +
		"Run this account with loadline start in a folder assigned to it, or set LOADLINE_ACCOUNT to its label and run loadline start."}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
}

// loadline start leaves --settings out where there is no shared file. A launcher
// cannot, so the user has to know.
func TestPlan_WarnsOfLaunchersWithoutTheSharedSettings(t *testing.T) {
	missing := func(f *fakeFS, path string) { delete(f.entries, path) }
	kept := func(*fakeFS, ...string) {}
	for _, tt := range []struct {
		name string
		// put changes the shared settings, path.
		put func(f *fakeFS, path string)
		// launchers changes the launchers, of which there are two.
		launchers func(f *fakeFS, paths ...string)
		// steps is how many launchers are planned, and warns whether they are
		// said to need the settings.
		steps int
		warns bool
	}{
		{"launchers still to be made", missing, func(f *fakeFS, paths ...string) {
			delete(f.entries, paths[0])
			delete(f.entries, paths[1])
		}, 2, true},
		{"launchers that are there", missing, kept, 0, true},
		{"launchers that are the user's", missing, func(f *fakeFS, paths ...string) {
			f.file(paths[0], "mine")
			f.file(paths[1], "mine")
		}, 0, false},
		{"a batch file that is the user's", missing, func(f *fakeFS, paths ...string) { f.file(paths[0], "mine") }, 0, true},
		{"a script that is the user's", missing, func(f *fakeFS, paths ...string) { f.file(paths[1], "mine") }, 0, true},
		{"launchers that cannot be read", missing, func(f *fakeFS, paths ...string) {
			for _, path := range paths {
				f.change(path, func(e *fakeEntry) { e.readErr = fs.ErrPermission })
			}
		}, 0, false},
		{"settings that are a link", func(f *fakeFS, path string) {
			f.file(path+".kept", "{}")
			f.link(path, path+".kept")
		}, kept, 0, false},
		{"settings that are a link that leads nowhere", func(f *fakeFS, path string) { f.link(path, path+".gone") }, kept, 0, true},
		{"settings that cannot be looked at", func(f *fakeFS, path string) {
			f.change(path, func(e *fakeEntry) { e.followErr = fs.ErrPermission })
		}, kept, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			l.Windows = true
			settings := filepath.Join(l.Main, settingsName)
			tt.put(f, settings)
			launchers := goldenLaunchers(t, l)
			for _, launcher := range launchers {
				f.file(launcher.Path, string(launcher.Content))
			}
			tt.launchers(f, launchers[0].Path, launchers[1].Path)

			setup := planFake(t, f, l)

			var want []string
			if tt.warns {
				want = []string{settings + " cannot be found, and the claude-b launchers need it: they give it to claude with --settings. " +
					"Bring it back, or make one that holds {}."}
			}
			got := slices.DeleteFunc(slices.Clone(setup.Warnings), func(w string) bool { return !strings.Contains(w, settingsName) })
			if !slices.Equal(got, want) {
				t.Errorf("Warnings = %q; want of the settings %q", setup.Warnings, want)
			}
			if len(setup.Steps) != tt.steps {
				t.Errorf("Steps = %q; want %d", lines(setup.Steps), tt.steps)
			}
		})
	}
}

// What a launcher holds does not matter to the rest, and the other way round:
// where the folder cannot be set up, no launcher leads to it.
func TestPlan_WritesNoLauncherBesideAConflict(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	for _, launcher := range goldenLaunchers(t, l) {
		delete(f.entries, launcher.Path)
	}
	if setup := planFake(t, f, l); len(setup.Steps) == 0 {
		t.Fatalf("Plan = %+v; want the launchers", setup)
	}
	f.file(filepath.Join(l.Folder, "agents"), "mine")
	if setup := planFake(t, f, l); len(setup.Conflicts) != 1 || setup.Steps != nil {
		t.Errorf("Plan = %+v; want one conflict and no step", setup)
	}
}

// To Windows a file has its name in any letter case.
func TestPlan_KnowsALauncherInAnotherLetterCase(t *testing.T) {
	skiptest.OnlyOn(t, "windows", "no other system gets a claude-b.cmd")
	l := newHome(t)
	setUp(t, l)
	launchers := goldenLaunchers(t, l)
	for _, launcher := range launchers {
		if _, err := os.Lstat(launcher.Path); err == nil {
			filetest.Remove(t, launcher.Path)
		}
	}
	path := filepath.Join(l.Bin, "CLAUDE-B.CMD")
	fileAt(t, path, string(launchers[0].Content))

	want := []string{"created  " + launchers[1].Path}
	if setup := mustPlan(t, l); !slices.Equal(lines(setup.Steps), want) || setup.Warnings != nil {
		t.Errorf("Plan = %+v; want the steps %q alone", setup, want)
	}
	fileAt(t, path, "mine")
	if setup := mustPlan(t, l); !slices.Equal(setup.Warnings, []string{otherContent(launchers[0].Path)}) {
		t.Errorf("with content of the user's, Warnings = %q; want one of it", setup.Warnings)
	}
}
