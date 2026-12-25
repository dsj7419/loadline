package procwatch

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// Process is a process that Watch watches, through a handle on it.
type Process struct {
	// handle is zero for a process that had exited before the watch began.
	handle windows.Handle
}

// Watch starts to watch the process pid. A handle keeps the process's
// record, and its ID, from going to another process once it exits.
func Watch(pid int) (*Process, error) { return watch(pid, windows.OpenProcess) }

// watch is Watch, which opens the process with openProcess. Tests give it one
// that fails: no process at hand refuses to be opened for watching.
func watch(pid int, openProcess func(access uint32, inherit bool, pid uint32) (windows.Handle, error)) (*Process, error) {
	handle, err := openProcess(windows.SYNCHRONIZE, false, uint32(pid)) //nolint:gosec // G115: a process ID is far below 2^32
	switch {
	case errors.Is(err, windows.ERROR_INVALID_PARAMETER):
		// Windows knows no such process: it has exited already.
		return &Process{}, nil
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		// It runs, as another account's or one more privileged.
		return nil, fmt.Errorf("open process %d: %w", pid, errors.Join(ErrCannotWatch, err))
	case err != nil:
		return nil, fmt.Errorf("open process %d: %w", pid, err)
	}
	return &Process{handle: handle}, nil
}

// Exited reports whether the process has exited by now.
func (p *Process) Exited() (bool, error) {
	if p.handle == 0 {
		return true, nil
	}
	event, err := windows.WaitForSingleObject(p.handle, 0)
	if err != nil {
		return false, err
	}
	return event == windows.WAIT_OBJECT_0, nil
}

// Close ends the watch.
func (p *Process) Close() {
	if p.handle != 0 {
		_ = windows.CloseHandle(p.handle)
	}
}
