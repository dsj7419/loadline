package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/jsonedit"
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
const tokenUsage = `Usage: loadline token rotate [flags]

Change the ingest token and end every dashboard sign-in.

Flags:
  --config-dir dir  rotate the token in dir/settings.json; repeat for several Claude Code config dirs (default ~/.claude)
`

// runToken runs a token subcommand. Only "rotate" exists.
func runToken(ctx context.Context, args []string, stdio IO, platform config.Platform) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stdio.Err, tokenUsage)
		return exitUsage
	}
	switch args[0] {
	case "rotate":
		return runTokenRotate(ctx, args[1:], stdio, platform)
	default:
		_, _ = fmt.Fprintf(stdio.Err, "loadline token: unknown subcommand %q\n\n%s", args[0], tokenUsage)
		return exitUsage
	}
}

// runTokenRotate changes the ingest token and ends every dashboard sign-in. It
// stops the server so the server itself reads the new token behind the
// history's lock, then starts one again. Sessions already running keep sending
// the old token until they restart.
func runTokenRotate(ctx context.Context, args []string, stdio IO, platform config.Platform) int {
	flags := newFlagSet("token rotate", stdio)
	var dirs configDirs
	addConfigDirFlag(flags, &dirs, "rotate the token in")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return fail(stdio, err)
	}
	files, err := settingsFiles(dirs)
	if err != nil {
		return fail(stdio, err)
	}

	out := &printer{w: stdio.Out}
	// Secure ends in Make, which would create the data directory; there is
	// nothing to rotate without one, so only secure one that already exists.
	if _, statErr := os.Stat(paths.DataDir); statErr == nil {
		dropped, err := secureDataDir(paths.DataDir)
		noteDroppedSpoolEvents(out, dropped)
		if err != nil {
			return out.exit(stdio, fail(stdio, err))
		}
	}

	// Read for the stop that follows; the swap reads the token again under the
	// lock. Without one there is nothing to change.
	oldTok, err := token.Read(paths.TokenFile)
	if errors.Is(err, fs.ErrNotExist) {
		return fail(stdio, errors.New("no token to change yet; run loadline install"))
	}
	if err != nil {
		return fail(stdio, err)
	}

	cfg, err := loadServerConfig(platform, paths)
	if err != nil {
		return fail(stdio, err)
	}
	port := cfg.Port
	client := forward.Client{BaseURL: wire.BaseURL(port), Token: oldTok, HealthTimeout: serverHealthTimeout}

	// A server holding the data directory on another port keeps any other from
	// starting, so the token cannot change behind the lock while it runs.
	if err := anotherPortHolds(paths.ServerLock, port); err != nil { //nolint:contextcheck // it asks for the lock without waiting
		return fail(stdio, err)
	}

	outcome := stopServer(ctx, client, nil)
	if code, handled := stopOutcomeFailure(stdio, port, outcome); handled {
		return code
	}

	r := rotation{stdio: stdio, out: out, paths: paths, client: client, port: port, files: files}
	return r.finish(ctx, outcome.Kind == serverctl.Stopped)
}

// rotation changes the token and the settings headers in one run of rotate.
type rotation struct {
	stdio  IO
	out    *printer
	paths  config.Paths
	client forward.Client
	port   int
	files  []string
}

