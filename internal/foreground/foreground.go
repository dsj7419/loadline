// Package foreground hands the terminal over to a program, as a shell does for
// a command typed in it. The program gets the terminal itself, not a copy of
// what passes through it: its console, its standard streams and its working
// folder, and Ctrl+C is the program's to act on.
package foreground

import (
	"fmt"
	"path/filepath"
	"runtime"
)

// Run runs the program at path, which must be absolute, with args as its
// arguments and env as its whole environment, and returns its exit code, which
// on Windows has 32 bits.
//
// On Unix the program takes this process over, so Run returns only when it
// could not start. On Windows Run waits for the program, and from then on this
// process ignores Ctrl+C, Ctrl+Break and the closing of the console: Exit is
// the way to end it. If it is killed, the program mostly ends too, but not what
// a batch file runs (tethered).
//
// On Windows a batch file, such as the claude.cmd that npm installs, gets its
// arguments as they are. Run refuses one with a BatchError when cmd.exe, which
// runs it, would act on its path or an argument.
//
// Any other error says why the program could not start. It wraps
//   - fs.ErrNotExist when there is no such program, but not when only the
//     interpreter or loader that it needs on Unix is missing,
//   - fs.ErrPermission when it may not be run,
//   - a WorkDirError when it is a batch file and cmd.exe cannot work in the
//     working folder,
//   - syscall.E2BIG when the arguments are more than the system takes, or, with
//     a BatchLineError too, than cmd.exe does.
func Run(path string, args, env []string) (int, error) {
	if !filepath.IsAbs(path) {
		return 0, fmt.Errorf("start %q: not an absolute path", path)
	}
	program := nameToStart(path)
	if err := checkBatch(runtime.GOOS, program, args); err != nil {
		return 0, err
	}
	code, err := run(program, args, env)
	if err != nil {
		return 0, fmt.Errorf("start %s: %w", program, err)
	}
	return code, nil
}

// Exit ends this process with code, the exit code that Run returned. On Windows
// os.Exit would not always do: if the console closes while it runs, the process
// ends with an exit code that Windows gives it.
func Exit(code int) {
	exit(code)
}
