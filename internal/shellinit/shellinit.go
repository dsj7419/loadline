// Package shellinit writes the shell function named claude that has every
// claude typed in that shell go through loadline start.
package shellinit

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dsj7419/loadline/internal/shellquote"
)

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

// Parse returns the shell of that name.
func Parse(name string) (Shell, error) {
	switch shell := Shell(name); shell {
	case Bash, Zsh:
		return shell, nil
	case "pwsh", "powershell":
		return "", errors.New("there is no function for PowerShell, only for bash or zsh; type loadline start there instead of claude")
	default:
		return "", fmt.Errorf("there is no function for %q, only for bash or zsh", name)
	}
}

// Script returns the function for the shell s. It runs the loadline at exe, an
// absolute path.
//
// The function calls nothing but loadline start, which decides everything, and
// claude itself once that loadline is gone.
func Script(s Shell, exe string) (string, error) {
	if strings.ContainsAny(exe, "\x00\r\n") {
		return "", ErrUnquotable
	}
	if !filepath.IsAbs(exe) {
		return "", fmt.Errorf("the path of loadline, %s, is not absolute", exe)
	}
	switch s {
	case Bash, Zsh:
		// In Git Bash too, which takes C:/ and would not take C:\.
		path := shellquote.POSIX(filepath.ToSlash(exe))
		return strings.NewReplacer("<shell>", string(s), "<loadline>", path).Replace(posixScript), nil
	default:
		return "", fmt.Errorf("there is no function for %q", s)
	}
}

// posixScript is for bash and zsh. In the form "function claude", an alias of
// that name cannot break the definition, and with ${1+"$@"}, neither can set -u
// break a call without arguments in the bash of macOS.
//
// A shell looks an alias up before a function, though. One like "claude --x" or
// "A=1 claude" leads to the function, and one like "/path/claude" goes past it, to
// plain claude on whatever account the shell is set to. So the script says when
// it finds an alias that it does not know to lead to the function. It does not
// know quotes, for one: A="a b" claude gets the notice too. The parentheses keep
// the variables out of the user's shell.
const posixScript = `# loadline shell-init <shell>: claude runs on the account its folder is assigned to.
# It comes from ` + "`" + `eval "$(loadline shell-init <shell>)"` + "`" + ` in your profile; delete that line to stop.
function claude {
  if [ -x <loadline> ]; then
    <loadline> start ${1+"$@"}
  else
    printf 'loadline: not found at %s; running claude without it, on the account your shell is set to\n' <loadline> >&2
    command claude ${1+"$@"}
  fi
}
( if found=$(alias claude 2>/dev/null); then
  found=${found#alias }
  before="(noglob|nocorrect)[[:blank:]]+|[A-Za-z_][A-Za-z0-9_]*=[^[:blank:];&|]*[[:blank:]]+"
  leads="^claude='?[[:blank:]]*($before)*\\\\?claude('?\$|[[:blank:]])"
  [[ $found =~ $leads ]] || printf 'loadline: the alias %s can go past Loadline, and claude then runs without the account of its folder; delete that alias\n' "$found" >&2
fi )
`
