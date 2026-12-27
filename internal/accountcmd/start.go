package accountcmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/foreground"
	"github.com/dsj7419/loadline/internal/sessionenv"
	"github.com/dsj7419/loadline/internal/startplan"
	"github.com/dsj7419/loadline/internal/termtext"
)

// The exit codes of loadline start when claude does not run, as env and nohup
// have them for the command they run. Otherwise it ends with claude's own.
const (
	exitRefused   = 125 // start did not try
	exitCannotRun = 126 // claude is there, and cannot or may not be run
	exitNotFound  = 127 // there is no claude
)

// What the errors of start add to say what to do.
const (
	adviceBrokenMap = ". Fix config.json, or run claude without Loadline, on the account your shell is set to: " +
		"command claude (bash, zsh), claude.exe (PowerShell on Windows), or claude.cmd there if npm installed it."
	adviceNoClaude     = "; have claude on PATH, or set claudePath in config.json to its absolute path"
	adviceWrongPath    = "; set claudePath in config.json to the absolute path of claude, or leave it empty to use the claude on PATH"
	adviceLeadsBack    = "; set claudePath in config.json to the real claude, and restart the Loadline server if one is running"
	adviceNoBatch      = "use Claude Code's native installer and set claudePath in config.json to its claude.exe"
	adviceTypeIt       = "leave that argument out and type it in claude instead, or " + adviceNoBatch
	adviceStdin        = "give the prompt on stdin, which claude -p reads"
	adviceNoSettings   = "; put that back, or delete the link if there are none to share"
	adviceNoPathPrefix = `write that path without the \\?\ in front, as C:\... or \\server\..., in claudePath in config.json or in the PATH entry that leads there`
)

var (
	errInterrupted = errors.New("interrupted before claude was started")
	// errLeadsBack does not name the claude. The one that start would find can
	// be another by now, as a server goes on with the claudePath it began with.
	errLeadsBack = errors.New("the claude that was run leads back to loadline start")
	// errNoSettings is why start does not go on without the shared settings.
	// They can hold deny rules, which the user would believe to be in force.
	errNoSettings = errors.New("cannot find the settings that the accounts share")
)

// RunStart runs claude with args in the account that the working folder is
// assigned to, and returns its exit code. When it is in doubt it runs nothing,
// because a session on the wrong account is worse than none.
//
// The folder, the config and LOADLINE_ACCOUNT alone choose the account. How
// much of an account is used has no part in it.
//
// Every argument is claude's, -h too, and so are the standard streams. What
// start itself has to say goes to stderr.
func RunStart(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	say := func(text string) { _, _ = fmt.Fprintf(stdio.Err, "loadline: %s\n", termtext.Cell(text)) }
	code, err := startClaude(ctx, platform, args, say)
	if err != nil {
		say(err.Error())
	}
	return code
}

// startClaude is RunStart, but returns why claude did not run with the exit
// code that says so.
//
// Preparing the start can take many seconds, or never end: the config, the
// folders and claude can each be on a drive whose server is gone. So it goes on
// by itself while startClaude also waits for a Ctrl+C. What such an interrupt
// leaves behind needs no clean-up, because the process ends.
func startClaude(ctx context.Context, platform config.Platform, args []string, say func(text string)) (int, error) {
	prepared := make(chan preparation, 1)
	go func() { prepared <- prepareStart(platform, args) }()
	var p preparation
	select {
	case <-ctx.Done():
		return exitRefused, errInterrupted
	case p = <-prepared:
	}

	for _, notice := range p.notices {
		say(notice)
	}
	if p.err != nil {
		return p.code, p.err
	}
	// A Ctrl+C from here on is claude's to act on. One that came before has to
	// count now, as nothing asks for it later.
	if ctx.Err() != nil {
		return exitRefused, errInterrupted
	}
	return runClaude(p, len(p.plan.Args)-len(args)) //nolint:contextcheck,nolintlint // ctx ends at the first Ctrl+C, which claude outlives; only on Windows is there anything to pass it to
}

// preparation is what prepareStart has found out.
type preparation struct {
	// notices are what to tell the user first, whether claude runs or not.
	notices []string
	// configFile is the path of config.json.
	configFile string
	// claude is the path of the claude to run, and plan says how.
	claude string
	plan   startplan.Plan
	// err is why claude is not to run, and code the exit code that says so.
	code int
	err  error
}

