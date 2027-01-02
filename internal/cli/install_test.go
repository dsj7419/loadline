package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/porttest"
)

const (
	restartNotice = "Claude Code sessions that are already running will show up fully after you restart them."

	ownerSettings = `{
  "model": "opus",
  "hooks": {
    "PostToolUse": [
      {
        "matcher": "Write|Edit",
        "hooks": [
          {
            "type": "command",
            "command": "node C:/Users/example/.claude/hooks/format.js"
          }
        ]
      }
    ]
  },
  "statusLine": {
    "type": "command",
    "command": "bash ~/.claude/statusline.sh",
    "refreshInterval": 5
  },
  "env": {
    "CLAUDE_CODE_USE_POWERSHELL_TOOL": "1"
  }
}
`
	knownToken = "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdef0123"
)

func runWithInput(t *testing.T, stdin string, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), args, console.IO{
		In:  strings.NewReader(stdin),
		Out: &stdout,
		Err: &stderr,
	}, cli.SealedPlatform)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// sandbox points Loadline's own files at a temporary directory and returns
// it, with a Claude Code config dir holding settings ("" for none). Its
// config names a free port: install asks whether a server answers on the
// configured port, and the machine's own Loadline may answer on the default.
func sandbox(t *testing.T, settings string) (home, configDir string) {
	t.Helper()

	home = t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))
	configDir = t.TempDir()
	if settings != "" {
		writeSettings(t, configDir, settings)
	}
	return home, configDir
}

