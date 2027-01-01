//go:build unix

package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/porttest"
)

// asCutShort is the part of a loadline that the system lets write no file beyond
// its first shortFile bytes: more than the token's file and the lock's record
// take. As on a full disk, a longer one is written in part and then refused.
const (
	asCutShort = "cut short"
	shortFile  = 4096
)

func init() {
	parts[asCutShort] = func() int {
		var usual syscall.Rlimit
		err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &usual)
		if err == nil {
			err = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: shortFile, Max: usual.Max})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// Under -cover the process writes its counters as it exits.
		defer func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &usual) }()
		// The config that the test wrote names the port. A command that loses
		// it is left with port 0, not with the user's server.
		platform := config.Platform{Paths: config.DefaultPaths, TrustFrom: filepath.Dir(os.Getenv("LOADLINE_HOME"))}
		return cli.Run(context.Background(), os.Args[1:], console.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, platform)
	}
}

// The limit holds for a whole process, so the command runs in one of its own.
// What is cut short is a backup or a temporary file, whose name says nothing to
// the user.
func TestTokenRotate_AWriteCutShortGivesTheSystemsAnswerAlone(t *testing.T) {
	home, dir := stopHome(t), t.TempDir()
	writeConfigPort(t, home, porttest.Free(t))
	writeTokenFile(t, home)
	settings := headerSettings() + strings.Repeat("\n", shortFile)
	writeSettings(t, dir, settings)
	cmd := exec.CommandContext(t.Context(), exetest.Path(t), "token", "rotate", "--config-dir", dir) //nolint:gosec // G204: the running test binary
	cmd.Env = append(os.Environ(), exetest.As(t, asCutShort)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); cmd.ProcessState == nil {
		t.Fatalf("run %s: %v", cmd.Path, err)
	}

	settingsFile := filepath.Join(dir, "settings.json")
	want := "loadline: " + settingsFile + ": it could not be written: " + syscall.EFBIG.Error() + "\n" +
		"loadline: run loadline install with the same --config-dir flags to finish\n"
	if code := cmd.ProcessState.ExitCode(); code != 1 || stderr.String() != want {
		t.Errorf("token rotate = %d, stderr %q; want 1, %q", code, stderr.String(), want)
	}
	if readSettings(t, dir) != settings {
		t.Error("the settings changed")
	}
	if names := filetest.Names(t, dir); len(names) != 1 {
		t.Errorf("the folder holds %q, want the settings file alone", names)
	}
}
