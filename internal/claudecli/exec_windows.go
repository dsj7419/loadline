package claudecli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// createNoWindow is the CREATE_NO_WINDOW process creation flag.
const createNoWindow = 0x08000000

// skipWorkDirVar is the variable that, set to anything, keeps cmd.exe from
// looking for a program in the working folder before it looks on PATH.
const skipWorkDirVar = "NoDefaultCurrentDirectoryInExePath"

// newCommand returns the command that runs the claude at path with args and env,
// and that the end of ctx kills. It has no console window, which would flash
// each time Loadline polls.
//
// A batch file, such as npm's claude.cmd, runs in cmd.exe, by the line that
// package batchfile writes, and in the environment that batchEnv makes of env.
func newCommand(ctx context.Context, path string, args, env []string) (*exec.Cmd, error) {
	attr := &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if file := batchfile.FileRun(path); batchfile.Is(file) {
		cmd, err := batchfile.Command(ctx, file, args)
		if err != nil {
			return nil, err
		}
		attr.CmdLine = cmd.SysProcAttr.CmdLine
		cmd.SysProcAttr, cmd.Env = attr, batchEnv(env)
		return cmd, nil
	}
	// Callers pass fixed arguments and the path comes from Loadline's own
	// configuration, so nothing here is attacker-controlled.
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: see above
	cmd.SysProcAttr, cmd.Env = attr, env
	return cmd, nil
}

// batchEnv returns env for a batch file, whose own calls of programs by name,
// such as npm's of node, cmd.exe looks up. It keeps cmd.exe out of the working
// folder as Locate keeps out of it: with skipWorkDirVar, and with none but the
// absolute entries in PATH.
//
// Once that variable is set, cmd.exe finds nothing at all on a PATH that begins
// with an empty entry, and reads one that begins with a blank without it. Both
// go with the entries that are not absolute.
func batchEnv(env []string) []string {
	narrowed := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if name, value, _ := strings.Cut(entry, "="); strings.EqualFold(name, "PATH") {
			entry = name + "=" + absoluteEntries(value)
		}
		narrowed = append(narrowed, entry)
	}
	return append(narrowed, skipWorkDirVar+"=1")
}

// absoluteEntries returns path, a value of PATH, without the entries that are
// not absolute. It leaves the others as they are written, in quotes or not. A
// semicolon in quotes does not end an entry, as filepath.SplitList has it too.
func absoluteEntries(path string) string {
	var absolute []string
	keep := func(entry string) {
		if filepath.IsAbs(strings.ReplaceAll(entry, `"`, "")) {
			absolute = append(absolute, entry)
		}
	}
	start, inQuotes := 0, false
	for i, char := range path {
		switch {
		case char == '"':
			inQuotes = !inQuotes
		case char == os.PathListSeparator && !inQuotes:
			keep(path[start:i])
			start = i + 1
		}
	}
	keep(path[start:])
	return strings.Join(absolute, string(os.PathListSeparator))
}

// processTree is a job object that holds a child and everything it starts.
// Killing the child alone leaves the descendants running, and with an npm
// shim the real program is one.
//
// The job does not set JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE. Closing the job
// when the call is over would then also kill what claude started on purpose
// and left running, such as the daemon that supervises background sessions.
// Only Cancel, which Run calls when it gives up on the child, ends the job's
// processes.
//
// If the job cannot be created, or the child cannot join it, processTree
// degrades to killing the child alone.
type processTree struct {
	job windows.Handle
}

// newProcessTree makes cmd's cancellation kill every process in its job.
func newProcessTree(cmd *exec.Cmd) *processTree {
	tree := &processTree{}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return tree
	}
	tree.job = job

	cmd.Cancel = func() error {
		// The job holds the child once adopted, but kill it directly too, for
		// the moment before it has joined and for a child that could not.
		_ = windows.TerminateJobObject(job, 1)
		return cmd.Process.Kill()
	}
	return tree
}

// adopt moves the started process into the job. It is best effort: a process
// that has exited cannot join, and then there is nothing left to stop.
//
// The child runs for a moment before it joins, and a descendant it starts in
// that moment is outside the job and survives a kill. The window is small for
// a program that is still loading. Closing it would take starting the child
// suspended, which os/exec cannot do.
//
// Process IDs are not reused while cmd has not been waited for, so the ID
// still names the child.
func (t *processTree) adopt(process *os.Process) {
	if t.job == 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(process.Pid)) //nolint:gosec // G115: a process ID is far below 2^32
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	_ = windows.AssignProcessToJobObject(t.job, handle)
}

// close releases the job handle. The processes in the job keep running.
func (t *processTree) close() {
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
	}
}