func writeSettings(t *testing.T, dir, settings string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readSettings(t *testing.T, dir string) string {
	t.Helper()
	return string(filetest.Read(t, filepath.Join(dir, "settings.json")))
}

func installedExe(home string) string {
	name := "loadline"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.ToSlash(filepath.Join(home, "bin", name))
}

func TestInstall_DryRunWritesNothing(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	path := filepath.Join(dir, "settings.json")

	got := run(t, "install", "--config-dir", dir, "--dry-run")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	for _, want := range []string{
		"--- " + path + "\n",
		"+++ " + path + " (loadline)\n",
		"hooks.SessionStart",
		"statusLine.command",
		`x-loadline-token=****`,
		installedExe(home),
		"add  bin/" + path2base(installedExe(home)),
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	if strings.Contains(got.stdout, "<created-on-install>") {
		t.Errorf("stdout shows the token placeholder unmasked:\n%s", got.stdout)
	}
	if strings.Contains(got.stdout, "Apply these changes?") {
		t.Errorf("a dry run asked to apply:\n%s", got.stdout)
	}
	if readSettings(t, dir) != ownerSettings {
		t.Error("a dry run changed settings.json")
	}
	if names := filetest.Names(t, dir); !slices.Equal(names, []string{"settings.json"}) {
		t.Errorf("config dir holds %q after a dry run, want only settings.json", names)
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
		t.Errorf("a dry run wrote %q to the Loadline home, want nothing beside the config (no binary, no token)", names)
	}
}

func path2base(slashPath string) string { return filepath.Base(filepath.FromSlash(slashPath)) }

func testBinary(t *testing.T) []byte {
	t.Helper()
	return filetest.Read(t, exetest.Path(t))
}

func TestInstall_RestoresTheInstalledBinary(t *testing.T) {
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, dir := sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install: %s", got.stderr)
	}
	exe := filepath.FromSlash(installedExe(home))
	settings := readSettings(t, dir)

	for _, damage := range []struct {
		name   string
		action string
		apply  func() error
	}{
		{"altered", "update", func() error { return os.WriteFile(exe, []byte("an older loadline"), 0o600) }},
		{"removed", "add", func() error { return os.Remove(exe) }},
	} {
		t.Run(damage.name, func(t *testing.T) {
			if err := damage.apply(); err != nil {
				t.Fatal(err)
			}

			// The settings are wired already, so the binary is all there is to show.
			change := fmt.Sprintf("%s\n  %s  bin/%s  copy of %s\n", exe, damage.action, filepath.Base(exe), running)

			dry := run(t, "install", "--config-dir", dir, "--dry-run")
			if want := (result{stdout: change + "Dry run: nothing was written.\n"}); dry != want {
				t.Errorf("dry run = %+v, want %+v", dry, want)
			}

			fixed := run(t, "install", "--config-dir", dir, "--yes")

			if want := (result{stdout: change + "Installed " + exe + "\n" + restartNotice + "\n"}); fixed != want {
				t.Fatalf("install = %+v, want %+v", fixed, want)
			}
			if got, err := os.ReadFile(exe); err != nil || !bytes.Equal(got, testBinary(t)) {
				t.Errorf("the installed binary was not restored (%v)", err)
			}
			if got := readSettings(t, dir); got != settings {
				t.Error("restoring the binary changed settings.json, which was already wired")
			}
			if names := filetest.Names(t, dir); len(names) != 2 {
				t.Errorf("config dir holds %q, want no backup for an unchanged settings file", names)
			}
		})
	}
}

func TestInstall_RejectsAMalformedToken(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("not-a-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, "token") {
		t.Errorf("code %d, stderr %q, want a failure about the token", got.code, got.stderr)
	}
	if strings.Contains(got.stdout, "not-a-token") {
		t.Errorf("stdout reveals the token file's contents:\n%s", got.stdout)
	}
	if readSettings(t, dir) != ownerSettings {
		t.Error("settings changed although the token is unusable")
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json", "token"}) {
		t.Errorf("Loadline home holds %q, want only the config and the untouched token file", names)
	}
}

func TestInstall_EditsARepeatedConfigDirOnce(t *testing.T) {
	_, dir := sandbox(t, ownerSettings)
	path := filepath.Join(dir, "settings.json")
	same := []string{dir, dir + string(filepath.Separator), filepath.Join(dir, ".")}
	if runtime.GOOS == "windows" {
		same = append(same, strings.ToUpper(dir))
	}
	args := []string{"install", "--dry-run"}
	for _, d := range same {
		args = append(args, "--config-dir", d)
	}

	got := run(t, args...)

	if got.code != 0 {
		t.Fatalf("exit code = %d; stderr: %s", got.code, got.stderr)
	}
	if n := strings.Count(strings.ToLower(got.stdout), strings.ToLower("--- "+path+"\n")); n != 1 {
		t.Errorf("the settings file is diffed %d times, want once:\n%s", n, got.stdout)
	}
}

func TestInstall_DryRunMasksTheExistingToken(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	if err := os.WriteFile(filepath.Join(home, "token"), []byte(knownToken), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "install", "--config-dir", dir, "--dry-run")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	if strings.Contains(got.stdout+got.stderr, knownToken) {
		t.Errorf("the output reveals the token:\n%s", got.stdout)
	}
	if !strings.Contains(got.stdout, "x-loadline-token=****") {
		t.Errorf("stdout lacks the masked token:\n%s", got.stdout)
	}
}

func TestEditingSettings_HidesATokenThatIsWrittenWithEscapes(t *testing.T) {
	everyCharacter := ""
	for _, char := range "x-loadline-token=" + knownToken {
		everyCharacter += fmt.Sprintf(`\u%04x`, char)
	}
	for name, header := range map[string]string{
		"the equals sign": `x-loadline-token\u003d` + knownToken,
		"every character": everyCharacter,
	} {
		for _, command := range [][]string{{"install", "--dry-run"}, {"install", "--yes"}, {"uninstall", "--dry-run"}, {"uninstall", "--yes"}} {
			t.Run(strings.Join(command, " ")+", "+name, func(t *testing.T) {
				home, dir := sandbox(t, `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"`+header+`"}}`)
				filetest.Write(t, filepath.Join(home, "token"), []byte(knownToken))

				got := run(t, append(command, "--config-dir", dir)...)

				if got.code != 0 {
					t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
				}
				for _, token := range []string{knownToken, header} {
					if strings.Contains(got.stdout+got.stderr, token) {
						t.Errorf("the output reveals the token:\n%s", got.stdout)
					}
				}
				if !strings.Contains(got.stdout, `"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"x-loadline-token=****"`) {
					t.Errorf("stdout lacks the masked token:\n%s", got.stdout)
				}
			})
		}
	}
}

func TestInstall_YesInstallsAndUninstallRestores(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)

	installed := run(t, "install", "--config-dir", dir, "--yes")

	if installed.code != 0 {
		t.Fatalf("install exit code = %d, want 0; stderr: %s", installed.code, installed.stderr)
	}
	if !strings.Contains(installed.stdout, restartNotice) {
		t.Errorf("stdout lacks the restart notice:\n%s", installed.stdout)
	}
	settings := []byte(readSettings(t, dir))
	exe := installedExe(home)
	if got := gjson.GetBytes(settings, "hooks.Stop.0.hooks.0.command").Str; got != exe {
		t.Errorf("Stop hook runs %q, want the installed binary %q", got, exe)
	}
	if _, err := os.Stat(filepath.FromSlash(exe)); err != nil {
		t.Errorf("the binary was not installed: %v", err)
	}
	token, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatalf("the token was not created: %v", err)
	}
	if got := gjson.GetBytes(settings, "env.OTEL_EXPORTER_OTLP_LOGS_HEADERS").Str; got != "x-loadline-token="+string(token) {
		t.Errorf("headers = %q, want the created token", got)
	}
	if strings.Contains(installed.stdout+installed.stderr, string(token)) {
		t.Errorf("the output reveals the token:\n%s", installed.stdout)
	}
	if names := filetest.Names(t, dir); len(names) != 2 {
		t.Errorf("config dir holds %q, want settings.json and one backup", names)
	}

	again := run(t, "install", "--config-dir", dir, "--yes")

	if again.code != 0 || !strings.Contains(again.stdout, "Already installed.") {
		t.Errorf("second install: code %d, stdout:\n%s", again.code, again.stdout)
	}
	if names := filetest.Names(t, dir); len(names) != 2 {
		t.Errorf("config dir holds %q after a no-op install, want no new backup", names)
	}

	removed := run(t, "uninstall", "--config-dir", dir, "--yes")

	if removed.code != 0 {
		t.Fatalf("uninstall exit code = %d, want 0; stderr: %s", removed.code, removed.stderr)
	}
	if got := readSettings(t, dir); got != ownerSettings {
		t.Errorf("uninstall did not restore the original settings:\n%s", got)
	}

	if strings.Contains(removed.stdout, "other Claude Code config directories") {
		t.Errorf("uninstall with --config-dir still points to other folders:\n%s", removed.stdout)
	}

	nothing := run(t, "uninstall", "--config-dir", dir, "--yes")

	if nothing.code != 0 || !strings.Contains(nothing.stdout, "Nothing to remove.") {
		t.Errorf("second uninstall: code %d, stdout:\n%s", nothing.code, nothing.stdout)
	}
}

