// Package accountcmd holds the commands that set up Claude Code accounts and
// start claude in them. None may know how much of an account's limits is used,
// so the package may import nothing that leads to usage. Package guardrail says
// why, and its tests hold it.
package accountcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/termtext"
)

const accountsUsage = `Usage: loadline accounts <command>

Commands:
  add NAME     Set up ~/.claude-NAME as an account that shares ~/.claude, or finish or repair it
  list         List the accounts, what each is for and whether it shares ~/.claude
  remove NAME  Take ~/.claude-NAME apart from ~/.claude again; no file of yours is deleted

Run loadline accounts add -h for the flags of add, and the same with remove.
`

const (
	dryRunLine        = "Dry run: nothing was written.\n"
	unchangedLine     = "Nothing was changed.\n"
	configReadLine    = "loadline start reads config.json each time; the dashboard picks up the change when its server next starts.\n"
	closeSessionsLine = "Close every Claude Code session of this account first: one that is running can write over what Loadline changes here.\n"
)

// takeAccountSteps is what accounts add and remove take their steps with. Tests
// replace it to have a step fail.
var takeAccountSteps = accountsetup.Apply

// RunAccounts adds, lists or removes the accounts that share the main one's
// files. People choose between accounts by what each is for.
func RunAccounts(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stdio.Err, accountsUsage)
		return console.ExitUsage
	}
	switch args[0] {
	case "add":
		return runAccountsAdd(ctx, args[1:], stdio, platform)
	case "list":
		return runAccountsList(ctx, args[1:], stdio, platform)
	case "remove":
		return runAccountsRemove(ctx, args[1:], stdio, platform)
	case "help", "-h", "--help":
		return console.PrintStdout(stdio, accountsUsage)
	default:
		_, _ = fmt.Fprintf(stdio.Err, "loadline accounts: unknown command %q\n\n%s", args[0], accountsUsage)
		return console.ExitUsage
	}
}

// changeFlags are the flags of a command that changes an account.
type changeFlags struct {
	*flag.FlagSet
	dryRun, yes *bool
}

// newChangeFlags returns the flags of loadline accounts command.
func newChangeFlags(command string, stdio console.IO) changeFlags {
	flags := console.NewFlagSet("accounts "+command, stdio, "NAME")
	return changeFlags{
		FlagSet: flags,
		dryRun:  flags.Bool("dry-run", false, "show the changes and write nothing"),
		yes:     flags.Bool("yes", false, "apply the changes without asking"),
	}
}

// parse reads args, the flags and the name of the account in any order. When the
// command should not go on it returns false with the exit code, as
// console.Parse does.
func (f changeFlags) parse(args []string, stdio console.IO) (name string, code int, ok bool) {
	var names []string
	for {
		if code, ok := console.Parse(f.FlagSet, args, stdio); !ok {
			return "", code, false
		}
		if f.NArg() == 0 {
			break
		}
		names, args = append(names, f.Arg(0)), f.Args()[1:]
	}
	if len(names) != 1 {
		return "", f.misused(errors.New("name one account, such as work")), false
	}
	return names[0], console.ExitOK, true
}

// misused says what is wrong with the arguments, and returns the exit code for
// that.
func (f changeFlags) misused(err error) int {
	_, _ = fmt.Fprintf(f.Output(), "loadline %s: %s\n", f.Name(), termtext.Error(err))
	f.Usage()
	return console.ExitUsage
}

// accountMap is the config as the accounts commands read it.
type accountMap struct {
	home string
	// file is the path of config.json, and content what it holds, or nil when
	// there is none.
	file    string
	content []byte
	cfg     config.Config
	// dataDir is the data directory, or empty when config.json is apart from it,
	// and trustFrom the platform's TrustFrom.
	dataDir, trustFrom string
}

// loadAccountMap reads the config. Nothing is changed yet when ctx ends while it
// waits for a program that keeps others from reading the file.
func loadAccountMap(ctx context.Context, platform config.Platform) (accountMap, error) {
	home, err := absoluteHome()
	if err != nil {
		return accountMap{}, err
	}
	paths, err := platform.Paths()
	if err != nil {
		return accountMap{}, err
	}
	m := accountMap{home: home, file: paths.ConfigFile}
	if paths.ConfigInDataDir() {
		m.dataDir, m.trustFrom = paths.DataDir, platform.TrustFrom
	}
	m.content, err = fileedit.ReadWhenFree(ctx, m.file)
	switch {
	case errors.Is(err, fileedit.ErrInterrupted):
		return accountMap{}, fmt.Errorf("%w, so %s", err, console.RunAgain)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return accountMap{}, err
	}
	m.cfg, err = config.Load(m.file, home)
	if err != nil {
		return accountMap{}, fmt.Errorf("fix config.json first: %w", err)
	}
	return m, nil
}

