package accountcmd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filetest"
)

// findShell returns the path of the shell of that name. The bash on PATH can be
// the one that starts Linux, so it has to be the one of Git for Windows.
func findShell(name string) (string, error) {
	if name == "bash" {
		return exec.LookPath(filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "bash.exe"))
	}
	return exec.LookPath(name)
}

// withoutWindow keeps cmd from opening a window where the tests run without a
// console.
func withoutWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// Through a loadline.cmd, cmd.exe would act on some characters of claude's
// arguments, and ask whether to end the batch job at each Ctrl+C.
func TestShellInit_BakesTheRealExecutableNotTheShim(t *testing.T) {
	f := newStartFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(f.folder("shims"), "loadline.cmd")
	f.write(shim, "@echo off\r\n\""+filetest.FromBatch(shim, exe)+"\" %*\r\n")

	cmd := exec.CommandContext(t.Context(), shim, "shell-init", "bash") //nolint:gosec // G204: a file of the test's own
	withoutWindow(cmd)
	got := f.run(cmd, asLoadline, f.none)
	if want := filepath.ToSlash(exe); got.code != 0 || !strings.Contains(got.stdout, "'"+want+"'") || strings.Contains(got.stdout, "loadline.cmd") {
		t.Errorf("shell-init ended with %d, said %q and printed\n%s\nwant %s in it, not %s", got.code, got.stderr, got.stdout, want, shim)
	}
}
