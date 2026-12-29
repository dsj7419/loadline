// Package launchtest has copies of a test binary report on themselves, in place
// of the programs that package launch starts. The TestMain of a package whose
// tests use it calls Main.
package launchtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/launch"
)

// The tests start this test binary again in place of a server or a browser.
// HelperEnv tells the copy which part to play; it inherits the variable,
// as a spawned server inherits its spawner's environment.
const (
	HelperEnv = "LOADLINE_LAUNCH_HELPER"
	// reportEnv names the file a reporter writes what it saw of itself to.
	reportEnv = "LOADLINE_LAUNCH_REPORT"
	// holdEnv, when set, names a file the reporter waits for before it
	// exits, so that a test can look at it while it runs.
	holdEnv = "LOADLINE_LAUNCH_HOLD"
	// LingerEnv, when set, has the reporter run on for lingerAfterExit once
	// it has written that it is exiting, as a race-enabled binary on a
	// loaded machine may take a while to exit.
	LingerEnv = "LOADLINE_LAUNCH_LINGER"

	// asReporter reports on itself and exits.
	asReporter = "report"
	// AsSpawner starts a reporter with SpawnDetached, says so on stdout and
	// exits at once, as a hook does.
	AsSpawner = "spawner"

	// HoldLimit is the longest a reporter waits for its hold file, so that
	// none outlives a test that failed before releasing it.
	HoldLimit = 30 * time.Second
	// lingerAfterExit is well past goleak's retry window of about 430 ms (20
	// retries, sleeping from 1 microsecond and doubling up to 100 ms), so
	// that a goroutine left waiting for a lingering child is still there for
	// goleak to find.
	lingerAfterExit = 2 * time.Second
)

// Main is the TestMain of a package whose tests start its test binary again. In
// such a copy it plays the copy's part and ends the process. Otherwise it runs
// the tests, and the run is sealed: claude on PATH is a stand-in that fails the
// run, and the home directory, in which the browser and the server start, is
// temporary.
func Main(m *testing.M) {
	hermetictest.StandIn()
	switch os.Getenv(HelperEnv) {
	case "":
		sealed, err := hermetictest.Seal()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) { os.Exit(sealed.Finish(code)) }))
	case asReporter:
		os.Exit(runReporter())
	case AsSpawner:
		os.Exit(runSpawner())
	default:
		os.Exit(2)
	}
}

// Report is what a reporter saw of itself.
type Report struct {
	PID  int
	Args []string
	Dir  string
	// Detached is true for a process with no console on Windows, and for
	// one that leads a session of its own on Unix.
	Detached bool
	// Hidden is true for a process told to start with its window hidden.
	Hidden bool
	// Created tells this process from a later one given the same ID, where
	// the system can tell.
	Created int64
}

func runReporter() int {
	path := os.Getenv(reportEnv)
	dir, err := os.Getwd()
	if err != nil {
		return 1
	}
	report := Report{PID: os.Getpid(), Args: os.Args[1:], Dir: dir}
	inspect(&report)
	if err := writeReport(path, report); err != nil {
		return 1
	}
	if hold := os.Getenv(holdEnv); hold != "" {
		for deadline := time.Now().Add(HoldLimit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(hold); err == nil { //nolint:gosec // G703: hold is a file in the parent test's temp dir
				break
			}
		}
	}
	if err := publish(path+".exit", nil); err != nil {
		return 1
	}
	if os.Getenv(LingerEnv) != "" {
		time.Sleep(lingerAfterExit)
	}
	return 0
}

func writeReport(path string, report Report) error {
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return publish(path, data)
}

// publish writes data to path whole or not at all: to a file beside it,
// closed, and then renamed into place. Whoever finds path finds all of it,
// written and closed.
func publish(path string, data []byte) error {
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil { //nolint:gosec // G703: path is a file in the parent test's temp dir
		return err
	}
	return os.Rename(path+".tmp", path) //nolint:gosec // G703: path is a file in the parent test's temp dir
}

// readPublished waits for a file that publish puts at path, and reads it.
// For a moment after the new name appears, the rename that put it there
// still holds the file, as a virus scanner may too, and Windows refuses to
// open it for reading; that refusal is waited out.
func readPublished(t *testing.T, path, what string) []byte {
	t.Helper()
	waitForFile(t, path, what)
	return fspermtest.ReadWhenPlaced(t, path)
}

func runSpawner() int {
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	if err := os.Setenv(HelperEnv, asReporter); err != nil {
		return 1
	}
	if err := launch.SpawnDetached(exe); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("spawned")
	return 0
}

// Child is a reporter a test is about to start.
type Child struct {
	report, hold string
	// Reaped, where what started the child tells of its reaper, is closed when
	// the reaper has waited for the child.
	Reaped <-chan struct{}
	// opened is set once the child has been started by what says nothing of
	// its reaper.
	opened bool
	// reapWaited is set once WaitReaped has run, so that the test's end
	// does not wait, and report a failure, a second time.
	reapWaited bool
	// pid is the child's process ID, once the test has read its report.
	pid int
}

