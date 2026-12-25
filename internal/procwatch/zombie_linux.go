package procwatch

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
)

// zombie reports whether the process pid has exited but not been reaped, by
// its state in /proc and its count of threads. The state is its main
// thread's, which may end before the others: until the last of them has
// ended, the process may still be freeing its memory and closing its files,
// and its parent cannot reap it.
//
// A missing entry is an error like any other, and does not say that the
// process is gone: a /proc mounted with hidepid hides one that runs, even one
// of the same user's in another group, which signal 0 still finds.
func zombie(pid int) (bool, error) { return zombieIn(os.ReadFile, pid) }

// zombieIn is zombie, which reads a file in /proc with readProcFile. Tests
// give it one of theirs: no process at hand is in each state when it is read.
func zombieIn(readProcFile func(path string) ([]byte, error), pid int) (bool, error) {
	if !procIsOwn(readProcFile) {
		return false, fmt.Errorf("read the state of process %d: /proc is not this process's own", pid)
	}
	stat, err := readProcFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	state, err := parseStatState(stat)
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	if state != 'Z' {
		return false, nil
	}
	threads, err := parseStatThreads(stat)
	if err != nil {
		return false, fmt.Errorf("read the threads of process %d: %w", pid, err)
	}
	// The main thread counts until the process is reaped.
	return threads == 1, nil
}

// procIsOwn reports whether /proc shows processes under the IDs this one
// knows them by: whether it shows this one under its own. It does not where
// it is not mounted, and in a sandbox with process IDs of its own but the
// host's /proc, where an ID names another process or none.
func procIsOwn(readProcFile func(path string) ([]byte, error)) bool {
	stat, err := readProcFile("/proc/self/stat")
	if err != nil {
		return false
	}
	id, _, _ := bytes.Cut(stat, []byte(" "))
	return string(id) == strconv.Itoa(os.Getpid())
}

// parseStatState returns the state in stat, the contents of a process's stat
// file.
func parseStatState(stat []byte) (byte, error) {
	fields := statFields(stat)
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, errors.New("its stat file holds no state after a command name")
	}
	return fields[0][0], nil
}

// parseStatThreads returns how many threads the process has left, from stat,
// the contents of its stat file.
func parseStatThreads(stat []byte) (int, error) {
	// num_threads is the file's field 20, and the state its field 3.
	const threadsAfterState = 20 - 3
	fields := statFields(stat)
	if len(fields) <= threadsAfterState {
		return 0, errors.New("its stat file holds no count of threads")
	}
	return strconv.Atoi(string(fields[threadsAfterState]))
}

// statFields returns the fields of stat, the contents of a process's stat
// file, from its state on: the file holds its ID, its command's name in
// parentheses, its state and more. The name may itself hold parentheses and
// spaces, so the state is what follows the last closing one. Without a name
// there are none.
func statFields(stat []byte) [][]byte {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return nil
	}
	return bytes.Fields(stat[end+1:])
}
