package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

const (
	// defaultDir is where claude looks with no CLAUDE_CONFIG_DIR set, inherited
	// is what a parent shell for another account may have exported, and account
	// is the account being asked about.
	defaultDir domain.ConfigDir = `C:\x\.claude`
	inherited  domain.ConfigDir = `C:\x\.claude-b`
	account    domain.ConfigDir = `C:\x\.claude-work`
)

// The server can be started by an account-B hook, and so inherit B's
// CLAUDE_CONFIG_DIR. Claude Code's default dir still comes from the home
// directory alone, so that polling it unsets the variable.
func TestNewExec_DefaultDirComesFromTheHomeDirAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude-b"))

	runner := NewExec(config.Config{ClaudePath: filepath.Join(home, "bin", "claude")}, home)

	if want := config.ResolveConfigDir("", home); runner.DefaultDir != want {
		t.Errorf("DefaultDir = %q, want %q", runner.DefaultDir, want)
	}
	if want := filepath.Join(home, "bin", "claude"); runner.Path != want {
		t.Errorf("Path = %q, want the configured %q", runner.Path, want)
	}
}

func TestExecEnv_DefaultDirUnsetsInherited(t *testing.T) {
	base := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=" + string(inherited), "HOME=/home/x"}

	got := ExecEnv(base, defaultDir, defaultDir)

	want := []string{"PATH=/bin", "HOME=/home/x", "LOADLINE_STARTS=10"}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestExecEnv_OtherDirSetsExactlyOnce(t *testing.T) {
	base := []string{
		"PATH=/bin",
		"CLAUDE_CONFIG_DIR=" + string(inherited),
		"HOME=/home/x",
		"CLAUDE_CONFIG_DIR=C:\\second",
	}

	got := ExecEnv(base, account, defaultDir)

	want := []string{"PATH=/bin", "HOME=/home/x", "LOADLINE_STARTS=10", "CLAUDE_CONFIG_DIR=" + string(account)}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestExecEnv_OtherDirAddsWhenNoneInherited(t *testing.T) {
	got := ExecEnv([]string{"PATH=/bin"}, account, defaultDir)

	want := []string{"PATH=/bin", "LOADLINE_STARTS=10", "CLAUDE_CONFIG_DIR=" + string(account)}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

// Every CLAUDE_ variable belongs to the session that started Loadline,
// CLAUDE_CONFIG_DIRECTORY too; a name that only contains one is the user's.
func TestExecEnv_LeavesBaseAndLookalikesAlone(t *testing.T) {
	base := []string{
		"CLAUDE_CONFIG_DIR=" + string(inherited),
		"CLAUDE_CONFIG_DIRECTORY=the session's",
		"MY_CLAUDE_CONFIG_DIR=keep",
		"=C:=C:\\work",
	}
	snapshot := slices.Clone(base)

	got := ExecEnv(base, account, defaultDir)

	if !slices.Equal(base, snapshot) {
		t.Errorf("base was modified: %q, want %q", base, snapshot)
	}
	want := []string{
		"MY_CLAUDE_CONFIG_DIR=keep",
		"=C:=C:\\work",
		"LOADLINE_STARTS=10",
		"CLAUDE_CONFIG_DIR=" + string(account),
	}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestExecEnv_NamesFoldCaseOnWindowsOnly(t *testing.T) {
	got := ExecEnv([]string{"Claude_Config_Dir=" + string(inherited)}, defaultDir, defaultDir)

	if dropped, want := len(got) == 1, runtime.GOOS == "windows"; dropped != want {
		t.Errorf("env = %q on %s: dropped a differently cased name = %v, want %v", got, runtime.GOOS, dropped, want)
	}
}

// A session that loadline start began can have started the server. What that
// session was given does not count for the claudes that the server runs.
func TestExecEnv_ReplacesTheCountOfStarts(t *testing.T) {
	got := ExecEnv([]string{"LOADLINE_STARTS=1", "PATH=/bin", "LOADLINE_STARTS=2"}, defaultDir, defaultDir)

	if want := []string{"PATH=/bin", "LOADLINE_STARTS=10"}; !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

// The tests below run the test binary itself as a stand-in for claude: when
// helperModeEnv is set, TestMain plays the part the mode names and exits
// before any test runs.
const (
	helperModeEnv    = "LOADLINE_CLAUDECLI_HELPER"
	helperStdoutEnv  = "LOADLINE_CLAUDECLI_STDOUT"
	helperStderrEnv  = "LOADLINE_CLAUDECLI_STDERR"
	helperExitEnv    = "LOADLINE_CLAUDECLI_EXIT"
	helperBytesEnv   = "LOADLINE_CLAUDECLI_BYTES"
	helperStartedEnv = "LOADLINE_CLAUDECLI_STARTED"
	helperReleaseEnv = "LOADLINE_CLAUDECLI_RELEASE"
	helperDoneEnv    = "LOADLINE_CLAUDECLI_DONE"
	helperPIDEnv     = "LOADLINE_CLAUDECLI_PIDFILE"
	helperParentEnv  = "LOADLINE_CLAUDECLI_PARENT"
	// helperExeEnv names the executable that a shim runs: the test binary.
	helperExeEnv = "LOADLINE_CLAUDECLI_EXE"

	// helperPatience bounds how long a helper waits for the test to release
	// it, so that one that is never released cannot outlive the test run.
	helperPatience = 30 * time.Second
	// helperLateBy is longer than an Exec without a Timeout waits.
	helperLateBy = 11 * time.Second
)

// The tests' own run is sealed: an Exec that loses the path a test gives it
// runs the claude on PATH, which is then a stand-in that fails the run,
// never the user's own.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	if mode := os.Getenv(helperModeEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}

func runHelper(mode string) int {
	switch mode {
	case "print":
		if err := printTo(os.Stdout, os.Getenv(helperStdoutEnv)); err != nil {
			return 2
		}
		if err := printTo(os.Stderr, os.Getenv(helperStderrEnv)); err != nil {
			return 2
		}
		code, _ := strconv.Atoi(os.Getenv(helperExitEnv))
		return code
	case "printenv":
		if err := printTo(os.Stdout, os.Getenv(os.Getenv(helperStdoutEnv))); err != nil {
			return 2
		}
		return 0
	case "cat":
		return catStdin()
	case "late":
		time.Sleep(helperLateBy)
		return catStdin()
	case "stdin":
		if err := json.NewEncoder(os.Stdout).Encode(lookAtStdin()); err != nil {
			return 2
		}
		return 0
	case "killed":
		self, err := os.FindProcess(os.Getpid())
		if err != nil || self.Kill() != nil {
			return 2
		}
		time.Sleep(helperPatience)
		return 2
	case "echo":
		_, set := os.LookupEnv("CLAUDE_CONFIG_DIR")
		echo := helperEcho{Args: os.Args[1:], ConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), ConfigDirSet: set}
		for _, name := range probedVars {
			if _, ok := os.LookupEnv(name); ok {
				echo.Seen = append(echo.Seen, name)
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(echo); err != nil {
			return 2
		}
		return 0
	case "flood":
		count, _ := strconv.Atoi(os.Getenv(helperBytesEnv))
		if err := printTo(os.Stdout, strings.Repeat("x", count)); err != nil {
			return 2
		}
		if os.Getenv(helperExitEnv) == "hang" {
			time.Sleep(helperPatience)
		}
		return 0
	case "hang":
		if err := touch(os.Getenv(helperStartedEnv)); err != nil {
			return 2
		}
		time.Sleep(helperPatience)
		return 0
	case "grandchild":
		// Hand the grandchild our stdout and exit, so that the pipe stays open
		// after claude itself is gone.
		child := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: re-executes the test binary as a stand-in for claude
		child.Env = append(os.Environ(), helperModeEnv+"=linger", helperParentEnv+"="+strconv.Itoa(os.Getpid()))
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			return 2
		}
		if err := printTo(os.Stdout, `["claude"]`); err != nil {
			return 2
		}
		code, _ := strconv.Atoi(os.Getenv(helperExitEnv))
		return code
	case "linger":
		// Say so once claude has exited, and is not just about to.
		if parent, err := strconv.Atoi(os.Getenv(helperParentEnv)); err != nil || !waitForExit(parent) {
			return 2
		}
		if err := touch(os.Getenv(helperStartedEnv)); err != nil {
			return 2
		}
		waitForFile(os.Getenv(helperReleaseEnv))
		if err := touch(os.Getenv(helperDoneEnv)); err != nil {
			return 2
		}
		return 0
	case "tree":
		// Start a descendant that outlives a kill of this process alone, then
		// wait to be killed.
		child := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: re-executes the test binary as a stand-in for claude
		child.Env = append(os.Environ(), helperModeEnv+"=sleeper")
		if err := child.Start(); err != nil {
			return 2
		}
		time.Sleep(helperPatience)
		return 0
	case "daemonize":
		// Leave a descendant running and exit at once, as a launcher that
		// starts a daemon on purpose does.
		child := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: re-executes the test binary as a stand-in for claude
		child.Env = append(os.Environ(), helperModeEnv+"=sleeper")
		if err := child.Start(); err != nil {
			return 2
		}
		return 0
	case "sleeper":
		if err := writePIDFile(os.Getenv(helperPIDEnv)); err != nil {
			return 2
		}
		time.Sleep(helperPatience)
		return 0
	default:
		return 3
	}
}

// catStdin prints what is on stdin, and returns the helper's exit code.
func catStdin() int {
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		return 2
	}
	return 0
}

// helperStdin is what a helper has for its stdin.
type helperStdin struct {
	// Pipe and Device say which of the two it is.
	Pipe, Device bool
	// Bytes is how much there was to read until it ended.
	Bytes int64
}

func lookAtStdin() helperStdin {
	info, err := os.Stdin.Stat()
	if err != nil {
		return helperStdin{Bytes: -1}
	}
	count, err := io.Copy(io.Discard, os.Stdin)
	if err != nil {
		count = -1
	}
	return helperStdin{Pipe: info.Mode()&fs.ModeNamedPipe != 0, Device: info.Mode()&fs.ModeCharDevice != 0, Bytes: count}
}

type helperEcho struct {
	Args         []string
	ConfigDir    string
	ConfigDirSet bool
	// Seen lists the probedVars set in the helper's environment.
	Seen []string
}

// probedVars are the variables the echo helper reports: a session's Claude
// credentials, which a server its hook started inherits, a cloud provider's,
// which a Bedrock account's own probe may need, and the Git Bash path, without
// which Claude Code on Windows cannot find a Git installed somewhere unusual.
var probedVars = []string{
	"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDECODE", "AWS_SECRET_ACCESS_KEY", "CLAUDE_CODE_GIT_BASH_PATH",
}

// writePIDFile records the process's ID at path. It writes a temporary file
// and renames it, so a reader that sees path sees the whole ID.
func writePIDFile(path string) error {
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil { //nolint:gosec // G703: path is a file in the test's own temp dir
		return err
	}
	return os.Rename(temp, path) //nolint:gosec // G703: path is a file in the test's own temp dir
}

func printTo(f *os.File, text string) error {
	_, err := f.WriteString(text)
	return err
}

// touch creates an empty file at path, and does nothing for an empty path.
func touch(path string) error {
	if path == "" {
		return nil
	}
	return os.WriteFile(path, nil, 0o600) //nolint:gosec // G703: path is a file in the test's own temp dir
}

func exists(path string) bool {
	_, err := os.Stat(path) //nolint:gosec // G703: path is a file in the test's own temp dir
	return err == nil
}

// waitForFile polls until path exists or helperPatience runs out, and reports
// whether it exists.
func waitForFile(path string) bool {
	for deadline := time.Now().Add(helperPatience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if exists(path) {
			return true
		}
	}
	return exists(path)
}

// waitForExit polls until the process pid is gone or helperPatience runs out, and
// reports whether it is.
func waitForExit(pid int) bool {
	for deadline := time.Now().Add(helperPatience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !processAlive(pid) {
			return true
		}
	}
	return false
}

// readPublished waits for the file a helper renames into place at path, as
// writePIDFile does, and reads it. For a moment after the new name appears,
// the rename that put it there still holds the file, as a virus scanner may
// too, and Windows refuses to open it for reading; that refusal is waited
// out.
func readPublished(t *testing.T, path, what string) []byte {
	t.Helper()
	if !waitForFile(path) {
		t.Fatalf("timed out waiting for %s", what)
	}
	return fspermtest.ReadWhenPlaced(t, path)
}

// helperExec returns an Exec that runs the test binary in the given helper
// mode.
func helperExec(t *testing.T, mode string) Exec {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperModeEnv, mode)
	return Exec{Path: exe, DefaultDir: defaultDir, Timeout: 30 * time.Second}
}

// helperExecs returns helperExec, and one that runs the same through a script, as
// an npm install does on Windows and a version manager anywhere.
func helperExecs(t *testing.T, mode string) map[string]Exec {
	t.Helper()
	program := helperExec(t, mode)
	script := program
	script.Path = writeHelperShim(t, t.TempDir(), mode)
	return map[string]Exec{"a program": program, "a script": script}
}

func TestExec_RunPassesArgsAndEnvironment(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", `C:\inherited\from\parent`)
	e := helperExec(t, "echo")

	run := func(dir domain.ConfigDir) helperEcho {
		t.Helper()
		out, err := e.Run(context.Background(), dir, "agents", "--json", "--all")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		var echo helperEcho
		if err := json.Unmarshal(out, &echo); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		return echo
	}

	other := run(account)
	if want := []string{"agents", "--json", "--all"}; !slices.Equal(other.Args, want) {
		t.Errorf("args = %q, want %q", other.Args, want)
	}
	if other.ConfigDir != string(account) {
		t.Errorf("CLAUDE_CONFIG_DIR = %q, want %q", other.ConfigDir, account)
	}

	if def := run(defaultDir); def.ConfigDirSet {
		t.Errorf("CLAUDE_CONFIG_DIR = %q for the default dir, want it unset", def.ConfigDir)
	}
}

// A server that a session's hook started holds that session's environment,
// with whatever Claude credentials its settings file sets. claude, run for
// any account, must not see them: they would sign it in as that session's
// account.
func TestExec_RunKeepsTheServersClaudeCredentialsFromClaude(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-canary")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth-canary")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-canary")
	t.Setenv("CLAUDE_CODE_GIT_BASH_PATH", `D:\tools\git\bin\bash.exe`)
	e := helperExec(t, "echo")

	for _, dir := range []domain.ConfigDir{account, defaultDir} {
		out, err := e.Run(context.Background(), dir, "auth", "status", "--json")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		var echo helperEcho
		if err := json.Unmarshal(out, &echo); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		if want := []string{"AWS_SECRET_ACCESS_KEY", "CLAUDE_CODE_GIT_BASH_PATH"}; !slices.Equal(echo.Seen, want) {
			t.Errorf("claude for %s sees %q, want only %q", dir, echo.Seen, want)
		}
		if dir == account && echo.ConfigDir != string(account) {
			t.Errorf("CLAUDE_CONFIG_DIR = %q, want %q", echo.ConfigDir, account)
		}
	}
}

func TestExec_RunNonZeroExitReturnsOutputAndStderr(t *testing.T) {
	t.Setenv(helperStdoutEnv, `{"loggedIn":false}`)
	t.Setenv(helperStderrEnv, "not logged in\nrun /login\n")
	t.Setenv(helperExitEnv, "1")

	out, err := helperExec(t, "print").Run(context.Background(), account, "auth", "status", "--json")

	if string(out) != `{"loggedIn":false}` {
		t.Errorf("stdout = %q, want the output printed before exiting", out)
	}
	var exit exitCoder
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("err = %v, want an error carrying exit code 1", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Errorf("err = %v, want it to wrap an *exec.ExitError", err)
	}
	const want = "claude auth status --json: exit status 1: not logged in run /login"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
}

func TestExec_RunNonZeroExitWithoutStderr(t *testing.T) {
	t.Setenv(helperExitEnv, "3")

	_, err := helperExec(t, "print").Run(context.Background(), account, "agents")

	if want := "claude agents: exit status 3"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestExec_RunTruncatesStderrInTheError(t *testing.T) {
	t.Setenv(helperStderrEnv, strings.Repeat("Q", 2000))
	t.Setenv(helperExitEnv, "1")

	_, err := helperExec(t, "print").Run(context.Background(), account, "agents")

	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	if got := strings.Count(err.Error(), "Q"); got != maxStderrBytes {
		t.Errorf("error holds %d bytes of stderr, want %d", got, maxStderrBytes)
	}
	if !strings.HasSuffix(err.Error(), "…") {
		t.Errorf("err = %q, want a trailing ellipsis marking the truncation", err)
	}
}

func TestExec_RunTruncatedStderrStaysValidUTF8(t *testing.T) {
	// 512 bytes cut a run of 3-byte characters in the middle of one.
	t.Setenv(helperStderrEnv, strings.Repeat("€", 400))
	t.Setenv(helperExitEnv, "1")

	_, err := helperExec(t, "print").Run(context.Background(), account, "agents")

	if err == nil || !utf8.ValidString(err.Error()) || strings.ContainsRune(err.Error(), utf8.RuneError) {
		t.Fatalf("err = %q, want valid UTF-8 without replacement characters", err)
	}
	if got, want := strings.Count(err.Error(), "€"), maxStderrBytes/len("€"); got != want {
		t.Errorf("error holds %d characters of stderr, want the %d that fit in %d bytes", got, want, maxStderrBytes)
	}
}

func TestExec_RunSuccessIgnoresStderr(t *testing.T) {
	t.Setenv(helperStdoutEnv, "[]")
	t.Setenv(helperStderrEnv, "a warning")

	out, err := helperExec(t, "print").Run(context.Background(), account, "agents")

	if err != nil || string(out) != "[]" {
		t.Errorf("Run = %q, %v, want %q and no error", out, err, "[]")
	}
}

func TestExec_RunStdoutCap(t *testing.T) {
	// The cap is written out rather than taken from maxOutputBytes, so that
	// the test holds it to four MiB.
	const fourMiB = 4 << 20

	t.Run("exactly at the cap", func(t *testing.T) {
		t.Setenv(helperBytesEnv, strconv.Itoa(fourMiB))

		out, err := helperExec(t, "flood").Run(context.Background(), account, "agents")

		if err != nil || len(out) != fourMiB {
			t.Errorf("Run = %d bytes, %v, want %d bytes and no error", len(out), err, fourMiB)
		}
	})

	t.Run("beyond the cap kills the child", func(t *testing.T) {
		t.Setenv(helperBytesEnv, strconv.Itoa(fourMiB+1))
		t.Setenv(helperExitEnv, "hang")

		start := time.Now()
		out, err := helperExec(t, "flood").Run(context.Background(), account, "agents")

		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("err = %v, want an error saying the output exceeds the cap", err)
		}
		if out != nil {
			t.Errorf("got %d bytes alongside the error, want none", len(out))
		}
		if elapsed := time.Since(start); elapsed > helperPatience/2 {
			t.Errorf("Run took %v: the child was left running to the end of its sleep", elapsed)
		}
	})
}

func TestExec_RunTimesOutAndKillsTheChild(t *testing.T) {
	e := helperExec(t, "hang")
	e.Timeout = 300 * time.Millisecond

	start := time.Now()
	out, err := e.Run(context.Background(), account, "agents")

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if out != nil {
		t.Errorf("got %q alongside the error, want none", out)
	}
	if elapsed := time.Since(start); elapsed > helperPatience/2 {
		t.Errorf("Run took %v, want it to return soon after the %v timeout", elapsed, e.Timeout)
	}
}

func TestExec_RunStopsWhenTheCallerCancels(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv(helperStartedEnv, started)
	e := helperExec(t, "hang")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Cancel once the child is running, so that this cancels a live
		// process and not just a start that never happened.
		waitForFile(started)
		cancel()
	}()

	start := time.Now()
	_, err := e.Run(ctx, account, "agents")

	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > helperPatience/2 {
		t.Errorf("Run took %v after the child started, want it to stop at once", elapsed)
	}
}

func TestExec_RunDoesNotWaitForAGrandchildHoldingThePipes(t *testing.T) {
	dir := t.TempDir()
	started, release, done := filepath.Join(dir, "started"), filepath.Join(dir, "release"), filepath.Join(dir, "done")
	t.Setenv(helperStartedEnv, started)
	t.Setenv(helperReleaseEnv, release)
	t.Setenv(helperDoneEnv, done)
	e := helperExec(t, "grandchild")
	e.waitDelay = 100 * time.Millisecond

	start := time.Now()
	out, err := e.Run(context.Background(), account, "agents")
	elapsed := time.Since(start)

	// Let the grandchild go and wait for it to finish, so that no process
	// outlives the test.
	if !waitForFile(started) {
		t.Fatal("the grandchild never started")
	}
	if err := touch(release); err != nil {
		t.Fatalf("release the grandchild: %v", err)
	}
	if !waitForFile(done) {
		t.Error("the grandchild did not finish")
	}

	if err != nil || string(out) != `["claude"]` {
		t.Errorf("Run = %q, %v, want what claude printed and no error", out, err)
	}
	if elapsed > helperPatience/2 {
		t.Errorf("Run took %v: it waited for the grandchild to release the pipes", elapsed)
	}
}

// The caller can give up, or the time can run out, once claude has exited but
// something it left running still holds the pipes. claude did what it was asked
// for, or said that it did not.
func TestExec_RunCountsTheExitOfAClaudeWhosePipesStayOpen(t *testing.T) {
	for name, code := range map[string]int{"it succeeded": 0, "it failed": 7} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exited, release, done := filepath.Join(dir, "exited"), filepath.Join(dir, "release"), filepath.Join(dir, "done")
			t.Setenv(helperStartedEnv, exited)
			t.Setenv(helperReleaseEnv, release)
			t.Setenv(helperDoneEnv, done)
			t.Setenv(helperExitEnv, strconv.Itoa(code))
			e := helperExec(t, "grandchild")
			e.waitDelay = time.Second
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				waitForFile(exited)
				// Run learns of the exit at the same moment, from the system.
				time.Sleep(100 * time.Millisecond)
				cancel()
			}()

			out, err := e.Run(ctx, account, "agents")

			if err := touch(release); err != nil {
				t.Fatalf("release the grandchild: %v", err)
			}
			if !waitForFile(done) {
				t.Error("the grandchild did not finish")
			}
			got := 0
			if exit, ok := errors.AsType[*exec.ExitError](err); ok {
				got = exit.ExitCode()
			}
			if string(out) != `["claude"]` || got != code || (err != nil) != (code != 0) {
				t.Errorf("Run = %q, %v; want what claude printed and exit code %d", out, err, code)
			}
		})
	}
}

