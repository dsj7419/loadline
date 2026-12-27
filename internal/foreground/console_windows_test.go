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
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// These tests raise console events, which Windows sends to every process in
// the console they are raised in. So a copy of the test binary, the driver,
// gets a console of its own, with a hidden window, runs a launcher there and
// raises them. Nothing is ever raised in the console the tests run in: the
// driver first makes sure that it is alone in its own, and the program that
// closes its console that only its launcher is in there with it.

// asDriver is the part of a driver, which reads its consoleScript from its
// standard input and writes its consoleResult to its standard output.
const asDriver = "driver"

// asWaitingLauncher is the part of a launcher that hands over only once it has
// read a byte of its standard input or that has ended, and asCloser that of a
// program that closes its console. asLateLauncher is that of a launcher that
// raises the console event that eventVar names once Run has returned, and
// asEnder that of a program that only ends. asSlowLauncher is that of a
// launcher that takes its time to end, and asLeaver that of a program that ends
// at once and leaves behind one of the part asLateCloser, which then closes the
// console.
const (
	asWaitingLauncher = "waiting launcher"
	asCloser          = "closer"
	asLateLauncher    = "late launcher"
	asEnder           = "ender"
	asSlowLauncher    = "slow launcher"
	asLeaver          = "leaver"
	asLateCloser      = "late closer"
)

// eventVar holds the number of a console event.
const eventVar = "LOADLINE_FOREGROUND_EVENT"

func init() {
	parts[asDriver] = drive
	parts[asWaitingLauncher] = launchWhenTold
	parts[asCloser] = closeConsole
	parts[asLateLauncher] = launchThenRaise
	parts[asEnder] = func() int { return programExit }
	parts[asSlowLauncher] = launchAndEndSlowly
	parts[asLeaver] = leaveCloser
	parts[asLateCloser] = closeConsoleLate
}

func launchWhenTold() int {
	return end(handOverWhenTold())
}

func handOverWhenTold() int {
	_, _ = os.Stdin.Read(make([]byte, 1))
	return handOver()
}

const (
	// patience bounds each of the driver's waits. The stand-in for claude
	// gives up by then too.
	patience = fakeclaude.CountLimit
	// settle is how long the driver waits after the last event for one that is
	// delivered twice to arrive the second time, and how long the work takes
	// that a program finishes as its console closes, for which Windows gives it
	// some seconds. It bounds no wait for something that must happen.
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
	getConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
	flsAlloc              = kernel32.NewProc("FlsAlloc")
	flsSetValue           = kernel32.NewProc("FlsSetValue")
	kernelSleep           = kernel32.NewProc("Sleep")
	postMessage           = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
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

	var input bytes.Buffer
	if err := gob.NewEncoder(&input).Encode(script); err != nil {
		t.Fatal(err)
	}
	driver := exec.CommandContext(context.Background(), exetest.Path(t)) //nolint:gosec // G204: the running test binary
	driver.Env = append(os.Environ(), partEnv+"="+asDriver, noExitDelay)

	stdout, stderr, err := runInNewConsole(t, driver, input.Bytes(), driverLimit(script))
	if err != nil {
		t.Fatalf("the driver ended with %v; it said %q", err, stderr)
	}
	var result consoleResult
	if err := gob.NewDecoder(strings.NewReader(stdout)).Decode(&result); err != nil {
		t.Fatalf("read what the driver saw: %v", err)
	}
	if result.NoConsole != "" {
		skiptest.OutsideCI(t, "the driver has no console of its own: %s", result.NoConsole)
	}
	return result, fakeclaude.ReadReport(t, report)
}

// runInNewConsole runs cmd in a console of its own, with a hidden window, and
// returns what it printed and how it ended. Once limit is over it ends cmd and
// all that cmd has started. So that all of it is in the job object, cmd must
// start nothing before it has read its standard input, which is input.
func runInNewConsole(t *testing.T, cmd *exec.Cmd, input []byte, limit time.Duration) (stdout, stderr string, err error) {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	kill := startInJob(t, cmd)
	_, inputErr := stdin.Write(input)
	inputErr = errors.Join(inputErr, stdin.Close())
	hang := time.AfterFunc(limit, kill)
	err = cmd.Wait()
	if !hang.Stop() {
		t.Fatalf("it still ran %v later, and was killed; it said %q", limit, errOut.String())
	}
	if cmd.ProcessState.ExitCode() == int(windows.STATUS_DLL_INIT_FAILED) {
		skiptest.OutsideCI(t, "Windows could not start a process in a console of its own")
	}
	if err == nil && inputErr != nil {
		err = fmt.Errorf("write its input: %w", inputErr)
	}
	return out.String(), errOut.String(), err
}

