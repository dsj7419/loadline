package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
)

type result struct {
	code   int
	stdout string
	stderr string
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	return runIn(context.Background(), args...)
}

// runIn is run in ctx.
func runIn(ctx context.Context, args ...string) result {
	return runWith(ctx, cli.SealedPlatform, args...)
}

// runWith is runIn with a platform of the test's own, for a command whose port
// the test must choose.
func runWith(ctx context.Context, platform config.Platform, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := cli.Run(ctx, args, console.IO{
		In:  strings.NewReader(""),
		Out: &stdout,
		Err: &stderr,
	}, platform)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// noClaude points PATH at a folder with no claude, so a command that falls back
// on the defaults, whose claudePath is empty, finds none and runs no stand-in,
// as a run with the real claude gone would.
func noClaudeOnPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

// loadlineHome points LOADLINE_HOME at a new folder, with a config there that
// names a port nothing listens on and the stand-in claude, and returns the
// paths Loadline finds its files at there.
func loadlineHome(t *testing.T) config.Paths {
	t.Helper()
	t.Setenv("LOADLINE_HOME", t.TempDir())
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("find the paths in LOADLINE_HOME: %v", err)
	}
	hermetictest.WriteConfig(t, paths.ConfigFile, `{}`, porttest.Free(t))
	return paths
}

// dataDirApart points Loadline's data directory at parent/loadline, which it
// leaves for the test to make or not, and its config at a folder of its own
// holding a config that names a port nothing listens on and the stand-in
// claude: LOADLINE_HOME is unset, and the system's folders for state and for
// configuration name parent and that folder. A command whose data directory
// the test keeps absent then still never reads the default port. On macOS,
// where the two share a folder, LOADLINE_HOME names parent/loadline instead,
// with no config. It returns the data directory.
func dataDirApart(t *testing.T, parent string) string {
	t.Helper()
	dataDir := filepath.Join(parent, "loadline")
	configHome := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LOCALAPPDATA", parent)
		t.Setenv("APPDATA", configHome)
	case "darwin":
		t.Setenv("LOADLINE_HOME", dataDir)
		return dataDir
	default:
		t.Setenv("XDG_STATE_HOME", parent)
		t.Setenv("XDG_CONFIG_HOME", configHome)
	}
	t.Setenv("LOADLINE_HOME", "")
	paths, err := config.DefaultPaths()
	if err != nil || paths.DataDir != dataDir {
		t.Fatalf("DefaultPaths = %+v, %v; want the data directory %s", paths, err, dataDir)
	}
	if err := os.MkdirAll(filepath.Dir(paths.ConfigFile), 0o700); err != nil {
		t.Fatal(err)
	}
	hermetictest.WriteConfig(t, paths.ConfigFile, `{}`, porttest.Free(t))
	return dataDir
}

func setVersion(t *testing.T, version string) {
	t.Helper()

	previous := cli.Version
	cli.Version = version
	t.Cleanup(func() { cli.Version = previous })
}

func TestRun_Version(t *testing.T) {
	setVersion(t, "v1.2.3")

	got := run(t, "version")

	if got.code != 0 {
		t.Errorf("exit code = %d, want 0", got.code)
	}
	if want := "loadline v1.2.3\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}
}

func TestVersion_DefaultsToDev(t *testing.T) {
	if cli.Version != "dev" {
		t.Errorf("Version = %q, want %q", cli.Version, "dev")
	}
}

func TestRun_UnknownCommand(t *testing.T) {
	got := run(t, "frobnicate")

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2", got.code)
	}
	if !strings.Contains(got.stderr, `unknown command "frobnicate"`) {
		t.Errorf("stderr = %q, want it to name the unknown command", got.stderr)
	}
	if !strings.Contains(got.stderr, "Usage:") {
		t.Errorf("stderr = %q, want it to include usage", got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty", got.stdout)
	}
}

func TestRun_NoArguments(t *testing.T) {
	got := run(t)

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2", got.code)
	}
	if !strings.Contains(got.stderr, "Usage:") {
		t.Errorf("stderr = %q, want usage", got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty", got.stdout)
	}
}