func TestInstall_AsksBeforeWriting(t *testing.T) {
	for _, answer := range []string{"n\n", "no\n", "\n", "", "maybe\n"} {
		t.Run(answer, func(t *testing.T) {
			home, dir := sandbox(t, ownerSettings)

			got := runWithInput(t, answer, "install", "--config-dir", dir)

			if got.code != 1 {
				t.Errorf("exit code = %d, want 1 when the answer is not yes", got.code)
			}
			if !strings.Contains(got.stdout, "Apply these changes? [y/N] ") {
				t.Errorf("stdout lacks the prompt:\n%s", got.stdout)
			}
			if readSettings(t, dir) != ownerSettings {
				t.Error("settings changed without a yes")
			}
			if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
				t.Errorf("Loadline home holds %q without a yes, want nothing beside the config", names)
			}
		})
	}
}

func TestInstall_AppliesOnYes(t *testing.T) {
	for _, answer := range []string{"y\n", "Y\n", "yes\n", "YES", " yes \r\n"} {
		t.Run(answer, func(t *testing.T) {
			_, dir := sandbox(t, ownerSettings)

			got := runWithInput(t, answer, "install", "--config-dir", dir)

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
			}
			if !gjson.Get(readSettings(t, dir), "hooks.Stop").Exists() {
				t.Error("the answer did not apply the changes")
			}
		})
	}
}

// editingAnswer answers yes to the prompt, but only after someone else has
// rewritten the settings file, as an editor might while the prompt waits.
type editingAnswer struct {
	path, settings string
	answered       bool
}

func (a *editingAnswer) Read(p []byte) (int, error) {
	if a.answered {
		return 0, io.EOF
	}
	a.answered = true
	if err := os.WriteFile(a.path, []byte(a.settings), 0o600); err != nil {
		return 0, err
	}
	return copy(p, "y\n"), nil
}

