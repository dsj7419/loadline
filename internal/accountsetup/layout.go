// Package accountsetup plans and makes the folder of a further Claude Code
// account, ~/.claude-<name>. The account signs in for itself there. What it
// shares with the main account's folder, ~/.claude, it reaches through links:
// skills, agents, commands, plugins, projects, the file history and the prompt
// history. Its CLAUDE.md imports the main account's.
//
// Plan looks and changes nothing. Apply takes the steps that Plan gave. Both
// work in folders that people use, so nothing in them is lost:
//
//   - What Loadline did not make stays as it is, and is reported.
//   - A name is only ever taken when it is free. No file is written over.
//   - A history that is not the shared one gets another name. Nothing else is
//     moved.
//   - Only three things are removed: an empty folder, where a link belongs or
//     where a run made it and stopped before anything was in it; a temporary
//     name that Loadline gave; and a file of Loadline's own that it could not
//     finish.
//   - Whoever follows the advice in a text to the letter loses nothing.
//
// Plan and Apply can be run again after a run that stopped anywhere, and go on
// from there.
package accountsetup

import "errors"

// SharedDirs are the folders in the main account's folder that every other
// account's folder links to.
var SharedDirs = []string{"skills", "agents", "commands", "plugins", "projects", "file-history"}

// historyFile holds the prompts. Accounts share it as one file with a name in
// each folder.
const historyFile = "history.jsonl"

// ErrBadName is NewLayout's answer for a name that no account can have.
var ErrBadName = errors.New("an account's name is 1 to 16 lower-case letters and digits, and starts with a letter")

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
func NewLayout(_, _, _ string, _ bool) (Layout, error) {
	return Layout{}, errors.ErrUnsupported
}
