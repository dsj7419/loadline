package accountcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
)

// runAccountsRemove takes an account apart from the main one: it removes the
// links, the launchers and then the account's entry in the config. The folder
// stays, with the account's sign-in and all its own files. No flag deletes it.
//
// The entry goes last. While it is there, the account is one that the next run
// can find, and that people see.
func runAccountsRemove(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := newChangeFlags("remove", stdio)
	name, code, ok := flags.parse(args, stdio)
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
	m, err := loadAccountMap(ctx, platform)
	if err != nil {
		return report.endsWith(err)
	}
	// The launchers go also when claude is not there any more.
	layout, err := m.layout(name, nativeBin(m.home))
	if errors.Is(err, accountsetup.ErrBadName) {
		return flags.misused(err)
	}
	if err != nil {
		return report.endsWith(err)
	}
	removal, err := planAccountRemoval(m, layout)
	if err != nil {
		return report.endsWith(err)
	}
	return removal.carryOut(ctx, report, *flags.dryRun, *flags.yes)
}

// accountRemoval is what accounts remove is about to do.
type accountRemoval struct {
	accountsetup.Removal
	accounts accountMap
	layout   accountsetup.Layout
	// edited is the config without the account, if listed says that it has it.
	edited []byte
	listed bool
	entry  config.AccountSetting
	// others are the accounts beside this one and the main one.
	others []config.AccountSetting
}

// planAccountRemoval changes nothing. It edits the config in memory first: a
// refusal has to come before any link is gone.
func planAccountRemoval(m accountMap, layout accountsetup.Layout) (accountRemoval, error) {
	r := accountRemoval{accounts: m, layout: layout}
	var err error
	r.edited, r.listed, err = config.RemoveAccount(m.file.Content, dirOf(layout), m.home)
	if err != nil {
		advice := ""
		if errors.Is(err, config.ErrAccountInUse) {
			advice = ". Give these folders to another account in config.json, and run the command again"
		}
		return r, m.refused(err, advice)
	}
	if r.entry, _, err = m.cfg.AccountAt(dirOf(layout), m.home); err != nil {
		return r, m.refused(err, "")
	}
	r.others = m.accountsBeside(layout)
	if r.Removal, err = accountsetup.PlanRemoval(layout, accountsetup.OSFS{}); err != nil {
		return r, fmt.Errorf("%s: %w", unchanged, err)
	}
	return r, nil
}

func (r accountRemoval) carryOut(ctx context.Context, report accountReport, dryRun, yes bool) int {
	hasFolder := isThere(r.layout.Folder)
	if len(r.Steps) == 0 && len(r.Conflicts) == 0 && !r.listed {
		report.warn(r.Warnings...)
		if !hasFolder {
			nowhere := "neither " + r.accounts.file.Path + " nor ~/.local/bin has anything of it"
			if len(r.Warnings) > 0 {
				nowhere = r.accounts.file.Path + " has nothing of it"
			}
			return report.endsWith(fmt.Errorf("there is no account %s: %s does not exist, and %s", r.layout.Name, r.layout.Folder, nowhere))
		}
		report.line("Nothing left to remove for account %s.", r.layout.Name)
		report.notes(r.Notes)
		r.sayWhatIsLeft(report)
		return report.exit(console.ExitOK)
	}

	named := nameAccount(r.entry.Label, r.layout.Name, r.entry.Purpose)
	if edits := r.editsConfig(); edits || len(r.Steps) > 0 {
		report.planned(named)
		report.steps(r.Steps)
		if edits {
			report.line("  config   %s taken out of %s", nameAccount(r.entry.Label, r.layout.Name, ""), r.accounts.file.Path)
		}
	}
	report.notes(r.Notes)
	report.warn(r.Warnings...)
	r.warnOfOthers(report)
	report.conflicts(r.Conflicts)
	if changesFolder(r.Steps, r.layout) {
		report.out.Printf(closeSessionsLine)
	}
	switch {
	case dryRun:
		report.out.Printf(dryRunLine)
		if len(r.Conflicts) > 0 {
			return report.exit(console.ExitFailure)
		}
		return report.exit(console.ExitOK)
	case len(r.Steps) == 0 && !r.editsConfig():
		report.out.Printf(unchanged + ".\n")
		return report.exit(console.ExitFailure)
	}
	if code, ok := report.agreed(ctx, "Remove these?", yes); !ok {
		return code
	}
	return r.apply(ctx, report, hasFolder)
}

// editsConfig reports whether the account's entry goes. It stays while something
// of the account could not be taken apart.
func (r accountRemoval) editsConfig() bool { return r.listed && len(r.Conflicts) == 0 }