// descendantPID returns the process ID that the descendant recorded in
// pidFile, and makes sure that no helper outlives the test, whatever the
// outcome.
func descendantPID(t *testing.T, pidFile string) int {
	t.Helper()

	data := readPublished(t, pidFile, "the descendant's process ID")
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatalf("descendant process ID %q: %v", data, err)
	}
	t.Cleanup(func() {
		if process, err := os.FindProcess(pid); err == nil && processAlive(pid) {
			_ = process.Kill()
		}
	})
	return pid
}

// awaitGone fails the test unless the process has exited within a few
// seconds.
func awaitGone(t *testing.T, pid int) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); processAlive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d, a descendant of the killed child, is still running", pid)
		}
	}
}

// runUntilDescendantStarts runs e until the descendant that pidFile belongs
// to has started, then cancels the call, as a timeout would, and returns the
// call's error.
func runUntilDescendantStarts(t *testing.T, e Exec, pidFile string) error {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Cancel only once the descendant exists, so that the call kills a
		// tree and not a start that never happened.
		waitForFile(pidFile)
		cancel()
	}()

	_, err := e.Run(ctx, account, "agents")
	return err
}

func TestExec_RunKillsTheWholeProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "descendant.pid")
	t.Setenv(helperPIDEnv, pidFile)

	err := runUntilDescendantStarts(t, helperExec(t, "tree"), pidFile)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	awaitGone(t, descendantPID(t, pidFile))
}