func TestRun_Help(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		t.Run(arg, func(t *testing.T) {
			got := run(t, arg)

			if got.code != 0 {
				t.Errorf("exit code = %d, want 0", got.code)
			}
			if !strings.Contains(got.stdout, "Usage:") || !strings.Contains(got.stdout, "version") {
				t.Errorf("stdout = %q, want usage listing the version command", got.stdout)
			}
			if got.stderr != "" {
				t.Errorf("stderr = %q, want empty", got.stderr)
			}
		})
	}
}

func TestRun_HelpListsServeStatusAndStart(t *testing.T) {
	got := run(t, "help")

	for _, command := range []string{"\n  serve ", "\n  status ", "\n  start ", "\n  shell-init ", "\n  token "} {
		if !strings.Contains(got.stdout, command) {
			t.Errorf("usage %q does not list %q", got.stdout, strings.TrimSpace(command))
		}
	}
}

func TestRun_DispatchesServeAndStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	contents := fmt.Sprintf(`{"port":%d}`, porttest.Free(t))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	if got := run(t, "serve", "--port", "80"); got.code != 2 || !strings.Contains(got.stderr, "--port") {
		t.Errorf("serve --port 80 = %d, stderr %q; want serve's usage error", got.code, got.stderr)
	}
	if got := run(t, "status"); got.code != 1 || got.stderr != "loadline is not running\n" {
		t.Errorf("status = %d, stderr %q; want the status command's answer", got.code, got.stderr)
	}
}

const (
	editFlagsUsage = "  --config-dir dir\n    \tedit dir/settings.json; repeat for several Claude Code config dirs (default ~/.claude)\n" +
		"  --dry-run\n    \tshow the changes and write nothing\n"
	yesUsage = "  --yes\n    \tapply the changes without asking\n"
)

// commandUsages are what the commands say of how they are used. start is not
// among them: all its arguments are claude's.
var commandUsages = []struct {
	command []string
	usage   string
}{
	{[]string{"serve"}, "Usage: loadline serve [flags]\n\n" +
		"  --demo\n    \tserve a made-up machine instead of this one\n" +
		"  --no-open\n    \tdo not open the dashboard as the server starts\n" +
		"  --port port\n    \tlisten on port (default from the Loadline config)\n"},
	{[]string{"status"}, "Usage: loadline status\n"},
	{[]string{"open"}, "Usage: loadline open\n"},
	{[]string{"stop"}, "Usage: loadline stop [flags]\n\n" +
		"  --port port\n    \tstop the server on port (default from the Loadline config)\n"},
	{[]string{"install"}, "Usage: loadline install [flags]\n\n" + editFlagsUsage +
		"  --port port\n    \tsend telemetry to the dashboard on port (default from the Loadline config)\n" + yesUsage},
	{[]string{"uninstall"}, "Usage: loadline uninstall [flags]\n\n" + editFlagsUsage + yesUsage},
	{[]string{"token"}, "Usage: loadline token <command>\n\n" +
		"Commands:\n  rotate  Change the ingest token and end every dashboard sign-in\n\n" +
		"Run loadline token rotate -h for its flags.\n"},
	{[]string{"token", "rotate"}, "Usage: loadline token rotate [flags]\n\n" +
		"  --config-dir dir\n    \trotate the token in dir/settings.json; repeat for several Claude Code config dirs (default ~/.claude)\n"},
	{[]string{"doctor"}, "Usage: loadline doctor [flags]\n\n" +
		"  --config-dir dir\n    \tcheck dir/settings.json; repeat for several Claude Code config dirs (default ~/.claude)\n"},
	{[]string{"accounts"}, "Usage: loadline accounts <command>\n\n" +
		"Commands:\n" +
		"  add NAME     Set up ~/.claude-NAME as an account that shares ~/.claude, or finish or repair it\n" +
		"  list         List the accounts, what each is for and whether it shares ~/.claude\n" +
		"  remove NAME  Take ~/.claude-NAME apart from ~/.claude again; no file of yours is deleted\n\n" +
		"Run loadline accounts add -h for the flags of add, and the same with remove.\n"},
	{[]string{"accounts", "add"}, "Usage: loadline accounts add NAME [flags]\n\n" +
		"  --dry-run\n    \tshow the changes and write nothing\n" +
		"  --label name\n    \tthe name that config.json and the dashboard give the account (default NAME with a capital)\n" +
		"  --no-mcp\n    \tcopy no MCP servers\n" +
		"  --purpose text\n    \twhat the account is for, a text of up to 40 characters; a new account needs one\n" +
		yesUsage},
	{[]string{"accounts", "list"}, "Usage: loadline accounts list\n"},
	{[]string{"accounts", "remove"}, "Usage: loadline accounts remove NAME [flags]\n\n" +
		"  --dry-run\n    \tshow the changes and write nothing\n" + yesUsage},
	{[]string{"shell-init"}, "Usage: loadline shell-init bash|zsh\n"},
	{[]string{"version"}, "Usage: loadline version\n"},
}

