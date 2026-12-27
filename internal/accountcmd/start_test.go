package accountcmd_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

func TestStart_MappedFolderRunsTheAssignedAccount(t *testing.T) {
	f := newStartFixture(t)

	checkRan(t, f.start(f.work, "fix the build"), f.on(".claude-work", f.work, "fix the build"), "loadline: account Work (Client work)\n")
	checkRan(t, f.start(f.team), f.on(".claude-team", f.team), "loadline: account Team\n")
	// The default account runs as claude does by itself.
	checkRan(t, f.start(f.main), plain(f.main), "loadline: account Main\n")

	below := f.folder("srv", "acme", "harbor-api", "cmd", "server")
	checkRan(t, f.start(below), f.on(".claude-work", below), "loadline: account Work (Client work)\n")
}

func TestStart_UnmappedFolderRunsPlainClaude(t *testing.T) {
	f := newStartFixture(t)

	checkRan(t, f.start(f.none, "fix the build"), plain(f.none, "fix the build"), "")

	// The account that the shell is set to stays.
	team := filepath.Join(f.home, ".claude-team")
	f.env["CLAUDE_CONFIG_DIR"] = team
	want := plain(f.none)
	want.ConfigDir, want.ConfigDirSet = team, true
	checkRan(t, f.start(f.none), want, "")

	// Without a config no folder is assigned.
	f.remove(f.configFile())
	want.WorkDir = f.work
	checkRan(t, f.start(f.work), want, "")
}

func TestStart_OverrideRunsTheNamedAccountOnce(t *testing.T) {
	f := newStartFixture(t)

	// checkRan sees that claude does not get the variable, which would have a
	// start inside the session choose this account again, whatever its folder.
	f.env["LOADLINE_ACCOUNT"] = "Team"
	checkRan(t, f.start(f.work), f.on(".claude-team", f.work), "loadline: account Team, from LOADLINE_ACCOUNT\n")
	f.env["LOADLINE_ACCOUNT"] = "work"
	checkRan(t, f.start(f.none), f.on(".claude-work", f.none), "loadline: account Work (Client work), from LOADLINE_ACCOUNT\n")
	f.env["LOADLINE_ACCOUNT"] = "Main"
	checkRan(t, f.start(f.work), plain(f.work), "loadline: account Main, from LOADLINE_ACCOUNT\n")
}

func TestStart_UnknownOverrideRefusesWithoutRunningClaude(t *testing.T) {
	f := newStartFixture(t)

	f.env["LOADLINE_ACCOUNT"] = "Nope"
	checkRefused(t, f.start(f.work), 125, "LOADLINE_ACCOUNT", `"Nope"`, f.configFile())

	f.env["LOADLINE_ACCOUNT"] = "Team"
	f.configure(map[string]any{
		"accounts": []map[string]string{{"configDir": "~/.claude-team", "label": "Team"}, {"configDir": "~/.claude-work", "label": "team"}},
		"projects": []map[string]string{},
	})
	checkRefused(t, f.start(f.work), 125, "LOADLINE_ACCOUNT", "more than one account", f.configFile())
}

// Claude would make the folder, and ask to sign in to a new account.
func TestStart_MissingAccountFolderRefuses(t *testing.T) {
	f := newStartFixture(t)
	folder := filepath.Join(f.home, ".claude-work")
	f.remove(folder)

	checkRefused(t, f.start(f.work), 125, `account "Work" has no folder at `+folder, "accounts[1].configDir", f.configFile())
	f.env["LOADLINE_ACCOUNT"] = "Work"
	checkRefused(t, f.start(f.none), 125, `account "Work" has no folder at `+folder)

	f.write(folder, "a file")
	checkRefused(t, f.start(f.work), 125, `account "Work" has no folder at `+folder)
}

// A folder that is there needs no making.
func TestStart_AnAccountFolderThatCannotBeLookedAt(t *testing.T) {
	f := newStartFixture(t)
	folder := f.folder("vault", ".claude-work")
	f.configure(map[string]any{
		"accounts": []map[string]string{{"configDir": "~/.claude", "label": "Main"}, {"configDir": folder, "label": "Work"}},
		"projects": []map[string]string{project(f.work, "Work")},
	})
	hide(t, folder)

	got := f.start(f.work)

	checkRefused(t, got, 125, `loadline: cannot look at the folder of account "Work": `, folder, "denied", "accounts[1].configDir", f.configFile())
}

