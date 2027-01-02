package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tidwall/gjson"
	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/waittest"
)

// asEcho is the part of an installed loadline that prints its arguments.
const asEcho = "echo"

func init() {
	parts[asEcho] = func() int {
		fmt.Println(strings.Join(os.Args[1:], " "))
		return 0
	}
}

// homePrefixes are what Windows lets a path begin with that is not to be read as
// a usual one.
var homePrefixes = []string{`\\?\`, `\\.\`}

func TestInstall_StatusLineStartsInGitBashWithAPrefixInLoadlineHome(t *testing.T) {
	bash := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe")
	if _, err := os.Stat(bash); err != nil { //nolint:gosec // G703: where Git for Windows puts it
		skiptest.OutsideCI(t, "there is no Git Bash: %v", err)
	}
	for _, prefix := range homePrefixes {
		t.Run(prefix, func(t *testing.T) {
			home, dir := sandbox(t, "")
			t.Setenv("LOADLINE_HOME", prefix+home)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
			}
			command := gjson.Get(readSettings(t, dir), "statusLine.command").Str

			cmd := exec.CommandContext(t.Context(), bash, "-c", command) //nolint:gosec // G204: a shell of this computer, with the command that install wrote
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
			cmd.Env = append(os.Environ(), exetest.As(t, asEcho)...)
			out, err := cmd.CombinedOutput()

			if got := strings.TrimSpace(string(out)); err != nil || got != "tap --print" {
				t.Errorf("Git Bash runs the status line %q: %v, %q; want the installed binary to run", command, err, got)
			}
		})
	}
}

// An earlier install wrote what LOADLINE_HOME began with into the settings.
func TestInstallAndUninstall_TakeWhatWasInstalledWithAPrefix(t *testing.T) {
	for _, prefix := range homePrefixes {
		t.Run(prefix, func(t *testing.T) {
			home, dir := sandbox(t, ownerSettings)
			t.Setenv("LOADLINE_HOME", prefix+home)
			edit := func(command string) string {
				t.Helper()
				if got := run(t, command, "--config-dir", dir, "--yes"); got.code != 0 {
					t.Fatalf("%s = %d, stderr %q", command, got.code, got.stderr)
				}
				return readSettings(t, dir)
			}
			installed, exe := edit("install"), installedExe(home)
			earlier := strings.ReplaceAll(installed, exe, filepath.ToSlash(prefix)+exe)
			if earlier == installed {
				t.Fatalf("install did not write %s:\n%s", exe, installed)
			}

			writeSettings(t, dir, earlier)
			if got := edit("install"); got != installed {
				t.Errorf("install over the entries with the prefix leaves\n%s\nwant\n%s", got, installed)
			}
			writeSettings(t, dir, earlier)
			if got := edit("uninstall"); got != ownerSettings {
				t.Errorf("uninstall leaves\n%s\nwant\n%s", got, ownerSettings)
			}
		})
	}
}

func TestRunServe_KeepsTheHistoryWithAPrefixInLoadlineHome(t *testing.T) {
	for _, prefix := range homePrefixes {
		t.Run(prefix, func(t *testing.T) {
			home, _ := sandbox(t, "")
			t.Setenv("LOADLINE_HOME", prefix+home)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan int, 1)
			var stderr bytes.Buffer
			go func() {
				done <- cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: &stderr}, cli.SealedPlatform)
			}()
			const restored = `msg="history restored"`
			var log string
			waittest.For(t, "the server to open the history or to go on without", func() bool {
				written, _ := os.ReadFile(filepath.Join(home, "loadline.log"))
				log = string(written)
				return strings.Contains(log, restored) || strings.Contains(log, "history is off")
			})
			cancel()

			if code := waittest.Receive(t, "RunServe to return", done); code != 0 {
				t.Errorf("RunServe = %d, stderr %q", code, stderr.String())
			}
			if !strings.Contains(log, restored) {
				t.Errorf("the log lacks %q:\n%s", restored, log)
			}
		})
	}
}
