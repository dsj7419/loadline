package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/porttest"
)

// twoConfigDirs is a sandbox with two config folders, for command to edit:
// both have Loadline's entries when that is uninstall. Nothing answers on port.
func twoConfigDirs(t *testing.T, command string) (first, second string, port int) {
	t.Helper()
	cli.SetElevated(t, false)
	noStarts(t)
	home, first := sandbox(t, ownerSettings)
	port = porttest.Free(t)
	writeConfigPort(t, home, port)
	second = t.TempDir()
	writeSettings(t, second, ownerSettings)
	if command == "uninstall" {
		if got := run(t, "install", "--config-dir", first, "--config-dir", second, "--yes"); got.code != 0 {
			t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
		}
	}
	return first, second, port
}

// inWords is the error a command says, with FIRST and SECOND in place of the
// settings in two config folders, and SERVER of how to replace a server on
// port that install says nothing of.
func inWords(says, first, second string, port int) string {
	return "loadline: " + strings.NewReplacer(
		"FIRST", filepath.Join(first, "settings.json"),
		"SECOND", filepath.Join(second, "settings.json"),
		"SERVER", fmt.Sprintf("if that says nothing of a server and one runs on port %d, run loadline stop --port %d and then loadline open", port, port),
	).Replace(says) + "\n"
}

// edited reports whether command has edited the settings in dir.
func edited(t *testing.T, command, dir string) bool {
	t.Helper()
	installed := gjson.Get(readSettings(t, dir), "hooks.SessionStart").Exists()
	return installed == (command == "install")
}

// Whoever presses Ctrl+C wants the command to stop. It says what it has done
// by then, what it has not, and that running it again does the rest.
func TestEditingSettings_StopsAtAnInterruptBeforeTheNextFile(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		// at begins the line of output that the interrupt follows, and is
		// empty where the interrupt comes with the answer to the prompt.
		at   string
		says string // as inWords takes it
		// changed says whether the first file is changed by then.
		changed bool
		// upToDate says that install finds its binary in place.
		upToDate bool
	}{
		{
			name: "install before the first", command: "install", at: "Installed ",
			says: "interrupted; the binary is in place; not changed: FIRST, SECOND; run the command again; SERVER",
		},
		{
			name: "install between two", command: "install", at: "Updated ", changed: true,
			says: "interrupted; the binary is in place; already changed: FIRST; not changed: SECOND; run the command again; SERVER",
		},
		{
			name: "install between two, with the binary up to date", command: "install", at: "Updated ", changed: true, upToDate: true,
			says: "interrupted; the binary is in place; already changed: FIRST; not changed: SECOND; run the command again",
		},
		{
			name: "uninstall before the first", command: "uninstall",
			says: "interrupted; not changed: FIRST, SECOND; run the command again",
		},
		{
			name: "uninstall between two", command: "uninstall", at: "Updated ", changed: true,
			says: "interrupted; already changed: FIRST; not changed: SECOND; run the command again",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second, port := twoConfigDirs(t, tc.command)
			if tc.upToDate {
				if got := run(t, "install", "--config-dir", first, "--yes"); got.code != 0 {
					t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
				}
				writeSettings(t, first, ownerSettings)
			}
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			stdout := &interruptedAt{line: tc.at, interrupt: interrupt}
			var stdin io.Reader = strings.NewReader("y\n")
			if tc.at == "" {
				stdin = interruptedAnswer{interrupt: interrupt, answer: stdin}
				stdout.interrupt = func() {}
			}
			var stderr bytes.Buffer
			args := []string{tc.command, "--config-dir", first, "--config-dir", second}

			code := cli.Run(ctx, args, console.IO{In: stdin, Out: stdout, Err: &stderr}, cli.SealedPlatform)

			if want := inWords(tc.says, first, second, port); code != 1 || stderr.String() != want {
				t.Errorf("%s = %d, stderr:\n%s\nwant 1 and:\n%s", tc.command, code, stderr.String(), want)
			}
			if got := edited(t, tc.command, first); got != tc.changed {
				t.Errorf("the first settings are changed: %t, want %t", got, tc.changed)
			}
			if edited(t, tc.command, second) {
				t.Error("the second settings are changed, after the interrupt")
			}

			if got := run(t, append(args, "--yes")...); got.code != 0 {
				t.Fatalf("%s, run again = %d, stderr %q", tc.command, got.code, got.stderr)
			}
			if !edited(t, tc.command, first) || !edited(t, tc.command, second) {
				t.Errorf("%s, run again, did not change what was left", tc.command)
			}
		})
	}
}
