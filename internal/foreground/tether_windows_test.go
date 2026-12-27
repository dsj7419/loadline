package foreground

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// These tests end a launcher and then look at what else still runs. What they
// watch is a worker, which the program under the launcher is or has started.

// asWorker is the part of a program that works until its standard input ends,
// and asStarter that of one that starts a worker. A nested launcher is in as
// many job objects, each in the one before, as Windows allows.
const (
	asWorker         = "worker"
	asStarter        = "starter"
	asNestedLauncher = "nested launcher"
)

// asShutdownLevel is the part of a program whose exit code is the level that
// Windows shuts it down at, asSorted that of one that says whether its
// environment is sorted, and asWriter that of one that writes to the handle
// that handleVar names. asStreamless is that of a waiting launcher without the
// standard streams that missingVar names, and asSleeper that of a program that
// needs none: it writes its process ID, and which streams it has, to the
// file that sleeperVar names, and runs until it is killed.
const (
	asShutdownLevel = "shutdown level"
	asSorted        = "sorted"
	asWriter        = "writer"
	asStreamless    = "streamless launcher"
	asSleeper       = "sleeper"
)

const (
	// workerFlagsVar holds the creation flags a starter starts its worker with.
	workerFlagsVar = "LOADLINE_FOREGROUND_WORKER_FLAGS"
	// staysVar, when it is 1, has a starter run until it is killed. Otherwise
	// it ends with the exit code programExit once it has started the worker.
	staysVar = "LOADLINE_FOREGROUND_STAYS"
	// ownJobVar, when it is 1, has a starter put itself in a job object of its
	// own first.
	ownJobVar = "LOADLINE_FOREGROUND_OWN_JOB"
	// missingVar holds the numbers of standard streams, and sleeperVar the path
	// of a file.
	missingVar = "LOADLINE_FOREGROUND_MISSING"
	sleeperVar = "LOADLINE_FOREGROUND_SLEEPER"
	// handleVar holds the value of a handle.
	handleVar = "LOADLINE_FOREGROUND_HANDLE"
	// workedOn is what a worker prints once its standard input has ended.
	workedOn = "worked on"
	// mostJobs is more job objects than Windows takes one within the other.
	mostJobs = 1000
)

func init() {
	parts[asWorker] = work
	parts[asStarter] = startWorker
	parts[asNestedLauncher] = launchNested
	parts[asShutdownLevel] = func() int {
		level, err := shutdownLevelOfThis()
		if err != nil {
			return 0
		}
		return int(level)
	}
	parts[asSorted] = func() int {
		if !slices.IsSortedFunc(os.Environ(), byName) {
			return 1
		}
		return programExit
	}
	parts[asWriter] = func() int {
		handle, err := strconv.ParseUint(os.Getenv(handleVar), 10, 64)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_, _ = windows.Write(windows.Handle(handle), []byte("written"))
		return programExit
	}
	parts[asStreamless] = launchStreamless
	parts[asSleeper] = sleep
}

func work() int {
	fmt.Println(os.Getpid(), os.Getppid())
	_, _ = io.Copy(io.Discard, os.Stdin)
	fmt.Println(workedOn)
	return programExit
}

func startWorker() int {
	flags, err := strconv.ParseUint(os.Getenv(workerFlagsVar), 10, 32)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if os.Getenv(ownJobVar) == "1" {
		// Its handle is closed when this process ends.
		job, err := windows.CreateJobObject(nil, nil)
		if err == nil {
			err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	worker := exec.Command(os.Args[0]) //nolint:gosec,noctx // G204: the running test binary, which outlives this process
	worker.Env = append(os.Environ(), exetest.NextPart(asWorker))
	worker.Stdin, worker.Stdout, worker.Stderr = os.Stdin, os.Stdout, os.Stderr
	worker.SysProcAttr = &syscall.SysProcAttr{CreationFlags: uint32(flags)}
	if err := worker.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if os.Getenv(staysVar) == "1" {
		time.Sleep(2 * patience)
	}
	return programExit
}

func launchNested() int {
	for range mostJobs {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return launcherFailed
		}
		if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
			return launchWhenTold()
		}
	}
	fmt.Fprintf(os.Stderr, "Windows took all of %d job objects within each other", mostJobs)
	return launcherFailed
}

