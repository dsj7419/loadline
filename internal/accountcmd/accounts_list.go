package accountcmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"text/tabwriter"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/termtext"
)

// emptyCell stands in a list for what the config does not say.
const emptyCell = "-"

var sharingWords = map[accountsetup.Sharing]string{
	accountsetup.SharingDefault:    "main",
	accountsetup.SharingShared:     "shared",
	accountsetup.SharingIncomplete: "incomplete",
	accountsetup.SharingOwnFiles:   "own files",
	accountsetup.SharingMissing:    "no folder",
	accountsetup.SharingUnknown:    "unknown",
}

// runAccountsList lists the accounts in the order of the config, the main one
// first when the config does not list it.
func runAccountsList(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if code, ok := console.ParseFlags(console.NewFlagSet("accounts list", stdio), args, stdio); !ok {
		return code
	}
	m, err := loadAccountMap(ctx, platform)
	if err != nil {
		return newAccountReport(stdio).endsWith(err)
	}
	accounts := m.cfg.Accounts
	// Several accounts for the one folder are an error, and all of them listed.
	if _, listed, err := m.cfg.AccountAt(config.ResolveConfigDir("", m.home), m.home); err == nil && !listed {
		accounts = slices.Concat([]config.AccountSetting{{ConfigDir: "~/.claude"}}, accounts)
	}

	out := console.NewPrinter(stdio.Out)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "ACCOUNT\tPURPOSE\tFOLDER\tSHARING\tPROJECTS")
	for _, account := range accounts {
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%d\n",
			cmp.Or(termtext.Cell(account.Label), emptyCell), cmp.Or(termtext.Cell(account.Purpose), emptyCell), termtext.Cell(account.ConfigDir),
			sharingWords[accountsetup.Classify(m.home, account.Folder(m.home), accountsetup.OSFS{})], m.projectsOf(account))
	}
	_ = table.Flush()
	return out.Exit(stdio, console.ExitOK)
}

// projectsOf returns how many entries of projects name account.
func (m accountMap) projectsOf(account config.AccountSetting) int {
	count := 0
	for _, project := range m.cfg.Projects {
		if named, err := m.cfg.AccountByLabel(project.Account); err == nil && named.Dir(m.home) == account.Dir(m.home) {
			count++
		}
	}
	return count
}
