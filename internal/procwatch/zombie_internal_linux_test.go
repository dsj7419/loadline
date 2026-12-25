package procwatch

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
)

func TestParseStatState(t *testing.T) {
	tests := []struct {
		name    string
		stat    string
		want    byte
		wantErr bool
	}{
		{name: "a zombie whose name holds a parenthesis and a space", stat: "123 (a) b) Z 1 123 123 0\n", want: 'Z'},
		{name: "a sleeping process", stat: "9 (x) S 1 9 9 0\n", want: 'S'},
		{name: "a name that reads like a zombie's state", stat: "7 (x) Z (y) S 1 7 7 0\n", want: 'S'},
		{name: "nothing", stat: "", wantErr: true},
		{name: "no name", stat: "9 S 1 9 9 0\n", wantErr: true},
		{name: "nothing after the name", stat: "9 (x)\n", wantErr: true},
		{name: "a state of more than one letter", stat: "9 (x) ZS 1 9 9 0\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStatState([]byte(tt.stat))
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("parseStatState(%q) = %q, %v; want %q, an error: %v", tt.stat, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// procFile is what reading a file in /proc gives.
type procFile struct {
	contents string
	err      error
}

// procHolds makes /proc hold process's state for the process that watch
// watches, and self for the process that reads it, for the rest of the test.
func procHolds(t *testing.T, watch *Process, process, self procFile) {
	t.Helper()
	files := map[string]procFile{
		fmt.Sprintf("/proc/%d/stat", watch.pid): process,
		"/proc/self/stat":                       self,
	}
	readProcFile := func(path string) ([]byte, error) {
		file, known := files[path]
		if !known {
			t.Errorf("read %s, want only the process's state and this one's own", path)
		}
		if file.err != nil {
			return nil, &os.PathError{Op: "read", Path: path, Err: file.err}
		}
		return []byte(file.contents), nil
	}
	watch.zombie = func(pid int) (bool, error) { return zombieIn(readProcFile, pid) }
}

// processStat is the stat file of a process whose main thread has state, and
// that has threads threads left.
func processStat(state string, threads int) procFile {
	return procFile{contents: fmt.Sprintf("1 (loadline) %s 0 1 1 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 %d 0 100 0 0\n", state, threads)}
}

// ownEntry is what /proc/self/stat holds for the process pid, which runs.
func ownEntry(pid int) procFile {
	return procFile{contents: fmt.Sprintf("%d (loadline) R 1 1 1 0\n", pid)}
}

// The process watched is the test's own, which signal 0 always finds, so
// that what /proc holds decides. Only a zombie's state with no other thread
// left, in a /proc that is this process's own, says that it has exited.
// Anything else leaves signal 0's answer, which says at the next look if the
// process has gone meanwhile.
func TestExitWatch_AsksProcOfAProcessSignal0Finds(t *testing.T) {
	own, another := ownEntry(os.Getpid()), ownEntry(os.Getpid()+1)
	absent := procFile{err: syscall.ENOENT}
	unreaped := processStat("Z", 1)
	tests := []struct {
		name          string
		process, self procFile
		want          bool
	}{
		{name: "a zombie", process: unreaped, self: own, want: true},
		{name: "a sleeping process", process: processStat("S", 9), self: own},
		{name: "a sleeping process with one thread", process: processStat("S", 1), self: own},
		{name: "a process whose main thread alone has ended", process: processStat("Z", 2), self: own},
		{name: "a zombie whose threads are not given", process: procFile{contents: "1 (loadline) Z 0 1 1 0\n"}, self: own},
		{name: "an entry that /proc hides", process: absent, self: own},
		{name: "gone while its state was read", process: procFile{err: syscall.ESRCH}, self: own},
		{name: "a state that may not be read", process: procFile{err: syscall.EACCES}, self: own},
		{name: "a state that does not parse", process: procFile{contents: "1 loadline\n"}, self: own},
		{name: "no entry in another PID namespace's /proc", process: absent, self: another},
		{name: "a zombie in another PID namespace's /proc", process: unreaped, self: another},
		{name: "no /proc mounted", process: absent, self: absent},
		{name: "a zombie in a /proc without this process", process: unreaped, self: absent},
		{name: "a zombie in a /proc where this process cannot be read", process: unreaped, self: procFile{err: syscall.ESRCH}},
		{name: "a zombie in a /proc where this process's entry is empty", process: unreaped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			watch, err := Watch(os.Getpid())
			if err != nil {
				t.Fatalf("Watch = %v", err)
			}
			defer watch.Close()
			procHolds(t, watch, tt.process, tt.self)

			if exited, err := watch.Exited(); exited != tt.want || err != nil {
				t.Errorf("exited = %v, %v; want %v", exited, err, tt.want)
			}
		})
	}
}

// A /proc mounted with hidepid shows no process that this one may not
// inspect, which can be one of the same user's, as one of another group is.
// So a missing entry says nothing, and signal 0 tells when the process goes.
func TestExitWatch_AProcessThatProcHidesRunsUntilItIsReaped(t *testing.T) {
	child := newChild(t)
	// Held open by child until the test waits for it.
	if _, err := child.StdinPipe(); err != nil {
		t.Fatalf("make the child's stdin: %v", err)
	}
	watch := startUnreaped(t, child)
	procHolds(t, watch, procFile{err: syscall.ENOENT}, ownEntry(os.Getpid()))

	if exited, err := watch.Exited(); exited || err != nil {
		t.Errorf("exited = %v, %v while the child runs; want false", exited, err)
	}

	_ = child.Process.Kill()
	_ = child.Wait()
	if exited, err := watch.Exited(); !exited || err != nil {
		t.Errorf("exited = %v, %v once the child was reaped; want true", exited, err)
	}
}

// A process that may not be signaled is another user's, and counts as
// running: /proc is not asked.
func TestExitWatch_AProcessThatMayNotBeSignaledRuns(t *testing.T) {
	pid := processThatMayNotBeSignaled(t)
	watch, err := Watch(pid)
	if err != nil {
		t.Fatalf("Watch = %v", err)
	}
	defer watch.Close()
	procHolds(t, watch, processStat("Z", 1), ownEntry(os.Getpid()))

	if exited, err := watch.Exited(); exited || err != nil {
		t.Errorf("exited = %v, %v; want false", exited, err)
	}
}

// processThatMayNotBeSignaled returns the ID of process 1, which is another
// user's on most systems. Where it may be signaled all the same, as by root,
// or in a container that runs it as the user of the tests, the test is
// skipped, except in CI (which sets CI=true), whose runners may not signal
// it: a skip there would pass unseen.
func processThatMayNotBeSignaled(t *testing.T) int {
	t.Helper()
	const initPID = 1

	err := syscall.Kill(initPID, 0)
	switch {
	case errors.Is(err, syscall.EPERM):
	case os.Getenv("CI") == "true":
		t.Fatalf("signal 0 to process %d in CI = %v, want %v", initPID, err, syscall.EPERM)
	default:
		t.Skipf("process %d may be signaled here, as by root or by the user it runs as (signal 0 to it = %v)", initPID, err)
	}
	return initPID
}
