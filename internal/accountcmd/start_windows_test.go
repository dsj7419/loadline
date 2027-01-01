package accountcmd_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// asHooked is the part of a loadline that sets the event that hookVar names if
// it ends in the ordinary way, in which Windows leaves other code a say.
const (
	asHooked = "hooked"
	hookVar  = "LOADLINE_TEST_HOOK"
)

func init() {
	startParts[asHooked] = func() int {
		if err := hookTheEnd(os.Getenv(hookVar)); err != nil {
			fmt.Fprintf(os.Stderr, "hook the end: %v\n", err)
			return 1
		}
		return loadline(context.Background(), os.Stderr)
	}
}

// hookTheEnd has Windows set the event name when this process ends in the
// ordinary way. It then passes a value of the thread, here the event, to the
// function that belongs to the value.
func hookTheEnd(name string) error {
	utf16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, utf16)
	if err != nil {
		return err
	}
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	runtime.LockOSThread()
	index, _, _ := kernel32.NewProc("FlsAlloc").Call(kernel32.NewProc("SetEvent").Addr())
	if ok, _, err := kernel32.NewProc("FlsSetValue").Call(index, uintptr(event)); ok == 0 {
		return err
	}
	return nil
}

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

// otherNames are the ways to write the name of a folder that the system takes
// for the same one. Each returns the path so written.
var otherNames = map[string]func(t *testing.T, folder string) string{
	"another letter case": func(_ *testing.T, folder string) string { return strings.ToUpper(folder) },
	"an 8.3 name": func(t *testing.T, folder string) string {
		t.Helper()
		long, err := windows.UTF16PtrFromString(folder)
		if err != nil {
			t.Fatal(err)
		}
		short := make([]uint16, 1024)
		n, err := windows.GetShortPathName(long, &short[0], uint32(len(short)))
		if err != nil {
			t.Fatal(err)
		}
		path := windows.UTF16ToString(short[:n])
		if strings.EqualFold(filepath.Base(path), filepath.Base(folder)) {
			skiptest.OutsideCI(t, "the drive gives %s no 8.3 name", folder)
		}
		return path
	},
}

// hide has the system refuse to say anything of path, though it is there. The
// folder above it is for the test alone.
func hide(t *testing.T, path string) {
	t.Helper()
	// The right to read a path's attributes comes with it, or with the right to
	// list the folder above.
	deny(t, path, "0x80")
	deny(t, filepath.Dir(path), "0x1")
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
		skiptest.OutsideCI(t, "this computer does not share its drives with the user: %v", err)
	}
	f.configure(map[string]any{"projects": []map[string]string{project(share, "Work")}})

	checkRan(t, f.start(share), f.on(".claude-work", share), "loadline: account Work (Client work)\n")
}

// npmClaude makes a claude.cmd as npm installs it, which runs the stand-in for
// claude, in the folder dir, and returns its path.
func (f *startFixture) npmClaude(dir string) string {
	f.t.Helper()
	path := filepath.Join(dir, "claude.cmd")
	f.write(path, "@echo off\r\n\""+filetest.FromBatch(path, claudeStandIn(f.t))+"\" %*\r\n")
	return path
}

// claudeThatStarts makes a claude in the folder dir that runs loadline start
// with its own arguments, and returns its path. It first adds the name of its
// config dir to the file calls, not the path, which cmd.exe would write in the
// console's code page. After twelve of itself, one within the other, it gives
// up, with exit code 99.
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
		"for %%I in (\"%CLAUDE_CONFIG_DIR%\") do echo [%%~nxI]>>\""+filetest.FromBatch(path, calls)+"\"\r\n"+
		"set \""+strings.Join(exetest.As(f.t, asLoadline), "\"\r\nset \"")+"\"\r\n"+
		"\""+filetest.FromBatch(path, exe)+"\" start %*\r\n")
	return path
}

