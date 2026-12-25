package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
)

// refusedLabel ends the error of a refusedConfig.
const refusedLabel = "accounts[1].label holds the invisible character U+200B"

// refusedConfig is a config that 0.1.1 takes and this version refuses, for
// the zero-width space in its second label.
func refusedConfig(port int) string {
	return fmt.Sprintf(`{"port":%d,"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-b","label":"Wo\u200brk"}]}`, port)
}

// contentsBelow returns the contents of every file below the dirs, by path.
func contentsBelow(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	contents := make(map[string]string)
	for _, dir := range dirs {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		files := root.FS()
		err = errors.Join(fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
			// The running server keeps its lock's file from other readers.
			if err != nil || entry.IsDir() || entry.Name() == "server.lock" {
				return err
			}
			data, err := fs.ReadFile(files, name)
			contents[filepath.Join(dir, filepath.FromSlash(name))] = string(data)
			return err
		}), root.Close())
		if err != nil {
			t.Fatal(err)
		}
	}
	return contents
}

// The server that takes over loads the config as it starts. With one it
// refuses, the old server would be gone and none would run in its place, so
// install refuses the config first and changes nothing.
func TestInstall_RefusesAConfigTheNewServerCannotLoad(t *testing.T) {
	for name, flags := range map[string][]string{
		"install":                    {"--yes"},
		"install --port":             {"--yes", "--port", "9123"},
		"install --dry-run":          {"--dry-run"},
		"install --dry-run and port": {"--dry-run", "--port", "9123"},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir, old := handOverHome(t)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			path := filepath.Join(home, "config.json")
			writeAllFiles(t, map[string]string{
				path:                                   refusedConfig(old.port),
				filepath.FromSlash(installedExe(home)): "the binary of 0.1.1",
			})
			before := contentsBelow(t, home, dir)

			got := run(t, append([]string{"install", "--config-dir", dir}, flags...)...)

			if want := "loadline: invalid config " + path + ": " + refusedLabel + "\n"; got.code != 1 || got.stderr != want || got.stdout != "" {
				t.Errorf("install = %d, stdout:\n%s\nstderr:\n%s\nwant 1, nothing, and:\n%s", got.code, got.stdout, got.stderr, want)
			}
			if after := contentsBelow(t, home, dir); !maps.Equal(after, before) {
				t.Errorf("install changed the files %q to %q",
					slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
			if n := old.stopsAsked(); n != 0 || !old.answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.answers())
			}
		})
	}
}

// Making the data directory private is a change too.
func TestInstall_LeavesTheDataDirAsItIsWithARefusedConfig(t *testing.T) {
	home := sharedHome(t)
	writeAllFiles(t, map[string]string{filepath.Join(home, "config.json"): refusedConfig(freePort(t))})

	if got := run(t, "install", "--config-dir", t.TempDir(), "--yes"); got.code != 1 || !strings.HasSuffix(got.stderr, refusedLabel+"\n") {
		t.Fatalf("install = %d, stderr %q; want 1 and the label refused", got.code, got.stderr)
	}

	doctorFallsBackHere(t, home)
	got := run(t, "doctor", "--config-dir", t.TempDir())
	if want := "✖ data directory: " + home + " is not private"; !strings.Contains(got.stdout, want) {
		t.Errorf("the doctor says:\n%s\nwant the data directory as it was: %q", got.stdout, want)
	}
}