func TestStart_ABrokenMapRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(f *startFixture)
		want  string
	}{
		{"an account that is not there", func(f *startFixture) {
			f.configureBroken(map[string]any{"projects": []map[string]string{project(f.work, "Nope")}})
		}, "projects[0].account"},
		{"accounts of the wrong kind", func(f *startFixture) { f.configureBroken(map[string]any{"accounts": "Work"}) }, "accounts"},
		{"no JSON", func(f *startFixture) { f.write(f.configFile(), "{") }, "unexpected"},
		{"a config that cannot be read", func(f *startFixture) {
			f.remove(f.configFile())
			f.folder("loadline", "config.json")
		}, "config.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			tc.spoil(f)

			got := f.start(f.none)

			checkRefused(t, got, 125, "loadline: cannot read the account map: ", tc.want, f.configFile(),
				"Fix config.json, or run claude without Loadline, on the account your shell is set to: "+
					"command claude (bash, zsh), claude.exe (PowerShell on Windows), or claude.cmd there if npm installed it.\n")

			// The account it names may not be the one the file means.
			f.env["LOADLINE_ACCOUNT"] = "Team"
			checkRefused(t, f.start(f.none), 125, tc.want)
		})
	}
}

func TestStart_AnotherConfigErrorOnlyWarns(t *testing.T) {
	const goesOn = "; start goes on with the accounts and projects that the file does hold\n"
	f := newStartFixture(t)
	check := func(got started, want fakeclaude.Report, key, notice string) {
		t.Helper()
		warning, rest, _ := strings.Cut(got.stderr, goesOn)
		if !strings.HasPrefix(warning, "loadline: warning: invalid config "+f.configFile()+": ") || !strings.Contains(warning, key) || strings.Contains(warning, "\n") {
			t.Errorf("start said %q, want one line first that warns of %s and ends with %q", got.stderr, key, goesOn)
		}
		got.stderr = rest
		checkRan(t, got, want, notice)
	}

	f.configureBroken(map[string]any{"retentionDays": 0})
	check(f.start(f.work), f.on(".claude-work", f.work), "retentionDays", "loadline: account Work (Client work)\n")

	// The file then assigns no folder, and the warning is all that says so.
	f.configureBroken(map[string]any{"projects": []map[string]string{}, "project": []map[string]string{project(f.work, "Work")}})
	check(f.start(f.work), plain(f.work), `"project"`, "")

	// It comes first when start then refuses, too.
	f.env["LOADLINE_ACCOUNT"] = "Nope"
	got := f.start(f.work)
	checkRefused(t, got, 125, `"project"`, "Nope")
	if !strings.HasPrefix(got.stderr, "loadline: warning: ") {
		t.Errorf("start said %q, want the warning first", got.stderr)
	}
}

// The path without links decides, as it does on the dashboard, and only when
// no project has it the one the user went there by.
func TestStart_MatchesThePhysicalThenTheLogicalFolder(t *testing.T) {
	for kind, link := range folderLinks {
		t.Run(kind, func(t *testing.T) {
			f := newStartFixture(t)
			linked := link(t, f, f.work)

			checkRan(t, f.start(linked), f.on(".claude-work", linked), "loadline: account Work (Client work)\n")

			byLink, byFolder := project(linked, "Team"), project(f.work, "Work")
			f.configure(map[string]any{"projects": []map[string]string{byLink}})
			checkRan(t, f.start(linked), f.on(".claude-team", linked), "loadline: account Team\n")

			f.configure(map[string]any{"projects": []map[string]string{byLink, byFolder}})
			checkRan(t, f.start(linked), f.on(".claude-work", linked), "loadline: account Work (Client work)\n")
		})
	}
}

