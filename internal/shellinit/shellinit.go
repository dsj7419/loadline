// Package shellinit writes the shell function named claude that has every
// claude typed in that shell go through loadline start.
package shellinit

import "errors"

// Shell is a shell that Script writes the function for.
type Shell string

// The shells there is a function for.
const (
	Bash Shell = "bash"
	Zsh  Shell = "zsh"
)

// ErrUnquotable is why Script refuses a path that would not stay on one line of
// the script, or that no shell could name.
var ErrUnquotable = errors.New("the path of loadline holds a line break or a NUL")

var errNotWritten = errors.New("there is no function for any shell")

// Parse returns the shell of that name.
func Parse(string) (Shell, error) { return "", errNotWritten }

// Script returns the function for the shell s. It runs the loadline at exe, an
// absolute path.
func Script(Shell, string) (string, error) { return "", errNotWritten }