// prepareDataDir refuses the data directory where install refuses it, and secures
// it as install does before the command reads anything in it and writes
// config.json there. It prints the note securing returns, and returns false with
// the exit code when it refuses. A dry run secures nothing: it is refused what
// Verify refuses, and ends when only securing would let it read the config.
// A config file apart from the data directory needs neither. Before all that, it
// refuses a command that would leave root's files in the home folder or beside the
// config (fsperm.RefuseSudo).
func (f changeFlags) prepareDataDir(paths config.Paths, trustFrom string, report accountReport) (int, bool) {
	home, err := absoluteHome()
	if err == nil {
		err = fsperm.RefuseSudo(f.Name(), home, filepath.Dir(paths.ConfigFile))
	}
	if err != nil {
		return report.endsWith(err), false
	}
	if !paths.ConfigInDataDir() {
		return console.ExitOK, true
	}
	if err := datadir.Verify(paths.DataDir, trustFrom); err != nil {
		return report.endsWith(err), false
	}
	if *f.dryRun {
		// What the file says is not judged here, so no home is needed.
		if _, err := config.Load(paths.ConfigFile, ""); datadir.SecureLetsRead(paths.ConfigFile, err) {
			return report.endsWith(f.putRightFirst(err)), false
		}
		return console.ExitOK, true
	}
	note, err := datadir.SecureIfPresent(paths.DataDir, trustFrom)
	if note != "" {
		report.out.Printf("%s\n", note)
	}
	if err != nil {
		return report.endsWith(err), false
	}
	return console.ExitOK, true
}

func (f changeFlags) putRightFirst(err error) error {
	return datadir.PutRightFirst(err, "loadline "+f.Name())
}

// makeDir makes the folder of config.json where it is missing. Somebody else can
// have made the data directory since it was judged, while the question waited, so
// it is secured again, as install does once the user has agreed. Events dropped
// here are not counted, as in install: the user's own spool was made private
// before the question.
func (m accountMap) makeDir() error {
	if m.dataDir != "" {
		_, err := datadir.Secure(m.dataDir, m.trustFrom)
		return err
	}
	if err := fsperm.MkdirAll(filepath.Dir(m.file)); err != nil {
		return fmt.Errorf("%s: %w", m.file, err)
	}
	return nil
}

// replace writes edited over the config that m holds, unless an interrupt came
// before it. The folder is there: makeDir has made it, or the config was read
// from it.
func (m accountMap) replace(ctx context.Context, edited []byte) error {
	if ctx.Err() != nil {
		return accountsetup.ErrInterrupted
	}
	_, err := fileedit.Apply(ctx, m.file, m.content, edited, time.Now())
	return err
}

// refused is the error for an edit of the config that changes nothing.
func (m accountMap) refused(err error, advice string) error {
	return fmt.Errorf("%s: %w%s. Nothing was changed", m.file, err, advice)
}

// layout says where the account name has its files. bin is as
// accountsetup.NewLayout takes it.
func (m accountMap) layout(name, bin string) (accountsetup.Layout, error) {
	return accountsetup.NewLayout(m.home, name, bin, runtime.GOOS == "windows")
}

// nativeBin is the folder of Claude Code's native install.
func nativeBin(home string) string { return filepath.Join(home, ".local", "bin") }

// dirOf is the key of the account's folder in the config.
func dirOf(layout accountsetup.Layout) domain.ConfigDir {
	return config.ResolveConfigDir(layout.Folder, layout.Home)
}

// accountsBeside returns the accounts of the config without that of layout and the
// main one.
func (m accountMap) accountsBeside(layout accountsetup.Layout) []config.AccountSetting {
	return slices.DeleteFunc(slices.Clone(m.cfg.Accounts), func(account config.AccountSetting) bool {
		dir := account.Dir(m.home)
		return dir == dirOf(layout) || dir == config.ResolveConfigDir("", m.home)
	})
}

