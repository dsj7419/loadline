package accountsetup

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/hermetictest"
)

// typed is what claude gets on its standard input in these tests.
const typed = "fix é\r\nand 'this' too"

// The variables by which a direct call finds what a launcher finds by itself.
// cutOffVar names the file that the program cutOff makes.
const (
	directClaude   = "LOADLINE_TEST_CLAUDE"
	directSettings = "LOADLINE_TEST_SETTINGS"
	directDir      = "LOADLINE_TEST_DIR"
	cutOffVar      = "LOADLINE_TEST_CUT_OFF"
)

// installedIn makes home a home directory with a stand-in for claude in the
// folder of the native install, and has Plan and Apply set up the account name
// there, launchers and all.
func installedIn(t *testing.T, home, name string) Layout {
	t.Helper()
	fileAt(t, filepath.Join(home, ".claude", settingsName), "{}")
	bin := filepath.Join(home, ".local", "bin")
	folderAt(t, bin)
	if _, err := hermetictest.CopyAsClaude(bin); err != nil {
		t.Fatal(err)
	}
	l, err := NewLayout(home, name, bin, runtime.GOOS == "windows")
	if err != nil {
		t.Fatal(err)
	}
	mustApply(t, mustPlanSteps(t, l))
	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("planned again: %+v; want nothing", setup)
	}
	return l
}

// ran is what came of a command.
type ran struct {
	call
	code   int
	output string
	// cutOff says that what was cut off an argument ran as a command.
	cutOff bool
}

// run runs cmd in workDir, which starts claude once on the account in l, by
// whatever way, and has claude exit with code. Until then another account is
// the one in use.
func run(t *testing.T, l Layout, cmd *exec.Cmd, workDir string, code uint32) ran {
	t.Helper()
	got, started := try(t, l, cmd, workDir, code)
	if !started {
		t.Fatalf("claude did not run. %s ended with %d and said %q", cmd, got.code, got.output)
	}
	return got
}

// try is run for a cmd that may start no claude, and reports whether it did.
func try(t *testing.T, l Layout, cmd *exec.Cmd, workDir string, code uint32) (got ran, started bool) {
	t.Helper()
	claude := filepath.Join(l.Bin, "claude")
	if l.Windows {
		claude += ".exe"
	}
	files := t.TempDir()
	path, cutOff := filepath.Join(files, "call"), filepath.Join(files, "cut-off")
	cmd.Dir = workDir
	cmd.Stdin = strings.NewReader(typed)
	// Nothing of the test's own environment gets in but what the system needs,
	// so a failure can show all of it.
	cmd.Env = append(systemEnv(),
		"PATH="+strings.Join(append([]string{l.Bin}, systemPath()...), string(os.PathListSeparator)),
		"HOME="+l.Home, "USERPROFILE="+l.Home, "CLAUDE_CONFIG_DIR="+filepath.Join(l.Home, ".claude-other"),
		callVar+"="+path, exitVar+"="+strconv.FormatUint(uint64(code), 10), cutOffVar+"="+cutOff,
		directClaude+"="+claude, directSettings+"="+filepath.Join(l.Main, settingsName), directDir+"="+l.Folder,
		// Else a copy of a test binary with the race detector waits a second
		// before it exits.
		"GORACE=atexit_sleep_ms=0",
	)
	output, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		t.Fatalf("%s did not run: %v", cmd, err)
	}
	got = ran{code: cmd.ProcessState.ExitCode(), output: string(output)}
	if _, err := os.Stat(path); err != nil {
		return got, false
	}
	got.call = readCall(t, path)
	_, err = os.Stat(cutOff)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	got.cutOff = err == nil
	// Each run has files of its own. A shell keeps in _ what it ran last, and
	// in SHLVL how many of them there are.
	got.Env = slices.DeleteFunc(got.Env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains([]string{callVar, cutOffVar, "_", "SHLVL"}, name)
	})
	slices.Sort(got.Env)
	return got, true
}

