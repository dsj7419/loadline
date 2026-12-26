package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/token"
)

const (
	// restartNotice ends a successful install: a session reads its hooks,
	// status line and environment when it starts.
	restartNotice = "Claude Code sessions that are already running will show up fully after you restart them."
	// tokenPlaceholder stands in for the ingest token before there is one. The
	// token is created only when install writes the settings, never in a dry
	// run.
	tokenPlaceholder = "<created-on-install>" //nolint:gosec // G101: a placeholder shown instead of a token, not a credential
)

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
func runInstall(ctx context.Context, args []string, stdio IO) int {
	flags := newFlagSet("install", stdio)
	edit := addEditFlags(flags)
	port := flags.Int("port", 0, "send telemetry to the dashboard on `port` (default from the Loadline config)")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}
	if isSet(flags, "port") {
		if err := config.ValidatePort(*port); err != nil {
			_, _ = fmt.Fprintf(stdio.Err, "loadline install: --port: %v\n", err)
			return exitUsage
		}
	}

	paths, err := config.DefaultPaths()
	if err != nil {
		return fail(stdio, err)
	}
	// Refused before anything is shown or asked, since nothing could be
	// installed there.
	if err := datadir.Verify(paths.DataDir, trustFrom); err != nil {
		return fail(stdio, err)
	}
	// Before the data directory is put right, which is a change too. Only a
	// config that this lets the user read is left until then.
	if _, err := serverConfig(paths); err != nil {
		switch {
		case !errors.Is(err, fs.ErrPermission) || !repairReaches(paths):
			return fail(stdio, err)
		case edit.dryRun:
			return fail(stdio, fmt.Errorf("%w; loadline install puts this right first", err))
		}
	}
	// Put right before the token and the binary are read, even with nothing
	// else to change: the doctor sends the user here for a data directory
	// that lets others in, or keeps them out of either. A new one is made
	// only once the user has agreed.
	out := &printer{w: stdio.Out}
	if _, err := os.Stat(paths.DataDir); err == nil && !edit.dryRun {
		dropped, err := secureDataDir(paths.DataDir)
		noteDroppedSpoolEvents(out, dropped)
		if err != nil {
			return fail(stdio, err)
		}
	}
	src, err := os.Executable()
	if err != nil {
		return fail(stdio, fmt.Errorf("find the running binary: %w", err))
	}
	binary, err := install.PlanSelfInstall(src, paths.DataDir)
	if err != nil {
		return fail(stdio, err)
	}
	cfg, err := serverConfig(paths)
	if err != nil {
		return fail(stdio, err)
	}
	opts, err := installOptions(paths, cmp.Or(*port, cfg.Port))
	if err != nil {
		return fail(stdio, err)
	}
	files, err := settingsFiles(edit.dirs)
	if err != nil {
		return fail(stdio, err)
	}
	edits, err := planEdits(ctx, files, installPlanner(opts))
	if err != nil {
		return fail(stdio, err)
	}

	code, proceed := review(out, stdio, edits, reviewOptions{
		dryRun: edit.dryRun, yes: edit.yes, nothingToDo: "Already installed.",
		binary: binary, binaryPath: filepath.FromSlash(opts.Exe),
	})
	// The binaries earlier upgrades moved aside go as housekeeping, apart
	// from the changes: the review neither shows nor counts them, so an
	// install with nothing else to do neither asks nor claims to install.
	switch {
	case code != exitOK:
		return code
	case edit.dryRun:
		noteAside(out, stdio, paths.DataDir)
		return out.exit(stdio, exitOK)
	case !proceed:
		// Already installed. A port change leaves nothing to write when
		// nothing in the settings names the port, as when the OpenTelemetry
		// setup is the user's own, and the server still to move. A server
		// of another version may still run, too.
		if err := handOverAndTidy(ctx, out, stdio, paths, cfg.Port, opts, false); err != nil {
			return out.exit(stdio, fail(stdio, err))
		}
		return out.exit(stdio, exitOK)
	}

	// Ctrl+C ends the context alone, not the prompt that still takes an
	// answer.
	if ctx.Err() != nil {
		return fail(stdio, errors.New("interrupted; nothing was installed, so run the command again"))
	}
	// The prompt can wait for minutes, and the config change meanwhile. On
	// another port, the server would not be where the settings shown send to.
	latest, err := serverConfig(paths)
	if err != nil {
		return fail(stdio, err)
	}
	if latest.Port != cfg.Port {
		return fail(stdio, fmt.Errorf("%s: the port changed from %d to %d after it was read; nothing was installed, so run the command again",
			paths.ConfigFile, cfg.Port, latest.Port))
	}
	if opts, err = prepareInstall(src, paths, opts); err != nil {
		return fail(stdio, err)
	}
	if install.HasEdits(binary) {
		out.printf("Installed %s\n", filepath.FromSlash(opts.Exe))
	}
	// The same plans again, now with the real token in place of the
	// placeholder the review showed masked.
	for i := range edits {
		if err := edits[i].plan(installPlanner(opts)); err != nil {
			return fail(stdio, err)
		}
	}
	says := ifInterrupted{before: "the binary is in place", next: runAgain}
	if install.HasEdits(binary) {
		// The next run finds no binary to replace, so it takes a server that
		// has the same version for one that runs this binary.
		says.next += fmt.Sprintf("; if that says nothing of a server and one runs on port %d, %s", cfg.Port, stopThenOpen(cfg.Port, isElevated()))
		if err := checkHome(); err != nil {
			says.next = fmt.Sprintf("a new server could not start: %v; once that is put right, %s", err, says.next)
		}
	}
	if err := writeEdits(ctx, out, edits, says); err != nil {
		return fail(stdio, err)
	}
	handoverErr := handOverAndTidy(ctx, out, stdio, paths, cfg.Port, opts, install.HasEdits(binary))
	out.printf("%s\n", restartNotice)
	if handoverErr != nil {
		return out.exit(stdio, fail(stdio, handoverErr))
	}
	return out.exit(stdio, exitOK)
}

