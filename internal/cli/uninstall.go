package cli

import (
	"context"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/selfinstall"
)

// otherConfigDirsNotice closes an uninstall that was given no --config-dir, so
// it reached only the default config dir.
const otherConfigDirsNotice = "If you installed Loadline into other Claude Code config directories, " +
	"run loadline uninstall with the same --config-dir flags you gave loadline install, " +
	"or sessions there keep using Loadline."

// runUninstall takes Loadline's entries out of each settings file and
// restores the user's own status line. Like install it shows the changes and
// asks unless --yes, and --dry-run writes nothing.
func runUninstall(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := console.NewFlagSet("uninstall", stdio)
	edit := addEditFlags(flags)
	if code, ok := console.ParseFlags(flags, args, stdio); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	files, err := settingsFilesToWrite(flags.Name(), edit.dirs)
	if err != nil {
		return console.Fail(stdio, err)
	}
	exe := selfinstall.Path(paths.DataDir)
	edits, err := planEdits(ctx, files, func(settings []byte) ([]byte, []install.Change, []string, error) {
		out, changes, err := install.Revert(settings, exe)
		return out, changes, nil, err
	})
	if err != nil {
		return console.Fail(stdio, err)
	}

	out := console.NewPrinter(stdio.Out)
	code, proceed := review(ctx, out, stdio, edits, reviewOptions{
		dryRun: edit.dryRun, yes: edit.yes, nothingToDo: "Nothing to remove.",
	})
	if code != console.ExitOK {
		return code
	}
	if proceed {
		if err := writeEdits(ctx, out, edits, ifInterrupted{next: console.RunAgain}); err != nil {
			return console.Fail(stdio, err)
		}
	}
	if len(edit.dirs) == 0 {
		out.Printf("%s\n", otherConfigDirsNotice)
	}
	return out.Exit(stdio, console.ExitOK)
}
