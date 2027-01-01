package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/onpath"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/token"
)

// restartNotice ends a successful install: a session reads its hooks,
// status line and environment when it starts.
const restartNotice = "Claude Code sessions that are already running will show up fully after you restart them."

// runInstall wires Loadline into each settings file and puts the running
// binary where the settings point. It shows the changes first and asks
// unless --yes; --dry-run writes nothing at all: not the settings, not the
// binary, not the token. Otherwise it then hands the running server over to
// the one the hooks start (handOver): one whose binary it has just replaced,
// or, even when there was nothing else to do, one on another port than the
// configured one or one that an earlier install left running. The server the
// hooks start loads the config as it starts, so install changes nothing while
// the config is one Load refuses: the old server would be gone, and none
// would run in its place.
func runInstall(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := console.NewFlagSet("install", stdio)
	edit := addEditFlags(flags)
	port := flags.Int("port", 0, "send telemetry to the dashboard on `port` (default from the Loadline config)")
	if code, ok := console.ParseFlags(flags, args, stdio); !ok {
		return code
	}
	if code, ok := checkPortFlag(flags, *port, stdio); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	files, err := settingsFilesToWrite(flags.Name(), edit.dirs)
	if err != nil {
		return console.Fail(stdio, claudeDirAdvice(err))
	}
	out := console.NewPrinter(stdio.Out)
	if err := checkAndRepairDataDir(out, platform, paths, edit.dryRun); err != nil {
		return console.Fail(stdio, err)
	}
	plan, err := planInstall(ctx, platform, paths, files, *port)
	if err != nil {
		return console.Fail(stdio, err)
	}

	code, proceed := review(out, stdio, plan.edits, reviewOptions{
		dryRun: edit.dryRun, yes: edit.yes, nothingToDo: "Already installed.",
		binary: plan.binaryChanges(), binaryPath: filepath.FromSlash(plan.opts.Exe),
	})
	// The binaries earlier upgrades moved aside go as housekeeping, apart
	// from the changes: the review neither shows nor counts them, so an
	// install with nothing else to do neither asks nor claims to install.
	switch {
	case code != console.ExitOK:
		return code
	case edit.dryRun:
		noteAside(out, stdio, paths.DataDir)
		return out.Exit(stdio, console.ExitOK)
	case proceed:
		if err := plan.apply(ctx, out, platform); err != nil {
			return console.Fail(stdio, err)
		}
	}
	// Even when already installed: a port change leaves nothing to write when
	// nothing in the settings names the port, as when the OpenTelemetry setup
	// is the user's own, and the server still to move. A server of another
	// version may still run, too.
	err = plan.handOverAndTidy(ctx, out, stdio)
	if proceed {
		out.Printf("%s\n", restartNotice)
		sayHowToRun(out, filepath.FromSlash(plan.opts.Exe))
	}
	if err != nil {
		return out.Exit(stdio, console.Fail(stdio, err))
	}
	return out.Exit(stdio, console.ExitOK)
}

// sayHowToRun says how to run the loadline installed at exe when PATH leads to
// none: other messages tell the user to run loadline by its name.
func sayHowToRun(out *console.Printer, exe string) {
	if _, found := onpath.Find("loadline"); found {
		return
	}
	out.Printf("loadline is not on PATH. To run it by its name, add this folder to PATH: %s\n", filepath.Dir(exe))
	out.Printf("Until then, run it by its full path: %s\n", exe)
}

// checkAndRepairDataDir makes the only changes install makes before it asks.
// A dry run only checks.
func checkAndRepairDataDir(out *console.Printer, platform config.Platform, paths config.Paths, dryRun bool) error {
	// Refused before anything is shown or asked, since nothing could be
	// installed there.
	if err := datadir.Verify(paths.DataDir, platform.TrustFrom); err != nil {
		return err
	}
	// Before the data directory is put right, which is a change too. Only a
	// config that this lets the user read is left until then.
	if _, err := loadServerConfig(platform, paths); err != nil {
		switch {
		case !securingLetsLoad(paths, err):
			return err
		case dryRun:
			return datadir.PutRightFirst(err, "loadline install")
		}
	}
	if dryRun {
		return keptFromOwnFiles(paths)
	}
	// Put right before the token and the binary are read, even with nothing
	// else to change: the doctor sends the user here for a data directory
	// that lets others in, or keeps them out of either. A new one is made
	// only once the user has agreed.
	note, err := datadir.SecureIfPresent(paths.DataDir, platform.TrustFrom)
	if note != "" {
		out.Printf("%s\n", note)
	}
	return err
}

