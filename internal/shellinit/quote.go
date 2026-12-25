package shellinit

import "strings"

// quotePOSIX returns s as one word of a script for bash or zsh.
func quotePOSIX(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
