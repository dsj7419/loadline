package foreground

import (
	"encoding/gob"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// partEnv names the part a copy of the test binary plays, one of parts.
const partEnv = "LOADLINE_FOREGROUND_PART"

// asLauncher is the part of a process that hands over with Run, as its
// argument, a handOff file, says, and ends with the exit code Run returns.
const asLauncher = "launcher"

// parts are what a copy of the test binary can play besides claude.
var parts = map[string]func() (exitCode int){asLauncher: launch}

// launcherFailed is a launcher's exit code when Run returned an error. No test
// gives the program this code.
const launcherFailed = 120

func TestMain(m *testing.M) {
	if fakeclaude.Invoked() {
		fakeclaude.Main()
	}
	hermetictest.StandIn()
	if play, found := parts[os.Getenv(partEnv)]; found {
		os.Exit(play())
	}
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) { os.Exit(sealed.Finish(code)) }))
}

// handOff is what a launcher passes to Run.
type handOff struct {
	Path      string
	Args, Env []string
}

func launch() int { return end(handOver()) }

// end ends this process with the exit code that handOver gave, as loadline
// start does, or returns it if Run failed.
func end(code int) int {
	if code != launcherFailed {
		Exit(code)
	}
	return code
}

// handOver hands over with Run and returns the exit code to end with.
func handOver() int {
	h, err := readHandOff(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return launcherFailed
	}
	code, err := Run(h.Path, h.Args, h.Env)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return launcherFailed
	}
	return code
}

func readHandOff(path string) (h handOff, err error) {
	file, err := os.Open(path) //nolint:gosec // G703: the parent test's own file
	if err != nil {
		return handOff{}, err
	}
	defer func() { _ = file.Close() }()
	err = gob.NewDecoder(file).Decode(&h) //nolint:gosec // G709: the parent test wrote it
	return h, err
}

// write puts the hand-off in a file for a launcher, and returns its path.
func (h handOff) write(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "handoff")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := gob.NewEncoder(file).Encode(h); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// launcher returns the command that runs a launcher with h.
func launcher(t *testing.T, h handOff) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), testBinary(t), h.write(t)) //nolint:gosec // G204: the running test binary
	cmd.Env = append(os.Environ(), partEnv+"="+asLauncher, noExitDelay)
	return cmd
}

func testBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	return exe
}

// claudeEnv is the test's own environment with extra added, and with report as
// the file the stand-in for claude reports to.
func claudeEnv(report string, extra ...string) []string {
	return append(append(os.Environ(), fakeclaude.ReportVar+"="+report, noExitDelay), extra...)
}

// noExitDelay has a copy of a test binary built with the race detector exit at
// once, where it would first wait a second for races in what still runs. The
// tests start copies by the hundred.
const noExitDelay = "GORACE=atexit_sleep_ms=0"
