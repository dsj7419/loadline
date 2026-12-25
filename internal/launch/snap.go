package launch

// snapFolders are where snapd puts the commands of the snaps.
var snapFolders = []string{"/snap/bin", "/var/lib/snapd/snap/bin"}

// ProfileRefusal returns why b cannot use the profile folder profileDir, or
// nil when nothing is known to keep it out.
func ProfileRefusal(_ Browser, _ string) error {
	return nil
}

// isSnap reports whether program is started by snapd.
func isSnap(_ string, _ func(string) (string, error)) bool {
	return false
}

// snapMayUse reports whether Snap lets a browser use folder, for a user whose
// home directory is home.
func snapMayUse(_, _ string) bool {
	return true
}
