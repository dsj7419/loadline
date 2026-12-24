package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"syscall"
)

// readProcFile reads a file in /proc. Tests replace it: no process at hand
// is in each state when it is read.
var readProcFile = os.ReadFile

// zombie reports whether the process pid has exited but not been reaped, by
// its state in /proc. The error is ESRCH for a process that is gone.
func zombie(pid int) (bool, error) {
	if !procIsOwn() {
		return false, fmt.Errorf("read the state of process %d: /proc is not this process's own", pid)
	}
	stat, err := readProcFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, fs.ErrNotExist) {
		err = syscall.ESRCH
	}
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	state, err := parseStatState(stat)
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	return state == 'Z', nil
}

// procIsOwn reports whether /proc shows processes under the IDs this one
// knows them by: whether it shows this one under its own. It does not where
// it is not mounted, and in a sandbox with process IDs of its own but the
// host's /proc, where an ID names another process or none.
func procIsOwn() bool {
	stat, err := readProcFile("/proc/self/stat")
	if err != nil {
		return false
	}
	id, _, _ := bytes.Cut(stat, []byte(" "))
	return string(id) == strconv.Itoa(os.Getpid())
}

// parseStatState returns the state in stat, the contents of a process's stat
// file: its ID, its command's name in parentheses, its state and more. The
// name may itself hold parentheses and spaces, so the state is what follows
// the last closing one.
func parseStatState(stat []byte) (byte, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, errors.New("its stat file holds no command name")
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, errors.New("its stat file holds no state after the command name")
	}
	return fields[0][0], nil
}