// A folder that could be a link into a project must not start on another
// account than the project's.
func TestStart_AFolderWhosePhysicalPathIsLost(t *testing.T) {
	f := newStartFixture(t)

	got := f.startAs(asLostPhysical, f.none)
	checkRefused(t, got, 125, f.none, errLost.Error(), "LOADLINE_ACCOUNT", "projects", f.configFile())

	checkRan(t, f.startAs(asLostPhysical, f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
	checkRan(t, f.startAs(asLostPhysical, f.main), plain(f.main), "loadline: account Main\n")

	f.env["LOADLINE_ACCOUNT"] = "Team"
	checkRan(t, f.startAs(asLostPhysical, f.none), f.on(".claude-team", f.none), "loadline: account Team, from LOADLINE_ACCOUNT\n")

	delete(f.env, "LOADLINE_ACCOUNT")
	f.configure(map[string]any{"projects": []map[string]string{}})
	checkRan(t, f.startAs(asLostPhysical, f.none), plain(f.none), "")
}

func TestStart_AFolderThatCannotBeFoundRefuses(t *testing.T) {
	f := newStartFixture(t)

	checkRefused(t, f.startAs(asLost, f.work), 125, errLost.Error(), "LOADLINE_ACCOUNT")

	f.env["LOADLINE_ACCOUNT"] = "Team"
	checkRan(t, f.startAs(asLost, f.work), f.on(".claude-team", f.work), "loadline: account Team, from LOADLINE_ACCOUNT\n")

	delete(f.env, "LOADLINE_ACCOUNT")
	f.configure(map[string]any{"projects": []map[string]string{}})
	checkRefused(t, f.startAs(asLost, f.work), 125, errLost.Error())
}

// A folder can be deleted or renamed while a shell is in it, and another one
// made in its place. macOS then goes on to give the path that the folder had.
func TestStart_APathThatNoLongerLeadsHere(t *testing.T) {
	f := newStartFixture(t)
	gone := filepath.Join(filepath.Dir(f.work), "gone")
	for _, tc := range []struct {
		name, dir, physical, typed string
		// want is what claude is given, or nil when it is not to run, and
		// notice what start says of it.
		want   *fakeclaude.Report
		notice string
	}{
		{name: "both lead nowhere", dir: f.none, physical: gone, typed: gone},
		{name: "both lead to another folder", dir: f.none, physical: f.work, typed: f.work},
		{name: "each leads to another folder", dir: f.main, physical: f.work, typed: f.team},
		{name: "the one without links leads to another folder", dir: f.work, physical: f.team, typed: f.work, want: new(f.on(".claude-work", f.work)), notice: "loadline: account Work (Client work)\n"},
		{name: "the one without links leads nowhere", dir: f.team, physical: gone, typed: f.team, want: new(f.on(".claude-team", f.team)), notice: "loadline: account Team\n"},
		{name: "the user's leads to another folder", dir: f.none, physical: f.none, typed: f.work, want: new(plain(f.none))},
		{name: "the user's leads nowhere", dir: f.none, physical: f.none, typed: gone, want: new(plain(f.none))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.t = t
			f.env[physicalVar], f.env[typedVar] = tc.physical, tc.typed

			got := f.startAs(asMisled, tc.dir)

			if tc.want == nil {
				checkRefused(t, got, 125, "cannot find out which folder this is: ", tc.physical, "LOADLINE_ACCOUNT")
				return
			}
			checkRan(t, got, *tc.want, tc.notice)
		})
	}
}

// Without the user's home directory or Loadline's own, the accounts could be
// other ones than the user's.
func TestStart_WithoutAHomeRefuses(t *testing.T) {
	for _, name := range []string{"HOME", "LOADLINE_HOME"} {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			if name == "HOME" && runtime.GOOS == "windows" {
				name = "USERPROFILE"
			}
			f.env[name] = "home"
			checkRefused(t, f.start(f.none), 125, "absolute")
		})
	}
	t.Run("none", func(t *testing.T) {
		f := newStartFixture(t)
		delete(f.env, "HOME")
		delete(f.env, "USERPROFILE")
		checkRefused(t, f.start(f.none), 125, "home")
	})
}

