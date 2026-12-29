// Package claudeshell tells which shell Claude Code runs a command with.
package claudeshell

import (
	"bytes"
	"runtime"
	"slices"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// Shell is the shell Claude Code runs the status-line command with, which
// decides how install has to quote it.
type Shell uint8

// The zero Shell is not valid, so that a caller has to choose one: a command
// quoted for the wrong shell breaks the user's status line.
const (
	// Bash is Git Bash on Windows and the shell everywhere else.
	Bash Shell = iota + 1
	// PowerShell is what Claude Code uses on Windows without Git Bash.
	PowerShell
)

// Detect reports the shell Claude Code uses on this system. getenv
// reads an environment variable, and should see the settings file's env
// through SettingsEnv; exists reports whether a file exists.
func Detect(getenv func(string) string, exists func(string) bool) Shell {
	return detectShell(runtime.GOOS, getenv, exists)
}

// SettingsEnv returns a getenv that reads the env object of settings first
// and getenv after, as Claude Code applies a settings file's env on top of
// the environment it starts in. Names match without regard to case, as they
// do on Windows, where the shell depends on them.
func SettingsEnv(settings []byte, getenv func(string) string) func(string) string {
	var env gjson.Result
	if body := bytes.TrimPrefix(settings, []byte(jsonedit.UTF8BOM)); gjson.ValidBytes(body) {
		env = gjson.GetBytes(body, "env")
	}
	return func(name string) string {
		value, found := "", false
		env.ForEach(func(key, v gjson.Result) bool {
			if strings.EqualFold(key.Str, name) && v.Type == gjson.String {
				value, found = v.Str, true
				return false
			}
			return true
		})
		if found {
			return value
		}
		return getenv(name)
	}
}

// detectShell follows Claude Code's own lookup. On Windows, Claude Code uses
// Git Bash when it finds one before it looks on PATH, or in the bin folder
// beside the folder that holds the first git.exe on PATH, and PowerShell
// otherwise.
func detectShell(goos string, getenv func(string) string, exists func(string) bool) Shell {
	if goos != "windows" {
		return Bash
	}
	if GitBashBeforePath(getenv, exists) || gitBashOnPath(getenv, exists) {
		return Bash
	}
	return PowerShell
}

// GitBashBeforePath reports whether Claude Code on Windows finds Git Bash
// before it looks on PATH: when CLAUDE_CODE_GIT_BASH_PATH names an existing
// bash or sh, or when Git Bash is at C:\Program Files\Git\bin\bash.exe or
// C:\Program Files (x86)\Git\bin\bash.exe. Claude Code passes over a
// CLAUDE_CODE_GIT_BASH_PATH that names anything else. getenv and exists are
// as Detect takes them.
func GitBashBeforePath(getenv func(string) string, exists func(string) bool) bool {
	if bash := getenv("CLAUDE_CODE_GIT_BASH_PATH"); isBashName(bash) && exists(bash) {
		return true
	}
	return slices.ContainsFunc(programFilesGitBash[:], exists)
}

// isBashName reports whether path names a shell Claude Code accepts in
// CLAUDE_CODE_GIT_BASH_PATH.
func isBashName(path string) bool {
	base := path[strings.LastIndexAny(path, `\/`)+1:]
	for _, name := range []string{"bash.exe", "sh.exe", "bash", "sh"} {
		if strings.EqualFold(base, name) {
			return true
		}
	}
	return false
}

// programFilesGitBash are where Claude Code looks for Git Bash before PATH,
// after CLAUDE_CODE_GIT_BASH_PATH. They are literal paths: Claude Code looks
// there whatever ProgramFiles says, and nowhere else, so a per-user install
// in %LOCALAPPDATA%\Programs\Git counts only through its git on PATH.
var programFilesGitBash = [...]string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files (x86)\Git\bin\bash.exe`}

// gitBashOnPath reports whether bash.exe is where Git for Windows keeps it
// for the first git.exe on PATH: in the bin folder beside the one that holds
// git.exe. Only that first git counts, as it does for Claude Code.
//
// Only absolute entries are searched. Claude Code resolves an entry such as
// cmd, \cmd or C:cmd against each session's own working directory, so what
// it leads to depends on where each session runs, which install cannot know.
// loadline doctor warns of such an entry that leads to a git.
//
// PATH is read as searchedEntries returns it, the same from any terminal.
func gitBashOnPath(getenv func(string) string, exists func(string) bool) bool {
	for _, entry := range searchedEntries(getenv, exists) {
		if !isWindowsAbs(entry) {
			continue
		}
		volume, rest := splitWindowsVolume(entry)
		if holdsGit(exists, volume, rest) {
			return bashBesideGit(exists, volume, rest)
		}
	}
	return false
}

// bashBesideGit reports whether bash.exe is in the bin folder beside the
// folder rest on volume, where Git for Windows keeps it for a git.exe there.
func bashBesideGit(exists func(string) bool, volume, rest string) bool {
	return exists(joinWindows(volume, rest, "..", "bin", "bash.exe"))
}

// RelativeGitEntries returns the entries of the Windows PATH that getenv
// reads which are not absolute, such as cmd, \cmd or D:cmd, and hold git.exe
// when resolved against workDir, in PATH's order. The shell detection skips
// them, since Claude Code resolves them against each session's own working
// directory. The list ends at the first absolute entry that holds git.exe
// among those the shell detection searches: Claude Code stops at the first
// git it finds, so it never reaches the entries after that one. Inside an
// MSYS shell the list leaves out the entries in front of the Windows PATH, as
// searchedEntries does. It returns nil when workDir is not an absolute
// Windows path.
func RelativeGitEntries(getenv func(string) string, exists func(string) bool, workDir string) []string {
	if !isWindowsAbs(workDir) {
		return nil
	}
	var entries []string
	for _, entry := range searchedEntries(getenv, exists) {
		if isWindowsAbs(entry) {
			if volume, rest := splitWindowsVolume(entry); holdsGit(exists, volume, rest) {
				return entries
			}
			continue
		}
		if volume, rest := resolveWindows(workDir, entry); holdsGit(exists, volume, rest) {
			entries = append(entries, entry)
		}
	}
	return entries
}

// searchedEntries returns the entries of the Windows PATH that getenv reads,
// as the shell detection searches them. Inside an MSYS shell, such as Git
// Bash, it leaves out the folders that shell puts in front of PATH for its
// own use. Among them is Git's mingw64\bin, with a git.exe that has no
// bin\bash.exe beside its folder, and a Claude Code started from PowerShell,
// cmd or the Start menu sees none of them. Without them, install and doctor
// answer for that Claude Code from whichever terminal they run in, and a
// status line written from Git Bash keeps working there.
//
// They are the entries before the end shellEntriesEnd finds, whichever shell
// or profile put them there. Where it finds none, as in a shell that shows
// nothing of the Windows PATH, they are msysFolders, wherever they stand.
//
// One of those folders whose git.exe has bash.exe beside it, as MSYS2's
// usr\bin has with git from pacman, stays: that git leads to the
// same bash from any terminal whose PATH holds the folder, and it is how
// Claude Code finds a bash on a machine whose only Git is MSYS2's. MSYS2's
// default shell does not show the Windows PATH, so it cannot tell such a
// machine from one whose Windows PATH lacks the folder; keeping it gives
// both the answer 0.1.0 gave.
func searchedEntries(getenv func(string) string, exists func(string) bool) []string {
	entries := pathEntries(getenv("PATH"))
	msystem := getenv("MSYSTEM")
	if msystem == "" {
		return entries
	}
	if end := shellEntriesEnd(entries, system32(getenv), exists); end > 0 {
		withBash := slices.DeleteFunc(entries[:end], func(entry string) bool { return !leadsToBash(exists, entry) })
		return slices.Concat(withBash, entries[end:])
	}
	own := msysFolders(msystem, entries, exists)
	return slices.DeleteFunc(entries, func(entry string) bool {
		if !isWindowsAbs(entry) {
			return false
		}
		folder := cleanWindows(entry)
		return slices.ContainsFunc(own, func(o string) bool { return strings.EqualFold(folder, o) }) &&
			!leadsToBash(exists, entry)
	})
}

// shellEntriesEnd returns how many of entries, from the first, MSYS shells
// put in front of the Windows PATH: those up to the last usr\bin that holds
// the MSYS runtime and has system32 after it. A shell puts its folders in
// front with its usr\bin last, and every Windows PATH holds System32. A shell
// started from another one has the other's folders behind its own, and a
// profile may put more in front, System32 among them, so the last such
// usr\bin counts and not the first System32. What stands between it and
// System32 stays: installers put folders there, as Scoop does with its
// git.exe for every user.
//
// It returns 0 when there is no such usr\bin.
//
// A Windows PATH that itself has such a usr\bin ahead of a System32 looks the
// same as a shell started from another one, so the entries before that
// usr\bin count as a shell's too.
func shellEntriesEnd(entries []string, system32 string, exists func(string) bool) int {
	beforeSystem32 := false
	for i, entry := range slices.Backward(entries) {
		if !isWindowsAbs(entry) {
			continue
		}
		folder := cleanWindows(entry)
		if strings.EqualFold(folder, system32) {
			beforeSystem32 = true
		}
		if !beforeSystem32 {
			continue
		}
		if _, ok := msysRoot(folder, exists); ok {
			return i + 1
		}
	}
	return 0
}

// system32 returns Windows' System32 folder, as cleanWindows writes it, under
// the SystemRoot that getenv reads, or under C:\Windows when that is not set
// to an absolute path.
func system32(getenv func(string) string) string {
	root := getenv("SystemRoot")
	if !isWindowsAbs(root) {
		root = `C:\Windows`
	}
	return cleanWindows(root + `\System32`)
}

// leadsToBash reports whether the folder that the PATH entry names holds
// git.exe with bash.exe where Git for Windows keeps it for that git.
func leadsToBash(exists func(string) bool, entry string) bool {
	if !isWindowsAbs(entry) {
		return false
	}
	volume, rest := splitWindowsVolume(entry)
	return holdsGit(exists, volume, rest) && bashBesideGit(exists, volume, rest)
}

// msysRuntime is the MSYS runtime, which every MSYS shell, Git Bash's among
// them, keeps in the usr\bin folder under its root.
const msysRuntime = "msys-2.0.dll"

// msysFolders returns the folders an MSYS shell puts in front of PATH for its
// own use, as cleanWindows writes them: the bin folder of the environment
// msystem names (mingw64\bin for MINGW64), usr\local\bin and usr\bin, under
// the shell's root. msystem is MSYSTEM, which every MSYS shell sets.
//
// The root is the folder above the first usr\bin among entries that holds
// the MSYS runtime, since the shell puts its own usr\bin ahead of the PATH
// it was started with. That finds it wherever Git for Windows is installed,
// and for MSYS2 too, which does not set EXEPATH as Git's own launcher does.
// It returns nil when no entry is such a folder.
func msysFolders(msystem string, entries []string, exists func(string) bool) []string {
	for _, entry := range entries {
		if !isWindowsAbs(entry) {
			continue
		}
		usrBin := cleanWindows(entry)
		if root, ok := msysRoot(usrBin, exists); ok {
			return []string{root + `\` + msystem + `\bin`, root + `\usr\local\bin`, usrBin}
		}
	}
	return nil
}

// msysRoot returns the folder an MSYS shell is installed in when folder, as
// cleanWindows writes it, is the usr\bin under it that holds the MSYS runtime,
// and whether it is.
func msysRoot(folder string, exists func(string) bool) (root string, found bool) {
	root, found = cutSuffixFold(folder, `\usr\bin`)
	return root, found && exists(folder+`\`+msysRuntime)
}

// cutSuffixFold returns s without suffix, matched without regard to case,
// and whether s ends with it.
func cutSuffixFold(s, suffix string) (before string, found bool) {
	if len(s) < len(suffix) || !strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return s, false
	}
	return s[:len(s)-len(suffix)], true
}

// holdsGit reports whether the folder rest on volume holds git.exe.
func holdsGit(exists func(string) bool, volume, rest string) bool {
	return exists(joinWindows(volume, rest, "git.exe"))
}

// pathEntries returns the folders the Windows PATH list names, without their
// quotes and surrounding spaces. It leaves out the entries that name none:
// empty ones, and those namesNoFolder finds.
func pathEntries(list string) []string {
	var entries []string
	for entry := range strings.SplitSeq(list, ";") {
		if entry = strings.TrimSpace(strings.Trim(entry, `"`)); entry != "" && !namesNoFolder(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}
