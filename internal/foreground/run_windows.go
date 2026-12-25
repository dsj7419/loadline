package foreground

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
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
	ignored := make(chan os.Signal, 1)
	signal.Notify(ignored, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(ignored)

	err = cmd.Run()
	switch _, exited := errors.AsType[*exec.ExitError](err); {
	case err == nil || exited:
		return cmd.ProcessState.ExitCode(), nil
	case errors.Is(err, exec.ErrNotFound):
		// What os/exec says of a missing file with no extension, which it
		// takes for a command to look up.
		return 0, fs.ErrNotExist
	default:
		return 0, err
	}
}

// command returns the command that runs program with args. It has no context,
// whose end would kill the program.
func command(program string, args []string) (*exec.Cmd, error) {
	if batchfile.Is(program) {
		return batchCommand(program, args)
	}
	return exec.Command(program, args...), nil //nolint:gosec,noctx // G204: running the program it is given is what Run is for; see above for the context
}

// longestLine is how many UTF-16 units cmd.exe takes in a command line. Of a
// longer one it runs nothing, and its exit code, 1, could be the program's.
const longestLine = 8191

// batchCommand returns the command that runs the batch file at path with args.
//
// It starts cmd.exe itself. Left to start the batch file, Windows would run
// whatever program COMSPEC names, which need not read the line as cmd.exe
// does, and with no /d and /s (batchLine).
func batchCommand(path string, args []string) (*exec.Cmd, error) {
	if err := checkFile(path); err != nil {
		return nil, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if !cmdWorksIn(dir) {
		return nil, &WorkDirError{Dir: dir}
	}
	line := batchLine(path, args)
	units, err := windows.UTF16FromString(line)
	if err != nil {
		return nil, err
	}
	// The last unit is the NUL that ends the string.
	if len(units)-1 > longestLine {
		return nil, syscall.E2BIG
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe")) //nolint:gosec,noctx // G204: the system's own cmd.exe; command says why it has no context
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd, nil
}

// checkFile returns why there is no file at path to read, if there is none.
// cmd.exe would run claude.cmd.bat for a claude.cmd that is missing, and gives
// an exit code of its own for one it cannot open.
func checkFile(path string) error {
	file, err := os.Open(path) //nolint:gosec // G304: the program Run is given
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fs.ErrPermission
	}
	return nil
}

// cmdWorksIn reports whether cmd.exe can have dir, as Windows names the working
// folder, for its own. It takes every name that begins with two backslashes
// for one on a network share, \\?\C:\work as well as \\server\share, and goes to
// the Windows folder instead.
func cmdWorksIn(dir string) bool {
	return !strings.HasPrefix(dir, `\\`)
}

// batchLine returns the command line that has cmd.exe run the batch file at
// path with args.
//
// Quotes keep cmd.exe from ending the path or an argument at a blank, a comma
// or any other character that checkBatch lets through. With /s it takes off
// the first and the last quote on the line, which are there for that, and no
// others; without it, that depends on what is between them. With /d it does
// not first run the commands that the registry's AutoRun value may hold.
func batchLine(path string, args []string) string {
	var line strings.Builder
	line.WriteString(`cmd.exe /d /s /c "` + quote(path))
	for _, arg := range args {
		line.WriteString(" " + quote(arg))
	}
	line.WriteString(`"`)
	return line.String()
}

// quote puts text, which holds no quote, in quotes as a Windows program reads
// them. A backslash right before the closing quote would make it a part of the
// text, so each one there is doubled.
func quote(text string) string {
	atEnd := len(text) - len(strings.TrimRight(text, `\`))
	return `"` + text + strings.Repeat(`\`, atEnd) + `"`
}