func TestInstall_RefusesWhenSettingsChangeDuringThePrompt(t *testing.T) {
	_, dir := sandbox(t, ownerSettings)
	const edited = `{"model": "sonnet"}`
	var stdout, stderr bytes.Buffer

	code := cli.Run(context.Background(), []string{"install", "--config-dir", dir}, console.IO{
		In:  &editingAnswer{path: filepath.Join(dir, "settings.json"), settings: edited},
		Out: &stdout,
		Err: &stderr,
	}, cli.SealedPlatform)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	want := "loadline: " + filepath.Join(dir, "settings.json") +
		": the settings file changed after it was read; nothing was written to it, so run the command again\n"
	if stderr.String() != want {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
	if got := readSettings(t, dir); got != edited {
		t.Errorf("settings = %s, want the other edit kept", got)
	}
	if names := filetest.Names(t, dir); !slices.Equal(names, []string{"settings.json"}) {
		t.Errorf("config dir holds %q, want no backup from a refused write", names)
	}
}

func TestInstall_RefusesInvalidJSON(t *testing.T) {
	home, dir := sandbox(t, `{"model": `)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 1 {
		t.Errorf("exit code = %d, want 1", got.code)
	}
	want := "loadline: " + filepath.Join(dir, "settings.json") + ": unusable settings file: it is not valid JSON\n"
	if got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}
	if readSettings(t, dir) != `{"model": ` {
		t.Error("an invalid settings file was rewritten")
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
		t.Errorf("Loadline home holds %q after a refusal, want nothing beside the config", names)
	}
}

func TestInstall_CreatesMissingSettings(t *testing.T) {
	_, dir := sandbox(t, "")

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	settings := readSettings(t, dir)
	if !gjson.Valid(settings) || !gjson.Get(settings, "hooks.SessionStart").Exists() {
		t.Errorf("created settings lack the hooks:\n%s", settings)
	}
	if names := filetest.Names(t, dir); !slices.Equal(names, []string{"settings.json"}) {
		t.Errorf("config dir holds %q, want only the new settings.json", names)
	}
}

func TestInstall_RefusesMissingConfigDir(t *testing.T) {
	home, dir := sandbox(t, "")
	missing := filepath.Join(dir, "typo")

	got := run(t, "install", "--config-dir", missing, "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, missing) {
		t.Errorf("code %d, stderr %q, want a failure naming %s", got.code, got.stderr, missing)
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
		t.Errorf("Loadline home holds %q after a refusal, want nothing beside the config", names)
	}
}

func TestInstall_WarnsAboutTheUsersOwnTelemetry(t *testing.T) {
	_, dir := sandbox(t, `{"env": {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4318"}}`)

	got := run(t, "install", "--config-dir", dir, "--dry-run")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "OTEL_EXPORTER_OTLP_ENDPOINT") || !strings.Contains(got.stderr, "per-model view will be unavailable") {
		t.Errorf("stderr = %q, want a warning about the user's telemetry", got.stderr)
	}
}

func TestErrorsAndWarnings_PrintNamesWithoutInvisibleCharacters(t *testing.T) {
	// folder returns a new one with a right-to-left override in its name, and
	// how it is printed.
	folder := func(t *testing.T) (path, printed string) {
		t.Helper()
		parent := t.TempDir()
		path = filepath.Join(parent, "ho\u202eme")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path, filepath.Join(parent, "home")
	}
	t.Run("an error", func(t *testing.T) {
		sandbox(t, "")
		dir, printed := folder(t)

		got := run(t, "install", "--config-dir", filepath.Join(dir, "typo"), "--yes")

		if want := "loadline: config dir " + filepath.Join(printed, "typo") + " does not exist\n"; got.code != 1 || got.stderr != want {
			t.Errorf("install = %d, stderr %+q; want 1 and %+q", got.code, got.stderr, want)
		}
	})
	t.Run("a warning", func(t *testing.T) {
		sandbox(t, "")
		dir, printed := folder(t)
		writeSettings(t, dir, `{"env": {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4318"}}`)

		got := run(t, "install", "--config-dir", dir, "--dry-run")

		if want := "loadline: warning: " + filepath.Join(printed, "settings.json") + ": "; got.code != 0 || !strings.HasPrefix(got.stderr, want) {
			t.Errorf("install = %d, stderr %+q; want 0 and %+q first", got.code, got.stderr, want)
		}
	})
	t.Run("a file that token rotate leaves as it was", func(t *testing.T) {
		rotateHome(t)
		noStarts(t)
		cli.SetElevated(t, true)
		dir, printed := folder(t)
		writeSettings(t, dir, `{}`)

		got := run(t, "token", "rotate", "--config-dir", dir)

		if want := "loadline: " + filepath.Join(printed, "settings.json") + ": it holds no header"; got.code != 1 || !strings.HasPrefix(got.stderr, want) {
			t.Errorf("token rotate = %d, stderr %+q; want 1 and %+q first", got.code, got.stderr, want)
		}
	})
}

