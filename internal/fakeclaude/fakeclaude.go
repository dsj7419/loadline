// Package fakeclaude is a stand-in for claude that a test runs on purpose. It
// is a copy of the test binary under claude's name, which reports what it was
// given and then does what its environment asks: print, read its standard
// input, count interrupts, and exit with a given code.
//
// It is not the stand-in that hermetictest.Seal puts first on PATH. That one
// answers a run of claude that no test meant, so it does nothing but record
// the call and fail the test run. Both are copies of the test binary under
// claude's name, so a copy plays the part of this one only when Install made
// it, which a file beside it shows, and ReportVar is set. The variable alone
// says nothing: a command under test may hand it on, with the rest of its
// environment, to a claude it was not meant to run.
//
// One report is that of one run. A second run with the same ReportVar says so,
// fails before it does anything it is asked, and leaves the report alone.
//
// hermetictest.StandIn ends any process that has claude's name, so the
// TestMain of a sealed package asks Invoked first:
//
//	func TestMain(m *testing.M) {
//		if fakeclaude.Invoked() {
//			fakeclaude.Main()
//		}
//		hermetictest.StandIn()
//		// Then Seal, as package hermetictest says.
//	}
package fakeclaude

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"strconv"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/hermetictest"
)

// The variables that tell the stand-in what to do.
const (
	// ReportVar names the file it writes its Report to, last of all. Each run
	// needs one of its own.
	ReportVar = "FAKE_CLAUDE_REPORT"
	// StdoutVar is what it prints on its standard output.
	StdoutVar = "FAKE_CLAUDE_STDOUT"
	// StdoutFileVar names a file whose bytes it prints after that. They can hold
	// a zero byte, which no variable can.
	StdoutFileVar = "FAKE_CLAUDE_STDOUT_FILE"
	// ReadStdinVar, when it is 1, has it read its standard input to the end.
	ReadStdinVar = "FAKE_CLAUDE_READ_STDIN"
	// CountUntilVar names a file that it waits for, counting interrupts until
	// then, though no longer than CountLimit.
	CountUntilVar = "FAKE_CLAUDE_COUNT_UNTIL"
	// ReadyVar names the file it makes once it counts interrupts. For each it
	// counts it makes another, which InterruptFile names.
	ReadyVar = "FAKE_CLAUDE_READY"
	// ExitVar is its exit code, of up to 32 bits; without it, that is 0.
	ExitVar = "FAKE_CLAUDE_EXIT"
)

const (
	// CountLimit is the longest it counts interrupts, so that it never
	// outlives by much a test that failed before it made the stop file.
	CountLimit = 30 * time.Second
	// failure is its exit code when it could not do what it was asked.
	failure = 1
	// readLimit is how long ReadReport waits for a report.
	readLimit = 10 * time.Second
	// pollEvery is how often a file that another process makes is looked for.
	pollEvery = 10 * time.Millisecond
	// installedMark ends the name of the file that Install makes beside a copy.
	installedMark = ".installed"
	// claimMark ends the name of the file that a run makes beside its report.
	claimMark = ".claimed"
)

// Report is what the stand-in was given, and what it saw as it ran.
type Report struct {
	// Args are its arguments, without its own name.
	Args []string
	// ConfigDir is CLAUDE_CONFIG_DIR, and ConfigDirSet whether it was set.
	ConfigDir    string
	ConfigDirSet bool
	// OverrideSet is whether LOADLINE_ACCOUNT was set.
	OverrideSet bool
	// Starts is LOADLINE_STARTS.
	Starts  string
	PID     int
	WorkDir string
	// Stdin is what it read, if it was asked to.
	Stdin string
	// Interrupts is how many it counted, if it was asked to.
	Interrupts int
}

// Invoked reports whether this process is the stand-in: whether it runs under
// claude's name, in any case on Windows, from a copy that Install made, with
// ReportVar set. Where it cannot tell, it is not, and hermetictest.StandIn
// fails the run.
func Invoked() bool {
	if !hermetictest.AsClaude() || os.Getenv(ReportVar) == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(exe + installedMark)
	return err == nil
}

// Main does what the stand-in's environment asks, writes its report and
// exits.
func Main() {
	code, err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "stand-in for claude: %v\n", err)
		os.Exit(failure)
	}
	os.Exit(code)
}