// isThere reports whether anything has the name path.
func isThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// accountReport says what a command is about to do and has done. What it prints
// can hold names from the disk and from the config, so all of it is printed as
// text.
type accountReport struct {
	out   *console.Printer
	stdio console.IO
}

func newAccountReport(stdio console.IO) accountReport {
	return accountReport{out: console.NewPrinter(stdio.Out), stdio: stdio}
}

func (r accountReport) line(format string, args ...any) {
	r.out.Printf("%s\n", termtext.Cell(fmt.Sprintf(format, args...)))
}

// say prints a problem.
func (r accountReport) say(format string, args ...any) {
	_, _ = fmt.Fprintf(r.stdio.Err, "loadline: %s\n", termtext.Cell(fmt.Sprintf(format, args...)))
}

func (r accountReport) warn(warnings ...string) {
	for _, warning := range warnings {
		r.say("warning: %s", warning)
	}
}

func (r accountReport) conflicts(conflicts []accountsetup.Conflict) {
	for _, conflict := range conflicts {
		r.say("%s", conflict)
	}
}

func (r accountReport) notes(notes []string) {
	for _, note := range notes {
		r.line("Note: %s", note)
	}
}

// list prints what the line before it speaks of.
func (r accountReport) list(items []string) {
	for _, item := range items {
		r.line("  %s", item)
	}
}

func (r accountReport) steps(steps []accountsetup.Step) {
	for _, step := range steps {
		r.line("  %s", step)
	}
}

func (r accountReport) planned(account string) {
	r.line("Planned for account %s, nothing is changed yet:", account)
}

// endsWith says why the command ends, and returns the exit code for that.
func (r accountReport) endsWith(err error) int {
	r.say("%v", err)
	return console.ExitFailure
}

// endedBy says how far the command got before err ended it: the steps that are
// done, and the state in which that leaves the account. An error can say itself
// what to do about it, so what is said here does not repeat that.
func (r accountReport) endedBy(done []accountsetup.Step, err error, state string) int {
	if len(done) > 0 {
		r.line("Done before that:")
		r.steps(done)
	}
	r.say("%v", err)
	next := "Once that is right, the next run goes on from here."
	if nothingToPutRight(err) {
		next = "Run the command again: it goes on from here."
	}
	r.say("%s. %s", state, next)
	return r.exit(console.ExitFailure)
}

// nothingToPutRight reports whether err only says that somebody interrupted the
// command, or changed a file meanwhile.
func nothingToPutRight(err error) bool {
	return slices.ContainsFunc([]error{
		accountsetup.ErrInterrupted, accountsetup.ErrSettingsChanged, fileedit.ErrInterrupted, fileedit.ErrChangedSincePlan,
	}, func(cause error) bool { return errors.Is(err, cause) })
}

func (r accountReport) exit(code int) int { return r.out.Exit(r.stdio, code) }

// agreed asks question, unless yes, and reports whether to go on. When not, it
// returns the exit code. Nobody can agree to what could not be shown.
func (r accountReport) agreed(ctx context.Context, question string, yes bool) (int, bool) {
	if r.out.Err() != nil {
		return r.exit(console.ExitFailure), false
	}
	if !yes {
		agreed, err := console.Confirm(r.out, r.stdio.In, question)
		if err != nil {
			return r.endsWith(err), false
		}
		if !agreed {
			r.out.Printf(unchangedLine)
			return r.exit(console.ExitFailure), false
		}
	}
	// Ctrl+C ends the context alone, not a prompt that still takes an answer.
	if ctx.Err() != nil {
		return r.endsWith(errors.New("interrupted; nothing was changed, so run the command again")), false
	}
	return console.ExitOK, true
}

// changesFolder reports whether one of steps is about something in the account's
// folder, where a session of the account works.
func changesFolder(steps []accountsetup.Step, layout accountsetup.Layout) bool {
	for _, step := range steps {
		if filepath.Dir(step.Path) == layout.Folder {
			return true
		}
	}
	return false
}

// nameAccount names an account by its label, or by name when it has none, and
// says what it is for.
func nameAccount(label, name, purpose string) string {
	named := name
	if label != "" {
		named = config.QuoteLabel(label)
	}
	if purpose != "" {
		named += " (" + purpose + ")"
	}
	return named
}