// The names and the commands are the user's own, and the diff shows them as the file
// has them.
func TestUninstall_ListsEachChangeInOneLine(t *testing.T) {
	const command, event = `"command":"first\n\u001b[2Jsecond"`, `"Stop\nnow"`
	_, dir := sandbox(t, `{"hooks":{`+event+`:[{"hooks":[{"type":"command","command":"loadline","args":["hook"]}]}]},"statusLine":{"type":"command",`+command+`}}`)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}

	got := run(t, "uninstall", "--config-dir", dir, "--dry-run")

	if got.code != 0 || strings.Contains(got.stdout, "\x1b") {
		t.Errorf("uninstall = %d, stdout:\n%q\nwant 0 and nothing that acts on the terminal", got.code, got.stdout)
	}
	for _, want := range []string{"  hooks.Stop now ", "  first  [2Jsecond\n", event, command} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%q", want, got.stdout)
		}
	}
}

func TestInstall_EditsEveryConfigDir(t *testing.T) {
	_, first := sandbox(t, ownerSettings)
	second := t.TempDir()
	writeSettings(t, second, `{}`)

	got := run(t, "install", "--config-dir", first, "--config-dir", second, "--yes")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	for _, dir := range []string{first, second} {
		if !gjson.Get(readSettings(t, dir), "hooks.Stop").Exists() {
			t.Errorf("%s was not installed", dir)
		}
	}
}

func TestInstall_DefaultsToTheClaudeDirInHome(t *testing.T) {
	sandbox(t, "")
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	claudeDir := filepath.Join(userHome, ".claude")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSettings(t, claudeDir, `{}`)

	got := run(t, "install", "--dry-run")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	if want := "--- " + filepath.Join(claudeDir, "settings.json") + "\n"; !strings.Contains(got.stdout, want) {
		t.Errorf("stdout does not diff %s:\n%s", want, got.stdout)
	}
}

func TestInstall_PortFlag(t *testing.T) {
	_, dir := sandbox(t, `{}`)

	got := run(t, "install", "--config-dir", dir, "--dry-run", "--port", "9123")

	if got.code != 0 || !strings.Contains(got.stdout, "http://127.0.0.1:9123/v1/logs") {
		t.Errorf("code %d, stdout:\n%s\nwant the endpoint on port 9123", got.code, got.stdout)
	}

	for _, port := range []string{"80", "70000", "-1"} {
		if bad := run(t, "install", "--config-dir", dir, "--dry-run", "--port", port); bad.code != 2 {
			t.Errorf("--port %s: exit code = %d, want 2", port, bad.code)
		}
	}
}

func TestInstall_RejectsUnknownFlagsAndArguments(t *testing.T) {
	_, dir := sandbox(t, `{}`)

	for _, args := range [][]string{
		{"install", "--config-dir", dir, "--frobnicate"},
		{"install", "--config-dir", dir, "extra"},
		{"uninstall", "--config-dir", dir, "--port", "9123"},
	} {
		if got := run(t, args...); got.code != 2 {
			t.Errorf("%q: exit code = %d, want 2", args, got.code)
		}
	}
}

func TestUninstall_DryRunWritesNothing(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install: %s", got.stderr)
	}
	installed := readSettings(t, dir)
	token, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}

	got := run(t, "uninstall", "--config-dir", dir, "--dry-run")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got.code, got.stderr)
	}
	for _, want := range []string{"remove", "hooks.Stop", `-    "OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=****"`} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	if strings.Contains(got.stdout, string(token)) {
		t.Errorf("the output reveals the token:\n%s", got.stdout)
	}
	if readSettings(t, dir) != installed {
		t.Error("a dry run changed settings.json")
	}
}

func TestUninstall_MissingSettingsHasNothingToRemove(t *testing.T) {
	_, dir := sandbox(t, "")

	got := run(t, "uninstall", "--config-dir", dir, "--yes")

	if got.code != 0 || !strings.Contains(got.stdout, "Nothing to remove.") {
		t.Errorf("code %d, stdout:\n%s", got.code, got.stdout)
	}
	if names := filetest.Names(t, dir); len(names) != 0 {
		t.Errorf("uninstall created %q", names)
	}
}

