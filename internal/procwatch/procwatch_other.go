//go:build !windows

package procwatch

import (
	"errors"
	"syscall"
)

// Process is a process that Watch watches, by signal 0, which only checks that
// the process exists, and by its state: one that has exited exists, as a
// zombie, until its parent waits for it.
type Process struct {
	pid int
	// zombie reports whether the process pid has exited but not been reaped.
	zombie func(pid int) (bool, error)
}

// Watch starts to watch the process pid.
func Watch(pid int) (*Process, error) { return &Process{pid: pid, zombie: zombie}, nil }

// Exited reports whether the process has exited by now.
func (p *Process) Exited() (bool, error) {
	err := syscall.Kill(p.pid, 0)
	switch {
	case errors.Is(err, syscall.ESRCH):
		return true, nil
	case errors.Is(err, syscall.EPERM):
		// It runs, as another user's.
		return false, nil
	case err != nil:
		return false, err
	}
	// Only a zombie has exited. A state that cannot be read leaves signal 0's
	// answer, that it runs; if it has just been reaped, signal 0 says so at
	// the next look.
	unreaped, err := p.zombie(p.pid)
	return err == nil && unreaped, nil
}

// Close ends the watch.
func (p *Process) Close() {}