func TestExec_RunLeavesWhatAChildStartedBeforeExitingByItself(t *testing.T) {
	// A launcher can start a daemon on purpose, such as the one that
	// supervises background sessions. Stopping the tree is for a call that is
	// given up on, not for one that finished.
	pidFile := filepath.Join(t.TempDir(), "descendant.pid")
	t.Setenv(helperPIDEnv, pidFile)

	_, err := helperExec(t, "daemonize").Run(context.Background(), account, "agents")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	pid := descendantPID(t, pidFile)
	if !processAlive(pid) {
		t.Errorf("process %d, left running by a child that exited by itself, was stopped", pid)
	}
}

func TestExec_RunReportsAMissingBinary(t *testing.T) {
	e := Exec{Path: filepath.Join(t.TempDir(), "no-such-claude")}

	out, err := e.Run(context.Background(), account, "agents")

	if err == nil || out != nil {
		t.Errorf("Run = %q, %v, want an error and no output", out, err)
	}
}

func TestExec_RunWithoutPathLooksUpClaudeOnPATH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := Exec{}.Run(context.Background(), account, "agents")

	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v, want exec.ErrNotFound when claude is not on PATH", err)
	}
}

func TestExec_RunRunsAShim(t *testing.T) {
	shim := writeShim(t, t.TempDir())
	e := Exec{Path: shim, DefaultDir: defaultDir}

	out, err := e.Run(context.Background(), account, "agents", "--json", "--all")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "args=agents --json --all dir=" + string(account)
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("shim printed %q, want %q", got, want)
	}
}

