//go:build unix

package cli_test

import (
	"context"
	"errors"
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
		skipButInCI(t, "root can look at every file")
	}
	above := filepath.Dir(path)
	if err := os.Chmod(above, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })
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
	path := filepath.Join(dir, "claude")
	f.write(path, "#!/bin/sh\n"+
		"[ \"$WITHIN\" = xxxxxxxxxxxx ] && exit 99\n"+
		"export WITHIN=\"${WITHIN}x\"\n"+
		"echo \"[$CLAUDE_CONFIG_DIR]\" >>'"+calls+"'\n"+
		"export "+startPartVar+"="+asLoadline+"\n"+
		"exec '"+exe+"' start \"$@\"\n")
	return path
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

// These are the parts of a loadline whose folder is deleted under it, whose
// folder is deleted and made again, whose folder is moved to movedVar and made
// again, and whose folder's own path is closed to the user.
const (
	asDeletedFolder  = "deleted folder"
	asReplacedFolder = "replaced folder"
	asMovedFolder    = "moved folder"
	asClosedFolder   = "closed folder"

	movedVar = "LOADLINE_TEST_MOVED"
)

func init() {
	for part, change := range map[string]func(dir string) error{
		asDeletedFolder: os.Remove,
		asReplacedFolder: func(dir string) error {
			return errors.Join(os.Remove(dir), os.Mkdir(dir, 0o700)) //nolint:gosec // G703: a folder of the test's own
		},
		asMovedFolder: func(dir string) error {
			return errors.Join(os.Rename(dir, os.Getenv(movedVar)), os.Mkdir(dir, 0o700)) //nolint:gosec // G703: folders of the test's own
		},
		asClosedFolder: func(dir string) error {
			return os.Chmod(filepath.Dir(dir), 0) //nolint:gosec // G703: a folder of the test's own
		},
	} {
		startParts[part] = func() int {
			if err := change(os.Getenv("PWD")); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			return loadline(context.Background(), os.Stderr)
		}
	}
}

// Only on Linux and macOS: Windows lets nobody delete or rename a folder that a
// process works in.
func TestStart_InADeletedFolderRefuses(t *testing.T) {
	f := newStartFixture(t)

	checkRefused(t, f.startAs(asDeletedFolder, f.work), 125, "no such file or directory")

	f.folder("srv", "acme", "harbor-api")
	// The folder that has its name by then is another one.
	checkRefused(t, f.startAs(asReplacedFolder, f.work), 125, "cannot find out which folder this is: ")
}

// The folder has gone from Work's projects, whatever took its place there.
func TestStart_InAMovedFolder(t *testing.T) {
	f := newStartFixture(t)
	moved := filepath.Join(f.none, "moved")
	f.env[movedVar] = moved

	checkRan(t, f.startAs(asMovedFolder, f.work), plain(moved), "")
}

// Nothing says then that the path leads elsewhere. Only Linux is sure to name
// such a folder at all.
func TestStart_InAFolderThatCannotBeLookedAt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the system may not name a folder that the user may not look at")
	}
	if os.Geteuid() == 0 {
		skipButInCI(t, "root can look at every file")
	}
	f := newStartFixture(t)
	above := filepath.Dir(f.work)
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })

	checkRan(t, f.startAs(asClosedFolder, f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")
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
		skipButInCI(t, "the file system tells letter case apart: %v", err)
	}

	checkRan(t, f.start(typed), f.on(".claude-work", typed), "loadline: account Work (Client work)\n")
}
