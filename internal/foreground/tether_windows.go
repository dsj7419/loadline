package foreground

import (
	"cmp"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// jobListAttribute is PROC_THREAD_ATTRIBUTE_JOB_LIST, which package windows
// does not have.
const jobListAttribute = 0x0002000d

// shutdownLevel is one below the level that Windows starts every process at.
// When the user logs off, it ends those of a higher level first.
const shutdownLevel = 0x280 - 1

// tethered is a running program that Windows ends when this process ends, even
// if that is killed and can do nothing more itself. A shell that kills it means
// the program: PowerShell does so at a Ctrl+C, when the program's input or
// output goes elsewhere.
//
// The tether is a job object that ends its processes once its last handle is
// closed. Only this process has one.
//
// The job holds the program alone. What the program starts is not in it, and
// goes on when the program ends or this process is killed: claude can leave a
// process running on purpose. The exception is a program that has put itself in
// a job of its own. What it starts stays in that one, and so in this one too,
// unless its own lets it go. It goes on when the program ends, since the limits
// then come off this job, but ends when this process is killed.
//
// For a batch file the program is cmd.exe, and what the file runs goes on too,
// as it does when PowerShell kills the cmd.exe of a batch file that is typed
// there. npm's claude differs in that: beside claude.cmd it puts a claude.ps1,
// which PowerShell runs instead, and then claude itself is what PowerShell
// kills.
type tethered struct {
	process, job windows.Handle
}

// startTethered starts cmd, which has this process's own standard streams and
// working folder, as its Start would, and tethers it. After an error nothing
// runs, and cmd can still be started without a tether.
func startTethered(cmd *exec.Cmd) (*tethered, error) {
	// There is no such program, though Windows may know one by that name.
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	// When the console closes, Windows tells the program first, as the newer
	// process in it, and this one only once that has ended. When the user logs
	// off, the order is that of the levels. This process must not end first, or
	// it would cut short the time that the program has to finish.
	if err := windows.SetProcessShutdownParameters(shutdownLevel, 0); err != nil {
		return nil, err
	}
	job, err := newTether()
	if err != nil {
		return nil, err
	}
	process, err := createProcess(job, cmd)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &tethered{process: process, job: job}, nil
}

// wait waits for the program to end and returns its exit code.
func (p *tethered) wait() (int, error) {
	defer func() {
		_ = windows.CloseHandle(p.process)
		_ = windows.CloseHandle(p.job)
	}()
	if _, err := windows.WaitForSingleObject(p.process, windows.INFINITE); err != nil {
		return 0, err
	}
	// What the program has left running can be in the job too, and closing the
	// job must not end it. Should the limits stay on, there is no other way to
	// spare it: the job is closed at the latest when this process ends.
	_ = limit(p.job, 0)
	var code uint32
	if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
		return 0, err
	}
	return int(code), nil
}

// newTether returns a job object that ends the processes in it once its last
// handle is closed, and that what those start is not in. No child inherits the
// handle, which would keep the job open.
func newTether() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	if err := limit(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// limit gives job the limits that flags name, in place of those it has.
func limit(job windows.Handle, flags uint32) error {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: flags}}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))) //nolint:gosec // G103: the call's documented buffer
	return err
}

// createProcess starts cmd in job and returns its process.
//
// Windows creates the process in the job, so there is no moment at which this
// process can be killed and leave the program behind. os/exec cannot ask for
// that. It could only start the program suspended, to be put in the job and
// resumed, and a kill before that would leave a process that never runs and
// never ends, and that holds the shell's pipes open.
func createProcess(job windows.Handle, cmd *exec.Cmd) (windows.Handle, error) {
	program, err := windows.UTF16PtrFromString(batchfile.WithExtension(cmd.Path))
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(commandLine(cmd))
	if err != nil {
		return 0, err
	}
	environment, err := environmentBlock(cmd)
	if err != nil {
		return 0, err
	}
	var streams standardStreams
	defer streams.close()
	if err := streams.duplicate(); err != nil {
		return 0, err
	}
	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attributes.Delete()
	// The program inherits these handles and no others. Windows takes a list
	// that holds a NULL for an empty one.
	inherited := slices.DeleteFunc(slices.Clone(streams[:]), func(stream windows.Handle) bool { return stream == 0 })
	if len(inherited) > 0 {
		if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
			unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil { //nolint:gosec // G103: the attribute's documented value
			return 0, err
		}
	}
	if err := attributes.Update(jobListAttribute, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil { //nolint:gosec // G103: the attribute's documented value
		return 0, err
	}
	startup := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Flags:    windows.STARTF_USESTDHANDLES,
			StdInput: streams[0], StdOutput: streams[1], StdErr: streams[2],
		},
		ProcThreadAttributeList: attributes.List(),
	}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var started windows.ProcessInformation
	if err := windows.CreateProcess(program, line, nil, nil, len(inherited) > 0, windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&environment[0], nil, &startup.StartupInfo, &started); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(started.Thread)
	return started.Process, nil
}

// commandLine returns the command line os/exec would start cmd with.
func commandLine(cmd *exec.Cmd) string {
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		return cmd.SysProcAttr.CmdLine
	}
	escaped := make([]string, len(cmd.Args))
	for i, arg := range cmd.Args {
		escaped[i] = windows.EscapeArg(arg)
	}
	return strings.Join(escaped, " ")
}

// environmentBlock returns the environment os/exec would start cmd with, as
// Windows takes it: sorted by the names, each variable with a NUL at its end,
// and one more NUL. What a variable holds differs only for half of a surrogate
// pair, which a path on Windows can hold: it arrives as it is, where os/exec
// puts U+FFFD for each of the bytes that Go spells it with.
func environmentBlock(cmd *exec.Cmd) ([]uint16, error) {
	// Environ would leave out a variable that holds a NUL, where Start refuses
	// to run the program without it.
	if slices.ContainsFunc(cmd.Env, func(variable string) bool { return strings.ContainsRune(variable, 0) }) {
		return nil, syscall.EINVAL
	}
	name := func(variable string) string {
		name, _, _ := strings.Cut(variable, "=")
		return strings.ToUpper(name)
	}
	sorted := slices.SortedStableFunc(slices.Values(cmd.Environ()), func(a, b string) int { return cmp.Compare(name(a), name(b)) })
	var block []uint16
	for _, variable := range sorted {
		units, err := windows.UTF16FromString(variable)
		if err != nil {
			return nil, err
		}
		block = append(block, units...)
	}
	return append(block, 0), nil
}

// standardStreams are handles for this process's own standard input, output and
// error that a child can inherit. One that this process does not have is 0.
type standardStreams [3]windows.Handle

func (s *standardStreams) duplicate() error {
	self := windows.CurrentProcess()
	for i, file := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		own := windows.Handle(file.Fd())
		if own == 0 {
			continue
		}
		if err := windows.DuplicateHandle(self, own, self, &s[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
	}
	return nil
}

func (s *standardStreams) close() {
	for _, stream := range s {
		if stream != 0 {
			_ = windows.CloseHandle(stream)
		}
	}
}
