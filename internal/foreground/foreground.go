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
// arguments and env as its whole environment, and returns its exit code.
//
// On Unix the program takes this process over, so Run returns only when it
// could not start. Windows cannot do that. There Run waits for the program,
// and this process ignores Ctrl+C, Ctrl+Break and the closing of the console,
// which Windows sends to both. It still does when Run has returned, or one that
// comes just then could replace the program's exit code. The exit code has the
// 32 bits of a Windows one, and Exit is the way to end with it.
//
// If this process is killed on Windows, that ends the program too, though not
// what the program has started. There are exceptions:
//   - Of a batch file only cmd.exe ends. The program that it runs goes on.
//   - A program from the Microsoft Store goes on, and so does any program where
//     Windows refuses the job object that this takes.
//   - If the program is in a job object of its own, what it has started can end
//     with it.
//
// A batch file, such as the claude.cmd that npm installs, runs through
// cmd.exe, which reads the command line again. The batch file gets its
// arguments as they are, or Run refuses it with a BatchError and runs nothing.
// What it hands on is its own doing: one that switches delayed expansion on, as
// npm's does not, loses an exclamation mark and what is between two, as it does
// when the command is typed.
//
// Run also runs no batch file from a working folder that cmd.exe cannot work
// in, such as one on a network share that no drive letter is mapped to; the
// error then wraps a WorkDirError. Any other program runs there.
//
// Any other error says why the program could not start. It wraps
// fs.ErrNotExist when there is no such program, and fs.ErrPermission when it
// may not be run. It wraps neither when, on Unix, the program is there but the
// interpreter that its #! line names, or the loader of a binary, is missing;
// the error then says that. It wraps syscall.E2BIG when the arguments are more
// than the system takes, or than cmd.exe does: then it wraps a BatchLineError
// too.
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
