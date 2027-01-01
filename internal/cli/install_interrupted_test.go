package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

// interruptedAnswer answers yes to the prompt, once Ctrl+C has ended the
// command's context.
type interruptedAnswer struct {
	interrupt func()
	answer    io.Reader
}

func (a interruptedAnswer) Read(p []byte) (int, error) {
	a.interrupt()
	return a.answer.Read(p)
}

// interruptedAt is install's output, which ends the command's context as the
// line that starts with line is written.
type interruptedAt struct {
	bytes.Buffer
	line      string
	interrupt func()
}

func (w *interruptedAt) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte(w.line)) {
		w.interrupt()
	}
	return w.Buffer.Write(p)
}

// interruptedBeforeHandOver is what install says once it is interrupted with
// everything but the server on port seen to.
func interruptedBeforeHandOver(port int) string {
	return fmt.Sprintf("loadline: the binary and the settings are in place, but install was interrupted before it could hand the server over; "+
		"if one runs on port %d, run loadline stop --port %d and then loadline open\n", port, port)
}

func TestInstall_InterruptedAtThePromptChangesNothing(t *testing.T) {
	home, dir, old := handOverHome(t)
	holdHistoryUntilGone(t, home, old)
	noStarts(t)
	before := contentsBelow(t, home, dir)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	var stdout, stderr bytes.Buffer

	code := cli.Run(ctx, []string{"install", "--config-dir", dir}, console.IO{
		In:  interruptedAnswer{interrupt: interrupt, answer: strings.NewReader("y\n")},
		Out: &stdout,
		Err: &stderr,
	}, cli.SealedPlatform)

	want := "loadline: interrupted; nothing was installed, so run the command again\n"
	if code != 1 || stderr.String() != want {
		t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), want)
	}
	if after := contentsBelow(t, home, dir); !maps.Equal(after, before) {
		t.Errorf("install changed the files from\n%q\nto\n%q", before, after)
	}
	if n := old.StopsAsked(); n != 0 || !old.Answers() {
		t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
	}
}

// The port is the one of the server install would have asked to stop, which one
// that was given its port is not.
func TestInstall_InterruptedBeforeTheHandOverSaysWhatToRun(t *testing.T) {
	for name, tt := range map[string]struct {
		moved, given, asked, taken bool
	}{
		"for a new binary":                        {},
		"for a new port":                          {moved: true},
		"for a new port that something has":       {moved: true, taken: true},
		"beside a server that was given its port": {moved: true, given: true},
		"while it asks whether one answers":       {asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			home, dir, old := handOverHome(t, func(f *servertest.Server) {
				if tt.asked {
					f.Silently = interrupt
				}
			})
			port := old.Port
			if tt.given {
				holdHistoryGivenPort(t, home, old)
			} else {
				holdHistoryUntilGone(t, home, old)
			}
			noStarts(t)
			if tt.moved {
				configured := porttest.Free(t)
				writeConfigPort(t, home, configured)
				if tt.given {
					port = configured
				}
				if tt.taken {
					servertest.ServeOn(t, configured, http.NotFound)
				}
			}
			stdout := &interruptedAt{line: "Updated ", interrupt: interrupt}
			if tt.asked {
				stdout.interrupt = func() {}
			}
			var stderr bytes.Buffer

			code := cli.Run(ctx, []string{"install", "--config-dir", dir, "--yes"}, console.IO{In: strings.NewReader(""), Out: stdout, Err: &stderr}, cli.SealedPlatform)

			if want := interruptedBeforeHandOver(port); code != 1 || stderr.String() != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), want)
			}
			if n := old.StopsAsked(); n != 0 {
				t.Errorf("the old server was asked to stop %d times, want it left running", n)
			}
			if data, err := os.ReadFile(filepath.FromSlash(installedExe(home))); err != nil || !bytes.Equal(data, testBinary(t)) {
				t.Errorf("the binary is not in place (%v)", err)
			}
			if !gjson.Get(readSettings(t, dir), "hooks.Stop").Exists() {
				t.Error("the settings are not in place")
			}
		})
	}
}