// finish takes the history's lock, swaps the token and the settings headers
// behind it, makes certain the port serves the new token, and reports what
// changed. When the lock cannot be taken or the swap fails, the token has not
// changed, so it only starts the server it stopped again and reports the error.
func (r rotation) finish(ctx context.Context, stopped bool) int {
	restart := func() {
		if stopped {
			r.restartStopped(ctx)
		}
	}

	lock, lockErr := r.acquireLock(ctx, &stopped)
	if lockErr != nil {
		restart()
		return r.out.exit(r.stdio, fail(r.stdio, lockErr))
	}

	results, oldTok, newTok, swapErr := r.swap(ctx)
	if lock != nil {
		_ = lock.Release()
	}
	if swapErr != nil {
		restart()
		return r.out.exit(r.stdio, fail(r.stdio, swapErr))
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
	original, readErr := jsonedit.ReadWhenFree(ctx, file)
	switch {
	case errors.Is(readErr, fs.ErrNotExist):
		original = emptySettings
	case readErr != nil:
		return fileResult{file: file, reason: "it cannot be read: " + leafCause(readErr)}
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

// writeFailureReason says why a settings write failed, in the leaf cause, and
// names any file the failed write left behind so the token in it can be
// deleted: install.Apply leaves a backup, or the new text, when another program
// keeps it from removing them. Left names those files by path, never their
// contents, so the token value is not printed.
func writeFailureReason(err error) string {
	reason := leafCause(err)
	if leftover, ok := errors.AsType[*jsonedit.LeftoverError](err); ok {
		reason += " (" + leftover.Left + ")"
	}
	return reason
}

// leafCause is the message at the end of err's chain: the cause itself, such as
// "Access is denied" or that a file is read-only, without the paths its
// wrappers add, since the reason line already names the file.
func leafCause(err error) string {
	for {
		unwrapped := errors.Unwrap(err)
		if unwrapped == nil {
			return err.Error()
		}
		err = unwrapped
	}
}

// report prints what rotate changed and, for any file it could not, the reason
// and how to finish. It claims that every sign-in has ended only when left is
// nil: that it is certain the port now serves the new token, or holds nothing.
// Otherwise left says a server on the port still serves the old token, or
// belongs to another installation, which it prints instead. It exits non-zero
// when a file was left behind or left is set: the token has changed, so the
// rest must be put right by hand. Those lines go to stderr before the exit, so
// they show even when stdout cannot be written.
func (r rotation) report(results []fileResult, left error) int {
	if left == nil {
		r.out.printf("Changed the ingest token. Every dashboard sign-in made with the old one has ended: run loadline open to sign in again.\n")
	} else {
		r.out.printf("Changed the ingest token.\n")
	}
	var stuck []fileResult
	for _, res := range results {
		if res.changed {
			r.out.printf("Changed the token in %s.\n", res.file)
		} else {
			stuck = append(stuck, res)
		}
	}
	r.out.printf("If you installed into other Claude Code folders, run loadline install with the same --config-dir flags, or their token counts and cost are not recorded.\n")
	r.out.printf("Claude Code sessions already running send OpenTelemetry with the old token until they restart, so their token counts and cost are not recorded until then; " +
		"their hooks and status lines are not affected.\n")

	code := exitOK
	for _, res := range stuck {
		_, _ = fmt.Fprintf(r.stdio.Err, "loadline: %s: %s\n", res.file, res.reason)
	}
	if len(stuck) > 0 {
		_, _ = io.WriteString(r.stdio.Err, "loadline: run loadline install with the same --config-dir flags to finish\n")
		code = exitFailure
	}
	if left != nil {
		_, _ = fmt.Fprintf(r.stdio.Err, "loadline: %v\n", left)
		code = exitFailure
	}
	return r.out.exit(r.stdio, code)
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

// settle makes certain that what serves the port takes the new token, and
// returns nil once it is, or once nothing holds the port. After the swap a
// server that read the old token before it changed may hold the port: one a
// session started where the file system takes no lock, or one that waited for
// the lock rotate held. Such a server answers health but refuses the new token,
// so settle stops it with the old token swap read under the lock and starts the
// installed server, which reads the new one, up to maxRotateStops times, since
// a session may start another each time. It checks again after it starts one:
// what answers may be a server that had the port all along. A server that
// refuses both tokens is another installation's and is left alone.
//
// It returns the server left on the port that still refuses the new token: one
// on the old token (oldTokenError), or another installation's (notOursError).
// Elevated, it starts none, as a server it started would keep those rights, and
// says so. The did-not-start note it prints itself, since the token has changed
// and loadline open can start one: that is not a failure.
func (r rotation) settle(ctx context.Context, stopped bool, oldTok, newTok []byte) error {
	if isElevated() {
		r.out.printf("This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n")
		return nil
	}
	newClient := forward.Client{BaseURL: wire.BaseURL(r.port), Token: newTok, HealthTimeout: serverHealthTimeout}
	oldClient := forward.Client{BaseURL: wire.BaseURL(r.port), Token: oldTok, HealthTimeout: serverHealthTimeout}
	for stops := 0; ; {
		switch {
		case !r.aServerAnswers(ctx, newClient):
			// Nothing holds the port. A server rotate stopped is started again;
			// where it stopped none, none is started, as before.
			if !stopped {
				return nil
			}
			if err := r.startInstalled(ctx, newClient); err != nil {
				r.out.printf("The server did not start again: %v; run loadline open.\n", err)
				return nil
			}
			stopped = false
		case !serverctl.RefusesToken(ctx, newClient):
			return nil // the port serves the new token
		case serverctl.RefusesToken(ctx, oldClient):
			return notOursError(r.port) // refuses both tokens: another installation's
		case stops >= maxRotateStops:
			return r.oldTokenError()
		default:
			stops++
			if stopServer(ctx, oldClient, nil).Kind != serverctl.Stopped {
				return r.oldTokenError()
			}
			stopped = true
		}
	}
}

// restartStopped starts the server again after rotate stopped one but could not
// change the token, so that stopping the old server does not leave the port
// bare. The token is unchanged, so a server that answers is on the old token
// still, which is right; settle, not this, guards the token after a swap.
// Elevated, or where a session already started one, it starts none.
func (r rotation) restartStopped(ctx context.Context) {
	if isElevated() {
		r.out.printf("This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n")
		return
	}
	client := forward.Client{BaseURL: wire.BaseURL(r.port), HealthTimeout: serverHealthTimeout}
	if _, answers := client.ServerInfo(ctx); answers {
		return
	}
	if err := r.startInstalled(ctx, client); err != nil {
		r.out.printf("The server did not start again: %v; run loadline open.\n", err)
	}
}

// aServerAnswers reports whether a Loadline server answers on the port, waiting
// out one that is starting or waiting for the history's lock, which takes the
// port but says nothing until it serves, as startServer's own wait does.
func (r rotation) aServerAnswers(ctx context.Context, client forward.Client) bool {
	switch answer := client.AskPort(ctx); {
	case answer.IsLoadline:
		return true
	case answer.IsSilent:
		_, answers, _ := serverctl.AwaitAnswer(ctx, client, nil, handoverStartWait)
		return answers
	default:
		return false
	}
}

// startInstalled starts the installed server on the configured port and waits
// for it to answer. handoverStartWait, not the shorter start wait: the server
// it starts may first wait out the history's lock a meanwhile-started session
// holds until it reads the new token.
func (r rotation) startInstalled(ctx context.Context, client forward.Client) error {
	exe := filepath.FromSlash(install.InstalledPath(r.paths.DataDir))
	start := serverctl.StartOptions{Exe: exe, Spawn: spawnServer, Wait: handoverStartWait}
	_, err := startServer(ctx, client, r.port, start)
	return err
}

// oldTokenError says that a server on the port still answers the old token and
// refuses the new one, so a dashboard signed in with the old token still opens,
// and how to clear it: loadline stop would send the new token that this server
// refuses, so only ending its process and starting again replaces it. It names
// the process when the history's record does.
func (r rotation) oldTokenError() error {
	const advice = "run loadline open to start the server on the new token"
	preamble := fmt.Sprintf("the server on port %d still answers the old token and refuses the new one, "+
		"so a dashboard signed in with the old token still works", r.port)
	if holder, runs := historyAt(r.paths.ServerLock).Recorded(); runs && holder.Port == r.port {
		return fmt.Errorf("%s; end its process, %d, then %s", preamble, holder.PID, advice)
	}
	return fmt.Errorf("%s; end that process, then %s", preamble, advice)
}
