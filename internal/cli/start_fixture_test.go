package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

const (
	// startPartVar names the part, one of startParts, that another process of
	// the test binary plays in place of running the tests.
	startPartVar = "LOADLINE_TEST_PART"
	// startPortVar is the port that process takes where a command would take
	// the default one.
	startPortVar = "LOADLINE_TEST_PORT"
	physicalVar  = "LOADLINE_TEST_PHYSICAL"
	typedVar     = "LOADLINE_TEST_TYPED"
)

const (
	// asLoadline is the part of loadline, run with the process's arguments.
	asLoadline = "loadline"
	// asInterrupted is that of a loadline that Ctrl+C reaches as it says which
	// account it chose, the last thing it does before it runs claude.
	asInterrupted = "interrupted"
	// asLostPhysical is that of a loadline that cannot find the path of its
	// folder without links, and asLost of one that finds no path at all.
	asLostPhysical = "lost physical folder"
	asLost         = "lost folder"
	// asMisled is that of a loadline that finds the paths in physicalVar and
	// typedVar for its folder, wherever they lead.
	asMisled = "misled"
	// asStuck is that of a loadline that Ctrl+C reaches as it looks for the
	// path of its folder without links, on a drive that never answers. For
	// asAnsweredLate the drive does answer, once loadline has ended.
	asStuck        = "a drive that never answers"
	asAnsweredLate = "a drive that answers late"
	// asRobbed is a loadline that has found claude, in the file that robbedVar
	// names, and says so just before the file goes.
	asRobbed  = "robbed of claude"
	robbedVar = "LOADLINE_TEST_ROBBED"
	// asWordy is a loadline with an argument more, of four million characters,
	// which no test could start it with.
	asWordy = "wordy"
	// waitedForDrive is the exit code of both when loadline does not end before
	// the drive answers.
	waitedForDrive = 119
)

// errLost is why a loadline does not find a path of its folder.
var errLost = errors.New("made-up fault of the drive")

// startParts are the parts a process of the test binary can play besides that
// of claude. Each returns the exit code.
var startParts = map[string]func() int{
	asLoadline: func() int { return loadline(context.Background(), os.Stderr) },
	asInterrupted: func() int {
		ctx, interrupt := context.WithCancel(context.Background())
		defer interrupt()
		return loadline(ctx, afterWrite{os.Stderr, interrupt})
	},
	asRobbed: func() int {
		return loadline(context.Background(), afterWrite{os.Stderr, func() { _ = os.Remove(os.Getenv(robbedVar)) }})
	},
	asWordy: func() int {
		os.Args = append(os.Args, strings.Repeat("a", 4_000_000))
		return loadline(context.Background(), os.Stderr)
	},
	asLostPhysical: func() int {
		defer cli.LosePhysicalWorkDir(errLost)()
		return loadline(context.Background(), os.Stderr)
	},
	asLost: func() int {
		defer cli.LosePhysicalWorkDir(errLost)()
		defer cli.LoseTypedWorkDir(errLost)()
		return loadline(context.Background(), os.Stderr)
	},
	asMisled: func() int {
		defer cli.SetWorkDirs(os.Getenv(physicalVar), os.Getenv(typedVar))()
		return loadline(context.Background(), os.Stderr)
	},
	asStuck: func() int { return interruptedAtTheDrive(nil) },
	asAnsweredLate: func() int {
		answer := make(chan struct{})
		code := interruptedAtTheDrive(answer)
		close(answer)
		// Whatever start left behind now goes on to its end.
		for goleak.Find() != nil {
			runtime.Gosched()
		}
		return code
	},
}

// interruptedAtTheDrive is loadline on a drive that answers when answer is
// closed, and Ctrl+C while it waits for that.
func interruptedAtTheDrive(answer <-chan struct{}) int {
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	cli.BeforePhysicalWorkDir(func() {
		interrupt()
		select {
		case <-answer:
		case <-time.After(fakeclaude.CountLimit):
			os.Exit(waitedForDrive)
		}
	})
	return loadline(ctx, os.Stderr)
}

func loadline(ctx context.Context, stderr io.Writer) int {
	return cli.Run(ctx, os.Args[1:], cli.IO{In: os.Stdin, Out: os.Stdout, Err: stderr}, cli.SealedPlatform)
}

// afterWrite calls then after each write.
type afterWrite struct {
	io.Writer
	then func()
}

func (w afterWrite) Write(p []byte) (int, error) {
	defer w.then()
	return w.Writer.Write(p)
}

// playStartPart returns at once, unless a test started this process to play a
// part. Then it plays it and ends the process.
func playStartPart() {
	play, found := startParts[os.Getenv(startPartVar)]
	if !found {
		return
	}
	port, err := strconv.Atoi(os.Getenv(startPortVar))
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s: %v\n", startPortVar, err)
		os.Exit(1)
	}
	cli.SealedPlatform = config.Platform{Port: port, Paths: config.DefaultPaths}
	os.Exit(play())
}