func (p preparation) refuse(code int, err error) preparation {
	p.code, p.err = code, err
	return p
}

// withConfigFile adds to err, which says to change config.json, where that is.
func (p preparation) withConfigFile(err error) error {
	return fmt.Errorf("%w (config.json is %s)", err, p.configFile)
}

// prepareStart finds out how to run claude with args in the working folder. It
// leaves what there is to say to startClaude, which may have stopped waiting.
func prepareStart(platform config.Platform, args []string) preparation {
	var p preparation
	home, err := absoluteHome()
	if err != nil {
		return p.refuse(exitRefused, err)
	}
	paths, err := platform.Paths()
	if err != nil {
		return p.refuse(exitRefused, err)
	}
	p.configFile = paths.ConfigFile

	// This comes before the config is read. What start has to say of that would
	// come first, and whoever called may quote only the beginning.
	starts := startsSoFar()
	if starts >= sessionenv.StartLimit {
		return p.refuse(exitCannotRun, p.withConfigFile(fmt.Errorf("%w%s", errLeadsBack, adviceLeadsBack)))
	}
	// planStart hands this process's environment on to claude.
	if err := os.Setenv(sessionenv.StartsVar, strconv.Itoa(starts+1)); err != nil {
		return p.refuse(exitRefused, err)
	}

	cfg, warning, err := config.LoadAccountMap(p.configFile, home)
	if err != nil {
		return p.refuse(exitRefused, fmt.Errorf("cannot read the account map: %w%s", err, adviceBrokenMap))
	}
	if warning != nil {
		p.notices = append(p.notices, fmt.Sprintf("warning: %v; start goes on with the accounts and projects that the file does hold", warning))
	}

	p.claude, err = claudecli.Locate(cfg.ClaudePath)
	switch {
	case errors.Is(err, exec.ErrNotFound) && cfg.ClaudePath == "":
		return p.refuse(exitNotFound, p.withConfigFile(fmt.Errorf("%w%s", err, adviceNoClaude)))
	case errors.Is(err, exec.ErrNotFound):
		return p.refuse(exitNotFound, p.withConfigFile(fmt.Errorf("%w%s", err, adviceWrongPath)))
	case err != nil:
		return p.refuse(exitCannotRun, p.withConfigFile(err))
	}

	p.plan, err = planStart(cfg, home, args)
	switch {
	case errors.Is(err, errNoSettings):
		return p.refuse(exitRefused, err)
	case err != nil:
		return p.refuse(exitRefused, p.withConfigFile(err))
	}
	if p.plan.By != startplan.ByNothing {
		p.notices = append(p.notices, accountNotice(p.plan))
	}
	if p.plan.Replaced != "" {
		p.notices = append(p.notices, fmt.Sprintf(
			"your --settings takes the place of %s, so its permission rules, hooks and cleanupPeriodDays don't apply here", p.plan.Replaced))
	}
	return p
}

// absoluteHome returns the user's home directory, which the folders of accounts
// and projects can start from. If its path were relative, they would be other
// folders wherever start runs.
func absoluteHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("the path of the home directory, %s, is not absolute", home)
	}
	return home, nil
}

// startsSoFar returns how many starts led to this one, as the last of them
// left it in the environment. What none of them can have left counts as none.
func startsSoFar() int {
	starts, err := strconv.Atoi(os.Getenv(sessionenv.StartsVar))
	if err != nil || starts < 0 || starts > sessionenv.StartLimit {
		return 0
	}
	return starts
}

