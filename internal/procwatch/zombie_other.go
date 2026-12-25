//go:build !windows && !linux && !darwin

package procwatch

// zombie always answers that the process is not a zombie. Each of the
// other Unix systems tells a process's state in a way of its own, and
// Loadline is released for none of them. There a server that has exited but
// was never reaped reads as running, since it still answers signal 0.
func zombie(int) (bool, error) { return false, nil }
