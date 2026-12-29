package accountcmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/install"
)

var errNoPurpose = errors.New("--purpose is required: say what this account is for")

const installedIsAnotherProgram = "The installed Loadline is another version, which may not be able to read what this " +
	"command writes to config.json. Run loadline install first, then this command again.\n"

// refuseIfAnotherInstalled refuses accounts add, before it reads the config,
// plans or asks anything, when a different Loadline is installed: install would
// replace it, and until it does, the installed version may not read what this
// writes to config.json. A dry run, and a config apart from the data directory,
// leave a locked data directory locked, with the installed program out of reach.
func (f addFlags) refuseIfAnotherInstalled(paths config.Paths, report accountReport) (int, bool) {
	another, err := installedIsAnother(paths.DataDir)
	// Outside Windows, install lets the user back into the data directory alone,
	// which does not help with a bin or a program that keeps them out itself.
	if datadir.SecureLetsRead(filepath.Dir(install.InstalledPath(paths.DataDir)), err) {
		if *f.dryRun && paths.ConfigInDataDir() {
			err = f.putRightFirst(err)
		} else {
			err = fmt.Errorf("%w; run loadline install, which lets you back in or says what keeps you out", err)
		}
	}
	if err != nil {
		return report.endsWith(err), false
	}
	if !another {
		return console.ExitOK, true
	}
	_, _ = fmt.Fprint(report.stdio.Err, installedIsAnotherProgram)
	return console.ExitFailure, false
}

// installedIsAnother reports whether the installed binary differs from the one
// now running. install plans a replacement (an update) for a different binary
// and an addition where none is installed, which tells the two apart.
func installedIsAnother(dataDir string) (bool, error) {
	src, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("find the running binary: %w", err)
	}
	changes, err := install.PlanSelfInstall(src, dataDir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(changes, func(c install.Change) bool { return c.Action == install.ActionUpdate }), nil
}

// addFlags are the flags of accounts add.
type addFlags struct {
	changeFlags
	purpose, label *string
	noMCP          *bool
}

// runAccountsAdd sets up ~/.claude-NAME as an account that shares the main one's
// files, enters it in the config and copies the main account's MCP servers. It
// does what is left to do, so running it again finishes a run that stopped, puts
// back what is missing, or changes nothing.
//
// The folder is ready before the config names it, and claude is run last: it
// would make a folder that is not there.
func runAccountsAdd(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := addFlags{changeFlags: newChangeFlags("add", stdio)}
	flags.purpose = flags.String("purpose", "", "what the account is for, a `text` of up to 40 characters; a new account needs one")
	flags.label = flags.String("label", "", "the `name` that config.json and the dashboard give the account (default NAME with a capital)")
	flags.noMCP = flags.Bool("no-mcp", false, "copy no MCP servers")
	name, code, ok := flags.parse(args)
	if !ok {
		return code
	}
	report := newAccountReport(stdio)
	paths, err := platform.Paths()
	if err != nil {
		return report.endsWith(err)
	}
	if code, ok := flags.prepareDataDir(paths, platform.TrustFrom, report); !ok {
		return code
	}
	if code, ok := flags.refuseIfAnotherInstalled(paths, report); !ok {
		return code
	}
	m, err := loadAccountMap(ctx, platform)
	if err != nil {
		return report.endsWith(err)
	}
	bin := ""
	if hasNativeClaude(m.home) {
		bin = nativeBin(m.home)
	}
	layout, err := m.layout(name, bin)
	if errors.Is(err, accountsetup.ErrBadName) {
		return flags.misused(err)
	}
	if err != nil {
		return report.endsWith(err)
	}
	entry, code, ok := flags.entry(m, layout, report)
	if !ok {
		return code
	}
	addition, ok, err := planAccountAddition(m, layout, entry, report)
	if err != nil {
		return report.endsWith(err)
	}
	if !ok {
		return report.exit(console.ExitFailure)
	}
	if !*flags.noMCP {
		addition.mcp = planMCPCopy(ctx, m, layout)
	}
	return addition.carryOut(ctx, report, *flags.dryRun, *flags.yes)
}

// hasNativeClaude reports whether the claude that the launchers start is there.
func hasNativeClaude(home string) bool {
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	info, err := os.Stat(filepath.Join(nativeBin(home), name))
	return err == nil && !info.IsDir()
}

