package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// folderLinks are the ways to reach a folder by another path. Each makes one to
// target and returns that path.
var folderLinks = map[string]func(t *testing.T, f *startFixture, target string) string{
	"junction": func(t *testing.T, f *startFixture, target string) string {
		t.Helper()
		link := filepath.Join(f.none, "link")
		fspermtest.Junction(t, link, target)
		return link
	},
	"subst drive": func(t *testing.T, _ *startFixture, target string) string {
		t.Helper()
		return filepath.Join(fspermtest.Subst(t, filepath.Dir(target)), filepath.Base(target))
	},
}

// hide has the system refuse to say anything of folder, though it is there. The
// folder above it is for the test alone.
func hide(t *testing.T, folder string) {
	t.Helper()
	// The right to read a folder's attributes comes with it, or with the right
	// to list the folder above.
	deny(t, folder, "0x80")
	deny(t, filepath.Dir(folder), "0x1")
}

// deny takes right, an access mask, from everyone in path's own access list
// until the test ends, and leaves the user the rest.
func deny(t *testing.T, path, right string) {
	t.Helper()
	rest := "(A;OICI;FA;;;" + fspermtest.UserSID(t) + ")"
	fspermtest.SetAccessList(t, path, "D:P(D;;"+right+";;;WD)"+rest)
	t.Cleanup(func() { fspermtest.SetAccessList(t, path, "D:P"+rest) })
}

// Windows lets a process work in a folder that the user may not open, and then
// does not tell which folder it is. Nothing says that its path leads elsewhere.
func TestStart_InAFolderThatCannotBeOpened(t *testing.T) {
	f := newStartFixture(t)
	const synchronize = "0x100000"
	deny(t, f.work, synchronize)

	checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
}

func TestStart_InAFolderOnAShare(t *testing.T) {
	f := newStartFixture(t)
	share := `\\localhost\` + strings.Replace(f.work, ":", "$", 1)
	if _, err := os.Stat(share); err != nil {
		t.Skipf("this computer does not share its drives with the user: %v", err)
	}
	f.configure(map[string]any{"projects": []map[string]string{project(share, "Work")}})

	checkRan(t, f.start(share), f.on(".claude-work", share), "loadline: account Work (Client work)\n")
}

// npmClaude makes a claude.cmd as npm installs it, which runs the stand-in for
// claude, in the folder dir, and returns its path.
func (f *startFixture) npmClaude(dir string) string {
	f.t.Helper()
	path := filepath.Join(dir, "claude.cmd")
	f.write(path, "@echo off\r\n\""+claudeStandIn(f.t)+"\" %*\r\n")
	return path
}

// claudeThatStarts makes a claude in the folder dir that runs loadline start
// with its own arguments, and returns its path. It first adds its config dir to
// the file calls. After twelve of itself, one within the other, it gives up,
// with exit code 99.
func (f *startFixture) claudeThatStarts(dir, calls string) string {
	f.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	path := filepath.Join(dir, "claude.cmd")
	f.write(path, "@echo off\r\n"+
		"if \"%WITHIN%\"==\"xxxxxxxxxxxx\" exit /b 99\r\n"+
		"set WITHIN=%WITHIN%x\r\n"+
		"echo [%CLAUDE_CONFIG_DIR%]>>\""+calls+"\"\r\n"+
		"set "+startPartVar+"="+asLoadline+"\r\n"+
		"\""+exe+"\" start %*\r\n")
	return path
}

// cmd.exe, which runs a claude.cmd, would act on some characters of its
// arguments. It does so for a user who runs the claude.cmd in a shell too, so
// that is no way out.
func TestStart_RefusesABatchClaudeWithUnsafeArguments(t *testing.T) {
	const notice = "loadline: account Work (Client work)\n"
	const native = "use Claude Code's native installer and set claudePath in config.json to its claude.exe\n"
	f := newStartFixture(t)
	shim := f.npmClaude(f.folder("npm"))
	npm, exe := map[string]any{"claudePath": shim}, map[string]any{"claudePath": claudeStandIn(t)}

	f.configure(npm)
	checkRan(t, f.start(f.work, "-p", "fix it!"), f.on(".claude-work", f.work, "-p", "fix it!"), notice)

	for _, prompt := range []string{"100%", "fix %OS% now", "a&b", "a^b", `say "hi" now`, "first line\nsecond line"} {
		// It is the user's own second argument, whatever start puts before it.
		f.configure(npm)
		for _, dir := range []string{f.work, f.none} {
			checkRefused(t, f.start(dir, "-p", prompt), 125, shim, " in argument 2; leave that argument out and type it in claude instead, or "+native)
		}
		f.configure(exe)
		checkRan(t, f.start(f.work, "-p", prompt), f.on(".claude-work", f.work, "-p", prompt), notice)
	}

	t.Run("in its path", func(t *testing.T) {
		f := newStartFixture(t)
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("R&D"))})
		checkRefused(t, f.start(f.work, "-p", "fix it!"), 125, "'&' in its path; "+native)
	})
	t.Run("in the path of the settings", func(t *testing.T) {
		f := newStartFixture(t)
		f.home = f.folder("R&D")
		f.env["USERPROFILE"] = f.home
		f.folder("R&D", ".claude")
		f.folder("R&D", ".claude-work")
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})
		f.write(f.settingsFile(), "{}")
		checkRefused(t, f.start(f.work, "-p", "fix it!"), 125, "'&' in argument 2, which start adds: "+f.settingsFile()+"; "+native)
	})
	t.Run("a prefix that cmd.exe does not know", func(t *testing.T) {
		f := newStartFixture(t)
		for _, path := range []string{f.npmClaude(f.folder("npm")), `UNC\files\tools\claude.cmd`} {
			f.configure(map[string]any{"claudePath": `\\?\` + path})
			checkRefused(t, f.start(f.work), 125, `'?' in its path; write that path without the \\?\ in front, as C:\... or \\server\..., `+
				"in claudePath in config.json or in the PATH entry that leads there\n")
		}
	})
}

// cmd.exe would run a claude.cmd in the Windows folder instead.
func TestStart_ABatchClaudeInAFolderWithoutADriveLetter(t *testing.T) {
	f := newStartFixture(t)
	f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})

	checkRefused(t, f.start(`\\?\`+f.work), 126, "drive letter")
}