// What the user changed by hand is theirs. But it uses a program that they are
// about to delete.
func TestUninstall_SaysWhereLoadlineStays(t *testing.T) {
	port := porttest.Free(t)
	telemetry := fmt.Sprintf(`"env":{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":"http://127.0.0.1:%d/v1/logs","OTEL_EXPORTER_OTLP_LOGS_HEADERS":"x-loadline-token=ab,team=red"}`, port)
	const (
		line  = `"statusLine":{"type":"command","command":"'loadline' tap | cat"}`
		hooks = `,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"loadline","args":["hook"]}]}]}`
	)
	stays := func(key, dir string) string {
		return "Loadline stays in " + key + " of " + filepath.Join(dir, "settings.json") + ". Take it out yourself before you delete the program.\n"
	}
	for name, tt := range map[string]struct {
		settings, left string
		flag           string
		ends           func(dir string) string
		anyDir         bool // no --config-dir
	}{
		"with nothing else": {"{" + line + "}", "{" + line + "}", "--yes", func(dir string) string {
			return "Nothing was removed.\n" + stays("statusLine.command", dir)
		}, false},
		"after a removal": {"{" + line + "," + telemetry + hooks + "}", "{" + line + "," + telemetry + "}", "--yes", func(dir string) string {
			return "\n" + stays("statusLine.command", dir) + stays("env.OTEL_EXPORTER_OTLP_LOGS_HEADERS", dir) + stays("env.OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", dir)
		}, false},
		"in a dry run": {"{" + line + hooks + "}", "{" + line + hooks + "}", "--dry-run", func(dir string) string {
			return "Dry run: nothing was written.\n" + stays("statusLine.command", dir)
		}, false},
		"with other folders to look at": {"{" + line + "}", "{" + line + "}", "--yes", func(dir string) string {
			return "or sessions there keep using Loadline.\n" + stays("statusLine.command", dir)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir := defaultClaudeDir(t, tt.settings)
			writeConfigPort(t, home, port)
			args := []string{"uninstall", tt.flag}
			if !tt.anyDir {
				args = append(args, "--config-dir", dir)
			}

			got := run(t, args...)

			if got.code != 0 || got.stderr != "" {
				t.Errorf("uninstall = %d, stderr %q; want 0 and none", got.code, got.stderr)
			}
			if want := tt.ends(dir); !strings.HasSuffix(got.stdout, want) || strings.Contains(got.stdout, "Nothing to remove.") {
				t.Errorf("stdout:\n%s\nwant it to end with\n%s", got.stdout, want)
			}
			if settings := readSettings(t, dir); settings != tt.left {
				t.Errorf("the settings are %s; want %s", settings, tt.left)
			}
		})
	}
}

func TestUninstall_WorksWithAConfigThatDoesNotLoad(t *testing.T) {
	const telemetry = `{"env":{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":"http://127.0.0.1:4321/v1/logs"`
	home, dir := sandbox(t, telemetry+`},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"loadline","args":["hook"]}]}]}}`)
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"port":4321,"no such key":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "uninstall", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "Loadline stays in env.OTEL_EXPORTER_OTLP_LOGS_ENDPOINT of ") {
		t.Errorf("uninstall = %d, stderr %q, stdout:\n%s\nwant 0, and the endpoint named by the port in the config", got.code, got.stderr, got.stdout)
	}
	if settings, want := readSettings(t, dir), telemetry+"}}"; settings != want {
		t.Errorf("the settings are %s; want %s", settings, want)
	}
}

// defaultClaudeDir points Loadline's own files at a sandbox and gives the
// environment a default `~/.claude` config dir holding settings, so a command
// run with no --config-dir finds it there. It returns the sandbox and that dir.
func defaultClaudeDir(t *testing.T, settings string) (home, claudeDir string) {
	t.Helper()

	home, _ = sandbox(t, "")
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	claudeDir = filepath.Join(userHome, ".claude")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSettings(t, claudeDir, settings)
	return home, claudeDir
}