func TestExec_RunWithoutPathFindsAShimOnPATH(t *testing.T) {
	t.Setenv("PATH", filepath.Dir(writeShim(t, t.TempDir())))

	out, err := Exec{DefaultDir: defaultDir}.Run(context.Background(), account, "auth", "status", "--json")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "args=auth status --json dir=" + string(account)
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("shim printed %q, want %q", got, want)
	}
}

func TestExec_RunLooksUpAConfiguredNameOnPATH(t *testing.T) {
	t.Setenv("PATH", filepath.Dir(writeShim(t, t.TempDir())))

	out, err := Exec{Path: "claude", DefaultDir: defaultDir}.Run(context.Background(), account, "agents", "--json", "--all")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "args=agents --json --all dir=" + string(account)
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("shim printed %q, want %q", got, want)
	}
}

// What os/exec would run without a word is refused before it starts.
func TestExec_RunNeverStartsAClaudeOfTheWorkingFolder(t *testing.T) {
	work := t.TempDir()
	shim := filepath.Join("bin", filepath.Base(shimIn(t, work, "bin")))
	t.Chdir(work)
	t.Setenv("PATH", "bin")
	lookup{godebug: "execerrdot=0"}.set(t)

	for path, want := range map[string]error{"": ErrClaudeInWorkDir, "claude": ErrClaudeInWorkDir, shim: ErrRelativeClaudePath} {
		out, err := Exec{Path: path, DefaultDir: defaultDir}.Run(context.Background(), account, "agents")
		if out != nil || !errors.Is(err, want) {
			t.Errorf("with the path %q, Run = %q, %v; want no output and %v", path, out, err, want)
		}
	}
}