func TestInstall_InterruptedBeforeTheHandOverSaysWhenAndWhereToOpen(t *testing.T) {
	const inPlace = "loadline: the binary and the settings are in place, but install was interrupted before it could hand the server over"
	for name, tt := range map[string]struct {
		home     func(*testing.T) error
		elevated bool
		open     string
	}{
		"without a home directory":              {home: noHomeDir, open: "loadline open"},
		"with a home directory not there":       {home: homeDirGone, open: "loadline open"},
		"elevated":                              {elevated: true, open: "loadline open from a normal shell"},
		"elevated and without a home directory": {home: noHomeDir, elevated: true, open: "loadline open from a normal shell"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			home, dir, old := handOverHome(t)
			cli.SetElevated(t, tt.elevated)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			want := fmt.Sprintf("%s; if one runs on port %d, run loadline stop --port %d and then %s\n", inPlace, old.Port, old.Port, tt.open)
			if tt.home != nil {
				want = fmt.Sprintf("%s, and a new one could not start: find the home directory: %v; "+
					"once that is put right, if one runs on port %d, run loadline stop --port %d and then %s\n",
					inPlace, tt.home(t), old.Port, old.Port, tt.open)
			}
			stdout := &interruptedAt{line: "Updated ", interrupt: interrupt}
			var stderr bytes.Buffer

			code := cli.Run(ctx, []string{"install", "--config-dir", dir, "--yes"}, console.IO{In: strings.NewReader(""), Out: stdout, Err: &stderr}, cli.SealedPlatform)

			if code != 1 || stderr.String() != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), want)
			}
			if n := old.StopsAsked(); n != 0 || !old.Answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
			}
		})
	}
}

// Install stops before the settings here, and says what to run about a server
// that the next run would not mention.
func TestInstall_InterruptedBeforeTheSettingsSaysWhenAndWhereToOpen(t *testing.T) {
	for name, tt := range map[string]struct {
		home     func(*testing.T) error
		elevated bool
		open     string
	}{
		"without a home directory":              {home: noHomeDir, open: "loadline open"},
		"with a home directory not there":       {home: homeDirGone, open: "loadline open"},
		"elevated":                              {elevated: true, open: "loadline open from a normal shell"},
		"elevated and without a home directory": {home: noHomeDir, elevated: true, open: "loadline open from a normal shell"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			home, dir, old := handOverHome(t)
			cli.SetElevated(t, tt.elevated)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			first := ""
			if tt.home != nil {
				first = fmt.Sprintf("a new server could not start: find the home directory: %v; once that is put right, ", tt.home(t))
			}
			want := fmt.Sprintf("loadline: interrupted; the binary is in place; not changed: %s; %srun the command again; "+
				"if that says nothing of a server and one runs on port %d, run loadline stop --port %d and then %s\n",
				filepath.Join(dir, "settings.json"), first, old.Port, old.Port, tt.open)
			stdout := &interruptedAt{line: "Installed ", interrupt: interrupt}
			var stderr bytes.Buffer

			code := cli.Run(ctx, []string{"install", "--config-dir", dir, "--yes"}, console.IO{In: strings.NewReader(""), Out: stdout, Err: &stderr}, cli.SealedPlatform)

			if code != 1 || stderr.String() != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), want)
			}
			if n := old.StopsAsked(); n != 0 || !old.Answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
			}
		})
	}
}

func TestInstall_InterruptedWithNothingToInstallSaysWhatToRun(t *testing.T) {
	cli.SetElevated(t, false)
	home, dir := sandbox(t, ownerSettings)
	noStarts(t)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	port := porttest.Free(t)
	writeConfigPort(t, home, port)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	ctx, interrupt := context.WithCancel(t.Context())
	interrupt()
	var stdout, stderr bytes.Buffer

	code := cli.Run(ctx, []string{"install", "--config-dir", dir, "--yes"}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, cli.SealedPlatform)

	if want := interruptedBeforeHandOver(port); code != 1 || stderr.String() != want {
		t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), want)
	}
}

