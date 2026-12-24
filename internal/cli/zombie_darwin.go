package cli

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// szomb is SZOMB in <sys/proc.h>, the state of a process that has exited but
// not been reaped.
const szomb = 5

// zombie reports whether the process pid has exited but not been reaped, by
// its state in the kernel's process table. A process that is gone has no
// entry there, for which the error is EIO, as it is for an entry of the wrong
// size, so the error does not say which.
func zombie(pid int) (bool, error) {
	process, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false, fmt.Errorf("read the state of process %d: %w", pid, err)
	}
	return process.Proc.P_stat == szomb, nil
}
