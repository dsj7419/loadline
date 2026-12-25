package procwatch

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// szomb is SZOMB in <sys/proc.h>, the state of a process that has exited but
// not been reaped.
const szomb = 5

// zombie reports whether the process pid has exited but not been reaped, by
// its state in the kernel's process table, which it gets once its last thread
// has ended and its files are closed. A process that is gone has no entry
// there, which is an error like any other.
func zombie(pid int) (bool, error) {
	process, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	return process.Proc.P_stat == szomb, nil
}
