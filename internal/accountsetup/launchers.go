package accountsetup

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// LauncherKind says what runs a launcher.
type LauncherKind uint8

const (
	// CmdLauncher is a batch file, which cmd.exe runs.
	CmdLauncher LauncherKind = iota + 1
	// ShLauncher is a script that sh runs, on Windows that of Git Bash.
	ShLauncher
)

// Launcher is a file beside claude with which people start it on an account.
type Launcher struct {
	Kind    LauncherKind
	Path    string
	Content []byte
	Mode    fs.FileMode
}

const (
	settingsFile = "settings.json"

	launcherMode fs.FileMode = 0o755
)

// The launchers' texts. NAME stands for the account's name, and UPPER for the
// same in capitals. A name is letters and digits alone, so it can stand anywhere
// in them. After a change to a line that runs, SameLauncher does not know the
// launchers any more that were written before it.
//
// They name claude by its full path. There is an older form that looks for it
// beside the launcher, and people have launchers of that form, so SameLauncher
// knows it too. It is not written any more: after "claude-b" in quotes in
// cmd.exe, or bash claude-b, the launcher's folder comes out as the working
// folder, and a claude in there would run.
//
// cmd.exe reads a comment too, so those here have to pass isCmdComment.
const (
	cmdText = `@echo off
rem Claude Code on account UPPER: its own sign-in in %USERPROFILE%\.claude-NAME; skills, agents, commands, rules, plugins, CLAUDE.md, settings, prompt history, transcripts and file history shared with %USERPROFILE%\.claude.
rem A --settings of your own takes the place of the shared settings.json: Claude Code reads the last one alone.
rem Made by loadline accounts add; loadline accounts remove NAME takes it away.
setlocal
set "CLAUDE_CONFIG_DIR=%USERPROFILE%\.claude-NAME"
"%USERPROFILE%\.local\bin\claude.exe" --settings "%USERPROFILE%\.claude\settings.json" %*
exit /b %ERRORLEVEL%
`
	gitBashText = `#!/bin/sh
# Claude Code on account UPPER for Git Bash. See claude-NAME.cmd next to this file. Made by loadline accounts add.
# A --settings of your own takes the place of the shared settings.json: Claude Code reads the last one alone.
CLAUDE_CONFIG_DIR="$USERPROFILE\\.claude-NAME" exec "$USERPROFILE\\.local\\bin\\claude.exe" --settings "$USERPROFILE\\.claude\\settings.json" "$@"
`
	unixText = `#!/bin/sh
# Claude Code on account UPPER: its own sign-in in ~/.claude-NAME; skills, agents, commands, rules, plugins, CLAUDE.md, settings, prompt history, transcripts and file history shared with ~/.claude. Made by loadline accounts add.
# A --settings of your own takes the place of the shared settings.json: Claude Code reads the last one alone.
CLAUDE_CONFIG_DIR="$HOME/.claude-NAME" exec "$HOME/.local/bin/claude" --settings "$HOME/.claude/settings.json" "$@"
`
)

// Launchers returns the launchers of the account in l, or none when claude is
// not in l.Bin, where they start it.
func Launchers(l Layout) []Launcher {
	if l.Bin == "" {
		return nil
	}
	launcher := func(kind LauncherKind, extension, text string) Launcher {
		content := strings.NewReplacer("NAME", l.Name, "UPPER", strings.ToUpper(l.Name)).Replace(text)
		return Launcher{Kind: kind, Path: filepath.Join(l.Bin, l.LauncherName()+extension), Content: []byte(content), Mode: launcherMode}
	}
	if !l.Windows {
		return []Launcher{launcher(ShLauncher, "", unixText)}
	}
	return []Launcher{launcher(CmdLauncher, ".cmd", cmdText), launcher(ShLauncher, "", gitBashText)}
}

// LauncherName is the command that people type for the account.
func (l Layout) LauncherName() string { return "claude-" + l.Name }

// SameLauncher reports whether the launchers existing and want, both of kind,
// run the same lines. Only comments may differ, and only those that certainly do
// nothing. Every other one counts as a line that runs, so a file that starts
// claude in another way is never taken for Loadline's. A carriage return at the
// end of a line that runs makes it another one: sh takes it for a part of the
// line.
//
// There are two forms of the line that starts claude, and they count as the same:
// by its full path, as Launchers writes it, and beside the launcher, as in the
// launchers that people made before Loadline did. Any other path is another
// line.
func SameLauncher(kind LauncherKind, existing, want []byte) bool {
	runs, _ := launcherLines(kind, existing)
	wanted, _ := launcherLines(kind, want)
	return slices.Equal(runs, wanted)
}

// olderComments are those of the launchers that people made before Loadline did.
var olderComments = []string{
	"rem Starts Claude Code with the second account.",
	"rem Skills, plugins and history are the first account's, through links.",
	"# Starts Claude Code with the second account, in Git Bash.",
}