// The prompt can wait for minutes, and the config change meanwhile.
func TestInstall_RefusesAConfigThatBreaksDuringThePrompt(t *testing.T) {
	home, dir, old := handOverHome(t)
	holdHistoryUntilGone(t, home, old)
	noStarts(t)
	path := filepath.Join(home, "config.json")
	want := contentsBelow(t, home, dir)
	want[path] = refusedConfig(old.port)
	var stdout, stderr bytes.Buffer

	code := cli.Run(context.Background(), []string{"install", "--config-dir", dir}, cli.IO{
		In:  &editingAnswer{path: path, settings: want[path]},
		Out: &stdout,
		Err: &stderr,
	})

	if says := "loadline: invalid config " + path + ": " + refusedLabel + "\n"; code != 1 || stderr.String() != says {
		t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), says)
	}
	if after := contentsBelow(t, home, dir); !maps.Equal(after, want) {
		t.Errorf("install changed the files %q to %q", slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(after)))
	}
	if n := old.stopsAsked(); n != 0 || !old.answers() {
		t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.answers())
	}
}

// The settings install shows name the port from before the prompt, and the
// server moves to the one in the config after it. On two ports, telemetry and
// the token in it would go to the port that Loadline has just left.
func TestInstall_RefusesAPortThatChangesDuringThePrompt(t *testing.T) {
	for name, flags := range map[string][]string{
		"install":        nil,
		"install --port": {"--port", strconv.Itoa(freePort(t))},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir, old := handOverHome(t)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			path, next := filepath.Join(home, "config.json"), freePort(t)
			want := contentsBelow(t, home, dir)
			want[path] = fmt.Sprintf(`{"port":%d}`, next)
			var stdout, stderr bytes.Buffer

			code := cli.Run(context.Background(), append([]string{"install", "--config-dir", dir}, flags...), cli.IO{
				In:  &editingAnswer{path: path, settings: want[path]},
				Out: &stdout,
				Err: &stderr,
			})

			says := fmt.Sprintf("loadline: %s: the port changed from %d to %d after it was read; nothing was installed, so run the command again\n",
				path, old.port, next)
			if code != 1 || stderr.String() != says {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", code, stderr.String(), says)
			}
			if after := contentsBelow(t, home, dir); !maps.Equal(after, want) {
				t.Errorf("install changed the files %q to %q", slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(after)))
			}
			if n := old.stopsAsked(); n != 0 || !old.answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.answers())
			}
		})
	}
}

// noHomeDir takes the user's home directory out of the environment, and
// returns what the system says when it is asked for.
func noHomeDir(t *testing.T) error {
	t.Helper()
	t.Setenv("USERPROFILE", "")
	t.Setenv("HOME", "")
	_, err := os.UserHomeDir()
	if err == nil {
		t.Fatal("there is a home directory without the environment")
	}
	return err
}

// homeDirGone names a home directory that is not there, and returns what the
// system says when it is looked at.
func homeDirGone(t *testing.T) error {
	t.Helper()
	gone := filepath.Join(t.TempDir(), "gone")
	t.Setenv("USERPROFILE", gone)
	t.Setenv("HOME", gone)
	_, err := os.Stat(gone)
	return err
}

// homeDirIsAFile names a file as the home directory, and returns what is
// wrong with it.
func homeDirIsAFile(t *testing.T) error {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", file)
	t.Setenv("HOME", file)
	return fmt.Errorf("%s is not a directory", file)
}

// A server is started in the user's home directory, and none starts without
// one, so install leaves the one that runs, whether it would restart it for
// the new binary or move it to a new port. The binary and the settings are in
// place by then.
func TestInstall_LeavesTheServerWhenThereIsNoHomeDirectory(t *testing.T) {
	for name, tt := range map[string]struct {
		home        func(*testing.T) error
		moved       bool
		elevated    bool
		diagnostics int
	}{
		"for a new binary":              {home: noHomeDir},
		"for a new port":                {home: noHomeDir, moved: true},
		"for a new binary, elevated":    {home: noHomeDir, elevated: true},
		"that is there":                 {home: homeDirGone},
		"that is there, for a new port": {home: homeDirGone, moved: true},
		"but a file":                    {home: homeDirIsAFile},
		"and the server does not say whether it is ours": {home: noHomeDir, diagnostics: http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir, old := handOverHome(t, func(f *fakeLoadline) { f.diagnostics = tt.diagnostics })
			cli.SetElevated(t, tt.elevated)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			if tt.moved {
				writeConfigPort(t, home, freePort(t))
			}
			missing := tt.home(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("loadline: the server on port %d was left running, since a new one could not start: find the home directory: %v; "+
				"once that is put right, run loadline stop --port %d and then loadline open\n", old.port, missing, old.port)
			if got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
			}
			if n := old.stopsAsked(); n != 0 || !old.answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.answers())
			}
			if data, err := os.ReadFile(filepath.FromSlash(installedExe(home))); err != nil || !bytes.Equal(data, testBinary(t)) {
				t.Errorf("the binary is not in place (%v)", err)
			}
		})
	}
}

