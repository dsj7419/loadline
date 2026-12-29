// Package accountsetup plans and makes the folder of a further Claude Code
// account, ~/.claude-<name>, and the launchers in ~/.local/bin that start claude
// on it. The account signs in for itself there. What it shares with the main
// account's folder, ~/.claude, it reaches through links: skills, agents,
// commands, rules, plugins, projects, the file history and the prompt history.
// Its CLAUDE.md imports the main account's. SharedCredentials says what, in a
// settings file that accounts share, would leave them no sign-in of their own.
//
// Plan and PlanRemoval look and change nothing. The first says how to set the
// account up, and the second how to take it apart from the main one again. Apply
// takes their steps. All work in folders that people use, so nothing in them is
// lost:
//
//   - What Loadline did not make stays as it is, and is reported.
//   - A name is only ever taken when it is free. One file is changed that is
//     there: in the account's settings.json, how long transcripts are kept. It
//     is kept beside that as it was.
//   - A history that is not the shared one gets another name. Nothing else is
//     moved.
//   - To set an account up, only three things are removed: an empty folder, where
//     a link belongs or where a run made it and stopped before anything was in
//     it; a temporary name that Loadline gave; and a file of Loadline's own that
//     it could not finish.
//   - To take it apart, only what Plan sets up is removed again: the links, the
//     account's name for the shared history, and launchers that hold what
//     Loadline writes. The account's folder stays, with everything else in it.
//   - Whoever follows the advice in a text to the letter loses nothing.
//
// Each can be run again after a run that stopped anywhere, and goes on from there.
package accountsetup

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/dsj7419/loadline/internal/pathkey"
)

// SharedDirs are the folders in the main account's folder that every other
// account's folder links to.
var SharedDirs = []string{"skills", "agents", "commands", "rules", "plugins", "projects", "file-history"}

const (
	mainDir = ".claude"
	// historyFile holds the prompts. Accounts share it as one file with a
	// name in each folder.
	historyFile = "history.jsonl"
)

// ErrBadName is NewLayout's answer for a name that no account can have.
var ErrBadName = errors.New("an account's name is 1 to 16 lower-case letters and digits, and starts with a letter")

var accountName = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)

// Layout says where the folders of an account are.
type Layout struct {
	// Home is the user's home directory.
	Home string
	// Main is the main account's folder.
	Main string
	// Folder is the account's folder.
	Folder string
	// Bin is the folder that Claude Code's native install goes into, or ""
	// when claude was not found in that one, by whatever path.
	Bin string
	// Name is the account's name.
	Name string
	// Windows says that files are written as on Windows.
	Windows bool
}

// NewLayout returns the layout of the account called name. home is the user's
// home directory, an absolute path. bin is the folder that claude was found in,
// or "" for none.
func NewLayout(home, name, bin string, windows bool) (Layout, error) {
	if !accountName.MatchString(name) {
		return Layout{}, fmt.Errorf("%q: %w", name, ErrBadName)
	}
	if !filepath.IsAbs(home) {
		return Layout{}, fmt.Errorf("the home directory %q is not an absolute path", home)
	}
	layout := Layout{
		Home:    home,
		Main:    filepath.Join(home, mainDir),
		Folder:  filepath.Join(home, mainDir+"-"+name),
		Name:    name,
		Windows: windows,
	}
	native := filepath.Join(home, ".local", "bin")
	if bin != "" && (pathkey.Key(bin) == pathkey.Key(native) || leadToOne(OSFS{}, bin, native)) {
		layout.Bin = native
	}
	return layout, nil
}
