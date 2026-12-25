// Package procwatch tells whether a process has exited, one that this program
// need not have started. It only looks: it signals no process and ends none.
// Nor does it say what the process is: whoever has only its ID may be looking
// at another program that has the ID by now.
package procwatch

import "errors"

// ErrCannotWatch is why a process cannot be watched to see it exit.
var ErrCannotWatch = errors.New("the process cannot be watched")

// WatchFunc starts to watch the process pid, as Watch does. The nil WatchFunc
// is Watch.
type WatchFunc func(pid int) (*Process, error)

// Start starts to watch the process pid.
func (w WatchFunc) Start(pid int) (*Process, error) {
	if w == nil {
		return Watch(pid)
	}
	return w(pid)
}

// Runs reports whether the process pid runs. One that the system will not let
// be watched does.
func (w WatchFunc) Runs(pid int) bool {
	process, err := w.Start(pid)
	if err != nil {
		return errors.Is(err, ErrCannotWatch)
	}
	defer process.Close()
	exited, err := process.Exited()
	return err == nil && !exited
}
