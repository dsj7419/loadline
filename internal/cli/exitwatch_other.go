//go:build !windows

package cli

import (
	"errors"
	"syscall"
)

// exitWatch tells whether one process has exited, by signal 0, which only
// checks that the process exists, and by its state: one that has exited
// exists, as a zombie, until its parent waits for it.
type exitWatch struct {
	pid int
}

func watchExit(pid int) (*exitWatch, error) { return &exitWatch{pid: pid}, nil }

func (w *exitWatch) exited() (bool, error) {
	err := syscall.Kill(w.pid, 0)
	switch {
	case errors.Is(err, syscall.ESRCH):
		return true, nil
	case errors.Is(err, syscall.EPERM):
		// It runs, as another user's.
		return false, nil
	case err != nil:
		return false, err
	}
	unreaped, err := zombie(w.pid)
	if errors.Is(err, syscall.ESRCH) {
		// Reaped since signal 0 found it.
		return true, nil
	}
	// A state that cannot be read leaves signal 0's answer: it runs.
	return err == nil && unreaped, nil
}

func (w *exitWatch) close() {}
