package accountsetup

import (
	"errors"
	"io/fs"
	"time"
)

// Op is what a Step does.
type Op uint8

const (
	// MakeDir makes the folder Path.
	MakeDir Op = iota + 1
	// LinkDir makes Path a link to the folder Target.
	LinkDir
	// RemoveEmptyDir removes Path, an empty folder where a link belongs.
	RemoveEmptyDir
	// HardLink gives the file Target a second name, Path.
	HardLink
	// MoveAside gives the file Path the name Target in place of its own.
	MoveAside
	// WriteNew makes the file Path, which holds Content.
	WriteNew
)

// Step is one change to the accounts' folders. What it makes must not exist
// yet.
type Step struct {
	Op   Op
	Path string
	// Target is, for MoveAside, the new name. Plan ends it in a *, for which
	// Apply puts something random, as os.CreateTemp does.
	Target string
	// Shared is, for MoveAside, the file that Path must not be a name of: a
	// file that is shared already is not moved.
	Shared string
	// Content is what WriteNew writes.
	Content []byte
	// Mode is that of the folder or file a step makes.
	Mode fs.FileMode
}

// String says in one line what the step does, or did.
func (Step) String() string {
	return ""
}

// Conflict is something that keeps the account's folder from being set up, and
// that only the user can move out of the way.
type Conflict struct {
	Path string
	// Problem says what is wrong with Path, and what to do about it.
	Problem string
}

// String is the whole sentence.
func (Conflict) String() string { return "" }

// Setup is what Plan found.
type Setup struct {
	// Steps are what is left to do, in order. There are none when there is a
	// conflict.
	Steps []Step
	// Warnings say what stays unshared, or is not as the user may expect.
	Warnings []string
	// Conflicts are all that Plan found, not only the first.
	Conflicts []Conflict
}

// Plan says what is left to do until the account's folder shares what it should
// with the main account's, and changes nothing. now is the time that a file
// moved aside is named by.
func Plan(_ Layout, _ FS, _ time.Time) (Setup, error) {
	return Setup{}, errors.ErrUnsupported
}
