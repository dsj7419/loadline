package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/sessionenv"
)

const (
	binaryName     = "claude"
	configDirVar   = "CLAUDE_CONFIG_DIR"
	defaultTimeout = 10 * time.Second
	// defaultWaitDelay bounds how long Run waits for the output pipes to close
	// once claude has exited or been killed. A background process that claude
	// leaves behind with the pipes still open would otherwise hold Run until
	// it exits itself.
	defaultWaitDelay = 2 * time.Second

	// maxOutputBytes caps the stdout Run keeps: far more than the list of
	// sessions on any machine, and little enough that a runaway child cannot
	// fill memory.
	maxOutputBytes = 4 << 20
	// maxStderrBytes caps the stderr that an error message quotes.
	maxStderrBytes = 512
)

// ErrNotStarted is what errors.Is finds in the error of a claude that never ran:
// it was not found or was refused, or the system did not start it. The text of
// the error says which.
var ErrNotStarted = errors.New("claude did not start")

// notStartedError is the reason why claude never ran, with a text of its own.
type notStartedError struct{ error }

func (e notStartedError) Unwrap() error { return e.error }

// Is reports whether target is ErrNotStarted.
func (notStartedError) Is(target error) bool { return target == ErrNotStarted }

// Exec is a Runner and an InputRunner that runs the claude binary.
type Exec struct {
	// Path is the claude executable, as Locate takes it. A name, or claude when
	// it is empty, is looked up each time Run is called, so an install or
	// upgrade after Loadline starts is picked up.
	Path string
	// DefaultDir is the configuration directory that claude uses with no
	// CLAUDE_CONFIG_DIR set. Running for it clears the variable, so that a
	// value inherited from Loadline's own environment cannot redirect the
	// call to another account.
	DefaultDir domain.ConfigDir
	// Timeout bounds each call, including starting the process. Zero means
	// ten seconds.
	Timeout time.Duration

	// waitDelay overrides defaultWaitDelay when positive.
	waitDelay time.Duration
}

// NewExec returns an Exec for the claude binary the config names. Claude Code's
// default config dir comes from the home directory alone: the server may have
// been started by another account's hook, and inherited that account's
// CLAUDE_CONFIG_DIR, which polling the default dir must clear.
func NewExec(cfg config.Config, home string) Exec {
	return Exec{Path: cfg.ClaudePath, DefaultDir: config.ResolveConfigDir("", home)}
}

// Run runs claude with args for the account in dir and returns what it wrote
// to stdout. The child's stdin is empty, and its stderr is quoted, cut short,
// in the error. Its environment is Loadline's own, as ExecEnv narrows it.
//
// When Run gives up on the child, because of the timeout, a canceled context
// or too much output, it stops the child's descendants as well: an npm-installed
// claude is a script that runs the real program as a child of its own. A child
// that exits by itself is not followed: what it left running stays. Its exit
// code counts, even when the timeout passes before the pipes are closed.
//
// A claude that Locate refuses is not run. Nor is a batch file, such as npm's
// claude.cmd, when cmd.exe, which runs it, would act on a character in its path
// or in args. The error then wraps batchfile.ErrUnsafe, and says what to do.
//
// When claude exits with a non-zero code Run returns its output along with an
// error that wraps the *exec.ExitError, because some commands report through
// the exit code and the output together. For every other failure (a start
// that failed, a timeout, a canceled context, output beyond four MiB) it
// returns no output.
func (e Exec) Run(ctx context.Context, dir domain.ConfigDir, args ...string) ([]byte, error) {
	return e.RunWithInput(ctx, dir, nil, args...)
}