// startFixture is a computer with three accounts, Main, Work and Team, and a
// folder of a project for each. What runs on it finds one claude, a stand-in
// that reports what it was given, and nothing of the real computer.
type startFixture struct {
	t *testing.T
	// root is the real path of the folder that holds all the rest.
	root               string
	home, loadlineHome string
	// Folders of the projects of Work, Team and Main, and one of none.
	work, team, main, none string
	port                   int
	// env is the whole environment that a command gets, but for what run adds.
	env   map[string]string
	stdin string
}

func newStartFixture(t *testing.T) *startFixture {
	t.Helper()
	root, err := fsperm.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &startFixture{t: t, root: root, port: hermetictest.ClosedPort(t)}
	f.home, f.loadlineHome = f.folder("home"), f.folder("loadline")
	for _, account := range []string{".claude", ".claude-work", ".claude-team"} {
		f.folder("home", account)
	}
	f.write(f.settingsFile(), "{}")
	f.work, f.team = f.folder("srv", "acme", "harbor-api"), f.folder("srv", "example", "site")
	f.main, f.none = f.folder("srv", "notes"), f.folder("srv", "scratch")
	temp := f.folder("temp")
	f.env = map[string]string{
		"HOME": f.home, "USERPROFILE": f.home, "LOADLINE_HOME": f.loadlineHome,
		"TMP": temp, "TEMP": temp, "TMPDIR": temp,
		"PATH": filepath.Dir(claudeStandIn(t)),
		// Built with the race detector, a process would wait a second as it
		// exits for races in what still runs.
		"GORACE": "atexit_sleep_ms=0",
	}
	f.configure(nil)
	return f
}