// handOverAndTidy hands the running server over to the one the hooks start
// (handOver) on port, the configured one, replaced saying that install has
// just replaced the binary at opts.Exe, and then removes the binaries earlier
// upgrades moved aside, trying again for a while once the old server has
// stopped. Without a token yet, no server of the installation's can be
// running. It returns what the hand-over could not do, saying what to run.
func handOverAndTidy(ctx context.Context, out *printer, stdio IO, paths config.Paths, port int, opts install.Options, replaced bool) error {
	var stoppedOld bool
	var err error
	if opts.Token != tokenPlaceholder {
		stoppedOld, err = handOver(ctx, out, handoverOptions{
			port: port, token: []byte(opts.Token), exe: filepath.FromSlash(opts.Exe),
			lockPath: paths.ServerLock, replaced: replaced, cannotStart: checkHome(), spawn: spawnServer, elevated: isElevated(),
		})
	}
	if stoppedOld {
		removeAsideSettlingAndSay(out, stdio, paths.DataDir)
	} else {
		removeAsideAndSay(out, stdio, paths.DataDir)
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

// asideBinaries and removeAside are install's. Tests replace them, since
// nothing on disk makes finding or removing those binaries fail on demand.
var (
	asideBinaries = install.AsideBinaries
	removeAside   = install.RemoveAside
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
func removeAsideAndSay(out *printer, stdio IO, dataDir string) {
	removed, err := removeAside(dataDir)
	sayAsideRemoved(out, dataDir, removed)
	warnAside(stdio, err)
}

// sayAsideRemoved says which binaries earlier upgrades moved aside in
// dataDir went.
func sayAsideRemoved(out *printer, dataDir string, removed []string) {
	for _, path := range removed {
		out.printf("Removed %s, which an earlier upgrade replaced.\n", dataDirName(dataDir, path))
	}
}

// noteDroppedSpoolEvents reports that securing the data directory made a spool
// that other users of the computer could write to anew, which drops the hook
// events that were waiting in it, since a file name does not show who wrote
// one. It says nothing when none were dropped, as for the common data
// directory, which nobody else can write to.
func noteDroppedSpoolEvents(out *printer, dropped int) {
	switch {
	case dropped == 1:
		out.printf("Note: other users of the computer could write to the spool, so it was made anew and 1 waiting hook event was dropped.\n")
	case dropped > 1:
		out.printf("Note: other users of the computer could write to the spool, so it was made anew and %d waiting hook events were dropped.\n", dropped)
	}
}

// noteAside says, in a dry run, which binaries earlier upgrades moved aside
// in dataDir an install would remove.
func noteAside(out *printer, stdio IO, dataDir string) {
	found, err := asideBinaries(dataDir)
	for _, path := range found {
		out.printf("Note: %s, left by an earlier upgrade, goes once nothing runs it.\n", dataDirName(dataDir, path))
	}
	warnAside(stdio, err)
}

// warnAside reports, as a warning, what finding or removing those binaries
// could not do.
func warnAside(stdio IO, err error) {
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline: warning: %v\n", err)
	}
}

// dataDirName is how path, in dataDir, is named to the user: from the data
// directory, as the README names the binary's folder.
func dataDirName(dataDir, path string) string {
	if name, err := filepath.Rel(dataDir, path); err == nil {
		return name
	}
	return path
}

// serverConfig loads the config that the server the hooks start will load.
func serverConfig(paths config.Paths) (config.Config, error) {
	// Without a home directory, Load refuses only a config that names a
	// folder from home, and says so.
	home, _ := os.UserHomeDir()
	return loadConfigFile(paths.ConfigFile, home)
}

// repairReaches reports whether making the data directory private, as install
// does, can let the user read a config they are kept out of. On Windows that
// clears what keeps them out of each file in the directory; elsewhere it
// changes the mode of the directory alone, which helps when that is what
// hides the file. A config kept elsewhere stays as it is.
func repairReaches(paths config.Paths) bool {
	name, err := filepath.Rel(paths.DataDir, paths.ConfigFile)
	if err != nil || !filepath.IsLocal(name) {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	_, err = os.Lstat(paths.ConfigFile)
	return errors.Is(err, fs.ErrPermission)
}

// installOptions describes the installation without creating any of it: the
// binary's planned path, the port the settings name, and the existing token
// or a placeholder.
func installOptions(paths config.Paths, port int) (install.Options, error) {
	token, err := existingToken(paths.TokenFile)
	if err != nil {
		return install.Options{}, err
	}
	return install.Options{Exe: install.InstalledPath(paths.DataDir), Port: port, Token: token}, nil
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
func statusLineShell(settings []byte) install.Shell {
	return install.DetectShell(install.SettingsEnv(settings, os.Getenv), isFile)
}

// prepareInstall makes the data directory private, copies the running binary
// into place and creates the token, which the settings are about to refer
// to.
func prepareInstall(src string, paths config.Paths, opts install.Options) (install.Options, error) {
	// The count is not reported here: an existing spool that others could write
	// to was already made anew before the review (secureDataDir above), and a
	// first install has no spool yet.
	if _, err := secureDataDir(paths.DataDir); err != nil {
		return opts, err
	}
	exe, err := install.SelfInstall(src, paths.DataDir)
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
// it to, or the placeholder when there is none yet.
func existingToken(path string) (string, error) {
	tok, err := token.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return tokenPlaceholder, nil
	}
	if err != nil {
		return "", err
	}
	return string(tok), nil
}
