package foreground

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// These tests raise console events, which Windows sends to every process in
// the console they are raised in. So a copy of the test binary, the driver,
// gets a console of its own, with a hidden window, runs a launcher there and
// raises them. Nothing is ever raised in the console the tests run in: the
// driver first makes sure that it is alone in its own.

// asDriver is the part of a driver, which reads its consoleScript from its
// standard input and writes its consoleResult to its standard output.
const asDriver = "driver"

func init() { parts[asDriver] = drive }

const (
	// patience bounds each of the driver's waits. The stand-in for claude
	// gives up by then too.
	patience = fakeclaude.CountLimit
	// settle is how long the driver waits after the last event for one that is
	// delivered twice to arrive the second time. It bounds no wait for
	// something that must happen.
	settle = 500 * time.Millisecond
)

// consoleScript is what a driver does.
type consoleScript struct {
	// HandOff is the file with what the launcher passes to Run.
	HandOff string
	// Ready and Stop are the files the stand-in for claude makes once it
	// counts interrupts, and stops at.
	Ready, Stop string
	// Events are the console events to raise, each once the stand-in has
	// counted the one before.
	Events []uint32
	// OwnGroup starts the launcher in a process group of its own, and raises
	// the events in that group alone. Otherwise they go to the whole console.
	OwnGroup bool
}

// consoleResult is what a driver saw.
type consoleResult struct {
	// NoConsole is why the driver has no console of its own, if it has none.
	// It then ran nothing.
	NoConsole string
	// Attached are the processes in the driver's console as the stand-in for
	// claude ran.
	Attached []uint32
	// ExitCode is the launcher's.
	ExitCode int
}

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

