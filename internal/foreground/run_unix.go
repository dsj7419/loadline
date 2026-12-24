//go:build unix

package foreground

import "syscall"

// execve replaces this process with the program at path. It returns only when
// it fails.
var execve = syscall.Exec

// nameToStart returns the name the program at path is started by.
func nameToStart(path string) string { return path }

// run replaces this process with program, whose own name is the first of its
// arguments, as a shell gives it.
func run(program string, args, env []string) (int, error) {
	return 0, execve(program, append([]string{program}, args...), env)
}