// wantAsDirect checks that claude got through a launcher all that it got from a
// direct call: its arguments, environment, working folder and input. What came
// back has to be the same too.
func wantAsDirect(t *testing.T, launched, direct ran) {
	t.Helper()
	// One path to it can be written with a short name of a folder, the other
	// with the long one.
	first, err := os.Stat(launched.Exe)
	second, otherErr := os.Stat(direct.Exe)
	if err := errors.Join(err, otherErr); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(first, second) {
		t.Errorf("the launcher started %s; want %s", launched.Exe, direct.Exe)
	}
	if !slices.Equal(launched.Args, direct.Args) {
		t.Errorf("claude got the arguments\n%q\nwant\n%q", launched.Args, direct.Args)
	}
	if !slices.Equal(launched.Env, direct.Env) {
		t.Errorf("claude got the environment\n%q\nwant\n%q", launched.Env, direct.Env)
	}
	if launched.WorkDir != direct.WorkDir || launched.Stdin != direct.Stdin {
		t.Errorf("claude ran in %s and read %q; want %s and %q", launched.WorkDir, launched.Stdin, direct.WorkDir, direct.Stdin)
	}
	if launched.code != direct.code || launched.output != direct.output || launched.cutOff != direct.cutOff {
		t.Errorf("the launcher ended with %d, said %q and ran something else: %v; want %d, %q and %v",
			launched.code, launched.output, launched.cutOff, direct.code, direct.output, direct.cutOff)
	}
}

// wantOnAccount checks a call by the paths in l, in case the launcher and the
// direct call are wrong in the same way.
func wantOnAccount(t *testing.T, l Layout, got ran, args []string, code uint32) {
	t.Helper()
	if want := append([]string{"--settings", filepath.Join(l.Main, settingsName)}, args...); !slices.Equal(got.Args, want) {
		t.Errorf("claude got the arguments\n%q\nwant\n%q", got.Args, want)
	}
	if !slices.Contains(got.Env, "CLAUDE_CONFIG_DIR="+l.Folder) {
		t.Errorf("claude got the environment\n%q\nwant CLAUDE_CONFIG_DIR=%s in it", got.Env, l.Folder)
	}
	if got.Stdin != typed || uint32(got.code) != code || got.output != "" { //nolint:gosec // G115: an exit code has 32 bits
		t.Errorf("claude read %q, and the launcher ended with %d and said %q; want %q, %d and nothing", got.Stdin, got.code, got.output, typed, code)
	}
}

// withPlantedClaude returns a new folder with another claude in it, which no
// launcher may start.
func withPlantedClaude(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	if _, err := hermetictest.CopyAsClaude(folder); err != nil {
		t.Fatal(err)
	}
	return folder
}

// wantInstalled checks that the claude in l.Bin ran on the account in l with the
// argument x, and that its exit code 7 came back.
func wantInstalled(t *testing.T, l Layout, got ran) {
	t.Helper()
	wantOnAccount(t, l, got, []string{"x"}, 7)
	installed := filepath.Join(l.Bin, filepath.Base(got.Exe))
	first, err := os.Stat(got.Exe)
	second, otherErr := os.Stat(installed)
	if err := errors.Join(err, otherErr); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(first, second) {
		t.Errorf("the launcher started %s; want %s", got.Exe, installed)
	}
}

// In sh, on Windows that of Git Bash, a launcher passes everything on as it is.
func TestLaunchers_ShPassesOnWhatADirectCallDoes(t *testing.T) {
	l := installedIn(t, filepath.Join(t.TempDir(), shHomeName), "b")
	workDir := filepath.Join(t.TempDir(), "w & é (x)")
	folderAt(t, workDir)
	args := []string{
		"-p", "fix \"it\" & 'that'", "", "é ü", "%OS% $HOME ${HOME} $(x) `x` !x", `a\b\`, `\\`, "*", "a;b|c<d>e^f", "~", "#", "two\nlines", "--settings", "other.json",
	}
	for _, tt := range []struct {
		args []string
		code uint32
	}{{nil, 0}, {args, 7}, {args[:2], 255}} {
		session := func(line string) *exec.Cmd {
			for _, arg := range tt.args {
				line += " '" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
			}
			path := filepath.Join(t.TempDir(), "session")
			fileAt(t, path, line+"\n")
			return shell(t, path)
		}

		launched := run(t, l, session("claude-b"), workDir, tt.code)
		direct := run(t, l, session(`CLAUDE_CONFIG_DIR="$`+directDir+`" "$`+directClaude+`" --settings "$`+directSettings+`"`), workDir, tt.code)

		wantAsDirect(t, launched, direct)
		wantOnAccount(t, l, launched, tt.args, tt.code)
	}
}