// programExit is the exit code of the program in a console, and notAlone that
// of one that did nothing, since its console is not the launcher's and its own.
const (
	programExit = 42
	notAlone    = 43
)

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

// When a console closes, Windows ends each process in it: at once, or if the
// process handles that, when it is done or has taken too long. The program
// gets to finish its work, and the launcher to say how it ended. Only an
// executable is tried here, since cmd.exe does not handle it, and the exit code
// of a batch file is then that of cmd.exe.
func TestRun_OutlivesTheClosingOfTheConsole(t *testing.T) {
	cmd := launcher(t, handOff{Path: exetest.Path(t), Env: append(os.Environ(), partEnv+"="+asCloser, noExitDelay)})
	cmd.Env = append(cmd.Env, partEnv+"="+asWaitingLauncher)

	runLauncherInNewConsole(t, cmd)
}

// An event can also come between the end of the program and that of the
// launcher, as the closing does when the program ends at it. By default it
// would end the launcher with an exit code of its own.
func TestRun_AnEventAfterTheProgramLeavesTheExitCode(t *testing.T) {
	for name, event := range map[string]uint32{"Ctrl+C": windows.CTRL_C_EVENT, "the closing of the console": windows.CTRL_CLOSE_EVENT} {
		t.Run(name, func(t *testing.T) {
			cmd := launcher(t, handOff{Path: exetest.Path(t), Env: append(os.Environ(), partEnv+"="+asEnder, noExitDelay)})
			cmd.Env = append(cmd.Env, partEnv+"="+asLateLauncher, fmt.Sprintf("%s=%d", eventVar, event))

			runLauncherInNewConsole(t, cmd)
		})
	}
}

// The event can come as late as when the launcher is ending. Nothing in a
// process can handle one by then.
func TestExit_TheClosingOfTheConsoleComesTooLate(t *testing.T) {
	cmd := launcher(t, handOff{Path: exetest.Path(t), Env: append(os.Environ(), partEnv+"="+asLeaver, noExitDelay)})
	cmd.Env = append(cmd.Env, partEnv+"="+asSlowLauncher)

	runLauncherInNewConsole(t, cmd)
}

// runLauncherInNewConsole runs cmd, a launcher, in a new console with a hidden
// window, and checks that it ends with the program's exit code.
func runLauncherInNewConsole(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	_, stderr, err := runInNewConsole(t, cmd, nil, deadlinetest.Limit(patience, patience))

	switch code := cmd.ProcessState.ExitCode(); code {
	case programExit:
	case notAlone:
		skiptest.OutsideCI(t, "there is no console for the launcher and its program alone: %s", stderr)
	default:
		t.Errorf("the launcher ended with %v (%#x), want the program's exit code, %d; it said %q", err, code, programExit, stderr)
	}
}

