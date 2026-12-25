//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// folderLinks are the ways to reach a folder by another path. Each makes one to
// target and returns that path.
var folderLinks = map[string]func(t *testing.T, f *startFixture, target string) string{
	"symbolic link": func(t *testing.T, f *startFixture, target string) string {
		t.Helper()
		link := filepath.Join(f.none, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return link
	},
}

// hide has the system refuse to say anything of path, though it is there. The
// folder above it is for the test alone.
func hide(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can look at every file")
	}
	above := filepath.Dir(path)
	if err := os.Chmod(above, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })
}

// A shell says in PWD how the user went to the folder, and other programs
// write it as they like.
func TestStart_ReadsPWDAsAPath(t *testing.T) {
	f := newStartFixture(t)
	deep := f.folder("srv", "scratch", "deep")
	link := filepath.Join(f.work, "link")
	if err := os.Symlink(deep, link); err != nil {
		t.Fatal(err)
	}

	f.configure(map[string]any{"projects": []map[string]string{project(link, "Team")}})
	f.env["PWD"] = link + "/"
	checkRan(t, f.start(deep), f.on(".claude-team", link+"/"), "loadline: account Team\n")

	// The folder above a link's target is not the one above the link, which is
	// how the path reads.
	f.configure(nil)
	f.env["PWD"] = link + "/.."
	checkRan(t, f.start(f.none), plain(link+"/.."), "")
}

// asDeletedFolder is the part of a loadline whose folder was deleted under it.
const asDeletedFolder = "deleted folder"

func init() {
	startParts[asDeletedFolder] = func() int {
		if err := os.Remove(os.Getenv("PWD")); err != nil { //nolint:gosec // G703: a folder of the test's own
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return loadline(context.Background(), os.Stderr)
	}
}

func TestStart_InADeletedFolderRefuses(t *testing.T) {
	f := newStartFixture(t)

	checkRefused(t, f.startAs(asDeletedFolder, f.work), 125, "no such file or directory")
}

// Only the settings file itself says that there is none. One that start cannot
// look at is there for all it knows, and claude says what is wrong with it.
func TestStart_PassesSettingsThatItCannotLookAt(t *testing.T) {
	f := newStartFixture(t)
	hide(t, f.settingsFile())

	checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
}

// The file system of macOS finds a folder in any letter case, and patterns
// name it as it is.
func TestStart_MatchesAFolderTypedInAnotherCase(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on macOS do a folder's paths differ in case alone")
	}
	f := newStartFixture(t)
	typed := filepath.Join(filepath.Dir(f.work), strings.ToUpper(filepath.Base(f.work)))
	if _, err := os.Stat(typed); err != nil {
		t.Skipf("the file system tells letter case apart: %v", err)
	}

	checkRan(t, f.start(typed), f.on(".claude-work", typed), "loadline: account Work (Client work)\n")
}
