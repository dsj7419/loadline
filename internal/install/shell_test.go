package install_test

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

func TestDetectShell(t *testing.T) {
	windowsEnv := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\example\AppData\Local`,
		"PATH":              `C:\Windows\system32;"D:\Tools\Git\cmd";C:\Windows`,
	}
	tests := []struct {
		name  string
		goos  string
		env   map[string]string
		files []string
		want  install.Shell
	}{
		{name: "linux", goos: "linux", want: install.ShellBash},
		{name: "macOS", goos: "darwin", want: install.ShellBash},
		{name: "linux ignores Windows settings", goos: "linux", env: windowsEnv, want: install.ShellBash},
		{name: "windows without Git", goos: "windows", env: windowsEnv, want: install.ShellPowerShell},
		{
			name:  "windows with CLAUDE_CODE_GIT_BASH_PATH",
			goos:  "windows",
			env:   map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:\git\bin\bash.exe`},
			files: []string{`E:\git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with CLAUDE_CODE_GIT_BASH_PATH naming sh in any case",
			goos:  "windows",
			env:   map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:/git/bin/SH.EXE`},
			files: []string{`E:/git/bin/SH.EXE`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with CLAUDE_CODE_GIT_BASH_PATH naming bash without .exe",
			goos:  "windows",
			env:   map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:\msys\usr\bin\bash`},
			files: []string{`E:\msys\usr\bin\bash`},
			want:  install.ShellBash,
		},
		{
			name: "windows with CLAUDE_CODE_GIT_BASH_PATH naming a missing file",
			goos: "windows",
			env:  map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:\git\bin\bash.exe`},
			want: install.ShellPowerShell,
		},
		{
			name:  "windows with CLAUDE_CODE_GIT_BASH_PATH naming another shell",
			goos:  "windows",
			env:   map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:\tools\zsh.exe`},
			files: []string{`E:\tools\zsh.exe`},
			want:  install.ShellPowerShell,
		},
		{
			name:  "windows with an invalid CLAUDE_CODE_GIT_BASH_PATH but Git installed",
			goos:  "windows",
			env:   map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": `E:\nowhere\bash.exe`, "ProgramFiles": `C:\Program Files`},
			files: []string{`C:\Program Files\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git in Program Files",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`C:\Program Files\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with 32-bit Git",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`C:\Program Files (x86)\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git in Program Files, whatever ProgramFiles says",
			goos:  "windows",
			env:   map[string]string{"ProgramFiles": `D:\Program Files`, "ProgramFiles(x86)": `D:\Program Files (x86)`},
			files: []string{`C:\Program Files\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			// Claude Code looks only at the literal C:\Program Files\Git and
			// C:\Program Files (x86)\Git before PATH, not where ProgramFiles
			// points.
			name:  "windows with Git only under a ProgramFiles on another drive",
			goos:  "windows",
			env:   map[string]string{"ProgramFiles": `D:\Program Files`},
			files: []string{`D:\Program Files\Git\bin\bash.exe`},
			want:  install.ShellPowerShell,
		},
		{
			// Claude Code looks only at the literal C:\Program Files\Git and
			// C:\Program Files (x86)\Git before PATH, so a per-user install
			// counts only through its git on PATH, as its installer puts it.
			name:  "windows with Git installed for the user but not on PATH",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`C:\Users\example\AppData\Local\Programs\Git\bin\bash.exe`},
			want:  install.ShellPowerShell,
		},
		{
			name:  "windows with Git on PATH",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`D:\Tools\Git\cmd\git.exe`, `D:\Tools\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with git on PATH but no bash beside it",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`D:\Tools\Git\cmd\git.exe`},
			want:  install.ShellPowerShell,
		},
		{
			name: "windows where only the first git on PATH counts",
			goos: "windows",
			env:  map[string]string{"PATH": `D:\Tools\Git\cmd;E:\Git\cmd`},
			files: []string{
				`D:\Tools\Git\cmd\git.exe`,
				`E:\Git\cmd\git.exe`, `E:\Git\bin\bash.exe`,
			},
			want: install.ShellPowerShell,
		},
		{
			name: "windows skips a root-relative PATH entry for the next git, with bash beside it",
			goos: "windows",
			env:  map[string]string{"PATH": `\cmd;D:\Tools\Git\cmd`},
			files: []string{
				`\cmd\git.exe`, `\bin\bash.exe`,
				`D:\Tools\Git\cmd\git.exe`, `D:\Tools\Git\bin\bash.exe`,
			},
			want: install.ShellBash,
		},
		{
			name: "windows skips a root-relative PATH entry for the next git, without bash beside it",
			goos: "windows",
			env:  map[string]string{"PATH": `\cmd;D:\Tools\Git\cmd`},
			files: []string{
				`\cmd\git.exe`, `\bin\bash.exe`,
				`D:\Tools\Git\cmd\git.exe`,
			},
			want: install.ShellPowerShell,
		},
		{
			name:  "windows skips a deeper root-relative PATH entry",
			goos:  "windows",
			env:   map[string]string{"PATH": `\Tools\Git\cmd`},
			files: []string{`\Tools\Git\cmd\git.exe`, `\Tools\Git\bin\bash.exe`},
			want:  install.ShellPowerShell,
		},
		{
			// Git is there when the entry is read from the root of the
			// current drive, and when it is read as it is written.
			name: "windows skips a relative PATH entry",
			goos: "windows",
			env:  map[string]string{"PATH": `Tools\Git\cmd`},
			files: []string{
				`Tools\Git\cmd\git.exe`, `Tools\Git\bin\bash.exe`,
				`\Tools\Git\cmd\git.exe`, `\Tools\Git\bin\bash.exe`,
			},
			want: install.ShellPowerShell,
		},
		{
			// Git is there when the root is the folder current on D:, and
			// when the entry is read as it is written.
			name: "windows skips a drive-relative PATH entry",
			goos: "windows",
			env:  map[string]string{"PATH": `D:Tools\Git\cmd`},
			files: []string{
				`D:Tools\Git\cmd\git.exe`, `D:Tools\Git\bin\bash.exe`,
				`D:\Tools\Git\cmd\git.exe`, `D:\Tools\Git\bin\bash.exe`,
			},
			want: install.ShellPowerShell,
		},
		{
			name:  "windows with git at the root of a drive on PATH",
			goos:  "windows",
			env:   map[string]string{"PATH": `E:\`},
			files: []string{`E:\git.exe`, `E:\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git on a share on PATH",
			goos:  "windows",
			env:   map[string]string{"PATH": `\\host\share\Git\cmd\`},
			files: []string{`\\host\share\Git\cmd\git.exe`, `\\host\share\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		// Windows takes a drive letter in either case, from a to z.
		{
			name:  "windows with Git on PATH on drive a:",
			goos:  "windows",
			env:   map[string]string{"PATH": `a:\Git\cmd`},
			files: []string{`a:\Git\cmd\git.exe`, `a:\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git on PATH on drive z:",
			goos:  "windows",
			env:   map[string]string{"PATH": `z:\Git\cmd`},
			files: []string{`z:\Git\cmd\git.exe`, `z:\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git on PATH on drive A:",
			goos:  "windows",
			env:   map[string]string{"PATH": `A:\Git\cmd`},
			files: []string{`A:\Git\cmd\git.exe`, `A:\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git on PATH on drive Z:",
			goos:  "windows",
			env:   map[string]string{"PATH": `Z:\Git\cmd`},
			files: []string{`Z:\Git\cmd\git.exe`, `Z:\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with Git on PATH under a path with the long-path prefix",
			goos:  "windows",
			env:   map[string]string{"PATH": `\\?\C:\Tools\Git\cmd`},
			files: []string{`\\?\C:\Tools\Git\cmd\git.exe`, `\\?\C:\Tools\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows resolves dots in a PATH entry as Windows does",
			goos:  "windows",
			env:   map[string]string{"PATH": `D:/Tools/Git/mingw64/../cmd/.`},
			files: []string{`D:\Tools\Git\cmd\git.exe`, `D:\Tools\Git\bin\bash.exe`},
			want:  install.ShellBash,
		},
		{
			name:  "windows with bash only somewhere unknown",
			goos:  "windows",
			env:   windowsEnv,
			files: []string{`C:\msys64\usr\bin\bash.exe`},
			want:  install.ShellPowerShell,
		},
		{
			// Outside an MSYS shell, Git's own folders on PATH are where
			// the user put them, and the first git counts as it is.
			name: "windows outside an MSYS shell, with Git's mingw64 folder first on PATH",
			goos: "windows",
			env:  map[string]string{"PATH": `D:\Git\mingw64\bin;D:\Git\usr\bin;D:\Git\cmd`},
			files: []string{
				`D:\Git\mingw64\bin\git.exe`, `D:\Git\usr\bin\msys-2.0.dll`,
				`D:\Git\cmd\git.exe`, `D:\Git\bin\bash.exe`,
			},
			want: install.ShellPowerShell,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(key string) string { return tt.env[key] }
			exists := func(path string) bool {
				for _, f := range tt.files {
					if f == path {
						return true
					}
				}
				return false
			}

			if got := install.DetectShellOn(tt.goos, getenv, exists); got != tt.want {
				t.Errorf("detectShell = %d, want %d", got, tt.want)
			}
		})
	}
}

// userGit is where Git for Windows installs without administrator rights.
const userGit = `C:\Users\example\AppData\Local\Programs\Git`

// gitForWindows are the files of a Git for Windows at root that the shell
// detection may look for: its git.exe in cmd, bin, mingw64\bin and
// mingw64\libexec\git-core, its bash.exe in bin and usr\bin, and the MSYS
// runtime beside the latter.
func gitForWindows(root string) []string {
	return []string{
		root + `\cmd\git.exe`,
		root + `\bin\git.exe`, root + `\bin\bash.exe`,
		root + `\mingw64\bin\git.exe`, root + `\mingw64\libexec\git-core\git.exe`,
		root + `\usr\bin\bash.exe`, root + `\usr\bin\msys-2.0.dll`,
	}
}

// inGitBash is the environment a program started from Git Bash, which runs
// from the Git for Windows at root, sees when every other terminal starts it
// with windowsPath: the folders Git Bash puts in front of PATH, and behind
// it, written as Windows paths, and the variables Git Bash sets.
func inGitBash(root, windowsPath string) map[string]string {
	return map[string]string{
		"MSYSTEM": "MINGW64",
		"EXEPATH": root + `\bin`,
		"PATH": `C:\Users\example\bin;` + root + `\mingw64\bin;` + root + `\usr\local\bin;` + root + `\usr\bin;` +
			windowsPath + `;` + root + `\usr\bin\vendor_perl;` + root + `\usr\bin\core_perl`,
	}
}

// msys2WithGit are the files of an MSYS2 in C:\msys64 with git installed
// through pacman: its git.exe in usr\bin, which has bash.exe in the folder
// that the bin beside it names, and the MSYS runtime.
var msys2WithGit = []string{`C:\msys64\usr\bin\git.exe`, `C:\msys64\usr\bin\bash.exe`, `C:\msys64\usr\bin\msys-2.0.dll`}

// inMSYS2 is the environment a program started from an MSYS2 UCRT64 shell
// that inherits the Windows PATH, windowsPath, sees.
func inMSYS2(windowsPath string) map[string]string {
	return map[string]string{
		"MSYSTEM": "UCRT64",
		"PATH":    `C:\msys64\ucrt64\bin;C:\msys64\usr\local\bin;C:\msys64\usr\bin;` + windowsPath,
	}
}

// inMSYS2Default is the environment a program started from MSYS2's default
// shell sees, whatever the Windows PATH holds: MSYS2's own folders and a
// minimal Windows PATH of system folders.
var inMSYS2Default = map[string]string{
	"MSYSTEM": "MSYS",
	"PATH": `C:\msys64\usr\local\bin;C:\msys64\usr\bin;C:\msys64\usr\bin;` +
		`C:\Windows\System32;C:\Windows;C:\Windows\System32\Wbem;C:\Windows\System32\WindowsPowerShell\v1.0\`,
}

// onWindowsDisk reports whether one of files exists, matching names without
// regard to case, as Windows does.
func onWindowsDisk(files []string) func(string) bool {
	return func(path string) bool {
		return slices.ContainsFunc(files, func(file string) bool { return strings.EqualFold(file, path) })
	}
}

// Git Bash, and any other MSYS shell, puts folders of its own in front of
// PATH, among them one with a git.exe and no bin\bash.exe beside it. Install
// and doctor, typed there or run through Claude Code's own Bash tool, must
// choose the shell that every other terminal, and 0.1.0, chooses on the same
// machine: a status line quoted for one shell is a syntax error under the
// other.
func TestDetectShell_TheTerminalInstallRunsInDoesNotChangeTheShell(t *testing.T) {
	const windowsPath = `C:\Windows\system32;C:\Windows`
	userGitPath := windowsPath + `;` + userGit + `\cmd`
	withoutExePath := inGitBash(userGit, userGitPath)
	delete(withoutExePath, "EXEPATH")
	gitBashInGitBash := inGitBash(userGit, inGitBash(userGit, userGitPath)["PATH"])
	spelledOtherwise := inGitBash(userGit, userGitPath)
	spelledOtherwise["PATH"] = `c:/users/example/appdata/local/programs/git/MINGW64/BIN/;` +
		`C:/Users/Example/AppData/Local/Programs/Git/usr/local/bin/;C:\USERS\EXAMPLE\APPDATA\LOCAL\PROGRAMS\GIT\USR\BIN\\;` + userGitPath
	onARM64 := map[string]string{
		"MSYSTEM": "CLANGARM64",
		"PATH":    userGit + `\clangarm64\bin;` + userGit + `\usr\local\bin;` + userGit + `\usr\bin;` + userGitPath,
	}
	msys2UsrBinPath := windowsPath + `;C:\msys64\usr\bin`
	tests := []struct {
		name  string
		files []string
		// windowsPath is PATH as PowerShell, cmd and the Start menu start
		// a program with, and msys the environment of the same program
		// started from an MSYS shell.
		windowsPath string
		msys        map[string]string
		want        install.Shell
	}{
		{
			name:        "Git installed for the user, with its cmd folder later on PATH",
			files:       gitForWindows(userGit),
			windowsPath: userGitPath,
			msys:        inGitBash(userGit, userGitPath),
			want:        install.ShellBash,
		},
		{
			name:        "Git installed for the user, with its Unix tools on PATH as well",
			files:       gitForWindows(userGit),
			windowsPath: userGitPath + `;` + userGit + `\mingw64\bin;` + userGit + `\usr\bin`,
			msys:        inGitBash(userGit, userGitPath+`;`+userGit+`\mingw64\bin;`+userGit+`\usr\bin`),
			want:        install.ShellBash,
		},
		{
			name:        "a portable Git on another drive, with its bin folder on PATH",
			files:       gitForWindows(`D:\PortableGit`),
			windowsPath: windowsPath + `;D:\PortableGit\bin`,
			msys:        inGitBash(`D:\PortableGit`, windowsPath+`;D:\PortableGit\bin`),
			want:        install.ShellBash,
		},
		{
			name:        "Git installed for the user, not on PATH",
			files:       gitForWindows(userGit),
			windowsPath: windowsPath,
			msys:        inGitBash(userGit, windowsPath),
			want:        install.ShellPowerShell,
		},
		{
			name:        "Git Bash without EXEPATH",
			files:       gitForWindows(userGit),
			windowsPath: userGitPath,
			msys:        withoutExePath,
			want:        install.ShellBash,
		},
		{
			name:        "Git Bash started from Git Bash",
			files:       gitForWindows(userGit),
			windowsPath: userGitPath,
			msys:        gitBashInGitBash,
			want:        install.ShellBash,
		},
		{
			name:        "Git Bash's folders written with other slashes, case and trailing separators",
			files:       gitForWindows(userGit),
			windowsPath: userGitPath,
			msys:        spelledOtherwise,
			want:        install.ShellBash,
		},
		{
			name:        "Git Bash on ARM64, whose environment is CLANGARM64",
			files:       append(gitForWindows(userGit), userGit+`\clangarm64\bin\git.exe`),
			windowsPath: userGitPath,
			msys:        onARM64,
			want:        install.ShellBash,
		},
		{
			// MSYS2's own git, in usr\bin, has bash.exe in the folder that
			// the bin beside it names, so Claude Code uses that bash.
			name:        "MSYS2 alone, its git from pacman, its usr\\bin on the Windows PATH",
			files:       msys2WithGit,
			windowsPath: msys2UsrBinPath,
			msys:        inMSYS2(msys2UsrBinPath),
			want:        install.ShellBash,
		},
		{
			name:        "the same, in MSYS2's default shell, which shows a minimal Windows PATH",
			files:       msys2WithGit,
			windowsPath: msys2UsrBinPath,
			msys:        inMSYS2Default,
			want:        install.ShellBash,
		},
		{
			name:        "MSYS2 with its MinGW git, beside a Git for Windows installed for the user",
			files:       append([]string{`C:\msys64\ucrt64\bin\git.exe`, `C:\msys64\usr\bin\bash.exe`, `C:\msys64\usr\bin\msys-2.0.dll`}, gitForWindows(userGit)...),
			windowsPath: userGitPath,
			msys:        inMSYS2(userGitPath),
			want:        install.ShellBash,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exists := onWindowsDisk(tt.files)

			fromWindows := install.DetectShellOn("windows", func(name string) string {
				if name == "PATH" {
					return tt.windowsPath
				}
				return ""
			}, exists)
			fromMSYS := install.DetectShellOn("windows", func(name string) string { return tt.msys[name] }, exists)

			if fromWindows != tt.want {
				t.Errorf("typed in PowerShell, install chose shell %d, want %d", fromWindows, tt.want)
			}
			if fromMSYS != fromWindows {
				t.Errorf("typed in an MSYS shell, install chose shell %d, and typed in PowerShell shell %d, on one machine",
					fromMSYS, fromWindows)
			}
		})
	}
}

// behindGitLauncher is the PATH that Git's own launcher, bin\bash.exe of the
// Git for Windows at root, starts bash with when windowsPath is the PATH it
// was started with. A login shell then puts its folders in front of these.
func behindGitLauncher(root, windowsPath string) string {
	return root + `\mingw64\bin;` + root + `\usr\bin;C:\Users\example\bin;` + windowsPath
}

// scoopShims is where Scoop keeps the shims of the programs it installs for
// every user. It puts the folder in front of the machine's PATH, so ahead of
// System32, and its git.exe has no bash.exe beside it.
const scoopShims = `C:\ProgramData\scoop\shims`

// One machine gets one answer: the one for a Claude Code started from
// PowerShell, cmd or the Start menu, whether install is typed there or in an
// MSYS shell. The rows whose two answers differ are the machines that look,
// from inside the shell, like another one.
func TestDetectShell_OneMachineOneAnswer(t *testing.T) {
	const (
		windowsPath = `C:\Windows\system32;C:\Windows`
		gitPath     = windowsPath + `;` + userGit + `\cmd`
		mingwFirst  = windowsPath + `;` + userGit + `\mingw64\bin;` + userGit + `\cmd`
		mingwAhead  = userGit + `\mingw64\bin;` + userGit + `\cmd;` + windowsPath
		unixTools   = gitPath + `;` + userGit + `\mingw64\bin;` + userGit + `\usr\bin`
		portableGit = `D:\PortableGit`
		msys2Path   = windowsPath + `;C:\msys64\usr\bin`
		shimsAhead  = scoopShims + `;` + gitPath
		hiddenShims = scoopShims + `;` + userGit + `\usr\bin;` + gitPath
		profileGit  = `C:\Tools\minimal-git`
	)
	perUser := gitForWindows(userGit)
	withMSYS2 := append(gitForWindows(userGit), `C:\msys64\usr\bin\bash.exe`, `C:\msys64\usr\bin\msys-2.0.dll`)
	withShims := append(gitForWindows(userGit), scoopShims+`\git.exe`)
	onlyPath := func(path string) map[string]string { return map[string]string{"MSYSTEM": "MINGW64", "PATH": path} }
	inFront := func(folder string, env map[string]string) map[string]string {
		return onlyPath(folder + `;` + env["PATH"])
	}
	system32InFront := inFront(`C:\Windows\System32\`, inGitBash(userGit, gitPath))

	tests := []struct {
		name        string
		files       []string
		windowsPath string
		msys        map[string]string
		want        install.Shell
		// wantInShell is the answer inside the MSYS shell where it differs
		// from want, the answer everywhere else.
		wantInShell install.Shell
	}{
		{
			name:        "Git installed for the user, its cmd folder on PATH",
			files:       perUser,
			windowsPath: gitPath,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, gitPath)),
			want:        install.ShellBash,
		},
		{
			name:        "the same, in a Git Bash that is not a login shell",
			files:       perUser,
			windowsPath: gitPath,
			msys:        onlyPath(behindGitLauncher(userGit, gitPath)),
			want:        install.ShellBash,
		},
		{
			// git puts the folder of its own commands in front of the rest,
			// and that folder holds a git.exe too.
			name:        "the same, from a git alias",
			files:       perUser,
			windowsPath: gitPath,
			msys:        onlyPath(userGit + `\mingw64\libexec\git-core;` + behindGitLauncher(userGit, gitPath)),
			want:        install.ShellBash,
		},
		{
			name:        "Git installed for the user, its Unix tools on PATH as well",
			files:       perUser,
			windowsPath: unixTools,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, unixTools)),
			want:        install.ShellBash,
		},
		{
			name:        "Git's mingw64\\bin put ahead of its cmd on PATH, behind System32",
			files:       perUser,
			windowsPath: mingwFirst,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, mingwFirst)),
			want:        install.ShellPowerShell,
		},
		{
			name:        "Git's mingw64\\bin and cmd put ahead of System32",
			files:       perUser,
			windowsPath: mingwAhead,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, mingwAhead)),
			want:        install.ShellPowerShell,
		},
		{
			name:        "Git Bash on ARM64, whose environment is CLANGARM64",
			files:       append(gitForWindows(userGit), userGit+`\clangarm64\bin\git.exe`),
			windowsPath: gitPath,
			msys: map[string]string{
				"MSYSTEM": "CLANGARM64",
				"PATH":    userGit + `\clangarm64\bin;` + userGit + `\usr\local\bin;` + userGit + `\usr\bin;` + gitPath,
			},
			want: install.ShellBash,
		},
		{
			name:        "a portable Git, not on PATH",
			files:       gitForWindows(portableGit),
			windowsPath: windowsPath,
			msys:        inGitBash(portableGit, behindGitLauncher(portableGit, windowsPath)),
			want:        install.ShellPowerShell,
		},
		{
			name:        "a portable Git, its cmd folder on PATH",
			files:       gitForWindows(portableGit),
			windowsPath: windowsPath + `;` + portableGit + `\cmd`,
			msys:        inGitBash(portableGit, behindGitLauncher(portableGit, windowsPath+`;`+portableGit+`\cmd`)),
			want:        install.ShellBash,
		},
		{
			name:        "an MSYS2 shell started from Git Bash",
			files:       withMSYS2,
			windowsPath: gitPath,
			msys:        inMSYS2(inGitBash(userGit, gitPath)["PATH"]),
			want:        install.ShellBash,
		},
		{
			name:        "Git Bash started from an MSYS2 shell",
			files:       withMSYS2,
			windowsPath: gitPath,
			msys:        inGitBash(userGit, inMSYS2(gitPath)["PATH"]),
			want:        install.ShellBash,
		},
		{
			name:        "Scoop's shims for every user ahead of System32, Git installed for the user behind it",
			files:       withShims,
			windowsPath: shimsAhead,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, shimsAhead)),
			want:        install.ShellPowerShell,
		},
		{
			// Neither a usr\bin without the MSYS runtime nor another
			// program's folder that holds a copy of it is a shell's own.
			name:        "the same, with folders that only resemble an MSYS usr\\bin between the two",
			files:       append(gitForWindows(userGit), scoopShims+`\git.exe`, `C:\Tools\sync\bin\msys-2.0.dll`),
			windowsPath: scoopShims + `;C:\Tools\unix\usr\bin;C:\Tools\sync\bin;` + gitPath,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, scoopShims+`;C:\Tools\unix\usr\bin;C:\Tools\sync\bin;`+gitPath)),
			want:        install.ShellPowerShell,
		},
		{
			name:        "System32 put in front of PATH by .bashrc",
			files:       perUser,
			windowsPath: gitPath,
			msys:        system32InFront,
			want:        install.ShellBash,
		},
		{
			name:        "the same, in a Git Bash started from Git Bash",
			files:       perUser,
			windowsPath: gitPath,
			msys:        inFront(`C:\Windows\System32\`, inGitBash(userGit, system32InFront["PATH"])),
			want:        install.ShellBash,
		},
		{
			name:        "a git without bash put in front of PATH by .bashrc",
			files:       append(gitForWindows(userGit), profileGit+`\git.exe`),
			windowsPath: gitPath,
			msys:        inFront(profileGit, inGitBash(userGit, gitPath)),
			want:        install.ShellBash,
		},
		{
			// A user's PATH that was saved with the machine's in it names
			// System32 a second time.
			name:        "System32 twice on PATH, Git's usr\\bin between them, its cmd before",
			files:       perUser,
			windowsPath: gitPath + `;` + userGit + `\usr\bin;` + windowsPath,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, gitPath+`;`+userGit+`\usr\bin;`+windowsPath)),
			want:        install.ShellBash,
		},
		{
			name:        "System32 twice on PATH, Git's usr\\bin between them, its cmd after",
			files:       perUser,
			windowsPath: windowsPath + `;` + userGit + `\usr\bin;` + gitPath,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, windowsPath+`;`+userGit+`\usr\bin;`+gitPath)),
			want:        install.ShellBash,
		},
		{
			// PATH names no System32 that can be found, so the shell's own
			// folders are those of the first MSYS usr\bin, Git's, not those
			// of the MSYS2 that PATH holds as well.
			name:        "%SystemRoot% not expanded on PATH, with Git's cmd and MSYS2's usr\\bin",
			files:       withMSYS2,
			windowsPath: `%SystemRoot%\system32;` + userGit + `\cmd;C:\msys64\usr\bin`,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, `%SystemRoot%\system32;`+userGit+`\cmd;C:\msys64\usr\bin`)),
			want:        install.ShellBash,
		},
		{
			name:        "MSYS2 alone, its git from pacman, its usr\\bin on PATH",
			files:       msys2WithGit,
			windowsPath: msys2Path,
			msys:        inMSYS2(msys2Path),
			want:        install.ShellBash,
		},
		{
			name:        "the same, in MSYS2's default shell, which shows a minimal PATH",
			files:       msys2WithGit,
			windowsPath: msys2Path,
			msys:        inMSYS2Default,
			want:        install.ShellBash,
		},
		{
			name:        "the same, with MSYS2_PATH_TYPE=strict, which shows nothing of PATH",
			files:       msys2WithGit,
			windowsPath: msys2Path,
			msys:        onlyPath(`C:\msys64\mingw64\bin;C:\msys64\usr\local\bin;C:\msys64\usr\bin;C:\msys64\usr\bin`),
			want:        install.ShellBash,
		},
		{
			// MSYS2's default shell cannot tell this machine from the one
			// above, so it gives the answer that is right there.
			name:        "MSYS2 alone, its git from pacman, not on PATH",
			files:       msys2WithGit,
			windowsPath: windowsPath,
			msys:        inMSYS2Default,
			want:        install.ShellPowerShell,
			wantInShell: install.ShellBash,
		},
		{
			// That shell does not show the folder the user's Git is in.
			name:        "Git installed for the user, in MSYS2's default shell",
			files:       withMSYS2,
			windowsPath: gitPath,
			msys:        inMSYS2Default,
			want:        install.ShellBash,
			wantInShell: install.ShellPowerShell,
		},
		{
			// PATH itself has a usr\bin of Git's ahead of System32, as a
			// shell started from another one has, so what stands before it
			// counts as a shell's own and the shims are passed over.
			name:        "Scoop's shims and then Git's usr\\bin ahead of System32, Git's cmd behind it",
			files:       withShims,
			windowsPath: hiddenShims,
			msys:        inGitBash(userGit, behindGitLauncher(userGit, hiddenShims)),
			want:        install.ShellPowerShell,
			wantInShell: install.ShellBash,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exists := onWindowsDisk(tt.files)
			wantInShell := tt.wantInShell
			if wantInShell == 0 {
				wantInShell = tt.want
			}

			fromWindows := install.DetectShellOn("windows", readsPath(tt.windowsPath), exists)
			fromMSYS := install.DetectShellOn("windows", func(name string) string { return tt.msys[name] }, exists)

			if fromWindows != tt.want {
				t.Errorf("typed in PowerShell, install chose shell %d, want %d", fromWindows, tt.want)
			}
			if fromMSYS != wantInShell {
				t.Errorf("typed in the MSYS shell, install chose shell %d, want %d", fromMSYS, wantInShell)
			}
		})
	}
}

// readsPath is the environment of a program that PowerShell, cmd or the Start
// menu starts with path as PATH.
func readsPath(path string) func(string) string {
	return func(name string) string {
		if name == "PATH" {
			return path
		}
		return ""
	}
}

// The folders an MSYS shell puts in front of PATH are told from the ones PATH
// had by the System32 after them, however PATH spells it. Here Git's
// mingw64\bin is ahead of its cmd on the Windows PATH too, so the answer is
// PowerShell, and Git Bash where System32 is not found.
func TestDetectShell_InAnMSYSShellFindsSystem32(t *testing.T) {
	tests := []struct {
		name       string
		systemRoot string
		system32   string
		want       install.Shell
	}{
		{name: "as Windows writes it", systemRoot: `C:\Windows`, system32: `C:\Windows\System32`, want: install.ShellPowerShell},
		{name: "in another case", systemRoot: `C:\WINDOWS`, system32: `c:\windows\SYSTEM32`, want: install.ShellPowerShell},
		{name: "with slashes and one at the end", systemRoot: `C:\Windows`, system32: `C:/Windows/System32/`, want: install.ShellPowerShell},
		{name: "in quotes", systemRoot: `C:\Windows`, system32: `"C:\Windows\System32\"`, want: install.ShellPowerShell},
		{name: "Windows on another drive", systemRoot: `D:\Windows\`, system32: `D:\Windows\System32`, want: install.ShellPowerShell},
		{name: "SystemRoot not set", system32: `C:\Windows\System32`, want: install.ShellPowerShell},
		{name: "SystemRoot relative", systemRoot: `Windows`, system32: `C:\Windows\System32`, want: install.ShellPowerShell},
		{name: "SystemRoot without a drive", systemRoot: `\Windows`, system32: `C:\Windows\System32`, want: install.ShellPowerShell},
		{name: "another drive's System32", systemRoot: `C:\Windows`, system32: `D:\Windows\System32`, want: install.ShellBash},
		{name: "a variable left in it", systemRoot: `C:\Windows`, system32: `%SystemRoot%\System32`, want: install.ShellBash},
		{name: "Sysnative", systemRoot: `C:\Windows`, system32: `C:\Windows\Sysnative`, want: install.ShellBash},
		{name: "a folder below it", systemRoot: `C:\Windows`, system32: `C:\Windows\System32\Wbem`, want: install.ShellBash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := inGitBash(userGit, tt.system32+`;`+userGit+`\mingw64\bin;`+userGit+`\cmd`)
			env["SystemRoot"] = tt.systemRoot

			got := install.DetectShellOn("windows", func(name string) string { return env[name] }, onWindowsDisk(gitForWindows(userGit)))

			if got != tt.want {
				t.Errorf("install chose shell %d, want %d", got, tt.want)
			}
		})
	}
}

// A machine whose only Git is MSYS2's, from pacman, and whose Windows PATH
// does not hold MSYS2's folders: Claude Code started from PowerShell finds
// no git there and uses PowerShell. Inside MSYS2's default shell the Windows
// PATH is not visible, so this machine and the one whose Windows PATH holds
// C:\msys64\usr\bin, where Claude Code uses MSYS2's bash, look the same from
// there, and one of them must get the other's answer. Install keeps the
// answer 0.1.0 gave: MSYS2's git, with bash beside it, counts.
func TestDetectShell_InsideMSYS2ItsOwnGitCountsAsIn010(t *testing.T) {
	const windowsPath = `C:\Windows\system32;C:\Windows`
	exists := onWindowsDisk(msys2WithGit)
	fromWindows := install.DetectShellOn("windows", func(name string) string {
		if name == "PATH" {
			return windowsPath
		}
		return ""
	}, exists)
	if fromWindows != install.ShellPowerShell {
		t.Errorf("typed in PowerShell, install chose shell %d, want PowerShell (%d)", fromWindows, install.ShellPowerShell)
	}
	for name, env := range map[string]map[string]string{
		"MSYS2's default shell":                         inMSYS2Default,
		"a UCRT64 shell that inherits the Windows PATH": inMSYS2(windowsPath),
	} {
		t.Run(name, func(t *testing.T) {
			if got := install.DetectShellOn("windows", func(name string) string { return env[name] }, exists); got != install.ShellBash {
				t.Errorf("install chose shell %d, want Git Bash (%d), as 0.1.0 did", got, install.ShellBash)
			}
		})
	}
}

// A working status line in the Git Bash form, which install wrote before,
// must survive an upgrade typed in an MSYS shell: Git Bash, or Claude Code's
// own Bash tool, where 0.1.0 wrote it so too, and MSYS2's shell on a machine
// whose only Git is MSYS2's, with its usr\bin on the Windows PATH. Rewritten
// into the PowerShell form, it is a syntax error under the bash Claude Code
// uses.
func TestPlan_AnUpgradeTypedInAnMSYSShellKeepsTheWorkingStatusLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		env   map[string]string
	}{
		{
			name:  "Git Bash, Git installed for the user",
			files: gitForWindows(userGit),
			env:   inGitBash(userGit, `C:\Windows\system32;C:\Windows;`+userGit+`\cmd`),
		},
		{
			name:  "MSYS2's shell, MSYS2 the only Git, its usr\\bin on the Windows PATH",
			files: msys2WithGit,
			env: map[string]string{
				"MSYSTEM": "UCRT64",
				"PATH": `C:\msys64\ucrt64\bin;C:\msys64\usr\local\bin;C:\msys64\usr\bin;C:\msys64\usr\bin;` +
					`C:\Windows\system32;C:\Windows;C:\msys64\usr\bin`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const exe = "C:/Users/example/AppData/Local/loadline/bin/loadline.exe"
			working := `"` + exe + `" tap | ~/.claude/statusline.sh`
			settings := []byte(`{"statusLine": {"type": "command", "command": ` + jsonQuote(t, working) + `}}`)
			shell := install.DetectShellOn("windows", install.SettingsEnv(settings, func(name string) string { return tc.env[name] }),
				onWindowsDisk(tc.files))

			out, _, _ := plan(t, settings, install.Options{Exe: exe, Port: 8289, Token: "token", Shell: shell})

			if got := statusCommand(t, out); got != working {
				t.Errorf("install made the status line %q, want it left as %q", got, working)
			}
		})
	}
}

// Windows reads a doubled separator after a share's host as one, so a PATH
// entry that has one still names that share, and the Git Bash for its git
// is one folder up within the share, not below the entry.
func TestDetectShell_ReadsADoubledSeparatorAfterAShareHostAsOne(t *testing.T) {
	files := []string{`\\host\share\Git\cmd\git.exe`, `\\host\share\Git\bin\bash.exe`}
	getenv := func(key string) string {
		if key == "PATH" {
			return `\\host\\share\Git\cmd`
		}
		return ""
	}
	exists := func(path string) bool { return slices.Contains(files, oneSeparatorEach(path)) }

	if got := install.DetectShellOn("windows", getenv, exists); got != install.ShellBash {
		t.Errorf("detectShell = %d, want %d (Git Bash)", got, install.ShellBash)
	}
}

// oneSeparatorEach reads the Windows path p as Windows does: after the two
// separators that open a share, each run of separators counts as one.
func oneSeparatorEach(p string) string {
	if len(p) < 2 {
		return p
	}
	rest := p[2:]
	for strings.Contains(rest, `\\`) {
		rest = strings.ReplaceAll(rest, `\\`, `\`)
	}
	return p[:2] + rest
}

// noFolderEntries are PATH entries that open as a share does but name no
// host, or no share on one, so none of them names a folder.
var noFolderEntries = []string{`\\`, `//`, `\/`, `\\\`, `\\host`, `\\host\`, `//host/`, `\\host\\`, `\\\host\share`}

// asksForNoFile reports whether the Windows path p opens as a share does but
// names no file on one: the host or the share is missing, and what p goes on
// with stands in its place. Windows cannot find such a file, and may search
// the network for the host of \\host\git.exe for seconds before it says so.
func asksForNoFile(p string) bool {
	p = strings.ReplaceAll(p, "/", `\`)
	if !strings.HasPrefix(p, `\\`) {
		return false
	}
	parts := strings.Split(oneSeparatorEach(p)[2:], `\`)
	return len(parts) < 3 || parts[0] == ""
}

// No git can be in an entry that names no folder, so the first git on PATH is
// one in a later entry, and install does not ask Windows for a file in it.
func TestDetectShell_SkipsAPathEntryThatNamesNoFolder(t *testing.T) {
	files := []string{`D:\Tools\Git\cmd\git.exe`, `D:\Tools\Git\bin\bash.exe`}
	for _, entry := range noFolderEntries {
		t.Run(entry, func(t *testing.T) {
			getenv := func(key string) string {
				return map[string]string{"PATH": entry + `;D:\Tools\Git\cmd`}[key]
			}
			exists := func(path string) bool {
				if asksForNoFile(path) {
					t.Errorf("detectShell looked for %q, want it to skip the entry %q", path, entry)
				}
				return slices.Contains(files, path)
			}

			if got := install.DetectShellOn("windows", getenv, exists); got != install.ShellBash {
				t.Errorf("detectShell = %d, want %d (Git Bash)", got, install.ShellBash)
			}
		})
	}
}

func TestDetectShell_ReadsTheSettingsEnvFirst(t *testing.T) {
	const bash = `E:\git\bin\bash.exe`
	exists := func(path string) bool { return path == bash }
	tests := []struct {
		name     string
		settings string
		process  map[string]string
		want     install.Shell
	}{
		{
			name:     "set only in the settings file",
			settings: `{"env": {"CLAUDE_CODE_GIT_BASH_PATH": "E:\\git\\bin\\bash.exe"}}`,
			want:     install.ShellBash,
		},
		{
			name:     "set in the settings file under another case",
			settings: `{"env": {"claude_code_git_bash_path": "E:\\git\\bin\\bash.exe"}}`,
			want:     install.ShellBash,
		},
		{
			name:     "the settings file overrides the environment",
			settings: `{"env": {"CLAUDE_CODE_GIT_BASH_PATH": "E:\\nowhere\\bash.exe"}}`,
			process:  map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": bash},
			want:     install.ShellPowerShell,
		},
		{
			name:     "the environment applies when the settings file does not set it",
			settings: `{"env": {"EDITOR": "vim"}}`,
			process:  map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": bash},
			want:     install.ShellBash,
		},
		{
			name:     "unreadable settings leave the environment",
			settings: `{"env": `,
			process:  map[string]string{"CLAUDE_CODE_GIT_BASH_PATH": bash},
			want:     install.ShellBash,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := install.SettingsEnv([]byte(tt.settings), func(key string) string { return tt.process[key] })

			if got := install.DetectShellOn("windows", getenv, exists); got != tt.want {
				t.Errorf("shell = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRelativeGitEntries(t *testing.T) {
	const workDir = `D:\work\project`
	type row struct {
		name    string
		workDir string
		path    string
		// msystem is MSYSTEM, which an MSYS shell such as Git Bash sets.
		msystem string
		files   []string
		want    []string
	}
	tests := []row{
		{name: "no PATH", workDir: workDir},
		{
			name:    "an absolute entry",
			workDir: workDir,
			path:    `C:\Git\cmd;\\host\share\Git\cmd`,
			files:   []string{`C:\Git\cmd\git.exe`, `\\host\share\Git\cmd\git.exe`},
		},
		{
			// Claude Code stops at the first git it finds, so no entry after
			// one that holds git.exe can lead it anywhere.
			name:    "relative entries up to the first absolute entry that holds git",
			workDir: workDir,
			path:    `tools;C:\Windows;C:\Git\cmd;bin`,
			files:   []string{`D:\work\project\tools\git.exe`, `C:\Git\cmd\git.exe`, `D:\work\project\bin\git.exe`},
			want:    []string{`tools`},
		},
		{
			name:    "a root-relative entry, from the root of the working directory's drive",
			workDir: workDir,
			path:    `C:\Windows;\cmd`,
			files:   []string{`D:\cmd\git.exe`},
			want:    []string{`\cmd`},
		},
		{
			name:    "a lone separator, the root of the working directory's drive",
			workDir: workDir,
			path:    `C:\Windows;\`,
			files:   []string{`D:\git.exe`},
			want:    []string{`\`},
		},
		{
			name:    "a relative entry, from the working directory",
			workDir: workDir,
			path:    `"tools\git";C:\Windows`,
			files:   []string{`D:\work\project\tools\git\git.exe`},
			want:    []string{`tools\git`},
		},
		{
			name:    "relative entries with dots, in PATH's order",
			workDir: workDir,
			path:    `..\shared;.\bin\`,
			files:   []string{`D:\work\project\bin\git.exe`, `D:\work\shared\git.exe`},
			want:    []string{`..\shared`, `.\bin\`},
		},
		{
			name:    "a relative entry without a git",
			workDir: workDir,
			path:    `tools`,
			files:   []string{`D:\work\project\tools\bash.exe`, `tools\git.exe`},
		},
		{
			name:    "a drive-relative entry on the working directory's drive, from the working directory",
			workDir: workDir,
			path:    `d:tools`,
			files:   []string{`D:\work\project\tools\git.exe`},
			want:    []string{`d:tools`},
		},
		{
			// Which folder is current on another drive is not known, so
			// the entry resolves from that drive's root, Windows' default.
			name:    "a drive-relative entry on another drive, from that drive's root",
			workDir: workDir,
			path:    `E:tools`,
			files:   []string{`E:\tools\git.exe`},
			want:    []string{`E:tools`},
		},
		{
			// A drive alone names the folder current on it.
			name:    "a bare drive, the working directory's, from the working directory",
			workDir: workDir,
			path:    `d:`,
			files:   []string{`D:\work\project\git.exe`},
			want:    []string{`d:`},
		},
		{
			name:    "a bare drive, another, from that drive's root",
			workDir: workDir,
			path:    `E:`,
			files:   []string{`E:\git.exe`},
			want:    []string{`E:`},
		},
		{
			name:    "a working directory on a share",
			workDir: `\\host\share\project`,
			path:    `\cmd;tools`,
			files:   []string{`\\host\share\cmd\git.exe`, `\\host\share\project\tools\git.exe`},
			want:    []string{`\cmd`, `tools`},
		},
		{
			name:    "a working directory that is not absolute",
			workDir: `work\project`,
			path:    `tools;\cmd`,
			files:   []string{`work\project\tools\git.exe`, `tools\git.exe`, `\cmd\git.exe`},
		},
		{
			// The shell detection passes over the folders an MSYS shell puts
			// in front of PATH for itself, so the list does not end there.
			name:    "relative entries past the folders Git Bash puts in front of PATH",
			workDir: workDir,
			path:    `C:\Git\mingw64\bin;C:\Git\usr\bin;tools;C:\Git\cmd;bin`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`,
				`D:\work\project\tools\git.exe`, `C:\Git\cmd\git.exe`, `D:\work\project\bin\git.exe`,
			},
			want: []string{`tools`},
		},
		{
			// A Claude Code started from PowerShell does not see what a
			// profile puts in front of PATH, only what Windows has on it.
			name:    "a relative entry put in front by .bashrc, and one on the Windows PATH",
			workDir: workDir,
			path:    `mine;C:\Git\mingw64\bin;C:\Git\usr\bin;tools;C:\Windows\System32;C:\Git\cmd;bin`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`,
				`D:\work\project\mine\git.exe`, `D:\work\project\tools\git.exe`, `D:\work\project\bin\git.exe`,
			},
			want: []string{`tools`},
		},
		{
			// Windows resolves \cmd on the working directory's drive, where
			// there is a Git with bash, but only this shell has the entry.
			name:    "a root-relative entry put in front by .bashrc that leads to a Git with bash",
			workDir: workDir,
			path:    `\cmd;C:\Git\mingw64\bin;C:\Git\usr\bin;C:\Windows\System32;C:\Git\cmd`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`,
				`D:\cmd\git.exe`, `\cmd\git.exe`, `\bin\bash.exe`,
			},
		},
		{
			// A shell writes its own folders in full.
			name:    "a root-relative usr\\bin on the Windows PATH, inside Git Bash",
			workDir: workDir,
			path:    `C:\Git\mingw64\bin;C:\Git\usr\bin;tools;\msys64\usr\bin;C:\Windows\System32;C:\Git\cmd`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`,
				`D:\work\project\tools\git.exe`, `\msys64\usr\bin\msys-2.0.dll`,
			},
			want: []string{`tools`},
		},
		{
			// That usr\bin counts as a shell's own, with all that is ahead of
			// it, so tools, which Claude Code does search, is left out.
			name:    "a relative entry ahead of a usr\\bin of Git's ahead of System32 on the Windows PATH, inside Git Bash",
			workDir: workDir,
			path:    `C:\Git\mingw64\bin;C:\Git\usr\bin;tools;C:\Git\usr\bin;C:\Windows\System32;C:\Git\cmd`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`,
				`D:\work\project\tools\git.exe`,
			},
		},
		{
			name:    "a relative entry after Git's mingw64\\bin on the Windows PATH, inside Git Bash",
			workDir: workDir,
			path:    `C:\Git\mingw64\bin;C:\Git\usr\bin;C:\Windows\System32;C:\Git\mingw64\bin;tools;C:\Git\cmd`,
			msystem: "MINGW64",
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`,
				`D:\work\project\tools\git.exe`,
			},
		},
	}
	for _, entry := range noFolderEntries {
		tests = append(tests, row{
			name:    "an entry that names no folder, " + entry,
			workDir: workDir,
			path:    entry + `;tools`,
			files:   []string{`D:\git.exe`, `D:\work\project\tools\git.exe`},
			want:    []string{`tools`},
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(key string) string {
				return map[string]string{"PATH": tt.path, "MSYSTEM": tt.msystem}[key]
			}
			exists := func(path string) bool {
				if asksForNoFile(path) {
					t.Errorf("RelativeGitEntries looked for %q, which names no file on a share", path)
				}
				return slices.Contains(tt.files, path)
			}

			got := install.RelativeGitEntries(getenv, exists, tt.workDir)

			if !slices.Equal(got, tt.want) {
				t.Errorf("RelativeGitEntries = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDetectShell_UsesThisSystem(t *testing.T) {
	want := install.ShellBash
	if runtime.GOOS == "windows" {
		want = install.ShellPowerShell
	}

	got := install.DetectShell(func(string) string { return "" }, func(string) bool { return false })

	if got != want {
		t.Errorf("DetectShell with no Git = %d, want %d on %s", got, want, runtime.GOOS)
	}
}