func (r accountRemoval) apply(ctx context.Context, report accountReport, hasFolder bool) int {
	applied, err := takeAccountSteps(ctx, r.Steps)
	if err != nil {
		return report.endedBy(applied.Steps, err, "the account is not taken apart yet, and "+r.accounts.file.Path+" is as it was")
	}
	report.warn(applied.Warnings...)
	if len(r.Conflicts) > 0 {
		stays := "the rest of account " + r.layout.Name + " stays"
		if r.listed {
			stays = nameAccount(r.entry.Label, r.layout.Name, "") + " stays in " + r.accounts.file.Path
		}
		report.say("%s until that is put right", stays)
		return report.exit(console.ExitFailure)
	}
	if r.listed {
		if err := r.accounts.replace(ctx, r.edited); err != nil {
			return report.endedBy(nil, err, "the account shares nothing any more, but is still entered in "+r.accounts.file.Path)
		}
		report.out.Printf(configReadLine)
	}
	if hasFolder {
		r.sayWhatIsLeft(report)
	}
	return report.exit(console.ExitOK)
}

// warnOfOthers tells of the accounts that reach something through this one's
// folder. People set accounts up by hand, too, and what Loadline takes out can be
// on another account's way.
func (r accountRemoval) warnOfOthers(report accountReport) {
	for _, other := range r.others {
		named := nameAccount(other.Label, other.ConfigDir, "")
		ties, err := accountsetup.Through(other.Folder(r.accounts.home), r.layout.Folder, accountsetup.OSFS{})
		through := "account"
		if len(ties) > 0 {
			report.warn(fmt.Sprintf("account %s goes through this one: %s. Such a way is cut when Loadline takes out the links here. "+
				"Let these lead to where they end themselves, and then run this command.", named, strings.Join(ties, "; ")))
			through = "more of account"
		}
		if err != nil {
			report.warn(fmt.Sprintf("Loadline cannot tell whether %s %s goes through this one: %s", through, named, inOneLine(err)))
		}
	}
}

// inOneLine returns the text of err, which can join several: the first of them, and
// how many more there are. An account can hold hundreds of links that Loadline
// cannot follow.
func inOneLine(err error) string {
	const most = 3
	reasons := strings.Split(err.Error(), "\n")
	if more := len(reasons) - most; more > 0 {
		reasons = append(reasons[:most], fmt.Sprintf("and %d more", more))
	}
	return strings.Join(reasons, "; ")
}

// sayWhatIsLeft ends the command with where the account's folder is. That it can
// be deleted is only said when a look at the accounts' folders finds no link that
// needs it: people link more than Loadline does.
func (r accountRemoval) sayWhatIsLeft(report accountReport) {
	const holds = "in place: it holds the account's sign-in, its MCP servers and its own files"
	var others []string
	for _, other := range r.others {
		others = append(others, other.Folder(r.accounts.home))
	}
	found, err := accountsetup.Ties(r.layout, others, accountsetup.OSFS{})
	const (
		first      = "Before you delete it, remove these links from it, but not what they lead to, because deleting it can also delete whatever that is by then:"
		unsearched = "these links lead to folders elsewhere, which Loadline does not search. Look there for links to %s before you delete it:"
	)
	reasons, answer, more := "", "", "There can be more: "
	if err != nil {
		reasons, more = inOneLine(err), "Besides, "
		if missing := (*accountsetup.MissingError)(nil); errors.As(err, &missing) {
			answer = " For an answer, bring back what is missing, or take an account that is gone for good out of config.json, and run this command again."
		}
	}
	switch {
	case len(found.Ties) > 0:
		report.line("left     %s in place. Do not delete it as it is, because it is still connected:", r.layout.Folder)
		report.list(found.Ties)
		if err != nil {
			if answer == "" {
				answer = " Look there too before you delete it."
			}
			report.line("There can be more, as Loadline cannot look everywhere (%s).%s", reasons, answer)
		}
	case err != nil:
		report.line("left     %s %s. Loadline cannot tell whether something else needs it (%s), so do not delete it before you have looked.%s",
			r.layout.Folder, holds, reasons, answer)
	case len(found.Elsewhere) > 0:
		report.line("left     %s %s. Loadline cannot tell whether something else needs it: "+unsearched, r.layout.Folder, holds, r.layout.Folder)
	case len(found.Out) > 0:
		report.line("left     %s %s.", r.layout.Folder, holds)
	default:
		report.line("left     %s %s. Deleting it now deletes no file of ~/.claude or another account in config.json. If their settings or a CLAUDE.md name a file in it, change that first. Delete it yourself if you no longer need it.",
			r.layout.Folder, holds)
	}
	if len(found.Elsewhere) > 0 && (len(found.Ties) > 0 || err != nil) {
		report.line(more+unsearched, r.layout.Folder)
	}
	report.list(found.Elsewhere)
	if len(found.Out) > 0 {
		report.line(first)
		report.list(found.Out)
	}
}