// RunWithInput is Run with input on the child's stdin. A child may exit without
// reading all of it, and what counts then is its exit code. One that neither
// reads nor exits is stopped at the timeout. With a nil input the child's stdin
// is the null device, as it is for Run, and not a pipe.
//
// Nothing here repeats input. But claude may, in what it prints, and the error
// quotes its stderr: a caller with a secret in input must not pass the error on.
func (e Exec) RunWithInput(ctx context.Context, dir domain.ConfigDir, input []byte, args ...string) ([]byte, error) {
	path, err := Locate(e.Path)
	if err != nil {
		return nil, notStartedError{err}
	}

	ctx, cancel := context.WithTimeout(ctx, e.timeout())
	defer cancel()

	stdout := cappedBuffer{limit: maxOutputBytes, onOverflow: cancel}
	stderr := cappedBuffer{limit: maxStderrBytes}

	command := describe(args)
	cmd, err := newCommand(ctx, path, args, ExecEnv(os.Environ(), dir, e.DefaultDir))
	if refused, ok := errors.AsType[*batchfile.UnsafeError](err); ok {
		return nil, notStartedError{adviseOn(refused)}
	}
	if err != nil {
		return nil, notStartedError{fmt.Errorf("%s: %w", command, err)}
	}
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = e.waitDelayOrDefault()
	tree := newProcessTree(cmd)
	defer tree.close()

	// Cancel is called when ctx ends before claude has exited, and not when it
	// ends after that, while something that claude left running holds the pipes.
	gaveUp, stop := false, cmd.Cancel
	cmd.Cancel = func() error {
		gaveUp = true
		return stop()
	}

	runErr := cmd.Start()
	started := runErr == nil
	if started {
		tree.adopt(cmd.Process)
		runErr = cmd.Wait()
	}

	switch {
	case stdout.truncated:
		return nil, fmt.Errorf("%s: output exceeds %d bytes", command, maxOutputBytes)
	case runErr == nil:
		return stdout.Bytes(), nil
	case ctx.Err() != nil && (gaveUp || !started):
		return nil, fmt.Errorf("%s: %w", command, ctx.Err())
	case !started:
		return nil, notStartedError{fmt.Errorf("%s: %w", command, runErr)}
	case errors.Is(runErr, exec.ErrWaitDelay):
		// claude exited cleanly and what it printed is complete; something it
		// started is still holding the pipes.
		return stdout.Bytes(), nil
	default:
		return stdout.Bytes(), fmt.Errorf("%s: %w%s", command, runErr, stderr.quote())
	}
}

// adviseOn adds to the refusal of a batch file what to do about it.
func adviseOn(refused *batchfile.UnsafeError) error {
	advice := "set claudePath in the Loadline config to claude's own claude.exe"
	switch {
	case refused.Arg >= 0:
		// No other path helps.
	case strings.HasPrefix(refused.Program, `\\?\`):
		change := `write that path without the \\?\ in front`
		if strings.HasPrefix(strings.ToUpper(refused.Program), `\\?\UNC\`) {
			change = `begin that path with \\ and the server's name in place of the \\?\UNC\`
		}
		advice = change + ", in claudePath in the Loadline config or in the PATH entry that leads there"
	default:
		advice += ", or have claude in a folder without that character"
	}
	return fmt.Errorf("%w; %s", refused, advice)
}

func (e Exec) timeout() time.Duration {
	if e.Timeout > 0 {
		return e.Timeout
	}
	return defaultTimeout
}

func (e Exec) waitDelayOrDefault() time.Duration {
	if e.waitDelay > 0 {
		return e.waitDelay
	}
	return defaultWaitDelay
}

func describe(args []string) string {
	return strings.Join(append([]string{binaryName}, args...), " ")
}

// ExecEnv returns base with the account's configuration directory applied. It
// drops the variables of the Claude Code session whose hook may have started
// Loadline, as sessionenv.Strip does, CLAUDE_CONFIG_DIR among them: that
// session's API key or token would sign claude in as its account, whichever
// account claude runs for. It then sets CLAUDE_CONFIG_DIR to dir unless dir
// is the folder defaultDir (config.SameConfigDir), where claude looks without
// being told. A claude that leads back to loadline start, which would choose an
// account itself, is stopped there by sessionenv.StartsVar. ExecEnv does not
// modify base.
func ExecEnv(base []string, dir, defaultDir domain.ConfigDir) []string {
	env := append(sessionenv.Strip(base), sessionenv.StartsVar+"="+strconv.Itoa(sessionenv.StartLimit))
	if !config.SameConfigDir(dir, defaultDir) {
		env = append(env, configDirVar+"="+string(dir))
	}
	return env
}

// cappedBuffer keeps the first limit bytes written to it and discards the
// rest. Discarding, rather than failing the write, keeps the child draining
// into it instead of blocking on a full pipe.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	// onOverflow, when set, runs once when a write first exceeds the limit.
	onOverflow func()
	truncated  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if len(p) <= room {
		return b.buf.Write(p)
	}
	b.buf.Write(p[:room])
	if !b.truncated {
		b.truncated = true
		if b.onOverflow != nil {
			b.onOverflow()
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }

// quote returns the captured text as a suffix for an error message: a colon
// and the text on a single line, marked with an ellipsis when it was cut, or
// nothing when there is none.
func (b *cappedBuffer) quote() string {
	text := strings.Join(strings.Fields(strings.ToValidUTF8(b.buf.String(), "")), " ")
	if text == "" {
		return ""
	}
	if b.truncated {
		text += "…"
	}
	return ": " + text
}
