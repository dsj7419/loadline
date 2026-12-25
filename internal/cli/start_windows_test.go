package cli_test

import (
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

// npmClaude makes a claude.cmd as npm installs it, which runs the stand-in for
// claude, in the folder dir, and returns its path.
func (f *startFixture) npmClaude(dir string) string {
	f.t.Helper()
	path := filepath.Join(dir, "claude.cmd")
	f.write(path, "@echo off\r\n\""+claudeStandIn(f.t)+"\" %*\r\n")
	return path
}

// cmd.exe, which runs a claude.cmd, would act on some characters of its
// arguments.
func TestStart_RefusesABatchClaudeWithUnsafeArguments(t *testing.T) {
	const notice = "loadline: account Work (Client work)\n"
	const advice = "use Claude Code's native installer, or run claude.cmd yourself, on the account your shell is set to"
	f := newStartFixture(t)
	shim := f.npmClaude(f.folder("npm"))
	f.configure(map[string]any{"claudePath": shim})

	checkRan(t, f.start(f.work, "-p", "fix it!"), f.on(".claude-work", f.work, "-p", "fix it!"), notice)

	// The user's own second argument, whatever start puts before it.
	for _, dir := range []string{f.work, f.none} {
		checkRefused(t, f.start(dir, "-p", "100%"), 125, shim, "'%' in argument 2;", "claude.exe", advice)
	}

	t.Run("in its path", func(t *testing.T) {
		f := newStartFixture(t)
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("R&D"))})
		checkRefused(t, f.start(f.work, "-p", "fix it!"), 125, "'&' in its path;", advice)
	})
	t.Run("in the path of the settings", func(t *testing.T) {
		f := newStartFixture(t)
		f.home = f.folder("R&D")
		f.env["USERPROFILE"] = f.home
		f.folder("R&D", ".claude")
		f.folder("R&D", ".claude-work")
		f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})
		f.write(f.settingsFile(), "{}")
		checkRefused(t, f.start(f.work, "-p", "fix it!"), 125, "'&' in argument 2, which start adds: ", f.settingsFile(), "claude.exe", advice)
	})
	t.Run("a prefix that cmd.exe does not know", func(t *testing.T) {
		f := newStartFixture(t)
		f.configure(map[string]any{"claudePath": `\\?\` + f.npmClaude(f.folder("npm"))})
		got := f.start(f.work)
		checkRefused(t, got, 125, `without the \\?\ in front`, "claudePath")
		if strings.Contains(got.stderr, advice) {
			t.Errorf("start said %q, with advice that the path does not need", got.stderr)
		}
	})
}

// cmd.exe would run a claude.cmd in the Windows folder instead.
func TestStart_ABatchClaudeInAFolderWithoutADriveLetter(t *testing.T) {
	f := newStartFixture(t)
	f.configure(map[string]any{"claudePath": f.npmClaude(f.folder("npm"))})

	checkRefused(t, f.start(`\\?\`+f.work), 126, "drive letter")
}