func TestExec_RunDefaultsToTenSecondTimeout(t *testing.T) {
	if got := (Exec{}).timeout(); got != 10*time.Second {
		t.Errorf("timeout = %v, want 10s", got)
	}
	if got := (Exec{Timeout: time.Second}).timeout(); got != time.Second {
		t.Errorf("timeout = %v, want the configured 1s", got)
	}
}

// oneMiB is more than any system's pipe holds, so that whoever writes it has to
// wait for the child to read.
var oneMiB = []byte(strings.Repeat("0123456789abcde\n", 1<<16))

func TestExec_RunWithInputFeedsStdin(t *testing.T) {
	for kind, e := range helperExecs(t, "cat") {
		for name, input := range map[string][]byte{
			"a line":       []byte(`{"command":"harbor-mcp"}`),
			"every byte":   allBytes(),
			"one MiB":      oneMiB,
			"no byte":      {},
			"no input":     nil,
			"a line end":   []byte("one\r\ntwo\n\x1athree"),
			"a byte order": []byte("\xef\xbb\xbf{}"),
		} {
			t.Run(kind+", "+name, func(t *testing.T) {
				out, err := e.RunWithInput(context.Background(), account, input, "mcp", "add-json")
				if err != nil || string(out) != string(input) {
					t.Errorf("claude read %d bytes, %v; want the %d it was given", len(out), err, len(input))
				}
			})
		}
	}
}

