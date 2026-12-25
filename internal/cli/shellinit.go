package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/dsj7419/loadline/internal/shellinit"
)

var errOneShell = errors.New("name one shell")

// runShellInit prints the function for the shell that args name. The user has
// the profile run that, which Loadline never touches.
func runShellInit(args []string, stdio IO) int {
	flags := newFlagSet("shell-init bash|zsh", stdio)
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return exitOK
	} else if err != nil {
		return exitUsage
	}
	shell, err := namedShell(flags.Args())
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline shell-init: %v\n", err)
		flags.Usage()
		return exitUsage
	}

	// The path of this program, and not the name it was called by: that can be
	// a loadline.cmd, and cmd.exe would act on some of claude's arguments.
	exe, err := os.Executable()
	if err != nil {
		return fail(stdio, fmt.Errorf("find the path of loadline: %w", err))
	}
	script, err := shellinit.Script(shell, exe)
	if err != nil {
		return fail(stdio, err)
	}
	return printStdout(stdio, script)
}

func namedShell(names []string) (shellinit.Shell, error) {
	if len(names) != 1 {
		return "", errOneShell
	}
	return shellinit.Parse(names[0])
}
