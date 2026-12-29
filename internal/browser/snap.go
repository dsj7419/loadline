package browser

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/termtext"
)

// snapFolders are where snapd puts the commands of the snaps: in bin of the
// folder it mounts them in, which not every distribution lets it make at
// /snap. Tests replace it: a snap cannot be put there.
var snapFolders = []string{"/snap/bin", "/var/lib/snapd/snap/bin"}

// snapCommand starts a snap. Every command in snapFolders is a link to it.
const snapCommand = "/usr/bin/snap"

// maxLinks is how many links isSnap follows, as many as Linux does.
const maxLinks = 40

// profileRefusal returns why b, which takes a profile, cannot use the profile
// folder profileDir, or nil when nothing is known to keep it out. Where Snap
// confines programs with AppArmor, as on Ubuntu, it keeps a browser out of
// most folders, and the browser then ends at once without a window, which Open
// cannot tell. profileRefusal goes by the same folders on every Linux, and
// does not look for AppArmor.
func profileRefusal(b Browser, profileDir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	program, _ := resolve(b, installed)
	if !isSnap(program, os.Readlink) || snapReaches(profileDir) {
		return nil
	}
	return fmt.Errorf("%s is a snap, and Snap keeps it out of the folder the dashboard's profile is in; "+
		"set browserProfile to default to leave out this warning", termtext.Escape(program))
}

// isSnap reports whether program is started by the snap command: by its own
// path, or by one that the links from it lead through, which readLink reads.
// A script that starts a snap is not looked into. The program inside a snap,
// by its own path, is none: only the snap command confines it.
func isSnap(program string, readLink func(string) (string, error)) bool {
	for range maxLinks + 1 {
		program = path.Clean(program)
		if program == snapCommand || slices.Contains(snapFolders, path.Dir(program)) {
			return true
		}
		target, err := readLink(program)
		if err != nil {
			// No link, or one that cannot be read.
			return false
		}
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(program), target)
		}
		program = target
	}
	return false
}

// snapReaches reports whether Snap lets a browser use folder, which need not
// exist yet. Snap goes by where a folder really is, so the links on the way to
// it and to the home directory are followed. When that cannot be told, it
// reports false: the dashboard then opens at least, in another profile.
func snapReaches(folder string) bool {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false
	}
	if home, err = fsperm.Resolved(home); err != nil {
		return false
	}
	folder, err = fsperm.Resolved(folder)
	return err == nil && snapMayUse(home, folder)
}

// snapMayUse reports whether Snap lets a browser write to folder, for a user
// whose home directory is home, both clean and without links. The AppArmor
// rules of its home interface open the home directory, but for three kinds of
// entries right in it: the hidden ones, the snaps' own folder, snap, and the
// user's programs, bin.
func snapMayUse(home, folder string) bool {
	inHome, ok := strings.CutPrefix(folder, home+"/")
	if !ok {
		return false
	}
	top, _, _ := strings.Cut(inHome, "/")
	return !strings.HasPrefix(top, ".") && top != "snap" && top != "bin"
}