// launchStreamless launches as a process does that was given NULL for a stream, which
// Go makes a file of like any other.
func launchStreamless() int {
	_, _ = os.Stdin.Read(make([]byte, 1))
	streams := []**os.File{&os.Stdin, &os.Stdout, &os.Stderr}
	for _, missing := range strings.Fields(os.Getenv(missingVar)) {
		i, err := strconv.Atoi(missing)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return launcherFailed
		}
		*streams[i] = os.NewFile(0, "missing")
	}
	return launch()
}

func sleep() int {
	path := os.Getenv(sleeperVar)
	has := []bool{syscall.Stdin != 0, syscall.Stdout != 0, syscall.Stderr != 0}
	if err := os.WriteFile(path+".new", fmt.Appendln(nil, os.Getpid(), has), 0o600); err != nil { //nolint:gosec // G703: a file of the parent test's own
		return 1
	}
	if err := os.Rename(path+".new", path); err != nil { //nolint:gosec // G703: as above
		return 1
	}
	time.Sleep(2 * patience)
	return programExit
}

func shutdownLevelOfThis() (level uint32, err error) {
	var flags uint32
	err = windows.GetProcessShutdownParameters(&level, &flags)
	return level, err
}

// byName compares two variables of an environment by their names.
func byName(a, b string) int {
	a, _, _ = strings.Cut(a, "=")
	b, _, _ = strings.Cut(b, "=")
	return strings.Compare(strings.ToUpper(a), strings.ToUpper(b))
}

// partOf is the environment in which a copy of the test binary plays part.
func partOf(t *testing.T, part string, extra ...string) []string {
	t.Helper()
	return append(append(os.Environ(), exetest.As(t, part)...), extra...)
}

// launcherAs is launcher for a launcher of the given part, with extra added to
// its environment.
func launcherAs(t *testing.T, part string, h handOff, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := launcher(t, h)
	cmd.Env = partOf(t, part, extra...)
	return cmd
}

// scene is a launcher that has started a program, and the worker that this is
// or has started.
type scene struct {
	launcher *exec.Cmd
	// worker is the ID of the worker's process, and parent that of the process
	// that started it.
	worker, parent uint32
	// input is the worker's standard input, output the rest of what it prints,
	// and errors the file that the standard error of all of them goes to.
	input  io.Closer
	output io.Reader
	errors string
}

// play has a launcher of the given part run h, and returns once the worker
// runs. All of the processes end with the test.
func play(t *testing.T, part string, h handOff) *scene {
	t.Helper()
	s := begin(t, part, h)
	if _, err := fmt.Fscanln(s.output, &s.worker, &s.parent); err != nil {
		t.Fatalf("read which processes run: %v; they said %q", err, s.said(t))
	}
	return s
}

// begin is play, with env added to the launcher's environment, but does not wait
// for a worker.
func begin(t *testing.T, part string, h handOff, env ...string) *scene {
	t.Helper()
	s := &scene{launcher: launcherAs(t, part, h, env...), errors: filepath.Join(t.TempDir(), "errors")}
	theirInput, input := pipe(t)
	output, theirOutput := pipe(t)
	theirErrors, err := os.Create(s.errors)
	if err != nil {
		t.Fatal(err)
	}
	s.launcher.Stdin, s.launcher.Stdout, s.launcher.Stderr = theirInput, theirOutput, theirErrors
	kill := startInJob(t, s.launcher)
	_, _, _ = theirInput.Close(), theirOutput.Close(), theirErrors.Close()
	// So that no read of the output waits longer. killLauncher gives up sooner.
	limit := time.AfterFunc(2*patience, kill)
	t.Cleanup(func() { limit.Stop() })

	if _, err := input.Write([]byte{'\n'}); err != nil {
		t.Fatalf("have the launcher hand over: %v", err)
	}
	s.input, s.output = input, bufio.NewReader(output)
	return s
}