func TestStart_ArgumentsPassVerbatim(t *testing.T) {
	f := newStartFixture(t)
	for _, args := range [][]string{
		{"-h"},
		{"--help"},
		{"--", "--version"},
		{"serve", "--port", "80"},
		{"-p", "fix it!", "", " ", `say "hi" & go | stop`, "100%", "%PATH%", "$HOME", `C:\x\`, `a\"b`, "two\nlines", "é", "*"},
	} {
		checkRan(t, f.start(f.none, args...), plain(f.none, args...), "")
		checkRan(t, f.start(f.work, args...), f.on(".claude-work", f.work, args...), "loadline: account Work (Client work)\n")
	}
}

// Claude complains of a settings file that is not there.
func TestStart_PassesTheSharedSettingsOnlyWhenThereAreSome(t *testing.T) {
	f := newStartFixture(t)
	f.remove(f.settingsFile())
	want := f.on(".claude-work", f.work, "fix the build")
	want.Args = []string{"fix the build"}

	checkRan(t, f.start(f.work, "fix the build"), want, "loadline: account Work (Client work)\n")
}

// Only the settings file itself says that there is none. One that start cannot
// look at is there for all it knows, and claude says what is wrong with it.
func TestStart_PassesSettingsThatItCannotLookAt(t *testing.T) {
	f := newStartFixture(t)
	hide(t, f.settingsFile())

	checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
}

// Claude Code takes the last --settings and nothing of any other, so the user's
// own drops the shared one, its deny rules too.
func TestStart_SaysWhenTheUsersSettingsReplaceTheSharedOnes(t *testing.T) {
	const account = "loadline: account Work (Client work)\n"
	f := newStartFixture(t)
	replaced := account + "loadline: your --settings takes the place of " + f.settingsFile() + ", so its permission rules, hooks and cleanupPeriodDays don't apply here\n"
	replacing := [][]string{
		{"--settings", "own.json"},
		{"--settings=own.json"},
		{`--settings={"model":"example"}`, "-p", "x"},
		{"-p", "x", "--settings", "own.json", "--settings=other.json"},
		{"--settings="},
		{"--settings"},
		{"--", "--settings"},
	}
	for _, args := range replacing {
		checkRan(t, f.start(f.work, args...), f.on(".claude-work", f.work, args...), replaced)
		// Nothing is dropped where start adds nothing.
		checkRan(t, f.start(f.main, args...), plain(f.main, args...), "loadline: account Main\n")
		checkRan(t, f.start(f.none, args...), plain(f.none, args...), "")
	}
	for _, args := range [][]string{{"--setting-sources", "user"}, {"--setting", "own.json"}, {"--settingsfile"}, {"-settings"}, {"-p", "what does --settings do"}} {
		checkRan(t, f.start(f.work, args...), f.on(".claude-work", f.work, args...), account)
	}

	f.remove(f.settingsFile())
	for _, args := range replacing {
		want := f.on(".claude-work", f.work)
		want.Args = args
		checkRan(t, f.start(f.work, args...), want, account)
	}
}

// The shared settings are there for all the user knows, with their deny rules.
func TestStart_SharedSettingsBehindABrokenLink(t *testing.T) {
	for kind, link := range settingsLinks {
		t.Run(kind, func(t *testing.T) {
			f := newStartFixture(t)
			broken, target := link(t, f)
			checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
			moved := target + "-moved"
			if err := os.Rename(target, moved); err != nil {
				t.Fatal(err)
			}

			want := "loadline: cannot find the settings that the accounts share, " + f.settingsFile() + ": " + broken + " is a link, and its target is not there; " +
				"put that back, or delete the link if there are none to share\n"
			got := f.start(f.work)
			checkRefused(t, got, 125, want)
			if got.stderr != want {
				t.Errorf("start said\n%s\nwant only\n%s", got.stderr, want)
			}

			// Who doesn't get them does not need them.
			checkRan(t, f.start(f.main), plain(f.main), "loadline: account Main\n")
			checkRan(t, f.start(f.none), plain(f.none), "")

			// The advice, one half and then the other.
			if err := os.Rename(moved, target); err != nil {
				t.Fatal(err)
			}
			checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
			if err := os.Remove(broken); err != nil {
				t.Fatal(err)
			}
			without := f.on(".claude-work", f.work)
			without.Args = nil
			checkRan(t, f.start(f.work), without, "loadline: account Work (Client work)\n")
		})
	}
}

func TestStart_PassesClaudesExitCode(t *testing.T) {
	codes := map[string]int{"0": 0, "3": 3, "125": 125, "255": 255}
	if runtime.GOOS == "windows" {
		// The last is that of a program that Ctrl+C ended.
		codes["300"], codes["0xC000013A"] = 300, 0xC000013A
	}
	f := newStartFixture(t)
	for text, code := range codes {
		f.env[fakeclaude.ExitVar] = text

		got := f.start(f.work)

		if got.claude == nil || got.code != code {
			t.Errorf("start ended with %#x and said %q, want claude's exit code, %#x", got.code, got.stderr, code)
		}
	}
}

func TestStart_NoticeOnStderrStdoutUntouched(t *testing.T) {
	f := newStartFixture(t)
	f.env[fakeclaude.StdoutVar], f.env[fakeclaude.ReadStdinVar] = "an answer\n", "1"
	f.stdin = "a question\n"

	got := f.start(f.work, "-p")

	if got.stdout != "an answer\n" {
		t.Errorf("stdout holds %q, want what claude printed and nothing else", got.stdout)
	}
	got.stdout = ""
	want := f.on(".claude-work", f.work, "-p")
	want.Stdin = "a question\n"
	checkRan(t, got, want, "loadline: account Work (Client work)\n")
}

// A path can hold what a terminal acts on, such as the character that turns
// the direction of the text around.
func TestStart_PrintsNoPathAsItIs(t *testing.T) {
	const turn = "\u202e"
	f := newStartFixture(t)
	f.configure(map[string]any{
		"accounts": []map[string]string{{"configDir": "~/.claude-" + turn + "work", "label": "Work"}},
		"projects": []map[string]string{project(f.work, "Work")},
	})

	got := f.start(f.work)

	checkRefused(t, got, 125, "has no folder")
	if strings.Contains(got.stderr, turn) {
		t.Errorf("start said %q, with U+202E in it", got.stderr)
	}
}

func TestStart_LeavesNoTraceInLoadlineHome(t *testing.T) {
	f := newStartFixture(t)
	files := func(dir string) (paths []string) {
		t.Helper()
		if err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
			paths = append(paths, path)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return paths
	}
	before, config := files(f.root), f.read(f.configFile())

	checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")

	if after := files(f.root); !slices.Equal(after, before) {
		t.Errorf("start left\n%q, want only what was there\n%q", after, before)
	}
	if got := f.read(f.configFile()); got != config {
		t.Errorf("start changed the config to %s", got)
	}

	f.remove(f.loadlineHome)
	checkRan(t, f.start(f.work), plain(f.work), "")
	if _, err := os.Stat(f.loadlineHome); err == nil {
		t.Errorf("start made %s", f.loadlineHome)
	}
}

// The folder a session works in can be a project that someone else wrote.
func TestStart_RefusesClaudeInTheWorkingDirectory(t *testing.T) {
	f := newStartFixture(t)
	dir, err := filepath.EvalSymlinks(filepath.Dir(claudeStandIn(t)))
	if err != nil {
		t.Fatal(err)
	}
	// Windows looks in the working folder before PATH, and Unix where PATH
	// has a relative entry.
	f.env["PATH"] = "."
	if runtime.GOOS == "windows" {
		f.env["PATH"] = f.none
	}
	f.checkAdvised(f.start(dir), 126, "to the absolute path of the claude to run", "working folder", "claudePath")

	f.configure(map[string]any{"claudePath": "./" + filepath.Base(claudeStandIn(t))})
	f.checkAdvised(f.start(dir), 126, "or leave it empty to use the claude on PATH", "claudePath is not an absolute path")
}

func TestStart_ClaudeThatCannotBeFound(t *testing.T) {
	f := newStartFixture(t)
	f.env["PATH"] = f.none
	f.checkAdvised(f.start(f.work), 127, "; have claude on PATH, or set claudePath in config.json to its absolute path")

	// Where claudePath decides, a claude on PATH does not help.
	f.env["PATH"] = filepath.Dir(claudeStandIn(t))
	for _, missing := range []string{"claude-beta", filepath.Join(f.none, filepath.Base(claudeStandIn(t)))} {
		f.configure(map[string]any{"claudePath": missing})
		f.checkAdvised(f.start(f.work), 127,
			"; set claudePath in config.json to the absolute path of claude, or leave it empty to use the claude on PATH", missing)
	}
}

// An update of claude can take it away for a moment.
func TestStart_ClaudeThatGoesOnceItIsFound(t *testing.T) {
	f := newStartFixture(t)
	gone := filepath.Join(f.none, filepath.Base(claudeStandIn(t)))
	f.write(gone, "claude")
	f.configure(map[string]any{"claudePath": gone})
	f.env[robbedVar] = gone

	f.checkAdvised(f.startAs(asRobbed, f.work), 127,
		"; set claudePath in config.json to the absolute path of claude, or leave it empty to use the claude on PATH", gone)
}

func TestStart_AClaudePathThatIsAFolder(t *testing.T) {
	f := newStartFixture(t)
	folder := f.folder("tools", "claude")
	f.configure(map[string]any{"claudePath": folder})

	f.checkAdvised(f.start(f.work), 126, "; set it in the Loadline config to the absolute path of claude itself", "loadline: claudePath is a folder: "+folder)
}

// No system takes an argument this long.
func TestStart_ACommandLineThatIsTooLong(t *testing.T) {
	f := newStartFixture(t)

	got := f.startAs(asWordy, f.work, "-p")

	checkRefused(t, got, 126, "loadline: start "+claudeStandIn(t)+": ", "too long; give the prompt on stdin, which claude -p reads\n")
}

func TestStart_ClaudeThatCannotRun(t *testing.T) {
	f := newStartFixture(t)
	broken := filepath.Join(f.none, filepath.Base(claudeStandIn(t)))
	if err := os.WriteFile(broken, []byte("no program"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.configure(map[string]any{"claudePath": broken})
	checkRefused(t, f.start(f.work), 126, broken)

	f.remove(broken)
	f.folder("srv", "scratch", filepath.Base(broken))
	checkRefused(t, f.start(f.work), 126, broken)
}

// An account map that cannot be read says nothing of claude, and one that can
// is of no use without a claude.
func TestStart_NamesTheFirstFault(t *testing.T) {
	f := newStartFixture(t)
	f.env["PATH"], f.env["LOADLINE_ACCOUNT"] = f.none, "Nope"
	checkRefused(t, f.start(f.work), 127, "claude")

	f.write(f.configFile(), "{")
	checkRefused(t, f.start(f.work), 125, "cannot read the account map")
}

// Once claude runs, Ctrl+C is its own to act on.
func TestStart_InterruptedBeforeClaudeRuns(t *testing.T) {
	f := newStartFixture(t)

	got := f.startAs(asInterrupted, f.work)

	checkRefused(t, got, 125)
	if want := "loadline: account Work (Client work)\nloadline: interrupted before claude was started\n"; got.stderr != want {
		t.Errorf("start said %q, want %q", got.stderr, want)
	}
}

// A drive whose server is gone can keep start waiting for many seconds, or for
// good. Ctrl+C ends start all the same, and nothing comes after it: no word of
// what start had found out by then, and no claude.
func TestStart_InterruptedWhileItLooksForTheAccount(t *testing.T) {
	for _, drive := range []string{asStuck, asAnsweredLate} {
		t.Run(drive, func(t *testing.T) {
			f := newStartFixture(t)
			// The config has a fault to warn of.
			f.configureBroken(map[string]any{"retentionDays": 0})

			got := f.startAs(drive, f.work)

			checkRefused(t, got, 125)
			if want := "loadline: interrupted before claude was started\n"; got.stderr != want {
				t.Errorf("start said %q, want %q", got.stderr, want)
			}
		})
	}
}

// To Windows a variable's name is the same in any letter case, and elsewhere
// it is another variable's.
func TestStart_ReadsVariablesAsTheSystemDoes(t *testing.T) {
	f := newStartFixture(t)
	f.env["Loadline_Account"] = "Team"

	want, notice := f.on(".claude-work", f.work), "loadline: account Work (Client work)\n"
	if runtime.GOOS == "windows" {
		want, notice = f.on(".claude-team", f.work), "loadline: account Team, from LOADLINE_ACCOUNT\n"
	}
	checkRan(t, f.start(f.work), want, notice)
}

// A session's own environment names the account it runs on.
func TestStart_InsideASessionTheFolderStillDecides(t *testing.T) {
	f := newStartFixture(t)
	f.env["CLAUDECODE"] = "1"
	f.env["CLAUDE_CONFIG_DIR"] = filepath.Join(f.home, ".claude-team")

	checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
	checkRan(t, f.start(f.main), plain(f.main), "loadline: account Main\n")
}