func drive() int {
	var script consoleScript
	if err := gob.NewDecoder(os.Stdin).Decode(&script); err != nil {
		fmt.Fprintf(os.Stderr, "read the script: %v\n", err)
		return 1
	}
	result, err := script.run()
	if err == nil {
		err = gob.NewEncoder(os.Stdout).Encode(result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func (s consoleScript) run() (consoleResult, error) {
	alone := []uint32{windows.GetCurrentProcessId()}
	if attached := consoleProcesses(); !slices.Equal(attached, alone) {
		return consoleResult{NoConsole: fmt.Sprintf("the processes in its console are %v, want only itself, %v", attached, alone)}, nil
	}
	// The driver outlives the events by handling them. It must not have
	// Windows ignore Ctrl+C for it, which the processes it starts would
	// inherit, and undoes that where it inherited it itself.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return consoleResult{}, fmt.Errorf("turn Ctrl+C on: %w", err)
	}

	launcher := exec.CommandContext(context.Background(), os.Args[0], s.HandOff) //nolint:gosec // G204: the running test binary
	launcher.Env = append(os.Environ(), partEnv+"="+asLauncher, noExitDelay)
	launcher.Stderr = os.Stderr
	if s.OwnGroup {
		launcher.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	}
	if err := launcher.Start(); err != nil {
		return consoleResult{}, fmt.Errorf("start the launcher: %w", err)
	}
	ended := make(chan struct{})
	go func() {
		_ = launcher.Wait()
		close(ended)
	}()

	if err := waitWhileRunning(s.Ready, ended); err != nil {
		return consoleResult{}, err
	}
	result := consoleResult{Attached: consoleProcesses()}
	group := uint32(0)
	if s.OwnGroup {
		group = uint32(launcher.Process.Pid) //nolint:gosec // G115: a process ID is far below 2^32
	}
	for i, event := range s.Events {
		if err := windows.GenerateConsoleCtrlEvent(event, group); err != nil {
			return consoleResult{}, fmt.Errorf("raise console event %d: %w", event, err)
		}
		if err := waitWhileRunning(fakeclaude.InterruptFile(s.Ready, i+1), ended); err != nil {
			return consoleResult{}, err
		}
	}
	time.Sleep(settle)
	if err := os.WriteFile(s.Stop, nil, 0o600); err != nil {
		return consoleResult{}, err
	}
	select {
	case <-ended:
		result.ExitCode = launcher.ProcessState.ExitCode()
		return result, nil
	case <-time.After(patience):
		return consoleResult{}, fmt.Errorf("the launcher still ran %v after its program was told to stop", patience)
	}
}

// waitWhileRunning waits for the file at path, for as long as patience and the
// launcher last.
func waitWhileRunning(path string, ended <-chan struct{}) error {
	limit := time.After(patience)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		select {
		case <-ended:
			return fmt.Errorf("the launcher ended before there was a file %s", filepath.Base(path))
		case <-limit:
			return fmt.Errorf("there was no file %s after %v", filepath.Base(path), patience)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// consoleProcesses returns the processes in this process's console, or none
// when it has none.
func consoleProcesses() []uint32 {
	list := make([]uint32, 64)
	count, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(len(list))) //nolint:gosec // G103: the call's documented buffer
	// A count above the buffer's length says that it did not fit.
	return list[:min(int(count), len(list))]
}

// inConsole runs the program at path, which is or starts the stand-in for
// claude, through a launcher in a new console with a hidden window, as script
// says. It returns the driver's result and the stand-in's report.
func inConsole(t *testing.T, path string, script consoleScript) (consoleResult, fakeclaude.Report) {
	t.Helper()
	dir := t.TempDir()
	report := filepath.Join(dir, "report")
	script.Ready, script.Stop = filepath.Join(dir, "ready"), filepath.Join(dir, "stop")
	script.HandOff = handOff{Path: path, Env: claudeEnv(report,
		fakeclaude.CountUntilVar+"="+script.Stop, fakeclaude.ReadyVar+"="+script.Ready, fmt.Sprintf("%s=%d", fakeclaude.ExitVar, programExit))}.write(t)

	driver := exec.CommandContext(context.Background(), testBinary(t)) //nolint:gosec // G204: the running test binary
	driver.Env = append(os.Environ(), partEnv+"="+asDriver, noExitDelay)
	driver.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
	var stdout, stderr bytes.Buffer
	driver.Stdout, driver.Stderr = &stdout, &stderr
	stdin, err := driver.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	kill := startInJob(t, driver)
	// The driver starts nothing before it has its script, so all it starts is
	// in the job too.
	scriptErr := gob.NewEncoder(stdin).Encode(script)
	hang := time.AfterFunc(driverLimit(script), kill)
	err = driver.Wait()
	if !hang.Stop() {
		t.Fatalf("the driver still ran %v later, and was killed; it said %q", driverLimit(script), stderr.String())
	}

	var result consoleResult
	switch {
	case driver.ProcessState != nil && driver.ProcessState.ExitCode() == int(windows.STATUS_DLL_INIT_FAILED):
		result.NoConsole = "Windows could not start it with one"
	case err != nil || scriptErr != nil:
		t.Fatalf("the driver ended with %v (its script: %v); it said %q", err, scriptErr, stderr.String())
	default:
		if err := gob.NewDecoder(&stdout).Decode(&result); err != nil {
			t.Fatalf("read what the driver saw: %v", err)
		}
	}
	if result.NoConsole != "" {
		if os.Getenv("CI") == "true" {
			t.Fatalf("the driver has no console of its own: %s", result.NoConsole)
		}
		t.Skipf("the driver has no console of its own: %s", result.NoConsole)
	}
	return result, fakeclaude.ReadReport(t, report)
}

// programExit is the exit code of the program in a console.
const programExit = 42

// driverLimit is how long a driver may take: until it has waited in turn for
// the ready file, for each event to be counted and for the launcher to end.
func driverLimit(script consoleScript) time.Duration {
	waits := slices.Repeat([]time.Duration{patience}, len(script.Events)+1)
	return deadlinetest.Limit(patience, waits...)
}

// startInJob starts cmd in a job object that ends with the test, or with the
// test run if that ends first, and with it every process cmd has started.
func startInJob(t *testing.T, cmd *exec.Cmd) (kill func()) {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatalf("create a job object: %v", err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(job) })
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil { //nolint:gosec // G103: the call's documented buffer
		t.Fatalf("have the job object end its processes: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the driver: %v", err)
	}
	var assigned error
	if err := cmd.Process.WithHandle(func(process uintptr) {
		assigned = windows.AssignProcessToJobObject(job, windows.Handle(process))
	}); err != nil || assigned != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("put the driver in the job object: %v", errors.Join(err, assigned))
	}
	return func() { _ = windows.TerminateJobObject(job, 1) }
}

// Windows sends Ctrl+C and Ctrl+Break to the program as well as to the process
// that waits for it. That one must neither end at them, as it would by
// default, nor pass them on, which would interrupt the program twice.
func TestRun_ConsoleEventsReachTheProgramOnce(t *testing.T) {
	forEachKindOfClaude(t, func(t *testing.T, path string) consoleResult {
		t.Helper()
		result, report := inConsole(t, path, consoleScript{Events: []uint32{windows.CTRL_C_EVENT, windows.CTRL_BREAK_EVENT}})

		if report.Interrupts != 2 {
			t.Errorf("the program counted %d interrupts, want one each for Ctrl+C and Ctrl+Break", report.Interrupts)
		}
		return result
	})
}

// In a console of its own the program would open a window, and in a process
// group of its own Windows would keep Ctrl+C from it. A Ctrl+Break raised in
// the launcher's group alone reaches the program only if it is in that group
// and in that console.
func TestRun_StartsNoNewConsoleOrGroup(t *testing.T) {
	forEachKindOfClaude(t, func(t *testing.T, path string) consoleResult {
		t.Helper()
		result, report := inConsole(t, path, consoleScript{Events: []uint32{windows.CTRL_BREAK_EVENT}, OwnGroup: true})

		if !slices.Contains(result.Attached, uint32(report.PID)) { //nolint:gosec // G115: a process ID is far below 2^32
			t.Errorf("the program, process %d, is not among those in the launcher's console, %v", report.PID, result.Attached)
		}
		if report.Interrupts != 1 {
			t.Errorf("the program counted %d interrupts, want the one raised in the launcher's group", report.Interrupts)
		}
		return result
	})
}

// forEachKindOfClaude runs test with an executable and with a batch file that
// starts one, and checks the exit code of the launcher that ran it.
func forEachKindOfClaude(t *testing.T, test func(t *testing.T, path string) consoleResult) {
	t.Helper()
	claude := fakeclaude.Install(t, t.TempDir())
	t.Run("an executable", func(t *testing.T) {
		if result := test(t, claude); result.ExitCode != programExit {
			t.Errorf("the launcher's exit code is %#x, want the program's, %d", result.ExitCode, programExit)
		}
	})
	t.Run("a batch file", func(t *testing.T) {
		shim := filepath.Join(t.TempDir(), "claude.cmd")
		writeShim(t, shim, claude)
		// After a Ctrl+C, cmd.exe asks whether to end the batch file, and what
		// it makes of an empty standard input is up to it. So the exit code
		// says only that the launcher itself outlived the events.
		if result := test(t, shim); result.ExitCode == launcherFailed {
			t.Error("the launcher failed")
		}
	})
}
