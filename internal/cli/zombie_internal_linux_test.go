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

// The process watched is the test's own, which signal 0 always finds, so
// that what /proc holds decides.
func TestExitWatch_AsksProcOfAProcessSignal0Finds(t *testing.T) {
	readable := procFile{contents: "1 (loadline) R 0 1 1 0\n"}
	tests := []struct {
		name          string
		process, self procFile
		want          bool
	}{
		{name: "a zombie", process: procFile{contents: "1 (loadline) Z 0 1 1 0\n"}, self: readable, want: true},
		{name: "a sleeping process", process: procFile{contents: "1 (loadline) S 0 1 1 0\n"}, self: readable},
		{name: "reaped before its state was opened", process: procFile{err: syscall.ENOENT}, self: readable, want: true},
		{name: "reaped before its state was read", process: procFile{err: syscall.ESRCH}, self: readable, want: true},
		{name: "no /proc mounted", process: procFile{err: syscall.ENOENT}, self: procFile{err: syscall.ENOENT}},
		{name: "a state that may not be read", process: procFile{err: syscall.EACCES}, self: readable},
		{name: "a state that does not parse", process: procFile{contents: "1 loadline\n"}, self: readable},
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

// A /proc mounted with hidepid shows no other user's process, so that one it
// does not show may well run.
func TestExitWatch_AProcessThatMayNotBeSignaledRuns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may signal every process")
	}
	const initPID = 1
	procHolds(t, initPID, procFile{err: syscall.ENOENT}, procFile{contents: "2 (loadline) R 1 2 2 0\n"})
	watch, err := watchExit(initPID)
	if err != nil {
		t.Fatalf("watchExit = %v", err)
	}
	defer watch.close()

	if exited, err := watch.exited(); exited || err != nil {
		t.Errorf("exited = %v, %v; want false", exited, err)
	}
}
