package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/waittest"
)

// putLoadline puts an empty loadline, which nothing here runs, into folder.
func putLoadline(folder string) error {
	path := filepath.Join(folder, filepath.Base(installedExe(folder)))
	if err := os.WriteFile(path, nil, 0o700); err != nil {
		return fmt.Errorf("put a loadline on PATH: %w", err)
	}
	return nil
}

// folderWithLoadline returns a new folder that holds a loadline.
func folderWithLoadline(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	if err := putLoadline(folder); err != nil {
		t.Fatal(err)
	}
	return folder
}

// howToRunLines are the lines that say how to run the loadline installed in
// home while PATH leads to none.
func howToRunLines(home string) string {
	exe := filepath.FromSlash(installedExe(home))
	return "loadline is not on PATH. To run it by its name, add this folder to PATH: " + filepath.Dir(exe) + "\n" +
		"Until then, run it by its full path: " + exe + "\n"
}

// installLacking is an installation in home, whose binary is gone since, so
// that the next install has that alone to put in place. change is what that
// install shows of it.
func installLacking(t *testing.T, home string) (dir, change string) {
	t.Helper()
	cli.SetElevated(t, false)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))
	dir = t.TempDir()
	writeSettings(t, dir, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("the first install: %s", got.stderr)
	}
	exe := filepath.FromSlash(installedExe(home))
	filetest.Remove(t, exe)
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return dir, fmt.Sprintf("%s\n  add  bin/%s  copy of %s\n", exe, filepath.Base(exe), running)
}

func TestInstall_SaysHowToRunLoadlineThatPATHDoesNotLeadTo(t *testing.T) {
	for _, tc := range []struct {
		name string
		// home is Loadline's folder, below a temporary one.
		home string
		// path and workDir make the only folder on PATH and the current one.
		path, workDir func(*testing.T) string
		says          bool
	}{
		{name: "not on PATH", home: "loadline", path: (*testing.T).TempDir, workDir: (*testing.T).TempDir, says: true},
		{name: "a home with a blank", home: "Jo Doe/loadline", path: (*testing.T).TempDir, workDir: (*testing.T).TempDir, says: true},
		{name: "only in the current folder", home: "loadline", path: (*testing.T).TempDir, workDir: folderWithLoadline, says: true},
		{name: "on PATH", home: "loadline", path: folderWithLoadline, workDir: (*testing.T).TempDir},
		{name: "on PATH, and another copy in the current folder", home: "loadline", path: folderWithLoadline, workDir: folderWithLoadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path(t))
			t.Chdir(tc.workDir(t))
			home := filepath.Join(t.TempDir(), filepath.FromSlash(tc.home))
			dir, change := installLacking(t, home)

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := result{stdout: change + "Installed " + filepath.FromSlash(installedExe(home)) + "\n" + restartNotice + "\n"}
			if tc.says {
				want.stdout += howToRunLines(home)
			}
			if got != want {
				t.Errorf("install = %+v\nwant %+v", got, want)
			}
		})
	}
}

// Without an install there is nothing new to run.
func TestInstall_SaysNothingOfPATHWhenItInstallsNothing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	dir, change := installLacking(t, home)
	exe := filepath.FromSlash(installedExe(home))

	if got, want := run(t, "install", "--config-dir", dir, "--dry-run"),
		(result{stdout: change + "Dry run: nothing was written.\n"}); got != want {
		t.Errorf("a dry run = %+v\nwant %+v", got, want)
	}
	if got, want := runWithInput(t, "n\n", "install", "--config-dir", dir),
		(result{code: 1, stdout: change + "Apply these changes? [y/N] None of this was done.\n"}); got != want {
		t.Errorf("a declined install = %+v\nwant %+v", got, want)
	}
	t.Run("a failed one", func(t *testing.T) {
		ctx, interrupt := context.WithCancel(t.Context())
		defer interrupt()
		// A terminal stays open and silent after a Ctrl+C. An install that waits on
		// gets its answer at the hang bound, and then prints no line break.
		terminal, keyboard := io.Pipe()
		defer func() { _ = keyboard.Close() }()
		defer time.AfterFunc(waittest.HangBound, func() { _, _ = io.WriteString(keyboard, "y\n") }).Stop()
		var stdout, stderr bytes.Buffer
		code := cli.Run(ctx, []string{"install", "--config-dir", dir}, console.IO{
			In: lateAnswer{meanwhile: interrupt, answer: terminal}, Out: &stdout, Err: &stderr,
		}, cli.SealedPlatform)
		got := result{code: code, stdout: stdout.String(), stderr: stderr.String()}
		want := result{
			code: 1, stdout: change + "Apply these changes? [y/N] \n",
			stderr: "loadline: interrupted; none of this was done, so run the command again\n",
		}
		if got != want {
			t.Errorf("install = %+v\nwant %+v", got, want)
		}
	})
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("put %s in place: %s", exe, got.stderr)
	}
	if got, want := run(t, "install", "--config-dir", dir, "--yes"), (result{stdout: "Already installed.\n"}); got != want {
		t.Errorf("an install with nothing to do = %+v\nwant %+v", got, want)
	}
}

// The next run finds everything installed and would not say it. This one asks
// for a next run, so it has to.
func TestInstall_SaysHowToRunLoadlineThoughTheServerDidNotMove(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home, dir, _, port := portChangeHome(t, ownerSettings)
	servertest.ServeOn(t, port, http.NotFound)
	noStarts(t)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if want := restartNotice + "\n" + howToRunLines(home); got.code != 1 || !strings.HasSuffix(got.stdout, want) {
		t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 1 and stdout to end %q", got.code, got.stderr, got.stdout, want)
	}
}
