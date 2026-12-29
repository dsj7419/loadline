package claudeshell_test

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/claudeshell"
)

// windowsPathCase is a generated Windows PATH and the machine it is on.
type windowsPathCase struct {
	entries []string
	// msys2Git says whether MSYS2 has git from pacman, in its usr\bin.
	msys2Git bool
}

const (
	otherGit = `D:\PortableGit`
	msys2    = `C:\msys64`
	// loneGit holds a git.exe with no bash.exe beside it, as scoopShims does.
	loneGit = `C:\Tools\minimal-git`
)

// system32Spellings are ways PATH spells System32.
var system32Spellings = []string{`C:\Windows\System32`, `C:\WINDOWS\system32\`, `c:/windows/system32`}

// pathGenerator draws Windows PATHs and what MSYS shells make of them.
type pathGenerator struct{ r *rand.Rand }

func (g pathGenerator) pick(from []string) string { return from[g.r.IntN(len(from))] }

// windowsPath draws a PATH that holds System32, as every Windows PATH does,
// with folders ahead of it and behind it, some with a git in them.
func (g pathGenerator) windowsPath() windowsPathCase {
	folders := slices.Concat(system32Spellings, []string{
		userGit + `\cmd`, userGit + `\bin`, userGit + `\mingw64\bin`, userGit + `\usr\bin`,
		otherGit + `\cmd`, otherGit + `\mingw64\bin`, msys2 + `\usr\bin`, scoopShims, loneGit,
		`C:\Program Files\Python314`, `C:\Program Files\nodejs`,
	})
	upTo := func(limit int) []string {
		drawn := make([]string, g.r.IntN(limit+1))
		for i := range drawn {
			drawn[i] = g.pick(folders)
		}
		return drawn
	}
	return windowsPathCase{
		entries:  slices.Concat(upTo(2), []string{g.pick(system32Spellings), `C:\Windows`}, upTo(4)),
		msys2Git: g.r.Float64() < 0.3,
	}
}

// files are the files on the case's machine that the shell detection may look
// for.
func (c windowsPathCase) files() []string {
	files := slices.Concat(gitForWindows(userGit), gitForWindows(otherGit),
		[]string{msys2 + `\usr\bin\bash.exe`, msys2 + `\usr\bin\msys-2.0.dll`, scoopShims + `\git.exe`, loneGit + `\git.exe`})
	if c.msys2Git {
		files = append(files, msys2+`\usr\bin\git.exe`)
	}
	return files
}

// looksLikeAnotherMachine reports whether PATH has a git without bash, then a
// usr\bin of an MSYS shell, then System32, and a Git with bash anywhere. That
// is how PATH looks inside a shell on a machine that has only what follows
// the usr\bin on its Windows PATH, so nothing on PATH tells the two apart.
func (c windowsPathCase) looksLikeAnotherMachine() bool {
	withBash := []string{userGit + `\cmd`, userGit + `\bin`, otherGit + `\cmd`}
	if c.msys2Git {
		withBash = append(withBash, msys2+`\usr\bin`)
	}
	isLone := func(entry string) bool {
		return slices.Contains([]string{userGit + `\mingw64\bin`, otherGit + `\mingw64\bin`, scoopShims, loneGit}, entry)
	}
	hasBash := func(entry string) bool { return slices.Contains(withBash, entry) }
	lone := slices.IndexFunc(c.entries, isLone)
	if lone < 0 || !slices.ContainsFunc(c.entries, hasBash) || slices.ContainsFunc(c.entries[:lone], hasBash) {
		return false
	}
	usrBin := slices.IndexFunc(c.entries[lone:], func(entry string) bool { return strings.HasSuffix(entry, `\usr\bin`) })
	return usrBin >= 0 && slices.ContainsFunc(c.entries[lone+usrBin:], func(entry string) bool {
		return slices.Contains(system32Spellings, entry)
	})
}

// msysShell draws the PATH of a program started from an MSYS shell that was
// started with windowsPath, or from one inside another, and reports whether
// one of the shells is MSYS2's.
func (g pathGenerator) msysShell(windowsPath string) (path string, inMSYS2Shell bool) {
	path = windowsPath
	for range 1 + g.r.IntN(2) {
		switch g.r.IntN(4) {
		case 0:
			path = behindGitLauncher(userGit, path)
		case 1:
			path = inGitBash(userGit, behindGitLauncher(userGit, path))["PATH"]
		case 2:
			path = inGitBash(otherGit, path)["PATH"]
		default:
			path, inMSYS2Shell = inMSYS2(path)["PATH"], true
		}
		if g.r.Float64() < 0.3 {
			// What .bashrc may put in front.
			path = g.pick([]string{loneGit, system32Spellings[0], `C:\Tools\scripts`}) + `;` + path
		}
	}
	return path, inMSYS2Shell
}

// One Windows PATH gives one answer, asked with no MSYSTEM and inside an MSYS
// shell, or one in another, with its own folders in front. Two kinds of
// machine are left out, as they look from inside the shell like another
// machine, whose answer they get: one whose MSYS2 has git from pacman while
// its Windows PATH leads to no bash, and the one looksLikeAnotherMachine
// describes. TestDetectShell_OneMachineOneAnswer holds the answers of both.
func TestDetectShell_AWindowsPathGivesOneAnswerWithOrWithoutMSYSTEM(t *testing.T) {
	g := pathGenerator{r: rand.New(rand.NewPCG(2026, 1225))} //nolint:gosec // G404: a fixed seed makes every run check the same cases
	compared := map[claudeshell.Shell]int{}
	const cases = 5000
	for i := range cases {
		c := g.windowsPath()
		windowsPath := strings.Join(c.entries, ";")
		shellPath, inMSYS2Shell := g.msysShell(windowsPath)
		exists := onWindowsDisk(c.files())

		fromWindows := claudeshell.DetectOn("windows", readsPath(windowsPath), exists)
		if c.looksLikeAnotherMachine() || inMSYS2Shell && c.msys2Git && fromWindows == claudeshell.PowerShell {
			continue
		}
		compared[fromWindows]++
		fromMSYS := claudeshell.DetectOn("windows", func(name string) string {
			return map[string]string{"MSYSTEM": "MINGW64", "PATH": shellPath}[name]
		}, exists)

		if fromMSYS != fromWindows {
			t.Fatalf("case %d: with the Windows PATH %q install chose shell %d, and with the MSYS shell's %q shell %d",
				i, windowsPath, fromWindows, shellPath, fromMSYS)
		}
	}
	if compared[claudeshell.Bash] < cases/4 || compared[claudeshell.PowerShell] < cases/4 {
		t.Errorf("compared %v answers of %d cases, want at least a quarter for each shell", compared, cases)
	}
}