func TestRun_HelpIsAnAnswer(t *testing.T) {
	loadlineHome(t)
	hook := "Usage: loadline hook\n\n" +
		"Forwards the Claude Code hook event on stdin to the Loadline server, and\n" +
		"prints nothing. Claude Code runs it: loadline install wires it in.\n"
	usages := append(slices.Clone(commandUsages), struct {
		command []string
		usage   string
	}{[]string{"hook"}, hook})
	for _, tc := range usages {
		for _, flag := range []string{"-h", "--help"} {
			got := run(t, append(slices.Clone(tc.command), flag)...)

			if want := (result{stdout: tc.usage}); got != want {
				t.Errorf("%q %s = %d, stderr %q, stdout\n%s\nwant 0 and\n%s", tc.command, flag, got.code, got.stderr, got.stdout, want.stdout)
			}
		}
	}
	for _, group := range []string{"token", "accounts"} {
		if got, want := run(t, group, "help"), run(t, group, "-h"); got != want {
			t.Errorf("%s help = %+v, want the same as for -h, %+v", group, got, want)
		}
	}
}

// hook and tap are not here: a wrong argument must not disturb the session.
func TestRun_AWrongArgumentIsAUsageError(t *testing.T) {
	loadlineHome(t)
	for _, tc := range commandUsages {
		says := "flag provided but not defined: --bogus\n"
		if slices.Contains([]string{"token", "accounts"}, strings.Join(tc.command, " ")) {
			says = "loadline " + tc.command[0] + ": unknown command \"--bogus\"\n\n"
		}
		got := run(t, append(slices.Clone(tc.command), "--bogus")...)

		if want := (result{code: 2, stderr: says + tc.usage}); got != want {
			t.Errorf("%q --bogus = %d, stdout %q, stderr\n%s\nwant 2 and\n%s", tc.command, got.code, got.stdout, got.stderr, want.stderr)
		}
	}
	for _, command := range []string{"status", "version", "open"} {
		want := result{code: 2, stderr: "loadline " + command + ": unexpected argument \"extra\"\nUsage: loadline " + command + "\n"}
		if got := run(t, command, "extra"); got != want {
			t.Errorf("%s extra = %+v, want %+v", command, got, want)
		}
	}
}

func TestRun_HelpListsTheCommandsInAColumnOfTheirOwn(t *testing.T) {
	_, list, _ := strings.Cut(run(t, "help").stdout, "Commands:\n")
	inColumn := regexp.MustCompile(`^  (\S+ {2,})\S`)
	widths := map[int]bool{}
	for line := range strings.Lines(list) {
		command := inColumn.FindStringSubmatch(line)
		if command == nil {
			t.Errorf("%q has no two blanks after the command", line)
			continue
		}
		widths[len(command[1])] = true
	}
	if len(widths) != 1 {
		t.Errorf("the descriptions do not begin in one column:\n%s", list)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestRun_StdoutWriteFailure(t *testing.T) {
	var stderr bytes.Buffer

	code := cli.Run(context.Background(), []string{"version"}, console.IO{
		In:  strings.NewReader(""),
		Out: failingWriter{},
		Err: &stderr,
	}, cli.SealedPlatform)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "broken pipe") {
		t.Errorf("stderr = %q, want it to report the write error", stderr.String())
	}
}

func TestRun_HelpListsHookAndTap(t *testing.T) {
	got := run(t, "help")

	for _, command := range []string{"hook", "tap"} {
		if !strings.Contains(got.stdout, "  "+command+" ") {
			t.Errorf("help %q does not list %s", got.stdout, command)
		}
	}
}
