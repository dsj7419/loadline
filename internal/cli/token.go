package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/rootcause"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/wire"
)

// maxRotateStops bounds how often rotate stops a server a session started again
// before it could take the lock.
const maxRotateStops = 3

// rotateLockWait bounds the wait for the history's lock once the server that
// held it has been stopped. Tests shorten it.
var rotateLockWait = 2 * time.Second

//nolint:gosec // G101: usage text, not a credential
const tokenUsage = `Usage: loadline token <command>

Commands:
  rotate  Change the ingest token and end every dashboard sign-in

Run loadline token rotate -h for its flags.
`

// runToken runs one of the token commands. Only "rotate" exists.
func runToken(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stdio.Err, tokenUsage)
		return console.ExitUsage
	}
	switch args[0] {
	case "rotate":
		return runTokenRotate(ctx, args[1:], stdio, platform)
	case "help", "-h", "--help":
		return console.PrintStdout(stdio, tokenUsage)
	default:
		_, _ = fmt.Fprintf(stdio.Err, "loadline token: unknown command %q\n\n%s", args[0], tokenUsage)
		return console.ExitUsage
	}
}

// runTokenRotate changes the ingest token and ends every dashboard sign-in. It
// stops the server so the server itself reads the new token behind the
// history's lock, then starts one again. Sessions already running keep sending
// the old token until they restart.
func runTokenRotate(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := console.NewFlagSet("token rotate", stdio)
	var dirs configDirs
	addConfigDirFlag(flags, &dirs, "rotate the token in")
	if code, ok := console.ParseFlags(flags, args, stdio); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	files, err := settingsFiles(dirs)
	if err != nil {
		return console.Fail(stdio, err)
	}

	out := console.NewPrinter(stdio.Out)
	note, err := datadir.SecureIfPresent(paths.DataDir, platform.TrustFrom)
	if note != "" {
		out.Printf("%s\n", note)
	}
	if err != nil {
		return out.Exit(stdio, console.Fail(stdio, err))
	}

	// Read for the stop that follows; the swap reads the token again under the
	// lock. Without one there is nothing to change.
	oldTok, err := token.Read(paths.TokenFile)
	if errors.Is(err, fs.ErrNotExist) {
		return console.Fail(stdio, errors.New("no token to change yet; run loadline install"))
	}
	if err != nil {
		return console.Fail(stdio, err)
	}

	cfg, err := loadServerConfig(platform, paths)
	if err != nil {
		return console.Fail(stdio, err)
	}
	port := cfg.Port
	client := serverclient.Client{BaseURL: wire.BaseURL(port), Token: oldTok, HealthTimeout: serverHealthTimeout}

	// A server holding the data directory on another port keeps any other from
	// starting, so the token cannot change behind the lock while it runs.
	if err := anotherPortHolds(paths.ServerLock, port); err != nil { //nolint:contextcheck // it asks for the lock without waiting
		return console.Fail(stdio, err)
	}

	outcome := stopServer(ctx, client, nil)
	// An ended ctx cuts the stop short, whatever it came to: finish says so.
	if ctx.Err() == nil {
		if code, handled := stopOutcomeFailure(stdio, port, outcome); handled {
			return code
		}
	}

	r := rotation{stdio: stdio, out: out, paths: paths, client: client, port: port, files: files}
	return r.finish(ctx, outcome.Kind == serverctl.Stopped)
}

// rotation changes the token and the settings headers in one run of rotate.
type rotation struct {
	stdio  console.IO
	out    *console.Printer
	paths  config.Paths
	client serverclient.Client
	port   int
	files  []string
}

// finish takes the history's lock, swaps the token and the settings headers
// behind it, makes certain the port serves the new token, and reports what
// changed. When it is interrupted by then, the lock cannot be taken or the swap
// fails, the token has not changed, so it only starts the server it stopped
// again and reports the error.
func (r rotation) finish(ctx context.Context, stopped bool) int {
	restart := func() {
		if stopped {
			r.restart(ctx)
		}
	}

	lock, lockErr := r.acquireLock(ctx, &stopped)
	if ctx.Err() != nil {
		if lock != nil {
			_ = lock.Release()
		}
		lockErr = fmt.Errorf("token rotate was interrupted before it changed the token or the settings; the server on port %d may have stopped: "+
			"run loadline token rotate again, or %s", r.port, openIfNoneRuns(isElevated()))
	}
	if lockErr != nil {
		restart()
		return r.out.Exit(r.stdio, console.Fail(r.stdio, lockErr))
	}

	results, oldTok, newTok, swapErr := r.swap(ctx)
	if lock != nil {
		_ = lock.Release()
	}
	if swapErr != nil {
		restart()
		return r.out.Exit(r.stdio, console.Fail(r.stdio, swapErr))
	}

	left := r.settle(ctx, stopped, oldTok, newTok)
	return r.report(results, left)
}