// Every run that ends well points to them: a removal, a dry run, and one that
// finds nothing to remove.
func TestUninstall_WithoutConfigDirPointsToOtherFolders(t *testing.T) {
	const notice = "other Claude Code config directories"

	t.Run("removal", func(t *testing.T) {
		defaultClaudeDir(t, ownerSettings)
		if got := run(t, "install", "--yes"); got.code != 0 {
			t.Fatalf("install: %s", got.stderr)
		}

		got := run(t, "uninstall", "--yes")

		if got.code != 0 {
			t.Fatalf("uninstall exit code = %d, want 0; stderr: %s", got.code, got.stderr)
		}
		if !strings.Contains(got.stdout, notice) {
			t.Errorf("a removal does not point to the other folders:\n%s", got.stdout)
		}
	})

	t.Run("nothing to remove", func(t *testing.T) {
		defaultClaudeDir(t, `{}`)

		got := run(t, "uninstall", "--yes")

		if got.code != 0 || !strings.Contains(got.stdout, "Nothing to remove.") {
			t.Fatalf("code %d, stdout:\n%s", got.code, got.stdout)
		}
		if !strings.Contains(got.stdout, notice) {
			t.Errorf("a run with nothing to remove does not point to the other folders:\n%s", got.stdout)
		}
	})

	t.Run("dry run", func(t *testing.T) {
		defaultClaudeDir(t, ownerSettings)
		if got := run(t, "install", "--yes"); got.code != 0 {
			t.Fatalf("install: %s", got.stderr)
		}

		got := run(t, "uninstall", "--dry-run")

		if got.code != 0 || !strings.Contains(got.stdout, "Dry run") {
			t.Fatalf("code %d, stdout:\n%s", got.code, got.stdout)
		}
		if !strings.Contains(got.stdout, notice) {
			t.Errorf("a dry run does not point to the other folders:\n%s", got.stdout)
		}
	})

	t.Run("declined says nothing", func(t *testing.T) {
		defaultClaudeDir(t, ownerSettings)
		if got := run(t, "install", "--yes"); got.code != 0 {
			t.Fatalf("install: %s", got.stderr)
		}

		got := runWithInput(t, "n\n", "uninstall")

		if got.code != 1 || !strings.Contains(got.stdout, "None of this was done.") {
			t.Fatalf("code %d, stdout:\n%s", got.code, got.stdout)
		}
		if strings.Contains(got.stdout, notice) {
			t.Errorf("a declined uninstall still points to the other folders:\n%s", got.stdout)
		}
	})
}

func TestUninstall_OutputWriteErrorIsReportedOnce(t *testing.T) {
	_, dir := sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install: %s", got.stderr)
	}

	var stderr bytes.Buffer
	code := cli.Run(context.Background(), []string{"uninstall", "--config-dir", dir, "--yes"},
		console.IO{In: strings.NewReader(""), Out: failingWriter{}, Err: &stderr}, cli.SealedPlatform)

	if code != 1 {
		t.Errorf("exit code = %d, want 1 when the output cannot be written", code)
	}
	if n := strings.Count(stderr.String(), "write output"); n != 1 {
		t.Errorf("the write-output error appears %d times, want once:\n%s", n, stderr.String())
	}
}

// LOADLINE_HOME is the data directory itself, which install makes private
// with all it holds, so it must be a folder of Loadline's own.
func TestInstall_RefusesALoadlineHomeThatHoldsOtherThings(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	notes := filepath.Join(home, "notes.txt")
	if err := os.WriteFile(notes, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, "notes.txt, which is not Loadline's") ||
		!strings.Contains(got.stderr, "LOADLINE_HOME must be a folder of Loadline's own") {
		t.Errorf("install = %d, stderr %q; want 1 and the folder refused", got.code, got.stderr)
	}
	if settings := readSettings(t, dir); settings != ownerSettings {
		t.Errorf("install changed the settings although it refused:\n%s", settings)
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json", "notes.txt"}) {
		t.Errorf("LOADLINE_HOME holds %q after the refusal, want only the config and notes.txt", names)
	}
}

func TestInstall_MakesNoDataDirWithoutAYes(t *testing.T) {
	home := dataDirApart(t, t.TempDir())
	dir := t.TempDir()
	writeSettings(t, dir, ownerSettings)

	got := runWithInput(t, "n\n", "install", "--config-dir", dir)

	if got.code != 1 {
		t.Errorf("install = %d, want 1 when the answer is no", got.code)
	}
	if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("install made %s without a yes (%v)", home, err)
	}
}