func run() (code int, err error) {
	if err := claim(os.Getenv(ReportVar)); err != nil {
		return 0, err
	}
	if code, err = exitCode(); err != nil {
		return 0, err
	}
	report := Report{Args: os.Args[1:], PID: os.Getpid(), Starts: os.Getenv("LOADLINE_STARTS")}
	report.ConfigDir, report.ConfigDirSet = os.LookupEnv("CLAUDE_CONFIG_DIR")
	_, report.OverrideSet = os.LookupEnv("LOADLINE_ACCOUNT")
	if report.WorkDir, err = os.Getwd(); err != nil {
		return 0, fmt.Errorf("find the working folder: %w", err)
	}
	if _, err := io.WriteString(os.Stdout, os.Getenv(StdoutVar)); err != nil {
		return 0, fmt.Errorf("print: %w", err)
	}
	if path := os.Getenv(StdoutFileVar); path != "" {
		if err := printFile(path); err != nil {
			return 0, err
		}
	}
	if os.Getenv(ReadStdinVar) == "1" {
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			return 0, fmt.Errorf("read the standard input: %w", err)
		}
		report.Stdin = string(input)
	}
	if stop := os.Getenv(CountUntilVar); stop != "" {
		if report.Interrupts, err = countInterrupts(os.Getenv(ReadyVar), stop); err != nil {
			return 0, err
		}
	}
	if err := report.write(os.Getenv(ReportVar)); err != nil {
		return 0, fmt.Errorf("write the report: %w", err)
	}
	return code, nil
}

// printFile prints the bytes of the file at path as they are.
func printFile(path string) error {
	contents, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test's own
	if err != nil {
		return fmt.Errorf("read what to print: %w", err)
	}
	if _, err := os.Stdout.Write(contents); err != nil {
		return fmt.Errorf("print: %w", err)
	}
	return nil
}

// claim makes the report at path this run's own, or fails when another run has
// it. Only one of any number of runs can create the file, whether or not the
// first has got as far as its report. It is not the report's own file, which a
// test that waits for the report could then find empty.
func claim(path string) error {
	file, err := os.OpenFile(path+claimMark, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // G703: a file of the test's own
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("another run of it has the report %s", path)
	}
	if err != nil {
		return fmt.Errorf("claim the report: %w", err)
	}
	return file.Close()
}

func exitCode() (int, error) {
	text := os.Getenv(ExitVar)
	if text == "" {
		return 0, nil
	}
	code, err := strconv.ParseUint(text, 0, 32)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", ExitVar, err)
	}
	return int(code), nil
}

// countInterrupts counts interrupts until the file stop is there. It makes the
// file ready once it counts, and the one InterruptFile names for each it has
// counted.
func countInterrupts(ready, stop string) (int, error) {
	interrupts := make(chan os.Signal, 16)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := os.WriteFile(ready, nil, 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
		return 0, fmt.Errorf("say that it counts interrupts: %w", err)
	}
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	limit := time.After(CountLimit)
	for count := 0; ; {
		select {
		case <-interrupts:
			count++
			if err := os.WriteFile(InterruptFile(ready, count), nil, 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
				return 0, fmt.Errorf("say that it counted an interrupt: %w", err)
			}
		case <-poll.C:
			if _, err := os.Stat(stop); err == nil && len(interrupts) == 0 { //nolint:gosec // G703: a file of the test's own
				return count, nil
			}
		case <-limit:
			return 0, fmt.Errorf("%s was not there after %v", stop, CountLimit)
		}
	}
}

// InterruptFile names the file the stand-in makes once it has counted n
// interrupts, given the file ReadyVar names. A test that raises more than one
// waits for it before it raises the next: two at once can arrive as one.
func InterruptFile(ready string, n int) string {
	return ready + "." + strconv.Itoa(n)
}

// write puts the report at path whole or not at all, under another name first,
// since a test may be waiting for it. It is encoded as gob, which keeps an
// argument that is not valid UTF-8 as it is, where JSON would change it.
func (r Report) write(path string) error {
	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(r); err != nil {
		return err
	}
	partial := path + ".partial"
	if err := os.WriteFile(partial, encoded.Bytes(), 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
		return err
	}
	return os.Rename(partial, path) //nolint:gosec // G703: a file of the test's own
}

// Install puts the stand-in in the folder dir, which must exist and hold no
// claude yet, and returns its path.
func Install(tb testing.TB, dir string) string {
	tb.Helper()
	path, err := hermetictest.CopyAsClaude(dir)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path+installedMark, nil, 0o600); err != nil {
		tb.Fatal(err)
	}
	return path
}

// ReadReport returns the report at path, and fails tb when there is none. It
// waits a while for it: Windows can refuse to open a file for a moment after
// it was renamed.
func ReadReport(tb testing.TB, path string) Report {
	tb.Helper()
	for deadline := time.Now().Add(readLimit); ; time.Sleep(pollEvery) {
		encoded, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test's own
		if err != nil {
			if time.Now().After(deadline) {
				tb.Fatalf("read the report of the stand-in for claude: %v", err)
			}
			continue
		}
		var report Report
		if err := gob.NewDecoder(bytes.NewReader(encoded)).Decode(&report); err != nil {
			tb.Fatalf("decode the report of the stand-in for claude: %v", err)
		}
		return report
	}
}
