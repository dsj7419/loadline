// Package startplan decides, for loadline start, which account Claude Code
// runs in, and with which arguments and environment. It runs nothing, and it
// reads no file and no environment of its own: what it decides follows from
// its Input, and from which folders the paths of the home directory and of the
// accounts lead to.
package startplan

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
)

const (
	// ConfigDirVar names the variable that tells Claude Code which config dir,
	// and so which account, to use.
	ConfigDirVar = "CLAUDE_CONFIG_DIR"
	// OverrideVar names the variable that chooses an account by its label,
	// whatever folder Claude Code starts in.
	OverrideVar = "LOADLINE_ACCOUNT"

	settingsFlag = "--settings"
)

// Why Make refuses to start Claude Code in the account that was chosen.
var (
	ErrUnknownAccount   = config.ErrNoSuchAccount
	ErrAmbiguousAccount = config.ErrAmbiguousLabel
	ErrMissingFolder    = errors.New("has no folder")
)

// Input is all that a Plan follows from.
type Input struct {
	// WorkDirs are the paths of the folder Claude Code starts in, each as
	// filepath.Abs writes it: first the one without links, then the one the
	// user went there by.
	WorkDirs []string
	// Args are the arguments the user gave for Claude Code.
	Args []string
	// Environ is the environment to start from, in the form os.Environ gives.
	// Where a variable comes twice, the first entry counts.
	Environ []string
	// Config holds the accounts and projects, as config.LoadAccountMap
	// returns them.
	Config config.Config
	// Home is the absolute path of the user's home directory.
	Home string
	// Exists reports whether there is a folder at path, or why the system does
	// not say.
	Exists func(path string) (bool, error)
	// SharedSettings returns the path of the settings file that every account
	// uses, or nothing when there is no such file, or why it cannot be found.
	// Make asks for it only when the default account, which has it anyway, was
	// not the one chosen.
	SharedSettings func() (string, error)
	// FoldEnv says that the names of environment variables ignore letter
	// case, as they do on Windows.
	FoldEnv bool
}

// Reason says what chose the account.
type Reason uint8

const (
	// ByNothing means that no account was chosen.
	ByNothing Reason = iota
	// ByProject means that the folder belongs to the account.
	ByProject
	// ByOverride means that OverrideVar names the account.
	ByOverride
)

// Plan is how to run Claude Code.
type Plan struct {
	// Args are the arguments to run it with.
	Args []string
	// Env is its whole environment, in which no variable comes twice. It is
	// never nil, which os/exec would take for the environment of this process.
	Env []string
	// Account is the account it runs in, and empty with ByNothing.
	Account config.AccountSetting
	// By says what chose Account.
	By Reason
	// Replaced is the path of the shared settings when Args hold them and the
	// user's own --settings too, and otherwise empty. Claude Code reads the last
	// one alone and merges nothing, so the shared ones then have no effect.
	Replaced string
}

// Make returns the Plan for in. A label in OverrideVar chooses the account.
// Without one, it is the account whose project holds the first of WorkDirs
// that any project holds, and when there is none, Claude Code runs as it would
// without Loadline.
//
// An account that was chosen but cannot be used is an error, and never a Plan
// for another: its label may be unknown or stand for two accounts, or its
// folder may be missing or out of the user's reach. Only the default account may
// lack its folder, which Claude Code makes as it does without Loadline. A fault
// in the projects of Config is an error as well, unless OverrideVar decides, and
// so is that of SharedSettings, which Make returns as it is.
//
// The default account is the one whose folder is <Home>/.claude, by whatever
// path its entry has it (config.SameConfigDir).
//
// Each error says what to correct. Its text can hold a path as the user wrote
// it, so a caller makes it printable before it shows it on a terminal.
func Make(in Input) (Plan, error) {
	dir, by, err := choose(in)
	if err != nil {
		return Plan{}, err
	}
	if by == ByNothing {
		return Plan{Args: slices.Clone(in.Args), Env: without(in.Environ, in.FoldEnv, OverrideVar)}, nil
	}

	// There is one, because choose took dir from the accounts.
	index := slices.IndexFunc(in.Config.Accounts, func(a config.AccountSetting) bool { return a.Dir(in.Home) == dir })
	account := in.Config.Accounts[index]
	plan := Plan{
		Args:    slices.Clone(in.Args),
		Env:     without(in.Environ, in.FoldEnv, ConfigDirVar, OverrideVar),
		Account: account,
		By:      by,
	}
	if config.SameConfigDir(dir, config.ResolveConfigDir("", in.Home)) {
		return plan, nil
	}

	folder := account.Folder(in.Home)
	exists, err := in.Exists(folder)
	if err != nil {
		return Plan{}, fmt.Errorf(
			"cannot look at the folder of account %s: %w; give yourself access to it, or correct accounts[%d].configDir in config.json",
			config.QuoteLabel(account.Label), err, index)
	}
	if !exists {
		return Plan{}, fmt.Errorf(
			"account %s %w at %s; correct accounts[%d].configDir in config.json, or create the folder if the account is new",
			config.QuoteLabel(account.Label), ErrMissingFolder, folder, index)
	}
	plan.Env = append(plan.Env, ConfigDirVar+"="+folder)

	shared, err := in.SharedSettings()
	if err != nil {
		return Plan{}, err
	}
	if shared != "" {
		plan.Args = slices.Concat([]string{settingsFlag, shared}, in.Args)
		if slices.ContainsFunc(in.Args, givesSettings) {
			plan.Replaced = shared
		}
	}
	return plan, nil
}

// givesSettings reports whether arg looks like the option that gives Claude
// Code its settings. After -- or as another option's value it is none, but to
// know that would take Claude Code's own list of options.
func givesSettings(arg string) bool {
	return arg == settingsFlag || strings.HasPrefix(arg, settingsFlag+"=")
}

// choose returns the config dir of the account to run in, and what chose it.
func choose(in Input) (domain.ConfigDir, Reason, error) {
	// A blank label is none: it is what cmd.exe leaves of
	// "set LOADLINE_ACCOUNT= " when the user means to clear the variable.
	if label := override(in.Environ, in.FoldEnv); strings.TrimSpace(label) != "" {
		account, err := in.Config.AccountByLabel(label)
		switch {
		case errors.Is(err, ErrAmbiguousAccount):
			return "", ByNothing, fmt.Errorf("%s %w; give each a label of its own in config.json", OverrideVar, err)
		case err != nil:
			return "", ByNothing, fmt.Errorf(
				"%s %w; set it to the label of an account in config.json (accounts[].label), or unset it to let the folder decide%s",
				OverrideVar, err, in.Config.NameDefault(in.Home))
		}
		return account.Dir(in.Home), ByOverride, nil
	}

	projects, err := in.Config.ProjectMap(in.Home)
	if err != nil {
		return "", ByNothing, fmt.Errorf("config.json: %w", err)
	}
	if match, found := projects.ResolveFirst(in.WorkDirs...); found {
		return match.Account, ByProject, nil
	}
	return "", ByNothing, nil
}