// entry returns the account as the config is to have it. Of what the flags leave
// out, the config's own entry has the label and the purpose. When the arguments
// do not do, it returns false with the exit code.
func (f addFlags) entry(m accountMap, layout accountsetup.Layout, report accountReport) (config.AccountSetting, int, bool) {
	none := config.AccountSetting{}
	recorded, _, err := m.cfg.AccountAt(dirOf(layout), m.home)
	if err != nil {
		return none, report.endsWith(m.refused(err, "")), false
	}
	entry := config.AccountSetting{
		ConfigDir: "~/" + filepath.Base(layout.Folder),
		Label:     cmp.Or(strings.TrimSpace(*f.label), recorded.Label, strings.ToUpper(layout.Name[:1])+layout.Name[1:]),
		Purpose:   cmp.Or(strings.TrimSpace(*f.purpose), recorded.Purpose),
	}
	for _, given := range []struct{ name, value string }{{"label", *f.label}, {"purpose", *f.purpose}} {
		if console.IsSet(f.FlagSet, given.name) && strings.TrimSpace(given.value) == "" {
			return none, f.misused(errors.New("--" + given.name + " must not be empty")), false
		}
	}
	if entry.Purpose == "" {
		return none, f.misused(errNoPurpose), false
	}
	// Whether the config can hold them has nothing to do with what it holds.
	if _, _, err := config.AddAccount(nil, entry, m.home); err != nil && !errors.Is(err, config.ErrDefaultAccount) {
		return none, f.misused(err), false
	}
	return entry, console.ExitOK, true
}

// accountAddition is what accounts add is about to do.
type accountAddition struct {
	accounts accountMap
	layout   accountsetup.Layout
	entry    config.AccountSetting
	setup    accountsetup.Setup
	// edited is the config with the account, unless change says that it has it
	// already.
	edited []byte
	change config.AccountChange
	mcp    mcpCopy
}

// planAccountAddition changes nothing. It returns false when something is in the
// way, once it has said what.
func planAccountAddition(m accountMap, layout accountsetup.Layout, entry config.AccountSetting, report accountReport) (accountAddition, bool, error) {
	a := accountAddition{accounts: m, layout: layout, entry: entry}
	var err error
	if a.setup, err = accountsetup.Plan(layout, accountsetup.OSFS{}, time.Now()); err != nil {
		return a, false, err
	}
	if len(a.setup.Conflicts) > 0 {
		report.conflicts(a.setup.Conflicts)
		report.out.Printf(unchangedLine)
		return a, false, nil
	}
	a.edited, a.change, err = config.AddAccount(m.content, entry, m.home)
	switch {
	case errors.Is(err, config.ErrLabelTaken):
		return a, false, m.refused(err, "; give this one another with --label")
	case errors.Is(err, config.ErrLabelDiffers):
		return a, false, m.refused(err, "; leave --label out, or change the label in config.json, in projects too")
	case err != nil:
		return a, false, m.refused(err, "")
	}
	// An entry that has a label keeps its own spelling of it.
	if recorded, _, err := m.cfg.AccountAt(dirOf(layout), m.home); err == nil {
		a.entry.Label = cmp.Or(recorded.Label, entry.Label)
	}
	return a, true, nil
}

func (a accountAddition) carryOut(ctx context.Context, report accountReport, dryRun, yes bool) int {
	named := nameAccount(a.entry.Label, a.layout.Name, "")
	hadFolder := isThere(a.layout.Folder)
	nothingToDo := len(a.setup.Steps) == 0 && len(a.mcp.steps) == 0 && a.change == config.AccountUnchanged
	if !nothingToDo {
		report.planned(nameAccount(a.entry.Label, a.layout.Name, a.entry.Purpose))
		report.steps(a.setup.Steps)
		switch a.change {
		case config.AccountAdded:
			report.line("  config   %s added to %s", named, a.accounts.file)
		case config.AccountUpdated:
			report.line("  config   %s changed in %s", named, a.accounts.file)
		case config.AccountUnchanged:
		}
		report.steps(a.mcp.steps)
	}
	a.remark(report)
	if nothingToDo {
		if a.mcp.again {
			report.line("Everything but the MCP servers is set up for account %s in %s.", named, a.layout.Folder)
		} else {
			report.line("Nothing left to do for account %s in %s.", named, a.layout.Folder)
		}
		return report.exit(a.mcp.exitCode())
	}
	if hadFolder && (changesFolder(a.setup.Steps, a.layout) || len(a.mcp.steps) > 0) {
		report.out.Printf(closeSessionsLine)
	}
	if dryRun {
		report.out.Printf(dryRunLine)
		return report.exit(console.ExitOK)
	}
	if code, ok := report.agreed(ctx, "Apply these changes?", yes); !ok {
		return code
	}
	return a.apply(ctx, report, !hadFolder)
}

