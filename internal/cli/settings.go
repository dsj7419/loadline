package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/pathkey"
	"github.com/dsj7419/loadline/internal/textdiff"
)

// This file holds what install and uninstall share: both plan an edit of one
// or more Claude Code settings files, show it, ask, and write it.

// settingsIn returns what file holds. Empty settings stand in for a file that does
// not exist yet.
func settingsIn(file fileedit.File) []byte {
	if file.Content == nil {
		return []byte("{}\n")
	}
	return file.Content
}

// editFlags are the flags of a command that edits settings files.
type editFlags struct {
	dirs   configDirs
	dryRun bool
	yes    bool
}

func addEditFlags(flags *flag.FlagSet) *editFlags {
	f := &editFlags{}
	addConfigDirFlag(flags, &f.dirs, "edit")
	flags.BoolVar(&f.dryRun, "dry-run", false, "show the changes and write nothing")
	flags.BoolVar(&f.yes, "yes", false, "apply the changes without asking")
	return f
}

// addConfigDirFlag declares --config-dir on flags, gathering each one into
// dirs. verb begins its help, as in "check" or "edit".
func addConfigDirFlag(flags *flag.FlagSet, dirs *configDirs, verb string) {
	flags.Var(dirs, "config-dir", verb+" `dir`/settings.json; repeat for several Claude Code config dirs (default ~/.claude)")
}

// configDirs collects every --config-dir.
type configDirs []string

func (d *configDirs) String() string { return strings.Join(*d, ", ") }

func (d *configDirs) Set(dir string) error {
	*d = append(*d, dir)
	return nil
}

// checkPortFlag reports a usage error naming the command, and false, when an
// explicit --port is not a valid port. Without --port, or with a valid one, it
// returns true.
func checkPortFlag(flags *flag.FlagSet, port int, stdio console.IO) (int, bool) {
	if console.IsSet(flags, "port") {
		if err := config.ValidatePort(port); err != nil {
			_, _ = fmt.Fprintf(stdio.Err, "loadline %s: --port: %v\n", flags.Name(), err)
			return console.ExitUsage, false
		}
	}
	return console.ExitOK, true
}

func isFile(path string) bool {
	info, err := os.Stat(filepath.Clean(path))
	return err == nil && !info.IsDir()
}

// missingClaudeDirError is the error of a home that Claude Code has never run in: the
// dir to read is the one it keeps, and running claude once is what makes it.
type missingClaudeDirError struct{ path string }

func (e *missingClaudeDirError) Error() string { return "config dir " + e.path + " does not exist" }

// claudeDirAdvice adds what makes a missing ~/.claude, for install and doctor.
// Uninstall and token rotate read the same folders, and someone who takes
// Loadline out or changes its token needs no advice about running claude, so
// they get the error as it is. So does a --config-dir that is not there: a typo
// is more likely than an account.
func claudeDirAdvice(err error) error {
	var missing *missingClaudeDirError
	if errors.As(err, &missing) {
		return fmt.Errorf("%w; run claude once, and it makes one", missing)
	}
	return err
}

// settingsFilesToWrite is settingsFiles for command, which writes to them. It
// fails when they would become root's (fsperm.RefuseSudo).
func settingsFilesToWrite(command string, dirs []string) ([]string, error) {
	files, err := settingsFiles(dirs)
	if err != nil {
		return nil, err
	}
	folders := make([]string, 0, len(files))
	for _, file := range files {
		folders = append(folders, filepath.Dir(file))
	}
	return files, fsperm.RefuseSudo(command, folders...)
}

