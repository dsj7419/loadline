package cli

import (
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

// procHolds makes /proc hold process's state for the process pid, and self
// for the process that reads it, for the rest of the test.
func procHolds(t *testing.T, pid int, process, self procFile) {
	t.Helper()
	files := map[string]procFile{
		fmt.Sprintf("/proc/%d/stat", pid): process,
		"/proc/self/stat":                 self,
	}
	previous := readProcFile
	readProcFile = func(path string) ([]byte, error) {
		file, known := files[path]
		if !known {
			t.Errorf("read %s, want only the process's state and this one's own", path)
		}
		if file.err != nil {
			return nil, &os.PathError{Op: "read", Path: path, Err: file.err}
		}
		return []byte(file.contents), nil
	}
	t.Cleanup(func() { readProcFile = previous })
}

// ownEntry is what /proc/self/stat holds for the process pid, which runs.
func ownEntry(pid int) procFile {
	return procFile{contents: fmt.Sprintf("%d (loadline) R 1 1 1 0\n", pid)}
}

// The process watched is the test's own, which signal 0 always finds, so
// that what /proc holds decides. Only a zombie's state, in a /proc that is
// this process's own, says that it has exited. Anything else leaves signal
// 0's answer, which says at the next look if the process has gone meanwhile.
func TestExitWatch_AsksProcOfAProcessSignal0Finds(t *testing.T) {
	own, another := ownEntry(os.Getpid()), ownEntry(os.Getpid()+1)
	absent := procFile{err: syscall.ENOENT}
	unreaped := procFile{contents: "1 (loadline) Z 0 1 1 0\n"}
	tests := []struct {
		name          string
		process, self procFile
		want          bool
	}{
		{name: "a zombie", process: unreaped, self: own, want: true},
		{name: "a sleeping process", process: procFile{contents: "1 (loadline) S 0 1 1 0\n"}, self: own},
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
			procHolds(t, os.Getpid(), tt.process, tt.self)
			watch, err := watchExit(os.Getpid())
			if err != nil {
				t.Fatalf("watchExit = %v", err)
			}
			defer watch.close()

			if exited, err := watch.exited(); exited != tt.want || err != nil {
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
	procHolds(t, child.Process.Pid, procFile{err: syscall.ENOENT}, ownEntry(os.Getpid()))

	if exited, err := watch.exited(); exited || err != nil {
		t.Errorf("exited = %v, %v while the child runs; want false", exited, err)
	}

	_ = child.Process.Kill()
	_ = child.Wait()
	if exited, err := watch.exited(); !exited || err != nil {
		t.Errorf("exited = %v, %v once the child was reaped; want true", exited, err)
	}
}

// A process that may not be signaled is another user's, and counts as
// running: /proc is not asked.
func TestExitWatch_AProcessThatMayNotBeSignaledRuns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may signal every process")
	}
	const initPID = 1
	procHolds(t, initPID, procFile{contents: "1 (init) Z 0 1 1 0\n"}, ownEntry(os.Getpid()))
	watch, err := watchExit(initPID)
	if err != nil {
		t.Fatalf("watchExit = %v", err)
	}
	defer watch.close()

	if exited, err := watch.exited(); exited || err != nil {
		t.Errorf("exited = %v, %v; want false", exited, err)
	}
}