func pipe(t *testing.T) (read, write *os.File) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = read.Close(), write.Close() })
	return read, write
}

// killLauncher kills the launcher and reports whether the process pid, which
// still runs, then ends while patience lasts.
func (s *scene) killLauncher(t *testing.T, pid uint32) (ended bool) {
	t.Helper()
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatalf("open process %d: %v", pid, err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := s.launcher.Process.Kill(); err != nil {
		t.Fatalf("kill the launcher: %v", err)
	}
	_ = s.launcher.Wait()
	event, err := windows.WaitForSingleObject(process, uint32(patience.Milliseconds())) //nolint:gosec // G115: patience is far below 2^32 ms
	if err != nil {
		t.Fatalf("wait for process %d to end: %v", pid, err)
	}
	return event == windows.WAIT_OBJECT_0
}

// goesOn reports whether the worker is still there to see its input end.
func (s *scene) goesOn(t *testing.T) bool {
	t.Helper()
	if err := s.input.Close(); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(s.output)
	if err != nil {
		t.Fatalf("read what the worker prints: %v", err)
	}
	return string(rest) == workedOn+"\n"
}

func (s *scene) said(t *testing.T) string {
	t.Helper()
	said, err := os.ReadFile(s.errors)
	if err != nil {
		t.Fatal(err)
	}
	return string(said)
}

// A shell can end the launcher at any time and means the program, which must
// not work on unseen. This also shows that the program has no handle to its job
// object, which would keep that open.
func TestRun_TheProgramEndsWhenTheLauncherIsKilled(t *testing.T) {
	path := exetest.Path(t)
	for name, path := range map[string]string{"with its extension": path, "without its extension": strings.TrimSuffix(path, ".exe")} {
		t.Run(name, func(t *testing.T) {
			s := play(t, asWaitingLauncher, handOff{Path: path, Env: partOf(t, asWorker)})

			if !s.killLauncher(t, s.worker) {
				t.Error("the program works on after its launcher was killed")
			}
		})
	}
}

// startedByTheProgram are the ways in which the program starts what it leaves
// running.
var startedByTheProgram = []struct {
	name  string
	flags uint32
}{
	{name: "a child"},
	{name: "a detached child", flags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP},
	{name: "a child with no window", flags: windows.CREATE_NO_WINDOW},
}

// Claude can leave a process running on purpose, such as a server that it
// started for the user. It goes on as it does without a launcher.
func TestRun_WhatTheProgramStartedGoesOn(t *testing.T) {
	for _, tc := range startedByTheProgram {
		env := partOf(t, asStarter, fmt.Sprintf("%s=%d", workerFlagsVar, tc.flags))
		t.Run(tc.name+", after the program has ended", func(t *testing.T) {
			checkGoesOnAfterTheEnd(t, env)
		})
		t.Run(tc.name+", after the launcher was killed", func(t *testing.T) {
			s := play(t, asWaitingLauncher, handOff{Path: exetest.Path(t), Env: append(env, staysVar+"=1")})

			if !s.killLauncher(t, s.parent) {
				t.Fatal("the program works on after its launcher was killed")
			}
			if !s.goesOn(t) {
				t.Error("it ended with the program that started it")
			}
		})
	}
}

// A program can put itself in a job object of its own, as cargo does. What it
// then starts is in that one, and so in the one that the program is tethered
// with too.
func TestRun_WhatAProgramInAJobOfItsOwnStartedGoesOn(t *testing.T) {
	for _, tc := range startedByTheProgram {
		t.Run(tc.name, func(t *testing.T) {
			checkGoesOnAfterTheEnd(t, partOf(t, asStarter, fmt.Sprintf("%s=%d", workerFlagsVar, tc.flags), ownJobVar+"=1"))
		})
	}
}

// checkGoesOnAfterTheEnd checks that the worker of a starter with the
// environment env goes on once the starter and its launcher have ended.
func checkGoesOnAfterTheEnd(t *testing.T, env []string) {
	t.Helper()
	s := play(t, asWaitingLauncher, handOff{Path: exetest.Path(t), Env: env})

	if err := s.launcher.Wait(); s.launcher.ProcessState.ExitCode() != programExit {
		t.Errorf("the launcher ended with %v, want the program's exit code, %d; it said %q", err, programExit, s.said(t))
	}

	if !s.goesOn(t) {
		t.Error("it ended with the program that started it")
	}
}

// A process without a console, such as an editor, can start the launcher
// without some of its standard streams. The program then does without them too.
func TestRun_TheProgramEndsWithALauncherThatLacksAStream(t *testing.T) {
	for _, tc := range []struct{ name, missing, has string }{
		{name: "standard input", missing: "0", has: "[false true true]"},
		{name: "standard output", missing: "1", has: "[true false true]"},
		{name: "standard error", missing: "2", has: "[true true false]"},
		{name: "all three", missing: "0 1 2", has: "[false false false]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "sleeper")
			s := begin(t, asStreamless, handOff{Path: exetest.Path(t), Env: partOf(t, asSleeper, sleeperVar+"="+file)}, missingVar+"="+tc.missing)
			if err := waitWhileRunning(file, nil); err != nil {
				t.Fatalf("%v; the launcher said %q", err, s.said(t))
			}
			said := fspermtest.ReadWhenPlaced(t, file)
			pid, has, _ := strings.Cut(strings.TrimSpace(string(said)), " ")
			program, err := strconv.ParseUint(pid, 10, 32)
			if err != nil {
				t.Fatal(err)
			}

			if has != tc.has {
				t.Errorf("the program has its standard input, output and error: %s, want %s", has, tc.has)
			}
			if !s.killLauncher(t, uint32(program)) {
				t.Error("the program works on after its launcher was killed")
			}
		})
	}
}

