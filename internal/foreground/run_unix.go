//go:build unix

package foreground

import "syscall"

var execve = syscall.Exec

func run(string, []string, []string) (int, error) { return 0, errNotSupported }
