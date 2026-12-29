package launchtest

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var getConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")

// inspect reports whether this process has no console at all, whether it
// was told to start hidden, and when it was created.
func inspect(r *Report) {
	// The list of the processes attached to this process's console is empty
	// only when it has none: a console without a window still lists it.
	var pid uint32
	attached, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pid)), 1) //nolint:gosec // G103: the call's documented one-element buffer
	r.Detached = attached == 0
	var startup windows.StartupInfo
	if err := windows.GetStartupInfo(&startup); err == nil {
		r.Hidden = startup.Flags&windows.STARTF_USESHOWWINDOW != 0 && startup.ShowWindow == windows.SW_HIDE
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err == nil {
		r.Created = created.Nanoseconds()
	}
}