// asideBinary puts, beside the binary install copies into home, one that an
// earlier upgrade moved aside, and returns its path.
func asideBinary(t *testing.T, home string) string {
	t.Helper()

	path := filepath.FromSlash(installedExe(home)) + ".old"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("a binary an upgrade replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// removedLine is what install says once it has removed the binary at path,
// which an upgrade moved aside.
func removedLine(path string) string {
	return "Removed " + filepath.Join("bin", filepath.Base(path)) + ", which an earlier upgrade replaced.\n"
}

// noteLine is what a dry run of install says of the binary at path, which
// an upgrade moved aside.
func noteLine(path string) string {
	return "Note: " + filepath.Join("bin", filepath.Base(path)) + ", left by an earlier upgrade, goes once nothing runs it.\n"
}

func TestInstall_DoesNotClaimToInstallWhenOnlyAsideBinariesGo(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install: %s", got.stderr)
	}
	aside := asideBinary(t, home)

	got := run(t, "install", "--config-dir", dir)

	want := "Already installed.\n" + removedLine(aside)
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("install = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, want)
	}
	if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there (%v)", aside, err)
	}
}

func TestInstall_RemovesAsideBinariesOnceItHasInstalled(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	aside := asideBinary(t, home)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Fatalf("install = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if want := removedLine(aside) + restartNotice + "\n"; !strings.HasSuffix(got.stdout, want) {
		t.Errorf("stdout does not end with %q:\n%s", want, got.stdout)
	}
	if n := strings.Count(got.stdout, filepath.Base(aside)); n != 1 {
		t.Errorf("stdout names %s %d times, want once, apart from the changes:\n%s", filepath.Base(aside), n, got.stdout)
	}
	if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there (%v)", aside, err)
	}
}

func TestInstall_DryRunNotesAsideBinariesOutsideTheChanges(t *testing.T) {
	for name, installed := range map[string]bool{"everything else up to date": true, "with changes": false} {
		t.Run(name, func(t *testing.T) {
			home, dir := sandbox(t, ownerSettings)
			if installed {
				if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
					t.Fatalf("install: %s", got.stderr)
				}
			}
			aside := asideBinary(t, home)

			got := run(t, "install", "--config-dir", dir, "--dry-run")

			if got.code != 0 || got.stderr != "" {
				t.Errorf("dry run = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
			}
			if installed {
				if want := "Already installed.\n" + noteLine(aside); got.stdout != want {
					t.Errorf("stdout = %q, want %q", got.stdout, want)
				}
			} else {
				if want := "Dry run: nothing was written.\n" + noteLine(aside); !strings.HasSuffix(got.stdout, want) {
					t.Errorf("stdout does not end with %q:\n%s", want, got.stdout)
				}
				if n := strings.Count(got.stdout, filepath.Base(aside)); n != 1 {
					t.Errorf("stdout names %s %d times, want once, apart from the changes:\n%s", filepath.Base(aside), n, got.stdout)
				}
			}
			if _, err := os.Lstat(aside); err != nil {
				t.Errorf("a dry run removed %s: %v", aside, err)
			}
		})
	}
}

func TestInstall_WarnsOfAsideBinariesItCannotHandleAndSucceeds(t *testing.T) {
	failure := errors.New("the disk is failing")
	for _, tc := range []struct {
		name      string
		installed bool
		args      []string
		says      string
		// tells is what install says of the binary an upgrade moved aside.
		tells func(path string) string
	}{
		{"installing", false, []string{"--yes"}, restartNotice, removedLine},
		{"already installed", true, nil, "Already installed.", removedLine},
		{"dry run", false, []string{"--dry-run"}, "Dry run: nothing was written.", noteLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := sandbox(t, ownerSettings)
			if tc.installed {
				if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
					t.Fatalf("install: %s", got.stderr)
				}
			}
			aside := asideBinary(t, home)
			cli.FailAsideHousekeeping(t, failure)

			got := run(t, append([]string{"install", "--config-dir", dir}, tc.args...)...)

			if want := "loadline: warning: " + failure.Error() + "\n"; got.code != 0 || got.stderr != want {
				t.Errorf("install = %d, stderr %q; want 0 and %q", got.code, got.stderr, want)
			}
			for _, want := range []string{tc.says, tc.tells(aside)} {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
				}
			}
		})
	}
}
