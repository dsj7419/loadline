package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// readProcFile reads a file in /proc. Tests replace it: no process at hand
// is in each state when it is read.
var readProcFile = os.ReadFile

// zombie reports whether the process pid has exited but not been reaped, by
// its state in /proc. The error is ESRCH for a process that is gone.
func zombie(pid int) (bool, error) {
	stat, err := readProcFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, fs.ErrNotExist) && procMounted() {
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

// procMounted reports whether /proc shows processes, by this one's own
// entry. Where it is not mounted, no process has an entry, running or not.
func procMounted() bool {
	_, err := readProcFile("/proc/self/stat")
	return err == nil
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