// planStart decides how to run claude in the working folder. A path of the
// folder that no longer leads to it is as good as not found.
//
// It goes by the folder's path without links first. Where that cannot be found,
// the path the user went there by could be a link into a project, and a folder
// that could be one must not start on another account than the project's. So
// planStart then refuses, unless the path without links makes no difference:
// LOADLINE_ACCOUNT names the account, the other path is in a project itself, or
// there are no projects.
func planStart(cfg config.Config, home string, args []string) (startplan.Plan, error) {
	physical, physicalErr := pathOfHere(physicalWorkDir())
	typed, typedErr := pathOfHere(typedWorkDir())
	plan, err := startplan.Make(startplan.Input{
		// One that was not found is empty, and in no project.
		WorkDirs:       []string{physical, typed},
		Args:           args,
		Environ:        os.Environ(),
		Config:         cfg,
		Home:           home,
		Exists:         isFolder,
		SharedSettings: func() (string, error) { return sharedSettings(home) },
		FoldEnv:        runtime.GOOS == "windows",
	})
	switch {
	case err != nil:
		return startplan.Plan{}, err
	case physicalErr == nil || plan.By != startplan.ByNothing:
		return plan, nil
	case typedErr != nil:
		return startplan.Plan{}, fmt.Errorf(
			"cannot find out which folder this is: %w; go to a folder that is there, or set %s to an account's label for this one start%s",
			physicalErr, startplan.OverrideVar, cfg.NameDefault(home))
	case len(cfg.Projects) == 0:
		return plan, nil
	default:
		return startplan.Plan{}, fmt.Errorf(
			"cannot find out whether %s is a link into a project: %w; set %s to an account's label for this one start, "+
				"or add the folder to projects in config.json with the account it should use, which can be the default one%s",
			typed, physicalErr, startplan.OverrideVar, cfg.NameDefault(home))
	}
}

func isFolder(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.IsDir(), err
}

// sharedSettings returns the path of the default account's settings file, which
// every account uses, or nothing when there is no such file. One that may well
// be there, behind a link that leads nowhere, is an error (config.CheckAbsent).
// One that is there and cannot be read is for claude to complain of.
func sharedSettings(home string) (string, error) {
	path := filepath.Join(home, ".claude", "settings.json")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	if err := config.CheckAbsent(path); err != nil {
		return "", fmt.Errorf("%w, %s: %w%s", errNoSettings, path, err, adviceNoSettings)
	}
	return "", nil
}

// accountNotice says which account plan runs claude in.
func accountNotice(plan startplan.Plan) string {
	notice := "account " + plan.Account.Label
	if plan.Account.Purpose != "" {
		notice += " (" + plan.Account.Purpose + ")"
	}
	if plan.By == startplan.ByOverride {
		notice += ", from " + startplan.OverrideVar
	}
	return notice
}

// runClaude runs claude as p says. The first added arguments of the plan are
// not the user's.
func runClaude(p preparation, added int) (int, error) {
	code, err := foreground.Run(p.claude, p.plan.Args, p.plan.Env)
	refused, unsafe := errors.AsType[*foreground.BatchError](err)
	_, longForBatch := errors.AsType[*foreground.BatchLineError](err)
	switch {
	case err == nil:
		foreground.Exit(code)
		return code, nil
	case unsafe:
		return exitRefused, p.withConfigFile(adviseOnBatch(*refused, p.plan.Args[:added]))
	case errors.Is(err, fs.ErrNotExist):
		return exitNotFound, p.withConfigFile(fmt.Errorf("%w%s", err, adviceWrongPath))
	case longForBatch:
		return exitCannotRun, p.withConfigFile(fmt.Errorf("%w; %s, or %s", err, adviceStdin, adviceNoBatch))
	case errors.Is(err, syscall.E2BIG):
		return exitCannotRun, fmt.Errorf("%w; %s", err, adviceStdin)
	default:
		return exitCannotRun, err
	}
}

// adviseOnBatch adds to the refusal to run a claude.cmd what to do about it.
// added are the arguments that start put before the user's own, who counts
// theirs alone.
func adviseOnBatch(refused foreground.BatchError, added []string) error {
	switch {
	case strings.HasPrefix(refused.Program, `\\?\`):
		return fmt.Errorf("%w; %s", &refused, adviceNoPathPrefix)
	case refused.Arg < 0:
		return fmt.Errorf("%w; %s", &refused, adviceNoBatch)
	case refused.Arg < len(added):
		return fmt.Errorf("%w, which start adds: %s; %s", &refused, added[refused.Arg], adviceNoBatch)
	default:
		refused.Arg -= len(added)
		return fmt.Errorf("%w; %s", &refused, adviceTypeIt)
	}
}