func allBytes() []byte {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	return all
}

// The pipe breaks when claude exits, and that says nothing. Its exit code does.
func TestExec_RunWithInputGivesTheExitCodeOfAClaudeThatDoesNotRead(t *testing.T) {
	t.Setenv(helperStdoutEnv, "done")
	for kind, e := range helperExecs(t, "print") {
		t.Run(kind+" that fails", func(t *testing.T) {
			t.Setenv(helperExitEnv, "7")

			out, err := e.RunWithInput(context.Background(), account, oneMiB, "mcp")

			var exit exitCoder
			if !errors.As(err, &exit) || exit.ExitCode() != 7 || err.Error() != "claude mcp: exit status 7" || string(out) != "done" {
				t.Errorf("RunWithInput = %q, %v; want what claude printed and exit code 7", out, err)
			}
		})
		t.Run(kind+" that succeeds", func(t *testing.T) {
			t.Setenv(helperExitEnv, "0")

			if out, err := e.RunWithInput(context.Background(), account, oneMiB, "mcp"); err != nil || string(out) != "done" {
				t.Errorf("RunWithInput = %q, %v; want what claude printed", out, err)
			}
		})
	}
}

func TestExec_RunWithInputStopsAClaudeThatNeverReads(t *testing.T) {
	for kind, e := range helperExecs(t, "hang") {
		t.Run(kind, func(t *testing.T) {
			e.Timeout = 300 * time.Millisecond

			if out, err := e.RunWithInput(context.Background(), account, oneMiB, "mcp"); out != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("RunWithInput = %q, %v; want no output and context.DeadlineExceeded", out, err)
			}
		})
	}
}

