package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/waittest"
)

// refusedClaude is a claude that is there, and that Loadline refuses to run.
type refusedClaude struct {
	name       string
	claudePath string
	// windowsOnly marks what no other system refuses.
	windowsOnly bool
	// place puts the claude where the test's environment leads to it, and
	// returns its path.
	place func(t *testing.T) string
	// want is what the refusal says, for the file it is about.
	want func(claude string) string
}

var refusedClaudes = []refusedClaude{
	{
		name:       "a relative claudePath",
		claudePath: "bin/claude",
		place:      placeInWorkDir,
		want: func(string) string {
			return `claudePath is not an absolute path: "bin/claude"; ` +
				"set it in the Loadline config to the absolute path of claude, or leave it empty to use the claude on PATH"
		},
	},
	{
		name:       "a claude found through the working folder",
		claudePath: "",
		place:      placeInWorkDir,
		want: func(claude string) string {
			return "refused to run a claude found through the working folder: " + claude +
				"; set claudePath in the Loadline config to the absolute path of the claude to run"
		},
	},
	{
		name:        "a batch file that cmd.exe would misread",
		claudePath:  "",
		windowsOnly: true,
		place:       placeWhereCmdExeCutsThePath,
		want: func(claude string) string {
			return claude + " is a batch file, and cmd.exe would act on the '&' in its path; " +
				"set claudePath in the Loadline config to claude's own claude.exe, or have claude in a folder without that character"
		},
	},
}

// skipElsewhere skips the test where nothing refuses the claude.
func (r refusedClaude) skipElsewhere(t *testing.T) {
	t.Helper()
	if r.windowsOnly {
		skiptest.OnlyOn(t, "windows", "no other system runs batch files")
	}
}

// moveClaude moves a stand-in for claude that prints version to dir, which it
// creates, and returns its new path.
func moveClaude(t *testing.T, dir, version string) string {
	t.Helper()
	written := writeClaude(t, version)
	claude := filepath.Join(dir, filepath.Base(written))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(written, claude); err != nil {
		t.Fatal(err)
	}
	return claude
}

// placeInWorkDir makes the test's working folder one with a stand-in for
// claude in its bin folder, which PATH names by a relative entry and os/exec is
// told to take.
func placeInWorkDir(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	claude := moveClaude(t, filepath.Join(work, "bin"), "2.1.330 (Claude Code)")
	t.Chdir(work)
	t.Setenv("PATH", "bin")
	t.Setenv("GODEBUG", "execerrdot=0")
	return claude
}

// placeWhereCmdExeCutsThePath puts a stand-in for claude in a folder on PATH
// whose name cmd.exe cuts, and another in the working folder, where the rest
// of that path leads.
func placeWhereCmdExeCutsThePath(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	claude := moveClaude(t, filepath.Join(t.TempDir(), "loadline-cut&loadline-planted"), "2.1.330 (Claude Code)")
	moveClaude(t, filepath.Join(work, "loadline-planted"), "9.9.9 (Claude Code)")
	t.Chdir(work)
	t.Setenv("PATH", filepath.Dir(claude))
	return claude
}

// The server serves on without its polls, as it does with no claude at all,
// and its log says what to correct.
func TestServe_LogsWhyItRefusesAClaude(t *testing.T) {
	for _, tt := range refusedClaudes {
		t.Run(tt.name, func(t *testing.T) {
			tt.skipElsewhere(t)
			f := daemontest.New(t, cli.SealedPlatform, cli.Version)
			f.WriteConfig(fmt.Sprintf(`{"claudePath":%q}`, tt.claudePath))
			claude := tt.place(t)

			r := f.Start(func(o *daemon.Options) { o.Runner = nil })
			for _, failed := range []string{`msg="poll failed"`, `msg="probe failed"`} {
				waittest.For(t, "the log to say "+failed, func() bool { return strings.Contains(f.LogText(), failed) })
			}
			f.Hook(f.DefaultDir(), "s1", "SessionStart")

			if _, ok := daemontest.SessionByID(f.Snapshot(), domain.SessionID("s1")); !ok {
				t.Error("the dashboard does not show the session a hook reported")
			}
			r.Stop(t)
			// The log quotes the text as Go does, after what the server was
			// about to do.
			logged := ": " + strconv.Quote(tt.want(claude))[1:]
			for line := range strings.Lines(f.LogText()) {
				if strings.Contains(line, " failed\"") && !strings.Contains(line, logged) {
					t.Errorf("the log says\n%swant it to hold\n%s", line, logged)
				}
			}
		})
	}
}

func TestDoctor_SaysWhyItRefusesAClaude(t *testing.T) {
	for _, tt := range refusedClaudes {
		t.Run(tt.name, func(t *testing.T) {
			tt.skipElsewhere(t)
			home := t.TempDir()
			t.Setenv("LOADLINE_HOME", home)
			contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), tt.claudePath)
			if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := fsperm.Private(home); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			claude := tt.place(t)

			got := run(t, "doctor", "--config-dir", dir)

			line, _, _ := strings.Cut(got.stdout, "\n")
			if want := "✖ claude: " + tt.want(claude); got.code != 1 || line != want {
				t.Errorf("doctor = %d and\n%s\nwant 1 and\n%s", got.code, line, want)
			}
		})
	}
}
