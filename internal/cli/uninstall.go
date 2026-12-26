package cli

import (
	"context"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/install"
)

// otherConfigDirsNotice closes an uninstall that was given no --config-dir, so
// it reached only the default config dir.
const otherConfigDirsNotice = "If you installed Loadline into other Claude Code config directories, " +
	"run loadline uninstall with the same --config-dir flags you gave loadline install, " +
	"or sessions there keep using Loadline."

// runUninstall takes Loadline's entries out of each settings file and
// restores the user's own status line. Like install it shows the changes and
// asks unless --yes, and --dry-run writes nothing.
func runUninstall(ctx context.Context, args []string, stdio IO, platform config.Platform) int {
	flags := newFlagSet("uninstall", stdio)
	edit := addEditFlags(flags)
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return fail(stdio, err)
	}
	files, err := settingsFiles(edit.dirs)
	if err != nil {
		return fail(stdio, err)
	}
	exe := install.InstalledPath(paths.DataDir)
	edits, err := planEdits(ctx, files, func(settings []byte) ([]byte, []install.Change, []string, error) {
		out, changes, err := install.Revert(settings, exe)
		return out, changes, nil, err
	})
	if err != nil {
		return fail(stdio, err)
	}

	out := &printer{w: stdio.Out}
	code, proceed := review(out, stdio, edits, reviewOptions{
		dryRun: edit.dryRun, yes: edit.yes, nothingToDo: "Nothing to remove.",
	})
	if proceed {
		if err := writeEdits(ctx, out, edits, ifInterrupted{next: runAgain}); err != nil {
			return fail(stdio, err)
		}
	}
	// Every run that ends well without --config-dir reached only the default
	// config dir, so it closes by naming the others it could not. A decline or
	// an error, which do not end exitOK, say nothing.
	if code == exitOK && len(edit.dirs) == 0 {
		out.printf("%s\n", otherConfigDirsNotice)
	}
	return out.exit(stdio, code)
}
