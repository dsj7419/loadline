package fakeclaude_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

func TestMain(m *testing.M) {
	if fakeclaude.Invoked() {
		fakeclaude.Main()
	}
	hermetictest.StandIn()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}

// command returns the command that runs the stand-in at claude with args, in
// the test's environment with env added.
func command(t *testing.T, claude string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), claude, args...) //nolint:gosec // G204: the stand-in for claude, with the test's own arguments
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

func TestMain_ReportsWhatItWasGivenAndDoesWhatItIsAsked(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	args := []string{"-p", "", "fix the bug", `C:\x\`, "a\nb"}
	cmd := command(t, fakeclaude.Install(t, t.TempDir()), []string{
		fakeclaude.ReportVar + "=" + report,
		fakeclaude.StdoutVar + "=hello\n",
		fakeclaude.ReadStdinVar + "=1",
		fakeclaude.ExitVar + "=7",
		"CLAUDE_CONFIG_DIR=",
		"LOADLINE_ACCOUNT=B",
	}, args...)
	cmd.Stdin = strings.NewReader("typed\r\n\x00")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Fatalf("the stand-in ended with %v, want exit code 7; it said %q", err, stderr.String())
	}

	if stdout.String() != "hello\n" {
		t.Errorf("it printed %q, want %q", stdout.String(), "hello\n")
	}
	got := fakeclaude.ReadReport(t, report)
	if !slices.Equal(got.Args, args) {
		t.Errorf("it reports the arguments %q, want %q", got.Args, args)
	}
	if got.Stdin != "typed\r\n\x00" {
		t.Errorf("it reports the input %q, want what was typed", got.Stdin)
	}
	if got.PID != cmd.Process.Pid {
		t.Errorf("it reports process %d, want %d", got.PID, cmd.Process.Pid)
	}
	if !got.ConfigDirSet || got.ConfigDir != "" || !got.OverrideSet {
		t.Errorf("it reports %+v, want an empty CLAUDE_CONFIG_DIR and a LOADLINE_ACCOUNT, both set", got)
	}
	assertSameFolder(t, got.WorkDir, cmd.Dir)
}

// A test must be able to tell a variable that is not set from an empty one.
func TestMain_ReportsVariablesThatAreNotSet(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	cmd := command(t, fakeclaude.Install(t, t.TempDir()), []string{fakeclaude.ReportVar + "=" + report})
	cmd.Env = slices.DeleteFunc(cmd.Env, func(variable string) bool {
		return strings.HasPrefix(variable, "CLAUDE_CONFIG_DIR=")
	})

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the stand-in ended with %v, want exit code 0; it said %q", err, out)
	}

	if got := fakeclaude.ReadReport(t, report); got.ConfigDirSet || got.OverrideSet {
		t.Errorf("it reports %+v, want neither CLAUDE_CONFIG_DIR nor LOADLINE_ACCOUNT set", got)
	}
}

func TestMain_PrintsTheBytesOfAFile(t *testing.T) {
	const contents = "é\n\x00 no line end"
	file := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := command(t, fakeclaude.Install(t, t.TempDir()), []string{
		fakeclaude.ReportVar + "=" + filepath.Join(t.TempDir(), "report"),
		fakeclaude.StdoutVar + "=first\n",
		fakeclaude.StdoutFileVar + "=" + file,
	})

	if got, err := cmd.Output(); err != nil || string(got) != "first\n"+contents {
		t.Errorf("it printed %q (%v), want %q", got, err, "first\n"+contents)
	}
}

// A run of claude that no test meant has no report to write. It must still
// meet the stand-in that fails the test run, which this one takes no part of.
func TestInvoked_LeavesARunWithoutAReportToTheSeal(t *testing.T) {
	cmd := command(t, fakeclaude.Install(t, t.TempDir()), []string{fakeclaude.StdoutVar + "=hello"}, "--version")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()

	if exit, failed := errors.AsType[*exec.ExitError](err); !failed || exit.ExitCode() != 1 {
		t.Errorf("it ended with %v, want the failure of the sealed stand-in", err)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "which no test may run") {
		t.Errorf("it printed %q and said %q, want only the sealed stand-in's complaint", stdout.String(), stderr.String())
	}
}

// A command under test can run the sealed stand-in with this one's variables
// set, by handing on the environment that was meant for another claude. The
// seal must catch that run too. The copy here is made as Seal makes its own,
// but in another folder, where its record does not fail this test run.
func TestInvoked_LeavesACopyThatInstallDidNotMakeToTheSeal(t *testing.T) {
	dir := t.TempDir()
	sealed, err := hermetictest.CopyAsClaude(dir)
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "report")
	cmd := command(t, sealed, []string{fakeclaude.ReportVar + "=" + report, fakeclaude.StdoutVar + "=hello"}, "auth", "status")

	out, err := cmd.CombinedOutput()

	if exit, failed := errors.AsType[*exec.ExitError](err); !failed || exit.ExitCode() != 1 || !strings.Contains(string(out), "which no test may run") {
		t.Errorf("it ended with %v and said %q, want the failure of the sealed stand-in", err, out)
	}
	if calls, err := os.ReadFile(filepath.Join(dir, "calls.jsonl")); err != nil || !strings.Contains(string(calls), `["auth","status"]`) {
		t.Errorf("the seal's record holds %q (%v), want the run", calls, err)
	}
	if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it left a report: %v", err)
	}
}

// Code under test that runs claude twice, to ask it something first, say,
// must not pass for code that runs it once.
func TestMain_FailsASecondRunWithTheSameReport(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	report := filepath.Join(t.TempDir(), "report")
	env := []string{fakeclaude.ReportVar + "=" + report, fakeclaude.StdoutVar + "=hello"}
	if out, err := command(t, claude, env, "auth", "status").CombinedOutput(); err != nil {
		t.Fatalf("the first run ended with %v, want exit code 0; it said %q", err, out)
	}

	out, err := command(t, claude, env, "-p").CombinedOutput()

	assertSecondRun(t, string(out), err)
	if got := fakeclaude.ReadReport(t, report).Args; !slices.Equal(got, []string{"auth", "status"}) {
		t.Errorf("the report holds the arguments %q, want those of the first run", got)
	}
}

// The first run has the report from its start, long before it writes it. So of
// two at once one fails, however close they are.
func TestMain_FailsASecondRunBesideTheFirst(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	dir := t.TempDir()
	report, ready, stop := filepath.Join(dir, "report"), filepath.Join(dir, "ready"), filepath.Join(dir, "stop")
	first := command(t, claude, []string{
		fakeclaude.ReportVar + "=" + report, fakeclaude.ReadyVar + "=" + ready, fakeclaude.CountUntilVar + "=" + stop,
	})
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ready)

	out, secondErr := command(t, claude, []string{fakeclaude.ReportVar + "=" + report, fakeclaude.StdoutVar + "=hello"}).CombinedOutput()

	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err != nil {
		t.Errorf("the first run ended with %v, want exit code 0", err)
	}
	assertSecondRun(t, string(out), secondErr)
	if got := fakeclaude.ReadReport(t, report).PID; got != first.Process.Pid {
		t.Errorf("the report is that of process %d, want the first run's, %d", got, first.Process.Pid)
	}
}

// assertSecondRun checks that a run failed because its report is another's,
// before it did anything it was asked.
func assertSecondRun(t *testing.T, out string, err error) {
	t.Helper()
	if exit, failed := errors.AsType[*exec.ExitError](err); !failed || exit.ExitCode() != 1 {
		t.Errorf("the second run ended with %v, want exit code 1", err)
	}
	if !strings.HasPrefix(out, "stand-in for claude: ") || !strings.Contains(out, "another run") {
		t.Errorf("the second run said %q, want only that there was another", out)
	}
}

// The test binary itself is not the stand-in, whatever its environment.
func TestInvoked_IsFalseUnderAnotherName(t *testing.T) {
	t.Setenv(fakeclaude.ReportVar, filepath.Join(t.TempDir(), "report"))

	if fakeclaude.Invoked() {
		t.Error("the test binary takes itself for the stand-in")
	}
}

// What it was asked and could not do must fail the run, not pass for claude.
func TestMain_FailsWhenItCannotDoWhatItIsAsked(t *testing.T) {
	claude := fakeclaude.Install(t, t.TempDir())
	for name, env := range map[string]string{
		"an exit code that is no number":            fakeclaude.ExitVar + "=seven",
		"an exit code of more than 32 bits":         fakeclaude.ExitVar + "=0x100000000",
		"interrupts to count and no file to say so": fakeclaude.CountUntilVar + "=stop",
	} {
		t.Run(name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report")

			out, err := command(t, claude, []string{fakeclaude.ReportVar + "=" + report, env}).CombinedOutput()

			if exit, failed := errors.AsType[*exec.ExitError](err); !failed || exit.ExitCode() != 1 {
				t.Errorf("it ended with %v, want exit code 1", err)
			}
			if !strings.HasPrefix(string(out), "stand-in for claude: ") {
				t.Errorf("it said %q, want what went wrong", out)
			}
			if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("it left a report: %v", err)
			}
		})
	}
}

// waitFor waits for the file at path. The stand-in gives up by itself, so one
// that is not there by then never comes.
func waitFor(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(fakeclaude.CountLimit); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not there after %v", filepath.Base(path), fakeclaude.CountLimit)
		}
	}
}

// assertSameFolder checks that got names the folder want, which a temporary
// folder's path can do in more than one way.
func assertSameFolder(t *testing.T, got, want string) {
	t.Helper()
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatal(err)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Errorf("it ran in %s, want %s", got, want)
	}
}