// settingsFiles returns the settings.json in each config dir, or in ~/.claude
// when none is given, once each however the dir is spelled. A leading ~/ is
// the home folder, as in config.json, since not every shell expands it. Each
// dir must exist: a missing one is more likely a typo than an account.
func settingsFiles(dirs []string) ([]string, error) {
	home, homeErr := os.UserHomeDir()
	// named says that the user gave the dirs, which a missing one may misspell.
	named := len(dirs) > 0
	if !named {
		if homeErr != nil {
			return nil, fmt.Errorf("find the home directory: %w", homeErr)
		}
		dirs = []string{"~/.claude"}
	}

	files := make([]string, 0, len(dirs))
	seen := map[string]bool{}
	for _, dir := range dirs {
		expanded, err := config.ExpandHome(dir, home)
		if err != nil {
			return nil, fmt.Errorf("--config-dir %w", err)
		}
		abs, err := config.AbsDir(expanded)
		if err != nil {
			return nil, fmt.Errorf("resolve config dir %s: %w", dir, err)
		}
		info, err := os.Stat(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !named {
				return nil, &missingClaudeDirError{path: abs}
			}
			return nil, fmt.Errorf("config dir %s does not exist", abs)
		case err != nil:
			return nil, fmt.Errorf("read config dir %s: %w", abs, err)
		case !info.IsDir():
			return nil, fmt.Errorf("config dir %s is not a directory", abs)
		}
		settings := filepath.Join(abs, "settings.json")
		key := settingsKey(settings)
		if seen[key] {
			continue
		}
		seen[key] = true
		files = append(files, settings)
	}
	return files, nil
}

// settingsKey compares where a dir's settings.json resolves to, not the dir
// itself, so two dirs that reach one file through a link edit it once. A hard
// link is no link to follow, so its two names resolve apart and each is edited.
func settingsKey(settings string) string {
	resolved, err := fspath.Resolved(settings)
	if err != nil {
		resolved = settings
	}
	return pathkey.Key(resolved)
}