// A poll has nothing to say to claude. The null device tells it so at once, on
// every system.
func TestExec_RunLeavesStdinNil(t *testing.T) {
	stdin := func(run func(e Exec) ([]byte, error)) helperStdin {
		t.Helper()
		out, err := run(helperExec(t, "stdin"))
		var seen helperStdin
		if err := errors.Join(err, json.Unmarshal(out, &seen)); err != nil {
			t.Fatalf("Run = %q, %v", out, err)
		}
		return seen
	}

	got := stdin(func(e Exec) ([]byte, error) { return e.Run(context.Background(), account, "agents") })
	if want := (helperStdin{Device: true}); got != want {
		t.Errorf("Run gives claude the stdin %+v; want the null device, %+v", got, want)
	}
	for _, input := range []string{"", "abc"} {
		got := stdin(func(e Exec) ([]byte, error) {
			return e.RunWithInput(context.Background(), account, []byte(input), "agents")
		})
		if want := (helperStdin{Pipe: true, Bytes: int64(len(input))}); got != want {
			t.Errorf("with the input %q, claude has the stdin %+v; want %+v", input, got, want)
		}
	}
}

func TestExec_RunSaysWhetherClaudeStarted(t *testing.T) {
	noProgram := filepath.Join(t.TempDir(), "claude.exe")
	if err := os.WriteFile(noProgram, []byte("no program"), 0o600); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tt := range map[string]struct {
		run     func(t *testing.T) error
		started bool
	}{
		"no file": {run: func(t *testing.T) error {
			t.Helper()
			_, err := Exec{Path: filepath.Join(t.TempDir(), "claude.exe")}.Run(context.Background(), account, "agents")
			return err
		}},
		"no program": {run: func(*testing.T) error {
			_, err := Exec{Path: noProgram}.Run(context.Background(), account, "agents")
			return err
		}},
		"a relative path": {run: func(*testing.T) error {
			_, err := Exec{Path: "bin/claude"}.Run(context.Background(), account, "agents")
			return err
		}},
		"an exit code": {started: true, run: func(t *testing.T) error {
			t.Helper()
			t.Setenv(helperExitEnv, "3")
			_, err := helperExec(t, "print").Run(context.Background(), account, "agents")
			return err
		}},
		"too much output": {started: true, run: func(t *testing.T) error {
			t.Helper()
			t.Setenv(helperBytesEnv, strconv.Itoa(maxOutputBytes+1))
			_, err := helperExec(t, "flood").Run(context.Background(), account, "agents")
			return err
		}},
		// Nobody can say of these how far claude got.
		"a timeout": {started: true, run: func(t *testing.T) error {
			t.Helper()
			e := helperExec(t, "hang")
			e.Timeout = 300 * time.Millisecond
			_, err := e.Run(context.Background(), account, "agents")
			return err
		}},
		"a context that has ended": {started: true, run: func(t *testing.T) error {
			t.Helper()
			_, err := helperExec(t, "print").Run(canceled, account, "agents")
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			err := tt.run(t)
			if err == nil || errors.Is(err, ErrNotStarted) == tt.started {
				t.Errorf("Run: %v; it wraps ErrNotStarted: %v, want %v", err, errors.Is(err, ErrNotStarted), !tt.started)
			}
			if !tt.started && (strings.Contains(err.Error(), ErrNotStarted.Error()) || errors.Is(err, context.Canceled)) {
				t.Errorf("Run: %v; want the reason alone, and no other error found in it", err)
			}
		})
	}
}