// launchThenRaise hands over, raises an event once it is alone in its console
// again, and ends when Windows has acted on that.
func launchThenRaise() int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return launcherFailed
	}
	event, err := strconv.ParseUint(os.Getenv(eventVar), 10, 32)
	if err != nil {
		return fail(err)
	}
	// Windows calls the handlers of an event in a thread of its own, the newest
	// first, and this one passes the event on to the others.
	told := make(chan windows.Handle, 1)
	handler := windows.NewCallback(func(uintptr) uintptr {
		// If this fails, so does the wait for the thread.
		thread, _ := windows.OpenThread(windows.SYNCHRONIZE, false, windows.GetCurrentThreadId())
		told <- thread
		return 0
	})
	if ok, _, err := setConsoleCtrlHandler.Call(handler, 1); ok == 0 {
		return fail(fmt.Errorf("handle console events: %w", err))
	}
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return fail(fmt.Errorf("turn Ctrl+C on: %w", err))
	}

	if !aloneInConsole() {
		return notAlone
	}

	code := handOverWhenTold()

	for limit := time.Now().Add(patience); len(consoleProcesses()) > 1; time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			return fail(fmt.Errorf("the program was still in the console %v after its end", patience))
		}
	}
	if event == windows.CTRL_CLOSE_EVENT {
		err = closeWindow()
	} else {
		err = windows.GenerateConsoleCtrlEvent(uint32(event), 0)
	}
	if err != nil {
		return fail(err)
	}
	select {
	case thread := <-told:
		// If nothing handles the event, this thread ends the process. If
		// something does, it ends itself, or at the closing never does.
		if _, err := windows.WaitForSingleObject(thread, uint32(settle.Milliseconds())); err != nil { //nolint:gosec // G115: settle is far below 2^32 ms
			return fail(fmt.Errorf("wait for the event's thread: %w", err))
		}
		return end(code)
	case <-time.After(patience):
		return fail(fmt.Errorf("Windows did not say in %v that there was an event", patience))
	}
}

// aloneInConsole reports whether this process has a console to itself, and says
// so if not.
func aloneInConsole() bool {
	attached, alone := consoleProcesses(), []uint32{windows.GetCurrentProcessId()}
	if !slices.Equal(attached, alone) {
		fmt.Fprintf(os.Stderr, "the processes in its console are %v, want only itself, %v", attached, alone)
		return false
	}
	return true
}

// launchAndEndSlowly launches in a process that Windows takes long to end, as
// it can with any DLL that has something left to do. The leftover here is a
// value of this thread, which Windows passes to the function that belongs to it
// when the process ends in the ordinary way: Sleep.
func launchAndEndSlowly() int {
	if !aloneInConsole() {
		return notAlone
	}
	runtime.LockOSThread()
	index, _, _ := flsAlloc.Call(kernelSleep.Addr())
	if ok, _, err := flsSetValue.Call(index, uintptr((4 * settle).Milliseconds())); ok == 0 { //nolint:gosec // G115: far below 2^32 ms
		fmt.Fprintf(os.Stderr, "leave something to do at the end: %v", err)
		return launcherFailed
	}
	return launchWhenTold()
}

// leaveCloser starts a program that closes the console later, and ends.
func leaveCloser() int {
	closer := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: the running test binary
	closer.Env = append(os.Environ(), partEnv+"="+asLateCloser)
	closer.Stderr = os.Stderr
	if err := closer.Start(); err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	return programExit
}

// closeConsoleLate closes the console, which only the launcher can still be in
// with it, once that has had the time to begin to end. Windows ends this
// process first, as the newer one, and then turns to the launcher.
func closeConsoleLate() int {
	time.Sleep(settle)
	if err := closeWindow(); err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	time.Sleep(patience)
	return 1
}

// closeConsole closes the console it shares with its launcher. As claude would,
// it does not end at that, but finishes some work first.
func closeConsole() int {
	told := make(chan os.Signal, 1)
	signal.Notify(told, syscall.SIGTERM)
	both := []uint32{windows.GetCurrentProcessId(), uint32(os.Getppid())} //nolint:gosec // G115: a process ID is far below 2^32
	attached := consoleProcesses()
	slices.Sort(both)
	slices.Sort(attached)
	if !slices.Equal(attached, both) {
		fmt.Fprintf(os.Stderr, "the processes in its console are %v, want only itself and the launcher, %v", attached, both)
		return notAlone
	}
	if err := closeWindow(); err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	select {
	case <-told:
	case <-time.After(patience):
		fmt.Fprintf(os.Stderr, "Windows did not say in %v that the console closes", patience)
		return 1
	}
	time.Sleep(settle)
	return programExit
}

// closeWindow closes the window of this process's console, and so the console.
func closeWindow() error {
	const wmClose = 0x10
	window, _, _ := getConsoleWindow.Call()
	if window == 0 {
		return errors.New("its console has no window to close")
	}
	if ok, _, err := postMessage.Call(window, wmClose, 0, 0); ok == 0 {
		return fmt.Errorf("close the console's window: %w", err)
	}
	return nil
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