// keptFromOwnFiles returns why a dry run cannot go on when the user is kept out
// of the installed program or the token, where an install, which secures the
// data directory first, can read them. What else is wrong with either is for
// planInstall, which an install comes to as well.
func keptFromOwnFiles(paths config.Paths) error {
	if _, err := selfinstall.ReplacesInstalled(paths.DataDir); selfinstall.SecureLetsCompare(paths.DataDir, err) {
		return datadir.PutRightFirst(err, "loadline install")
	}
	if _, err := token.Read(paths.TokenFile); datadir.SecureLetsRead(paths.TokenFile, err) {
		return datadir.PutRightFirst(err, "loadline install")
	}
	return nil
}

// installPlan is what an install would change, and what it takes to do it.
type installPlan struct {
	src    string // the running binary
	paths  config.Paths
	port   int // the configured one, whatever --port says
	opts   install.Options
	binary selfinstall.Pending
	edits  []settingsEdit
}

// planInstall plans an install into files, the settings files, which are to name
// settingsPort, or the configured port when that is 0. It changes no file and
// prints nothing.
func planInstall(ctx context.Context, platform config.Platform, paths config.Paths, files []string, settingsPort int) (*installPlan, error) {
	src, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the running binary: %w", err)
	}
	binary, err := selfinstall.Plan(src, paths.DataDir)
	if err != nil {
		return nil, err
	}
	cfg, err := loadServerConfig(platform, paths)
	if err != nil {
		return nil, err
	}
	token, err := existingToken(paths.TokenFile)
	if err != nil {
		return nil, err
	}
	opts := install.Options{Exe: selfinstall.Path(paths.DataDir), Port: cmp.Or(settingsPort, cfg.Port), Token: token}
	edits, err := planEdits(ctx, files, installPlanner(opts))
	if err != nil {
		return nil, err
	}
	return &installPlan{src: src, paths: paths, port: cfg.Port, opts: opts, binary: binary, edits: edits}, nil
}

// binaryChanges is what the review shows of the binary.
func (p *installPlan) binaryChanges() []install.Change {
	change := install.Change{Path: "bin/" + filepath.Base(p.opts.Exe), Detail: "copy of " + p.src}
	switch p.binary {
	case selfinstall.Add:
		change.Action = install.ActionAdd
	case selfinstall.Replace:
		change.Action = install.ActionUpdate
	default:
		return nil
	}
	return []install.Change{change}
}

// apply puts the binary and the settings in place, and the real token in
// p.opts, which the hand-over needs.
func (p *installPlan) apply(ctx context.Context, out *console.Printer, platform config.Platform) error {
	// Ctrl+C ends the context alone, not the prompt that still takes an
	// answer.
	if ctx.Err() != nil {
		return errors.New("interrupted; nothing was installed, so run the command again")
	}
	// The prompt can wait for minutes, and the config change meanwhile. On
	// another port, the server would not be where the settings shown send to.
	latest, err := loadServerConfig(platform, p.paths)
	if err != nil {
		return err
	}
	if latest.Port != p.port {
		return fmt.Errorf("%s: the port changed from %d to %d after it was read; nothing was installed, so run the command again",
			p.paths.ConfigFile, p.port, latest.Port)
	}
	if p.opts, err = prepareInstall(p.src, p.paths, platform.TrustFrom, p.opts); err != nil {
		return err
	}
	says := ifInterrupted{before: "the binary is in place", next: console.RunAgain}
	if p.binary != selfinstall.Nothing {
		out.Printf("Installed %s\n", filepath.FromSlash(p.opts.Exe))
		// The next run finds no binary to replace, so it takes a server that
		// has the same version for one that runs this binary.
		says.next += fmt.Sprintf("; if that says nothing of a server and one runs on port %d, %s", p.port, stopThenOpen(p.port, isElevated()))
		if err := checkHome(); err != nil {
			says.next = fmt.Sprintf("a new server could not start: %v; once that is put right, %s", err, says.next)
		}
	}
	// The same plans again, now with the real token in place of the
	// placeholder the review showed masked.
	for i := range p.edits {
		if err := p.edits[i].plan(installPlanner(p.opts)); err != nil {
			return err
		}
	}
	return writeEdits(ctx, out, p.edits, says)
}

