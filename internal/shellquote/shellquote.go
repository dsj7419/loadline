// Package shellquote quotes text for a command line.
package shellquote

import "strings"

// POSIX returns s as one word for bash, zsh or another POSIX shell. fish takes
// it as the same word only when s holds no backslash.
func POSIX(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
