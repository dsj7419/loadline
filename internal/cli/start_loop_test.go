package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
)

// leadsBack is what start says of the claude at path when it leads back to
// start.
func (f *startFixture) leadsBack(path string) string {
	return path + " leads back to loadline start; set claudePath in config.json to the real claude (config.json is " + f.configFile() + ")"
}

// Whoever has every claude go through loadline start, by a program with the
// name claude, has start find that program too.
func TestStart_AClaudeThatLeadsBackToStartIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		find func(f *startFixture, claude string)
	}{
		{"on PATH", func(f *startFixture, claude string) { f.env["PATH"] = filepath.Dir(claude) }},
		{"as claudePath", func(f *startFixture, claude string) { f.configure(map[string]any{"claudePath": claude}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			calls := filepath.Join(f.root, "calls")
			claude := f.claudeThatStarts(f.folder("wrapper"), calls)
			tc.find(f, claude)

			checkRefused(t, f.start(f.none, "-p", "fix the build"), 126, "loadline: "+f.leadsBack(claude)+"\n")

			if got := strings.Count(f.read(calls), "\n"); got != 10 {
				t.Errorf("claude ran %d times, want 10", got)
			}
		})
	}
}

// A session within a session, and one more within that, is nobody's mistake.
func TestStart_CountsTheStartsThatLedToIt(t *testing.T) {
	f := newStartFixture(t)
	for before, want := range map[string]string{
		"": "1", "0": "1", "1": "2", "9": "10",
		// None of these is a count that start has left.
		"11": "1", "-1": "1", "99999999999999999999": "1", "many": "1", "1.5": "1", "3x": "1",
	} {
		f.env["LOADLINE_STARTS"] = before
		for _, report := range []struct {
			dir, notice string
		}{{f.work, "loadline: account Work (Client work)\n"}, {f.none, ""}} {
			given := plain(report.dir)
			if report.dir == f.work {
				given = f.on(".claude-work", f.work)
			}
			given.Starts = want
			checkRan(t, f.start(report.dir), given, report.notice)
		}
	}

	f.env["LOADLINE_STARTS"] = "10"
	checkRefused(t, f.start(f.work), 126, "leads back to loadline start")

	// Loadline quotes only the beginning of what its own calls of claude said.
	f.configureBroken(map[string]any{"retentionDays": 0})
	got := f.start(f.work)
	checkRefused(t, got, 126, "leads back to loadline start")
	if strings.Contains(got.stderr, "warning") {
		t.Errorf("start said\n%s\nwant the refusal alone", got.stderr)
	}
}

// Loadline's own calls of claude are each for one account. A claude that leads
// back to start would have start choose another one, by the folder that the
// server works in.
func TestPoll_AClaudeThatLeadsBackToStartReachesNoOtherAccount(t *testing.T) {
	f := newStartFixture(t)
	calls := filepath.Join(f.root, "calls")
	claude := f.claudeThatStarts(f.folder("wrapper"), calls)
	f.configure(map[string]any{"claudePath": claude})
	// A session that start began can have started the server, from its folder.
	f.env["LOADLINE_STARTS"] = "1"
	for name, value := range f.env {
		t.Setenv(name, value)
	}
	t.Setenv(startPortVar, strconv.Itoa(f.port))
	t.Chdir(f.work)
	team := filepath.Join(f.home, ".claude-team")

	client := claudecli.Client{R: claudecli.Exec{Path: claude, DefaultDir: domain.ConfigDir(filepath.Join(f.home, ".claude"))}}
	_, err := client.Agents(t.Context(), domain.ConfigDir(team), time.Now())

	if want := "exit status 126: loadline: " + f.leadsBack(claude); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("the poll ended with\n%v\nwant\n%s", err, want)
	}
	if got := strings.Fields(f.read(calls)); len(got) != 1 || got[0] != "["+team+"]" {
		t.Errorf("claude ran for %q, want once for %s", got, team)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	doctor := f.run(exec.CommandContext(t.Context(), exe, "doctor"), asLoadline, f.work) //nolint:gosec // G204: the running test binary
	if want := "claude: failed: claude --version: exit status 126: loadline: " + f.leadsBack(claude); !strings.Contains(doctor.stdout, want) {
		t.Errorf("doctor printed\n%s\nwant a line with\n%s", doctor.stdout, want)
	}
}