// Another installation's server is not this one's to stop, so without a home
// directory it is the same note as with one, and no failure.
func TestInstall_NotesAnotherInstallationsServerWithoutAHomeDirectory(t *testing.T) {
	for name, missing := range map[string]func(*testing.T) error{
		"with one":           func(*testing.T) error { return nil },
		"with none named":    noHomeDir,
		"with one not there": homeDirGone,
	} {
		t.Run(name, func(t *testing.T) {
			_, dir, other := handOverHome(t, ours(tokenFor(2)))
			noStarts(t)
			_ = missing(t)

			got := run(t, "install", "--config-dir", dir, "--yes")

			if got.code != 0 || got.stderr != "" {
				t.Errorf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
			}
			want := fmt.Sprintf("Note: the server on port %d did not take this installation's token: it belongs to another installation, and was left running.\n"+
				"If it is yours, end its process, or else set another port in the config; then run loadline install again, "+
				"and a running session starts the installed server.\n", other.port)
			if strings.Count(got.stdout, "Note: ") != 1 || !strings.Contains(got.stdout, want) {
				t.Errorf("stdout does not hold %q alone of the notes:\n%s", want, got.stdout)
			}
			if !other.answers() {
				t.Error("the other installation's server is gone")
			}
		})
	}
}

// With no server to hand over, there is nothing to leave running.
func TestInstall_NeedsNoHomeDirectoryWithoutAServer(t *testing.T) {
	cli.SetElevated(t, false)
	_, dir := sandbox(t, ownerSettings)
	noStarts(t)
	_ = noHomeDir(t)

	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 || got.stderr != "" {
		t.Errorf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
}

// The settings follow --port; the server goes on where the config puts it,
// which is where the hooks look for it.
func TestInstall_PortFlagWinsOverTheConfigInTheSettingsOnly(t *testing.T) {
	setVersion(t, "0.2.0-test")
	home, dir, old := handOverHome(t)
	holdHistoryUntilGone(t, home, old)
	cli.SetServerSpawn(t, func(string, ...string) error {
		fakeAt(t, old.port, func(f *fakeLoadline) { f.version = "0.2.0-test" })
		return nil
	})

	port := strconv.Itoa(freePort(t))

	got := run(t, "install", "--config-dir", dir, "--yes", "--port", port)

	if got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	if endpoint := gjson.Get(readSettings(t, dir), "env.OTEL_EXPORTER_OTLP_LOGS_ENDPOINT").String(); endpoint != "http://127.0.0.1:"+port+"/v1/logs" {
		t.Errorf("the settings send telemetry to %q, want the port of --port", endpoint)
	}
	if n := old.stopsAsked(); n != 1 {
		t.Errorf("the server on the config's port was asked to stop %d times, want once", n)
	}
}

// doctorFallsBackHere gives the doctor, for a config it cannot load, a free
// port and a claude that is not there.
func doctorFallsBackHere(t *testing.T, home string) {
	t.Helper()
	fallback := config.Defaults()
	fallback.Port, fallback.ClaudePath = freePort(t), filepath.Join(home, "no-claude")
	t.Cleanup(cli.DoctorFallsBackOn(fallback))
}

func writeAllFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, contents := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