// remark prints what there is to know besides the changes.
func (a accountAddition) remark(report accountReport) {
	report.notes(slices.Concat(a.setup.Notes, a.mcp.notes))
	report.warn(a.setup.Warnings...)
	report.warn(a.mcp.warnings...)
	shared := filepath.Join(a.layout.Main, "settings.json")
	// Planning has read the file, so one that cannot be read by now changed in
	// this moment.
	settings, _ := os.ReadFile(filepath.Clean(shared))
	if warning := accountsetup.SharedCredentialsWarning(shared, accountsetup.SharedCredentials(settings)); warning != "" {
		report.warn(warning)
	}
}

func (a accountAddition) apply(ctx context.Context, report accountReport, isNew bool) int {
	state := "the account is not set up yet"
	if a.change != config.AccountAdded {
		state = "the account is not changed as planned yet"
	}
	state += ", and " + a.accounts.file + " is as it was"
	if err := a.accounts.makeDir(); err != nil {
		return report.endedBy(nil, err, state)
	}
	applied, err := takeAccountSteps(ctx, a.setup.Steps)
	if err != nil {
		return report.endedBy(applied.Steps, err, state)
	}
	report.warn(applied.Warnings...)
	for _, step := range applied.Steps {
		switch {
		case step.Target == "":
		case step.Op == accountsetup.KeepDays:
			report.line("The settings as they were are in %s.", step.Target)
		case step.Op == accountsetup.MoveAside:
			report.line("The prompts that this account had are in %s.", step.Target)
		}
	}
	if a.change != config.AccountUnchanged {
		if err := a.accounts.replace(ctx, a.edited); err != nil {
			entry := "the account is not entered in " + a.accounts.file + " yet"
			if a.change == config.AccountUpdated {
				entry = "its entry in " + a.accounts.file + " is not changed yet"
			}
			return report.endedBy(nil, err, "the account's folder is set up, but "+entry)
		}
	}
	code := a.mcp.carryOut(ctx, report, a.accounts, a.layout)
	report.line("%s", a.ready(isNew))
	if a.change != config.AccountUnchanged {
		report.out.Printf(configReadLine)
	}
	return report.exit(code)
}

// ready says how to start claude on the account.
func (a accountAddition) ready(isNew bool) string {
	start := fmt.Sprintf("run loadline start with the environment variable LOADLINE_ACCOUNT set to %s", config.QuoteLabel(a.entry.Label))
	comma := ","
	if a.launcherStarts() {
		start, comma = "run '"+a.layout.LauncherName()+"'", ""
	}
	if isNew {
		return fmt.Sprintf("ready    %s. Next: %s%s and sign in with this account's email.", a.layout.Folder, start, comma)
	}
	return fmt.Sprintf("ready    %s. To use it, %s. If it has no sign-in yet, sign in there with this account's email.", a.layout.Folder, start)
}

// launcherStarts reports whether the launcher's name, typed in a shell, starts
// the launcher that Loadline wrote. The shell can look elsewhere, or find a file
// of the user's own.
func (a accountAddition) launcherStarts() bool {
	if !accountsetup.HasLaunchers(a.layout, accountsetup.OSFS{}) {
		return false
	}
	found, err := exec.LookPath(a.layout.LauncherName())
	if err != nil {
		return false
	}
	folder, err := os.Stat(filepath.Dir(found))
	if err != nil {
		return false
	}
	bin, err := os.Stat(a.layout.Bin)
	return err == nil && os.SameFile(folder, bin)
}