// folder makes a folder below root and returns its path.
func (f *startFixture) folder(elem ...string) string {
	f.t.Helper()
	path := filepath.Join(append([]string{f.root}, elem...)...)
	if err := os.MkdirAll(path, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *startFixture) write(path, contents string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *startFixture) read(path string) string {
	f.t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(contents)
}

func (f *startFixture) remove(path string) {
	f.t.Helper()
	if err := os.RemoveAll(path); err != nil {
		f.t.Fatal(err)
	}
}

func (f *startFixture) configFile() string { return filepath.Join(f.loadlineHome, "config.json") }

// settingsFile is the settings file that the accounts share.
func (f *startFixture) settingsFile() string {
	return filepath.Join(f.home, ".claude", "settings.json")
}

// configure writes the config, with each key in changes in place of the
// fixture's own. An empty claudePath leaves claude to be found on PATH.
func (f *startFixture) configure(changes map[string]any) {
	f.t.Helper()
	hermetictest.WriteConfig(f.t, f.configFile(), f.settings(changes), f.port)
}

// configureBroken is configure for a config that does not load.
func (f *startFixture) configureBroken(changes map[string]any) {
	f.t.Helper()
	f.write(f.configFile(), f.settings(changes))
}

func (f *startFixture) settings(changes map[string]any) string {
	f.t.Helper()
	settings := map[string]any{
		"port":       f.port,
		"claudePath": "",
		"accounts": []map[string]string{
			{"configDir": "~/.claude", "label": "Main"},
			{"configDir": "~/.claude-work", "label": "Work", "purpose": "Client work"},
			{"configDir": "~/.claude-team", "label": "Team"},
		},
		"projects": []map[string]string{
			project(filepath.Join(f.root, "srv", "acme", "**"), "Work"),
			project(filepath.Join(f.root, "srv", "example", "**"), "Team"),
			project(f.main, "Main"),
		},
	}
	maps.Copy(settings, changes)
	encoded, err := json.Marshal(settings)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(encoded)
}

// project is an entry of the config's projects.
func project(path, account string) map[string]string {
	return map[string]string{"path": filepath.ToSlash(path), "account": account}
}

// started is how a start ended.
type started struct {
	result
	// claude is what claude was given, less its process ID, or nil when it did
	// not run.
	claude *fakeclaude.Report
}

// start runs loadline start with args in the folder dir.
func (f *startFixture) start(dir string, args ...string) started {
	f.t.Helper()
	return f.startAs(asLoadline, dir, args...)
}

// startAs is start with one of startParts in place of loadline.
func (f *startFixture) startAs(part, dir string, args ...string) started {
	f.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	//nolint:gosec // G204: the running test binary
	return f.run(exec.CommandContext(f.t.Context(), exe, append([]string{"start"}, args...)...), part, dir)
}

// run runs cmd in the folder dir with the fixture's environment. On Unix that
// has PWD too, as a shell sets it: the path the user went to dir by.
func (f *startFixture) run(cmd *exec.Cmd, part, dir string) started {
	f.t.Helper()
	reports := f.t.TempDir()
	env := map[string]string{
		startPartVar: part, startPortVar: strconv.Itoa(f.port),
		fakeclaude.ReportVar: filepath.Join(reports, "report"),
	}
	if runtime.GOOS != "windows" {
		env["PWD"] = dir
	}
	// Under -cover the test binary is coverage-instrumented, so the re-exec
	// child needs GOCOVERDIR or it warns to stderr, which the strict assertion
	// (every line begins "loadline: ") would reject.
	if testing.CoverMode() != "" {
		env["GOCOVERDIR"] = f.t.TempDir()
	}
	maps.Copy(env, f.env)
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(f.stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); cmd.ProcessState == nil {
		f.t.Fatalf("run %s: %v", cmd.Path, err)
	}

	got := started{result: result{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}}
	// Claude leaves a trace here as soon as it runs, and its report at the end.
	traces, err := os.ReadDir(reports)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(traces) > 0 {
		report := fakeclaude.ReadReport(f.t, env[fakeclaude.ReportVar])
		report.PID = 0
		got.claude = &report
	}
	return got
}

// plain is what claude is given when it runs in dir with args as it would
// without Loadline.
func plain(dir string, args ...string) fakeclaude.Report {
	return fakeclaude.Report{Args: args, WorkDir: dir, Starts: "1"}
}

// on is what claude is given when it runs in dir with args on the account that
// has the folder account in the home directory.
func (f *startFixture) on(account, dir string, args ...string) fakeclaude.Report {
	return fakeclaude.Report{
		Args:      append([]string{"--settings", f.settingsFile()}, args...),
		ConfigDir: filepath.Join(f.home, account), ConfigDirSet: true,
		WorkDir: dir, Starts: "1",
	}
}

// checkRan checks that claude ran once, that it was given want and that start
// said stderr and nothing else.
func checkRan(t *testing.T, got started, want fakeclaude.Report, stderr string) {
	t.Helper()
	if got.claude == nil {
		t.Fatalf("claude did not run; start ended with %d and said %q", got.code, got.stderr)
	}
	if !reflect.DeepEqual(*got.claude, want) {
		t.Errorf("claude was given\n%+v, want\n%+v", *got.claude, want)
	}
	if got.code != 0 || got.stdout != "" || got.stderr != stderr {
		t.Errorf("start ended with %d and printed %q, and on stderr\n%q, want 0, nothing, and\n%q", got.code, got.stdout, got.stderr, stderr)
	}
}

// checkRefused checks that start ended with code and did not run claude, and
// that it said each of reasons, and all it said on stderr, as Loadline's own.
func checkRefused(t *testing.T, got started, code int, reasons ...string) {
	t.Helper()
	if got.claude != nil {
		t.Errorf("claude ran, and was given %+v", *got.claude)
	}
	if got.code != code || got.stdout != "" {
		t.Errorf("start ended with %d and printed %q, want %d and nothing", got.code, got.stdout, code)
	}
	for _, reason := range reasons {
		if !strings.Contains(got.stderr, reason) {
			t.Errorf("start said\n%s\nwant %q in it", got.stderr, reason)
		}
	}
	foreign := func(line string) bool {
		return !strings.HasPrefix(line, "loadline: ") || !strings.HasSuffix(line, "\n")
	}
	if slices.ContainsFunc(slices.Collect(strings.Lines(got.stderr)), foreign) {
		t.Errorf("start said %q, want whole lines that begin with %q", got.stderr, "loadline: ")
	}
}

// checkAdvised checks that start refused with code and for reasons, and that it
// ends with advice, says where config.json is, and is short enough. Loadline
// quotes 512 bytes of what its own calls of claude said, and the advice is no
// use without its end.
func (f *startFixture) checkAdvised(got started, code int, advice string, reasons ...string) {
	f.t.Helper()
	checkRefused(f.t, got, code, append(reasons, advice+" (config.json is "+f.configFile()+")\n")...)

	const quoted, appData = 512, `C:\Users\somebody\AppData\Roaming`
	ordinary := strings.NewReplacer(f.loadlineHome, appData+`\loadline`, f.root, appData).Replace(got.stderr)
	if len(ordinary) > quoted {
		f.t.Errorf("start said %d bytes, want at most %d:\n%s", len(ordinary), quoted, ordinary)
	}
}

// skipButInCI skips the test on a computer that cannot run it. In CI, where
// nobody would notice that, the test fails.
func skipButInCI(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") == "true" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// claudeStandIn returns the path of the stand-in for claude that a start is
// meant to run. All the tests share it: each copy is as big as the test binary.
func claudeStandIn(t *testing.T) string {
	t.Helper()
	installClaude.Do(func() {
		dir, err := os.MkdirTemp("", "claude-")
		if err != nil {
			t.Fatal(err)
		}
		installedClaude = fakeclaude.Install(t, dir)
	})
	if installedClaude == "" {
		t.Fatal("another test could not install the stand-in for claude")
	}
	return installedClaude
}

var (
	installClaude   sync.Once
	installedClaude string
)
