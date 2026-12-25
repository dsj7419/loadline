//go:build unix

package foreground

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// execve replaces this process with the program at path. It returns only when
// it fails.
var execve = syscall.Exec

// nameToStart returns the name the program at path is started by.
func nameToStart(path string) string { return path }

func exit(code int) { os.Exit(code) }

// errNoInterpreter is why a program that is there cannot start when the system
// says that there is no such file.
var errNoInterpreter = errors.New("it is there, but the interpreter or loader it needs is missing")

// run replaces this process with program, whose own name is the first of its
// arguments, as a shell gives it.
func run(program string, args, env []string) (int, error) {
	err := execve(program, append([]string{program}, args...), env)
	if errors.Is(err, fs.ErrNotExist) {
		// The system says the same of the file that a script's #! line or a
		// binary names to run it with.
		if _, statErr := os.Stat(program); statErr == nil {
			return 0, errNoInterpreter
		}
	}
	return 0, err
}
