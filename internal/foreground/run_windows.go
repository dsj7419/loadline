package foreground

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// nameToStart returns the name the program at path is started by: for a batch
// file that of the file that runs, which is the one to check and to give to
// cmd.exe, and for any other program path itself.
func nameToStart(path string) string {
	if file := batchfile.FileRun(path); batchfile.Is(file) {
		return file
	}
	return path
}

// run starts program in this process's console and process group, with this
// process's own standard handles, and waits for it to end.
func run(program string, args, env []string) (int, error) {
	cmd, err := command(program, args)
	if err != nil {
		return 0, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Never nil, which os/exec takes for this process's own environment.
	cmd.Env = append([]string{}, env...)

	// Windows sends a Ctrl+C, a Ctrl+Break and the closing of the console to
	// every process in it, the program included, and by default they end a
	// process. Taking them, before there is a program to miss one, keeps this
	// process waiting. It must not pass them on, or the program would get each
	// twice. Nothing reads the channel: signals that do not fit are dropped.
	//
	// They stay taken for good. One that comes between the end of the program
	// and that of this process would otherwise end this process with an exit
	// code of its own in place of the program's.
	ignored := make(chan os.Signal, 1)
	signal.Notify(ignored, os.Interrupt, syscall.SIGTERM)

	// A program that cannot be tethered, such as one from the Microsoft Store,
	// runs without. If it cannot run at all, os/exec says why.
	if started, err := startTethered(cmd); err == nil {
		return started.wait()
	}
	err = cmd.Run()
	switch _, exited := errors.AsType[*exec.ExitError](err); {
	case err == nil || exited:
		return cmd.ProcessState.ExitCode(), nil
	case errors.Is(err, exec.ErrNotFound):
		// What os/exec says of a missing file with no extension, which it
		// takes for a command to look up.
		return 0, fs.ErrNotExist
	case errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE):
		// CreateProcess says this of a command line of more than 32,767
		// characters. A program's path is never as long.
		return 0, syscall.E2BIG
	default:
		return 0, err
	}
}

// exit ends this process at once. os.Exit has Windows first end the other
// threads and then let the DLLs finish, and nothing can handle a console event
// that comes meanwhile: it ends the process with an exit code of its own. The
// closing of the console does come just then when the program ends at it, since
// Windows turns to this process once the program has ended.
func exit(code int) {
	_ = windows.TerminateProcess(windows.CurrentProcess(), uint32(code)) //nolint:gosec // G115: the 32 bits of a Windows exit code
	os.Exit(code)
}

// command returns the command that runs program with args. It has no context,
// or one that never ends: the end of one would kill the program.
func command(program string, args []string) (*exec.Cmd, error) {
	if batchfile.Is(program) {
		return batchCommand(program, args)
	}
	return exec.Command(program, args...), nil //nolint:gosec,noctx // G204: running the program it is given is what Run is for; see above for the context
}

// batchCommand returns the command that runs the batch file at path with args.
// Of a file that is missing it says that, whatever the working folder is.
func batchCommand(path string, args []string) (*exec.Cmd, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if !cmdWorksIn(dir) {
		if err := batchfile.CheckFile(path); err != nil {
			return nil, err
		}
		return nil, &WorkDirError{Dir: dir}
	}
	return batchfile.Command(context.Background(), path, args)
}

// cmdWorksIn reports whether cmd.exe can have dir, as Windows names the working
// folder, for its own. It takes every name that begins with two backslashes
// for one on a network share, \\?\C:\work as well as \\server\share, and goes to
// the Windows folder instead.
func cmdWorksIn(dir string) bool {
	return !strings.HasPrefix(dir, `\\`)
}