// installCommand returns the command that installs into the settings file at
// path: install finds the usual one by itself, and any other by --config-dir.
// With forward slashes, one pair of double quotes serves the shells of each
// system, Git Bash included. A folder that one of them could still read as
// another stays out of the command.
func installCommand(path string) string {
	const command = "loadline install"
	usual, _ := settingsFiles(nil)
	if slices.ContainsFunc(usual, func(file string) bool { return settingsKey(file) == settingsKey(path) }) {
		return command
	}
	dir := filepath.ToSlash(filepath.Dir(path))
	if fsperm.PasteUnsafe(dir) || strings.Contains(dir, `\`) {
		return command + " with --config-dir for the folder of this file"
	}
	return command + ` --config-dir "` + dir + `"`
}

// planner plans the edit of one settings file's contents.
type planner func(settings []byte) (out []byte, changes []install.Change, warnings []string, err error)

// settingsEdit is a settings file and what a command will write to it.
type settingsEdit struct {
	file     fileedit.File
	out      []byte
	changes  []install.Change
	warnings []string
}

func (e settingsEdit) pending() bool { return install.HasEdits(e.changes) }

func (e *settingsEdit) plan(plan planner) error {
	out, changes, warnings, err := plan(settingsIn(e.file))
	if err != nil {
		return fmt.Errorf("%s: %w", e.file.Path, err)
	}
	e.out, e.changes, e.warnings = out, changes, warnings
	return nil
}

// planEdits reads each file and plans its edit. Nothing is written yet when
// ctx ends while it waits to read one.
func planEdits(ctx context.Context, files []string, plan planner) ([]settingsEdit, error) {
	edits := make([]settingsEdit, 0, len(files))
	for _, path := range files {
		file, err := fileedit.ReadWhenFree(ctx, path)
		switch {
		case errors.Is(err, fileedit.ErrInterrupted):
			return nil, fmt.Errorf("%w, so %s", err, console.RunAgain)
		case err != nil:
			return nil, err
		}
		edit := settingsEdit{file: file}
		if err := edit.plan(plan); err != nil {
			return nil, err
		}
		edits = append(edits, edit)
	}
	return edits, nil
}

type reviewOptions struct {
	dryRun bool
	yes    bool
	// nothingToDo is printed when nothing needs a change.
	nothingToDo string
	// binary lists what installing the binary at binaryPath changes.
	binary     []install.Change
	binaryPath string
}

// review shows the changes and their warnings and decides whether to make
// them. When the command should stop instead, because there is nothing to
// change, the run is dry or the user declines, it returns false with the
// exit code.
func review(out *console.Printer, stdio console.IO, edits []settingsEdit, o reviewOptions) (int, bool) {
	showChanges(out, o.binaryPath, o.binary)
	for _, e := range edits {
		show(out, e)
		for _, warning := range e.warnings {
			console.Warn(stdio, fmt.Errorf("%s: %s", e.file.Path, warning))
		}
	}

	switch {
	case out.Err() != nil:
		// Nobody saw the changes, so they must not be made.
		return out.Exit(stdio, console.ExitFailure), false
	case upToDate(o.binary, edits):
		out.Printf("%s\n", o.nothingToDo)
		return out.Exit(stdio, console.ExitOK), false
	case o.dryRun:
		out.Printf("Dry run: nothing was written.\n")
		return out.Exit(stdio, console.ExitOK), false
	case o.yes:
		return console.ExitOK, true
	}

	yes, err := console.Confirm(out, stdio.In, "Apply these changes?")
	if err != nil {
		return console.Fail(stdio, err), false
	}
	if !yes {
		out.Printf("Nothing was changed.\n")
		return out.Exit(stdio, console.ExitFailure), false
	}
	return console.ExitOK, true
}

// upToDate reports whether neither the binary nor any settings file needs a
// change.
func upToDate(binary []install.Change, edits []settingsEdit) bool {
	return !install.HasEdits(binary) && !slices.ContainsFunc(edits, settingsEdit.pending)
}

// show prints an edit's changes as a list and as a unified diff, with the
// ingest token masked.
func show(out *console.Printer, e settingsEdit) {
	if len(e.changes) == 0 {
		return
	}
	showChanges(out, e.file.Path, e.changes)
	out.Printf("%s", textdiff.Unified(e.file.Path, install.MaskToken(e.file.Content), install.MaskToken(e.out)))
}

func showChanges(out *console.Printer, header string, changes []install.Change) {
	if len(changes) == 0 {
		return
	}
	out.Printf("%s\n", header)
	list := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, c := range changes {
		_, _ = fmt.Fprintf(list, "  %s\t%s\t%s\n", c.Action, c.Path, c.Detail)
	}
	_ = list.Flush()
}

// ifInterrupted is what a command that is interrupted among its edits says,
// besides which files are changed and which are not.
type ifInterrupted struct {
	// before is what the command did before the first edit, empty for nothing.
	before string
	// next is what to do.
	next string
}

// writeEdits applies each edit that changes its file and says where the
// backup went. It begins none once ctx has ended, and then its error says
// which files are changed and which are not, with what says adds.
func writeEdits(ctx context.Context, out *console.Printer, edits []settingsEdit, says ifInterrupted) error {
	var left, changed []string
	for _, e := range edits {
		if e.pending() {
			left = append(left, e.file.Path)
		}
	}
	interrupted := func(err error) error {
		var said []string
		if says.before != "" {
			said = append(said, says.before)
		}
		if len(changed) > 0 {
			said = append(said, "already changed: "+strings.Join(changed, ", "))
		}
		said = append(said, "not changed: "+strings.Join(left, ", "), says.next)
		return fmt.Errorf("%w; %s", err, strings.Join(said, "; "))
	}
	for _, e := range edits {
		if !e.pending() {
			continue
		}
		if ctx.Err() != nil {
			return interrupted(errors.New("interrupted"))
		}
		backup, err := install.Apply(ctx, e.file, e.out, time.Now())
		switch {
		case errors.Is(err, fileedit.ErrInterrupted):
			return interrupted(err)
		case errors.Is(err, install.ErrChangedSincePlan):
			return fmt.Errorf("%w; nothing was written to it, so run the command again", err)
		case err != nil:
			return err
		}
		left, changed = left[1:], append(changed, e.file.Path)
		if backup == "" {
			out.Printf("Created %s\n", e.file.Path)
		} else {
			out.Printf("Updated %s (backup: %s)\n", e.file.Path, backup)
		}
	}
	return nil
}