// Expect arranges for the next copy of the test binary to report on
// itself, and, when hold is set, to wait until the test releases it. The
// test's end releases it, waits for it to exit and, if it was opened as a
// browser, for the reaper to have waited for it.
func Expect(t *testing.T, hold bool) *Child {
	t.Helper()
	dir := t.TempDir()
	c := &Child{report: filepath.Join(dir, "report.json")}
	t.Setenv(HelperEnv, asReporter)
	t.Setenv(reportEnv, c.report)
	if hold {
		c.hold = filepath.Join(dir, "hold")
		t.Setenv(holdEnv, c.hold)
	}
	t.Cleanup(func() {
		c.release(t)
		c.WaitExit(t)
		if !c.reapWaited {
			c.WaitReaped(t)
		}
	})
	return c
}

// Started takes what starting the child gave, for the test's end to wait until
// the child has been reaped, and returns err. A nil reaped says that whatever
// started the child does not tell of its reaper.
func (c *Child) Started(reaped <-chan struct{}, err error) error {
	c.Reaped = reaped
	c.opened = reaped == nil && err == nil
	return err
}

// Read waits for the child's report.
func (c *Child) Read(t *testing.T) Report {
	t.Helper()
	data := readPublished(t, c.report, "the started program to report")
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode the report %s: %v", data, err)
	}
	c.pid = report.PID
	return report
}

// Exited reports whether the child has written that it is about to exit.
func (c *Child) Exited() bool {
	_, err := os.Stat(c.report + ".exit")
	return err == nil
}

func (c *Child) release(t *testing.T) {
	t.Helper()
	if c.hold == "" {
		return
	}
	if err := publish(c.hold, nil); err != nil {
		t.Errorf("release the started program: %v", err)
	}
}

// WaitExit waits until the child has written that it is about to exit. A
// race-enabled child can still take a second or more to do so.
func (c *Child) WaitExit(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(c.report); errors.Is(err, fs.ErrNotExist) && t.Failed() {
		// It may never have started; there is nothing to wait for then.
		return
	}
	waitForFile(t, c.report+".exit", "the started program to exit")
}

// WaitReaped waits until the reaper of a child opened as a browser has
// waited for it, and reports whether it has. The child can run on for a
// while after it has written that it is exiting, and a test that ended
// first would leave the reaper behind, for goleak to find once the
// package's tests are done.
func (c *Child) WaitReaped(t *testing.T) bool {
	t.Helper()
	c.reapWaited = true
	limit := ReapLimit()
	switch {
	case c.Reaped != nil:
		select {
		case <-c.Reaped:
		case <-time.After(limit):
			t.Errorf("%s still ran %v after it said it was exiting, so its reaper still waits for it", c.Process(), limit)
			return false
		}
	case c.opened:
		// Open gives no word of its reaper, so the wait is for goleak to find
		// no goroutine left, which Find retries for a while on each call.
		// That holds only for a package whose tests run one at a time: Find
		// cannot tell one test's goroutines from another's, so beside a
		// parallel test it would wait on goroutines that are not the reaper.
		deadline := time.Now().Add(limit)
		for err := goleak.Find(); err != nil; err = goleak.Find() {
			if time.Now().After(deadline) {
				t.Errorf("%s still ran %v after it said it was exiting, so Open's reaper still waits for it: %v", c.Process(), limit, err)
				return false
			}
		}
	}
	return true
}

// Process names the child's process, by its ID once its report has given
// it.
func (c *Child) Process() string {
	if c.pid == 0 {
		return "the started program, which never reported its process ID,"
	}
	return fmt.Sprintf("the started program, process %d,", c.pid)
}

// raceSlowdown is how much longer the race detector may make a test binary
// take to exit.
const raceSlowdown = 5

// ReapLimit is how long a test's end waits for a browser it opened to exit
// and be reaped: well past lingerAfterExit, and raceSlowdown times longer
// under the race detector, which slows a test binary's exit.
func ReapLimit() time.Duration {
	const limit = 10 * time.Second
	if raceEnabled {
		return raceSlowdown * limit
	}
	return limit
}

func waitForFile(t *testing.T, path, what string) {
	t.Helper()
	deadline := time.Now().Add(HoldLimit + 5*time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// AssertInHome checks that the child runs in the user's home directory, so
// that it holds no project directory open.
func AssertInHome(t *testing.T, report Report) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("find the home directory: %v", err)
	}
	got, err := os.Stat(report.Dir)
	if err != nil {
		t.Fatalf("stat %s: %v", report.Dir, err)
	}
	want, err := os.Stat(home)
	if err != nil {
		t.Fatalf("stat %s: %v", home, err)
	}
	if !os.SameFile(got, want) {
		t.Errorf("the started program runs in %s, want the home directory %s", report.Dir, home)
	}
}