// cmd.exe, which runs a claude.cmd, would act on some characters of its
// arguments. It does so for a user who runs the claude.cmd in a shell too, so
// that is no way out.
func TestStart_RefusesABatchClaudeWithUnsafeArguments(t *testing.T) {
	const notice = "loadline: account Work (Client work)\n"
	const native = "use Claude Code's native installer and set claudePath in config.json to its claude.exe"
	f := newStartFixture(t)
	shim := f.npmClaude(f.folder("npm"))
	npm, exe := map[string]any{"claudePath": shim}, map[string]any{"claudePath": claudeStandIn(t)}

	f.configure(npm)
	checkRan(t, f.start(f.work, "-p", "fix it!"), f.on(".claude-work", f.work, "-p", "fix it!"), notice)

	for _, prompt := range []string{"100%", "fix %OS% now", "a&b", "a^b", `say "hi" now`, "first line\nsecond line"} {
		// The count is of the user's own arguments, whatever start puts before them.
		f.configure(npm)
		for _, dir := range []string{f.work, f.none} {
			f.checkAdvised(f.start(dir, "-p", prompt), 125, " in argument 2; leave that argument out and type it in claude instead, or "+native, shim)
			f.checkAdvised(f.start(dir, prompt), 125, " in argument 1; leave that argument out and type it in claude instead, or "+native, shim)
		}
		f.configure(exe)
		checkRan(t, f.start(f.work, "-p", prompt), f.on(".claude-work", f.work, "-p", prompt), notice)
	}

	t.Run("in its path", func(t *testing.T) {
		f := newStartFixture(t)
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("R&D"))})
		f.checkAdvised(f.start(f.work, "-p", "fix it!"), 126, "'&' in its path; set claudePath in the Loadline config to claude's own claude.exe, or have claude in a folder without that character")
	})
	t.Run("in the path of the settings", func(t *testing.T) {
		f := newStartFixture(t)
		f.home = f.folder("R&D")
		f.env["USERPROFILE"] = f.home
		f.folder("R&D", ".claude")
		f.folder("R&D", ".claude-work")
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})
		f.write(f.settingsFile(), "{}")
		f.checkAdvised(f.start(f.work, "-p", "fix it!"), 125, "'&' in argument 2, which start adds: "+f.settingsFile()+"; "+native)
	})
	t.Run("a prefix that cmd.exe does not know", func(t *testing.T) {
		f := newStartFixture(t)
		for path, change := range map[string]string{
			f.npmClaude(f.folder("npm")): `write that path without the \\?\ in front`,
			`UNC\files\tools\claude.cmd`: `begin that path with \\ and the server's name in place of the \\?\UNC\`,
		} {
			f.configure(map[string]any{"claudePath": `\\?\` + path})
			f.checkAdvised(f.start(f.work), 126, "'?' in its path; "+change+", in claudePath in the Loadline config or in the PATH entry that leads there")
		}
	})
}

// It would end with exit code 1, which could be claude's.
func TestStart_ACommandLineThatIsTooLongForABatchClaude(t *testing.T) {
	f := newStartFixture(t)
	shim := f.npmClaude(f.folder("npm"))
	f.configure(map[string]any{"claudePath": shim})

	got := f.start(f.work, "-p", strings.Repeat("a", 8500))

	f.checkAdvised(got, 126, "; give the prompt on stdin, which claude -p reads, or use Claude Code's native installer and set claudePath in config.json to its claude.exe",
		"loadline: start "+shim+": cmd.exe takes at most 8191 characters for a batch file, and this command line has ")
	if len(got.stderr) > 2000 {
		t.Errorf("start said %d characters, want the prompt left out", len(got.stderr))
	}
}

// The console can close as claude ends, and would then replace the exit code of
// a loadline that takes the ordinary way to its end. Where claude did not run,
// loadline does take it.
func TestStart_EndsAtOnceAfterClaude(t *testing.T) {
	for name, tc := range map[string]struct {
		path     string
		code     int
		ordinary uint32
	}{
		"claude ran":         {path: filepath.Dir(claudeStandIn(t)), code: 42, ordinary: uint32(windows.WAIT_TIMEOUT)},
		"there is no claude": {code: 127, ordinary: windows.WAIT_OBJECT_0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			f.env["PATH"], f.env[fakeclaude.ExitVar] = tc.path, "42"
			f.env[hookVar] = fmt.Sprintf("loadline-test-%d-%s", os.Getpid(), filepath.Base(t.Name()))
			utf16, err := windows.UTF16PtrFromString(f.env[hookVar])
			if err != nil {
				t.Fatal(err)
			}
			event, err := windows.CreateEvent(nil, 1, 0, utf16)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = windows.CloseHandle(event) }()

			got := f.startAs(asHooked, f.work)

			if got.code != tc.code {
				t.Errorf("start ended with %d and said %q, want %d", got.code, got.stderr, tc.code)
			}
			if ordinary, err := windows.WaitForSingleObject(event, 0); err != nil || ordinary != tc.ordinary {
				t.Errorf("waiting for the event of an ordinary end gave %#x (%v), want %#x", ordinary, err, tc.ordinary)
			}
		})
	}
}

// Windows itself would run a program without an extension.
func TestStart_AClaudeWithoutAnExtension(t *testing.T) {
	f := newStartFixture(t)
	path := filepath.Join(f.none, "claude")
	f.write(path, f.read(claudeStandIn(t)))
	f.configure(map[string]any{"claudePath": path})

	f.checkAdvised(f.start(f.work), 127,
		"; set claudePath in config.json to the absolute path of claude, or leave it empty to use the claude on PATH", path)
}

// linkedMainFolder puts the main account's folder somewhere else, and in
// its place a link to it.
func linkedMainFolder(t *testing.T, f *startFixture) (link, target string) {
	t.Helper()
	link, target = filepath.Join(f.home, ".claude"), filepath.Join(f.none, "claude-settings")
	if err := os.Rename(link, target); err != nil {
		t.Fatal(err)
	}
	fspermtest.Junction(t, link, target)
	return link, target
}

// settingsLinks are the ways to have the shared settings behind a link. Each
// returns the link and what it leads to.
var settingsLinks = map[string]func(t *testing.T, f *startFixture) (link, target string){
	"the main account's folder": linkedMainFolder,
}

// cmd.exe would run a claude.cmd in the Windows folder instead.
func TestStart_ABatchClaudeInAFolderWithoutADriveLetter(t *testing.T) {
	f := newStartFixture(t)
	f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})

	checkRefused(t, f.start(`\\?\`+f.work), 126, "drive letter")
}