// acquireLock takes the history's lock, returning a nil lock and no error on a
// file system that takes none. When the lock is held on the configured port, a
// session started a server that took the history first: it is stopped and the
// lock tried again, at most maxRotateStops times. A holder on another port is
// reported rather than stopped.
func (r rotation) acquireLock(ctx context.Context, stopped *bool) (*serverlock.Lock, error) {
	for try := 1; ; try++ {
		lock, err := acquireLock(ctx, r.paths.ServerLock, rotateLockWait, nil)
		switch {
		case err == nil:
			return lock, nil
		case errors.Is(err, serverlock.ErrUnsupported):
			return nil, nil
		case !errors.Is(err, serverlock.ErrHeld):
			return nil, fmt.Errorf("lock the data directory: %w", err)
		}
		if err := anotherPortHolds(r.paths.ServerLock, r.port); err != nil { //nolint:contextcheck // it asks for the lock without waiting
			return nil, err
		}
		if try >= maxRotateStops {
			return nil, errors.New("a session started the server again before the token could change; run loadline token rotate again")
		}
		if stopServer(ctx, r.client, nil).Kind == serverctl.Stopped {
			*stopped = true
		}
	}
}

// fileResult is what rotate did with one settings file: it changed, or the
// reason it did not.
type fileResult struct {
	file    string
	changed bool
	reason  string
}

// swap writes a fresh token over the old one, then puts it into every settings
// file that holds the old token, each with a backup. It reads the old token
// itself, under the caller's lock, so a rotate racing another swaps against the
// token in place rather than one already replaced. It goes through every file
// whatever happens to one, returning a result each: a file that cannot be read,
// is not valid JSON, cannot be written, or holds no header of this
// installation's is left unchanged and the rest are still done.
func (r rotation) swap(ctx context.Context) (results []fileResult, oldTok, newTok []byte, err error) {
	oldTok, err = token.Read(r.paths.TokenFile)
	if err != nil {
		return nil, nil, nil, err
	}
	newTok, err = token.Rotate(r.paths.TokenFile)
	if err != nil {
		return nil, nil, nil, err
	}

	results = make([]fileResult, 0, len(r.files))
	for _, file := range r.files {
		results = append(results, swapOneFile(ctx, file, oldTok, newTok))
	}
	return results, oldTok, newTok, nil
}

// swapOneFile puts newTok into one settings file in place of oldTok, with a
// backup, and reports what it did.
func swapOneFile(ctx context.Context, file string, oldTok, newTok []byte) fileResult {
	original, readErr := fileedit.ReadWhenFree(ctx, file)
	switch {
	case errors.Is(readErr, fs.ErrNotExist):
		original = emptySettings
	case readErr != nil:
		return fileResult{file: file, reason: "it cannot be read: " + rootcause.Of(readErr).Error()}
	}
	out, did, replaceErr := install.ReplaceToken(original, string(oldTok), string(newTok))
	switch {
	case replaceErr != nil:
		return fileResult{file: file, reason: "it is not valid JSON"}
	case !did:
		return fileResult{file: file, reason: "it holds no header with this installation's token"}
	}
	if _, applyErr := install.Apply(ctx, file, original, out, time.Now()); applyErr != nil {
		return fileResult{file: file, reason: "it could not be written: " + writeFailureReason(applyErr)}
	}
	return fileResult{file: file, changed: true}
}

// writeFailureReason says why a settings write failed, in its root cause, and
// names any file the failed write left behind so the token in it can be
// deleted: install.Apply leaves a backup, or the new text, when another program
// keeps it from removing them. Left names those files by path, never their
// contents, so the token value is not printed.
func writeFailureReason(err error) string {
	reason := rootcause.Of(err).Error()
	if leftover, ok := errors.AsType[*fileedit.LeftoverError](err); ok {
		reason += " (" + leftover.Left + ")"
	}
	return reason
}

// report prints what rotate changed, and for any file it could not the reason
// and how to finish. It claims every sign-in has ended only when left is nil;
// otherwise it prints left, the reason it is not certain, on stderr and exits
// non-zero, as it also does when a settings file was left behind.
func (r rotation) report(results []fileResult, left error) int {
	if left == nil {
		r.out.Printf("Changed the ingest token. Every dashboard sign-in made with the old one has ended: run loadline open to sign in again.\n")
	} else {
		r.out.Printf("Changed the ingest token.\n")
	}
	var stuck []fileResult
	for _, res := range results {
		if res.changed {
			r.out.Printf("Changed the token in %s.\n", res.file)
		} else {
			stuck = append(stuck, res)
		}
	}
	r.out.Printf("If you installed into other Claude Code folders, run loadline install with the same --config-dir flags, or their token counts and cost are not recorded.\n")
	r.out.Printf("Claude Code sessions already running send OpenTelemetry with the old token until they restart, so their token counts and cost are not recorded until then; " +
		"their hooks and status lines are not affected.\n")

	code := console.ExitOK
	for _, res := range stuck {
		_, _ = fmt.Fprintf(r.stdio.Err, "loadline: %s: %s\n", res.file, res.reason)
	}
	if len(stuck) > 0 {
		_, _ = io.WriteString(r.stdio.Err, "loadline: run loadline install with the same --config-dir flags to finish\n")
		code = console.ExitFailure
	}
	if left != nil {
		_, _ = fmt.Fprintf(r.stdio.Err, "loadline: %v\n", left)
		code = console.ExitFailure
	}
	return r.out.Exit(r.stdio, code)
}

// anotherPortHolds returns the error to show when a live server holds the data
// directory on a port other than this one, or nil when none does. It asks for
// the lock without waiting.
func anotherPortHolds(lockPath string, port int) error {
	if holder, held := historyAt(lockPath).Holder(); held && holder.Port != port {
		return fmt.Errorf("the server on port %d holds the data directory; stop it with loadline stop --port %d, then run loadline token rotate again",
			holder.Port, holder.Port)
	}
	return nil
}
