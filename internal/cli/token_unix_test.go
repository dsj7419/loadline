//go:build unix

package cli_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/filetest"
)

// asCutShort is the part of a loadline that the system lets write no file beyond
// its first shortFile bytes: more than the token's file and the lock's record
// take. As on a full disk, a longer one is written in part and then refused.
const (
	asCutShort = "cut short"
	shortFile  = 4096
)

func init() {
	startParts[asCutShort] = func() int {
		defer cli.TrustFoldersFrom(filepath.Dir(os.Getenv("LOADLINE_HOME")))()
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
		return loadline(context.Background(), os.Stderr)
	}
}

// What is cut short is a backup or a temporary file, whose name says nothing to
// the user.
func TestTokenRotate_AWriteCutShortGivesTheSystemsAnswerAlone(t *testing.T) {
	f := newStartFixture(t)
	writeTokenFile(t, f.loadlineHome)
	settings := headerSettings() + strings.Repeat("\n", shortFile)
	f.write(f.settingsFile(), settings)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	got := f.run(exec.CommandContext(t.Context(), exe, "token", "rotate", "--config-dir", filepath.Dir(f.settingsFile())), asCutShort, f.none) //nolint:gosec // G204: the running test binary

	want := "loadline: " + f.settingsFile() + ": it could not be written: " + syscall.EFBIG.Error() + "\n" +
		"loadline: run loadline install with the same --config-dir flags to finish\n"
	if got.code != 1 || got.stderr != want {
		t.Errorf("token rotate = %d, stderr %q; want 1, %q", got.code, got.stderr, want)
	}
	if f.read(f.settingsFile()) != settings {
		t.Error("the settings changed")
	}
	if names := filetest.Names(t, filepath.Dir(f.settingsFile())); len(names) != 1 {
		t.Errorf("the folder holds %q, want the settings file alone", names)
	}
}
