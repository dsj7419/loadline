//go:build unix

package accountcmd_test

import "os/exec"

// findShell returns the path of the shell of that name. bash is the system's
// own, which on macOS is 3.2, whatever else is installed.
func findShell(name string) (string, error) {
	if name == "bash" {
		return exec.LookPath("/bin/bash")
	}
	return exec.LookPath(name)
}

// withoutWindow does nothing: only Windows opens one for a program.
func withoutWindow(*exec.Cmd) {}