// hasNoOtherComment reports whether existing is the SameLauncher as want and has
// no comment but those of want and the olderComments. Another one can be a note
// that somebody wants to keep.
func hasNoOtherComment(kind LauncherKind, existing, want []byte) bool {
	_, comments := launcherLines(kind, existing)
	_, known := launcherLines(kind, want)
	known = append(known, olderComments...)
	return SameLauncher(kind, existing, want) &&
		!slices.ContainsFunc(comments, func(comment string) bool { return !slices.Contains(known, comment) })
}

// byFullPath puts the full path of claude in the place of the older form.
var byFullPath = map[LauncherKind]*strings.Replacer{
	CmdLauncher: strings.NewReplacer(`"%~dp0claude.exe"`, `"%USERPROFILE%\.local\bin\claude.exe"`),
	ShLauncher: strings.NewReplacer(
		`"$(dirname "$0")/claude.exe"`, `"$USERPROFILE\\.local\\bin\\claude.exe"`,
		`"$(dirname "$0")/claude"`, `"$HOME/.local/bin/claude"`,
	),
}

// launcherLines returns the lines of a launcher that run, with claude by its full
// path, and the comments, which do nothing. The first line always runs: that of a
// script names the shell, and before the first of a batch file cmd.exe shows every
// line that it reads.
func launcherLines(kind LauncherKind, content []byte) (run, comments []string) {
	isComment := isShComment
	if kind == CmdLauncher {
		isComment = isCmdComment
	}
	lines := strings.Split(string(content), "\n")
	run = []string{lines[0]}
	for _, line := range lines[1:] {
		if isComment(line) {
			comments = append(comments, strings.TrimSuffix(line, "\r"))
		} else {
			run = append(run, byFullPath[kind].Replace(line))
		}
	}
	return run, comments
}

// isShComment reports whether line is a comment that sh does nothing with. With
// a NUL in it, bash can take the whole file for a program and refuse it.
func isShComment(line string) bool {
	return strings.HasPrefix(line, "#") && !strings.Contains(line, "\x00")
}

// longestComment is far below the 8191 characters after which cmd.exe reads on
// as if a new line began.
const longestComment = 1000

// cmdComment matches the comments of a batch file that hold nothing but tabs and
// printable ASCII. cmd.exe reads the file in the code page of the console, and
// in some of them another letter takes in the end of the line.
var cmdComment = regexp.MustCompile(`(?i)^(::|[ \t]*rem([ \t]|$))[\t -~]*$`)

// isCmdComment reports whether line is a comment that cmd.exe certainly does
// nothing with: it holds no character that cmd.exe acts on anywhere, and no /?.
// cmd.exe does act on some comments. One that ends in a caret or in >& can take
// in the next line, a variable or an argument can bring a caret in, and "rem /?"
// prints a help text and then runs what follows an &. %USERPROFILE% may stand in
// a comment, since it does in Loadline's own.
func isCmdComment(line string) bool {
	line = strings.TrimSuffix(line, "\r")
	if len(line) > longestComment || !cmdComment.MatchString(line) || strings.Contains(line, "/?") {
		return false
	}
	return !strings.ContainsAny(strings.ReplaceAll(line, "%USERPROFILE%", ""), "^%&|<>")
}

// launchers plans the account's launchers. They never keep the rest from being
// set up: people can start claude on the account without them.
func (p *planner) launchers() {
	if p.Bin == "" {
		p.note("No %s launchers: Claude Code's native install is not in ~/.local/bin. "+
			"Run this account with loadline start in a folder assigned to it, or set LOADLINE_ACCOUNT to its label and run loadline start.", p.LauncherName())
		return
	}
	used := false
	for _, launcher := range Launchers(p.Layout) {
		used = p.launcher(launcher) || used
	}
	settings := filepath.Join(p.Main, settingsFile)
	if _, err := p.fsys.Follow(settings); used && errors.Is(err, fs.ErrNotExist) {
		p.warn("%s cannot be found, and the %s launchers need it: they give it to claude with --settings. "+
			"Bring it back, or make one that holds {}.", settings, p.LauncherName())
	}
}

// launcher plans one launcher, and reports whether Loadline's is there or will
// be. Whatever else has its name is the user's, and stays.
func (p *planner) launcher(l Launcher) bool {
	entry, found, err := look(p.fsys, l.Path)
	if err == nil && !found {
		p.step(Step{Op: WriteNew, Path: l.Path, Content: l.Content, Mode: l.Mode})
		return true
	}
	// What is no ordinary file is not opened, and so counts as an empty one.
	var existing []byte
	if err == nil && !entry.Link && !entry.Folder {
		existing, err = p.fsys.ReadFile(l.Path)
	}
	switch {
	case err != nil:
		p.warn("%s cannot be read (%v); leaving it alone", l.Path, err)
		return false
	case !SameLauncher(l.Kind, existing, l.Content):
		p.warn("%s exists with other content; leaving it alone", l.Path)
		return false
	}
	return true
}