// handOverAndTidy hands the running server over to the one the hooks start
// (handOver) on the configured port, and then removes the binaries earlier
// upgrades moved aside, trying again for a while once the old server has
// stopped. Without a token yet, no server of the installation's can be
// running. It returns what the hand-over could not do, saying what to run.
func (p *installPlan) handOverAndTidy(ctx context.Context, out *console.Printer, stdio console.IO) error {
	var stoppedOld bool
	var err error
	if p.opts.Token != install.TokenPlaceholder {
		stoppedOld, err = handOver(ctx, out, handoverOptions{
			port: p.port, token: []byte(p.opts.Token), exe: filepath.FromSlash(p.opts.Exe),
			lockPath: p.paths.ServerLock, replaced: p.binary != selfinstall.Nothing, cannotStart: checkHome(), spawn: spawnServer, elevated: isElevated(),
		})
	}
	if stoppedOld {
		removeAsideSettlingAndSay(out, stdio, p.paths.DataDir)
	} else {
		removeAsideAndSay(out, stdio, p.paths.DataDir)
	}
	return err
}

// checkHome returns why no server could start in the user's home directory,
// which is where install and the hooks start it.
func checkHome() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	info, err := os.Stat(home)
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("find the home directory: %s is not a directory", home)
	}
	return nil
}

// asideBinaries and removeAside are selfinstall's. Tests replace them, since
// nothing on disk makes finding or removing those binaries fail on demand.
var (
	asideBinaries = selfinstall.Aside
	removeAside   = selfinstall.RemoveAside
)

// spawnServer starts the server install hands over to, and isElevated says
// whether install runs elevated. Tests replace them.
var (
	spawnServer = launch.SpawnDetached
	isElevated  = processElevated
)

// removeAsideAndSay removes the binaries earlier upgrades moved aside in
// dataDir that nothing runs any more, and says which went. One that still
// runs goes on a later run, and needs no word. What fails is a warning: it
// never fails the install.
func removeAsideAndSay(out *console.Printer, stdio console.IO, dataDir string) {
	removed, err := removeAside(dataDir)
	sayAsideRemoved(out, dataDir, removed)
	warnAside(stdio, err)
}

func sayAsideRemoved(out *console.Printer, dataDir string, removed []string) {
	for _, path := range removed {
		out.Printf("Removed %s, which an earlier upgrade replaced.\n", dataDirName(dataDir, path))
	}
}

// noteAside says, in a dry run, which binaries earlier upgrades moved aside
// in dataDir an install would remove.
func noteAside(out *console.Printer, stdio console.IO, dataDir string) {
	found, err := asideBinaries(dataDir)
	for _, path := range found {
		out.Printf("Note: %s, left by an earlier upgrade, goes once nothing runs it.\n", dataDirName(dataDir, path))
	}
	warnAside(stdio, err)
}

func warnAside(stdio console.IO, err error) {
	if err != nil {
		console.Warn(stdio, err)
	}
}

// dataDirName is how path, in dataDir, is named to the user: from the data
// directory, as the documentation names the binary's folder.
func dataDirName(dataDir, path string) string {
	if name, err := filepath.Rel(dataDir, path); err == nil {
		return name
	}
	return path
}

// installPlanner plans each settings file for the shell Claude Code will run
// its status line with.
func installPlanner(opts install.Options) planner {
	return func(settings []byte) ([]byte, []install.Change, []string, error) {
		o := opts
		o.Shell = statusLineShell(settings)
		return install.Plan(settings, o)
	}
}

// statusLineShell is the shell Claude Code will run the status line of
// settings with, which the file's own env can change.
func statusLineShell(settings []byte) claudeshell.Shell {
	return claudeshell.Detect(claudeshell.SettingsEnv(settings, os.Getenv), isFile)
}

// prepareInstall makes the data directory private, copies the running binary
// into place and creates the token, which the settings are about to refer
// to.
func prepareInstall(src string, paths config.Paths, trustFrom string, opts install.Options) (install.Options, error) {
	// The count is not reported here: an existing spool that others could write
	// to was already made anew before the review (checkAndRepairDataDir), and
	// a first install has no spool yet.
	if _, err := datadir.Secure(paths.DataDir, trustFrom); err != nil {
		return opts, err
	}
	exe, err := selfinstall.Install(src, paths.DataDir)
	if err != nil {
		return opts, err
	}
	tok, err := token.Ensure(paths.TokenFile)
	if err != nil {
		return opts, err
	}
	opts.Exe, opts.Token = exe, string(tok)
	return opts, nil
}

// existingToken returns the ingest token, held to the rule the server holds
// it to, or install.TokenPlaceholder when there is none yet.
func existingToken(path string) (string, error) {
	tok, err := token.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return install.TokenPlaceholder, nil
	}
	if err != nil {
		return "", err
	}
	return string(tok), nil
}
