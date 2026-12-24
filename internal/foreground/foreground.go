// Package foreground hands the terminal it runs in over to a program.
package foreground

import (
	"errors"
	"runtime"
)

var errNotSupported = errors.New("running a program in the foreground is not supported yet")

// Run runs the program at path with args and env, and returns its exit code.
func Run(path string, args, env []string) (int, error) {
	if err := checkBatch(runtime.GOOS, path, args); err != nil {
		return 0, err
	}
	return run(path, args, env)
}
