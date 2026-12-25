package accountsetup

import "io/fs"

// LauncherKind says what runs a launcher.
type LauncherKind uint8

const (
	// CmdLauncher is a batch file, which cmd.exe runs.
	CmdLauncher LauncherKind = iota + 1
	// ShLauncher is a script that sh runs, on Windows that of Git Bash.
	ShLauncher
)

// Launcher is a file beside claude with which people start it on an account.
type Launcher struct {
	Kind    LauncherKind
	Path    string
	Content []byte
	Mode    fs.FileMode
}

// Launchers returns the launchers of the account in l, or none when claude is
// not in l.Bin, where they start it.
func Launchers(_ Layout) []Launcher { return nil }

// SameLauncher reports whether the launchers existing and want, both of kind,
// run the same lines. Only comments may differ, and the form of
// the line that starts claude.
func SameLauncher(_ LauncherKind, _, _ []byte) bool { return false }