// The program of a batch file is cmd.exe, and what the file runs is only what
// cmd.exe has started. PowerShell leaves the same behind when it kills the
// cmd.exe of a batch file that is typed there.
func TestRun_OnlyCmdEndsWhenTheLauncherOfABatchFileIsKilled(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "claude.cmd")
	writeShim(t, shim, exetest.Path(t))
	s := play(t, asWaitingLauncher, handOff{Path: shim, Env: partOf(t, asWorker)})

	if !s.killLauncher(t, s.parent) {
		t.Fatal("cmd.exe runs on after its launcher was killed")
	}
	if !s.goesOn(t) {
		t.Error("the program that the batch file runs ended with cmd.exe")
	}
}

// Terminals, editors and CI can run what they start in a job object, and
// Windows can refuse another within it. The program then runs all the same,
// though it does not end with its launcher.
func TestRun_TheProgramRunsWhereNoJobObjectCanBeNested(t *testing.T) {
	s := play(t, asNestedLauncher, handOff{Path: exetest.Path(t), Env: partOf(t, asWorker)})

	if !s.goesOn(t) {
		t.Error("the program did not work to its end")
	}
	if err := s.launcher.Wait(); s.launcher.ProcessState.ExitCode() != programExit {
		t.Errorf("the launcher ended with %v, want the program's exit code, %d", err, programExit)
	}
	if said := s.said(t); said != "" {
		t.Errorf("the launcher said %q, want nothing", said)
	}
}