// Only its version tells the next run that the server is an old one. Of one
// that has the same version, as after a build from source, that run says
// nothing, and what the first said is enough to replace it.
func TestInstall_RunAgainAfterAnInterruptFinishesTheUpgrade(t *testing.T) {
	for name, tt := range map[string]struct {
		version    string
		handedOver bool
	}{
		"over a server of an earlier version": {version: "0.2.0-test", handedOver: true},
		"over a server of the same version":   {version: "0.1.1"},
	} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, tt.version)
			home, dir, old := handOverHome(t)
			holdHistoryUntilGone(t, home, old)
			starts := noStarts(t)
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			var stderr bytes.Buffer
			code := cli.Run(ctx, []string{"install", "--config-dir", dir, "--yes"}, console.IO{
				In: strings.NewReader(""), Out: &interruptedAt{line: "Installed ", interrupt: interrupt}, Err: &stderr,
			}, cli.SealedPlatform)
			want := fmt.Sprintf("loadline: interrupted; the binary is in place; not changed: %s; run the command again; "+
				"if that says nothing of a server and one runs on port %d, run loadline stop --port %d and then loadline open\n",
				filepath.Join(dir, "settings.json"), old.Port, old.Port)
			if code != 1 || stderr.String() != want || old.StopsAsked() != 0 || len(starts.started()) != 0 {
				t.Fatalf("the first install = %d, stderr:\n%s\nand asked the old server to stop %d times; want 1, never, and:\n%s",
					code, stderr.String(), old.StopsAsked(), want)
			}
			var next *servertest.Server
			cli.SetServerSpawn(t, func(string, ...string) error {
				next = fakeAt(t, old.Port, named(tt.version))
				return nil
			})

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 0 || got.stderr != "" || !gjson.Get(readSettings(t, dir), "hooks.SessionStart").Exists() {
				t.Errorf("install, run again = %d, stderr %q; want 0, nothing, and the settings written", got.code, got.stderr)
			}
			if !tt.handedOver {
				if strings.Contains(got.stdout, "server") || old.StopsAsked() != 0 {
					t.Errorf("install, run again, asked the old server to stop %d times and says:\n%s\nwant nothing of a server", old.StopsAsked(), got.stdout)
				}
				return
			}
			want = "Restarted the Loadline server on 0.2.0-test, in place of 0.1.1 from an earlier install; reload an open dashboard.\n"
			if !strings.Contains(got.stdout, want) || old.StopsAsked() != 1 {
				t.Errorf("install, run again, asked the old server to stop %d times and says:\n%s\nwant once and %q", old.StopsAsked(), got.stdout, want)
			}
			if next == nil || !next.Answers() {
				t.Error("no new server answers")
			}
		})
	}
}

// The server that install started may answer a moment later.
func TestInstall_InterruptedWhileTheNextServerStartsSaysThatItStarted(t *testing.T) {
	_, dir, old := handOverHome(t)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	cli.SetServerSpawn(t, func(string, ...string) error {
		interrupt()
		return nil
	})

	got := runIn(ctx, "install", "--config-dir", dir, "--yes")

	want := fmt.Sprintf("loadline: the binary and the settings are in place, the old server stopped and the new one was started on port %d, "+
		"but install was interrupted before it answered; run loadline open, which starts a server if none runs\n", old.Port)
	if got.code != 1 || got.stderr != want {
		t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
	}
}

// Whether the server stops all the same, install does not learn.
func TestInstall_InterruptedWhileTheOldServerStopsSaysWhatToRun(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	_, dir, old := handOverHome(t, func(f *servertest.Server) { f.KeepsProcess, f.OnStop = true, interrupt })
	noStarts(t)

	got := runIn(ctx, "install", "--config-dir", dir, "--yes")

	if want := interruptedBeforeHandOver(old.Port); got.code != 1 || got.stderr != want {
		t.Errorf("install = %d, stderr %q\nwant 1 and %q", got.code, got.stderr, want)
	}
}
