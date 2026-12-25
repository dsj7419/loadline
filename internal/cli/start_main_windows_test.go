package cli_test

import (
	"context"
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

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// asConsole is the part of a process that has a console of its own, runs the
// command in its arguments there and raises one Ctrl+C. Windows sends that to
// every process in the console, so nothing is ever raised in the one the tests
// run in.
const asConsole = "console"

func init() { startParts[asConsole] = interruptInConsole }

const (
	// noConsole is the exit code of asConsole when it is not alone in its
	// console. It has then run nothing. consoleFailed is that of any other
	// failure. No test gives claude one of them.
	noConsole     = 121
	consoleFailed = 120
	// consolePatience bounds each of its waits. The stand-in for claude gives
	// up by then too.
	consolePatience = fakeclaude.CountLimit
	// secondInterrupt is how long an interrupt that is delivered twice has to
	// arrive the second time.
	secondInterrupt = 500 * time.Millisecond
)

// The context that main ends at a Ctrl+C is not to end claude, which gets the
// Ctrl+C itself, once.
func TestStart_AnInterruptThroughTheRealMain(t *testing.T) {
	f := newStartFixture(t)
	signs := f.folder("signs")
	f.env[fakeclaude.ReadyVar], f.env[fakeclaude.CountUntilVar] = filepath.Join(signs, "ready"), filepath.Join(signs, "stop")
	f.env[fakeclaude.ExitVar] = "42"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, builtLoadline(t), "start") //nolint:gosec // G204: the running test binary
	// The window that a console comes with stays hidden.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}

	got := f.run(cmd, asConsole, f.work)

	if got.code == noConsole || uint32(got.code) == uint32(windows.STATUS_DLL_INIT_FAILED) { //nolint:gosec // G115: a Windows exit code has 32 bits
		if os.Getenv("CI") == "true" {
			t.Fatalf("there is no console to raise a Ctrl+C in: %#x %s", got.code, got.stderr)
		}
		t.Skipf("there is no console to raise a Ctrl+C in: %#x %s", got.code, got.stderr)
	}
	if got.claude == nil || got.claude.Interrupts != 1 {
		t.Errorf("claude was given %+v, want one interrupt", got.claude)
	}
	if want := "loadline: account Work (Client work)\n"; got.code != 42 || got.stderr != want {
		t.Errorf("loadline ended with %#x and said %q, want claude's exit code, 42, and %q", got.code, got.stderr, want)
	}
}

func interruptInConsole() int {
	if attached, alone := consoleProcesses(), []uint32{windows.GetCurrentProcessId()}; !slices.Equal(attached, alone) {
		fmt.Fprintf(os.Stderr, "the processes in the console are %v, want only %v\n", attached, alone)
		return noConsole
	}
	code, err := interruptCommand(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return consoleFailed
	}
	return code
}

// interruptCommand runs the program exe with args, raises a Ctrl+C once the
// stand-in for claude counts them, has the stand-in stop after it, and returns
// the program's exit code.
func interruptCommand(exe string, args []string) (int, error) {
	// This process outlives the Ctrl+C by handling it. It must not have Windows
	// ignore it, which the processes it starts would inherit, and undoes that
	// where it inherited it itself.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	if ok, _, err := kernel32.NewProc("SetConsoleCtrlHandler").Call(0, 0); ok == 0 {
		return 0, fmt.Errorf("turn Ctrl+C on: %w", err)
	}
	cmd := exec.CommandContext(context.Background(), exe, args...) //nolint:gosec // G204: the program the test built
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()

	ready := os.Getenv(fakeclaude.ReadyVar)
	if err := awaitFile(ready, ended); err != nil {
		return 0, err
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0); err != nil {
		return 0, fmt.Errorf("raise a Ctrl+C: %w", err)
	}
	if err := awaitFile(fakeclaude.InterruptFile(ready, 1), ended); err != nil {
		return 0, err
	}
	time.Sleep(secondInterrupt)
	if err := os.WriteFile(os.Getenv(fakeclaude.CountUntilVar), nil, 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
		return 0, err
	}
	select {
	case <-ended:
		return cmd.ProcessState.ExitCode(), nil
	case <-time.After(consolePatience):
		return 0, errors.New("the program outlives claude")
	}
}

// awaitFile waits for the file at path, for as long as the program runs that is
// to have it made.
func awaitFile(path string, ended <-chan struct{}) error {
	limit := time.After(consolePatience)
	for {
		if _, err := os.Stat(path); err == nil { //nolint:gosec // G703: a file of the test's own
			return nil
		}
		select {
		case <-ended:
			return fmt.Errorf("the program ended before there was a file %s", filepath.Base(path))
		case <-limit:
			return fmt.Errorf("there was no file %s after %v", filepath.Base(path), consolePatience)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")

// consoleProcesses returns the processes in this process's console, or none
// when it has none.
func consoleProcesses() []uint32 {
	list := make([]uint32, 64)
	count, _, _ := kernel32.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&list[0])), uintptr(len(list))) //nolint:gosec // G103: the call's documented buffer
	// A count above the buffer's length says that it did not fit.
	return list[:min(int(count), len(list))]
}