// When the user logs off, Windows ends the processes of a higher level first.
// If the launcher were not after the program, its end would cut short the time
// that the program has to finish.
func TestRun_TheLauncherIsShutDownAfterTheProgram(t *testing.T) {
	program, err := Run(exetest.Path(t), nil, partOf(t, asShutdownLevel))
	if err != nil {
		t.Fatal(err)
	}

	own, err := shutdownLevelOfThis()

	if err != nil || int(own) != program-1 {
		t.Errorf("the launcher's shutdown level is %#x (%v), want one below the program's, %#x", own, err, program)
	}
}

// Windows takes an environment for sorted.
func TestRun_TheEnvironmentIsSorted(t *testing.T) {
	code, err := Run(exetest.Path(t), nil, partOf(t, asSorted, "b_example=1", "Z_EXAMPLE=1", "A_EXAMPLE=1", "a_example_2=1"))

	if err != nil || code != programExit {
		t.Errorf("Run gave exit code %d and %v, want %d, for a sorted environment", code, err, programExit)
	}
}

// Windows reads an environment up to an empty string, and past the end of one
// that has none.
func TestEnvironmentBlock_EndsWithAnEmptyString(t *testing.T) {
	block, err := environmentBlock(&exec.Cmd{Env: []string{"EXAMPLE=1"}})
	if err != nil {
		t.Fatal(err)
	}
	if end := block[max(0, len(block)-2):]; !slices.Equal(end, []uint16{0, 0}) {
		t.Errorf("the environment ends with %v, want two NULs", end)
	}
}

// Of a variable that is there twice the last value counts, and a program that is
// given no SYSTEMROOT gets this process's, since many cannot start without it.
// Half a character stays what it is.
func TestEnvironmentBlock_Variables(t *testing.T) {
	root := "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")
	for _, tc := range []struct {
		name      string
		env, want []string
	}{
		{name: "one that is there twice, and no SYSTEMROOT", env: []string{"A=1", "A=2"}, want: []string{"A=2", root}},
		{name: "half a character", env: []string{"A=" + loneSurrogate, root}, want: []string{"A=" + loneSurrogate, root}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block, err := environmentBlock(&exec.Cmd{Env: tc.env})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for len(block) > 0 && block[0] != 0 {
				variable := windows.UTF16ToString(block)
				got = append(got, variable)
				block = block[slices.Index(block, 0)+1:]
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("the environment is %q, want %q", got, tc.want)
			}
		})
	}
}

// Without the variable the program could run on another account.
func TestRun_RefusesAVariableThatHoldsANUL(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")

	code, err := Run(fakeclaude.Install(t, t.TempDir()), nil, claudeEnv(report, "CLAUDE_CONFIG_DIR=D:\\work\x00\\.claude"))

	if err == nil {
		t.Errorf("Run gave exit code %d, want an error", code)
	}
	if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("claude ran: %v", err)
	}
}

// A shell can hand the launcher more than its standard streams. The program
// gets only those. Otherwise the reader of a pipe, for one, could wait for the
// end of a program that knows nothing of it.
func TestRun_TheProgramInheritsNothingButTheStreams(t *testing.T) {
	for name, missing := range map[string]string{"all of them": "", "none, when the launcher has none": "0 1 2"} {
		t.Run(name, func(t *testing.T) {
			output, extra := pipe(t)
			handle := windows.Handle(extra.Fd())
			if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
				t.Fatal(err)
			}
			program := handOff{Path: exetest.Path(t), Env: partOf(t, asWriter, fmt.Sprintf("%s=%d", handleVar, handle))}
			cmd := launcherAs(t, asStreamless, program, missingVar+"="+missing)
			cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(handle)}}

			out, err := cmd.CombinedOutput()

			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != programExit {
				t.Fatalf("the launcher ended with %v, want the program's exit code, %d; it said %q", err, programExit, out)
			}
			if err := extra.Close(); err != nil {
				t.Fatal(err)
			}
			if written, err := io.ReadAll(output); err != nil || len(written) > 0 {
				t.Errorf("the program wrote %q (%v) to a handle that only its launcher was given", written, err)
			}
		})
	}
}
