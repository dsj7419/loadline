package accountcmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/shellinit"
)

var errOneShell = errors.New("name one shell")

// RunShellInit prints the function for the shell that args name. The user has
// the profile run that, which Loadline never touches.
func RunShellInit(args []string, stdio console.IO) int {
	flags := console.NewFlagSet("shell-init", stdio, "bash|zsh")
	if code, ok := console.Parse(flags, args, stdio); !ok {
		return code
	}
	shell, err := namedShell(flags.Args())
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline shell-init: %v\n", err)
		flags.Usage()
		return console.ExitUsage
	}

	// The path of this program, and not the name it was called by: that can be
	// a loadline.cmd, and cmd.exe would act on some of claude's arguments, and
	// ask whether to end the batch job at each Ctrl+C.
	exe, err := os.Executable()
	if err != nil {
		return console.Fail(stdio, fmt.Errorf("find the path of loadline: %w", err))
	}
	script, err := shellinit.Script(shell, exe)
	if err != nil {
		return console.Fail(stdio, err)
	}
	return console.PrintStdout(stdio, script)
}

func namedShell(names []string) (shellinit.Shell, error) {
	if len(names) != 1 {
		return "", errOneShell
	}
	return shellinit.Parse(names[0])
}
