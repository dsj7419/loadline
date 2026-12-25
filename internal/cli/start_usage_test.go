package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/store"
	"github.com/dsj7419/loadline/internal/tracker"
)

// Which account a session runs on follows from its folder and the user's word
// alone. An account at its limit is started all the same, though the history
// and the running server both show another with plenty left.
func TestStart_ChoiceIgnoresUsage(t *testing.T) {
	for _, tc := range []struct {
		name, override string
		mapped         bool
		// want is what claude is given, and notice what start says of it.
		want   func(f *startFixture) fakeclaude.Report
		notice string
	}{
		{
			name: "a project's folder", mapped: true,
			want:   func(f *startFixture) fakeclaude.Report { return f.on(".claude-work", f.work) },
			notice: "loadline: account Work (Client work)\n",
		},
		{
			name: "a folder of no project",
			want: func(f *startFixture) fakeclaude.Report { return plain(f.none) },
		},
		{
			name: "a project's folder and the other account by name", mapped: true, override: "Team",
			want:   func(f *startFixture) fakeclaude.Report { return f.on(".claude-team", f.work) },
			notice: "loadline: account Team, from LOADLINE_ACCOUNT\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			dir := f.none
			if tc.mapped {
				dir = f.work
			}
			if tc.override != "" {
				f.env["LOADLINE_ACCOUNT"] = tc.override
			}
			usage := serveUsage(t, f, map[string]float64{".claude-work": 100, ".claude-team": 5})
			requests := usage.requests.Load()

			// Both have the same config, and the first has nothing else.
			withUsage := f.loadlineHome
			f.env["LOADLINE_HOME"] = f.folder("loadline without usage")
			f.write(filepath.Join(f.env["LOADLINE_HOME"], "config.json"), f.read(f.configFile()))
			without := f.start(dir)
			f.env["LOADLINE_HOME"] = withUsage
			with := f.start(dir)

			checkRan(t, without, tc.want(f), tc.notice)
			if !reflect.DeepEqual(with, without) {
				t.Errorf("with usage at hand, start ended as\n%+v, claude given %+v, want as without\n%+v, claude given %+v",
					with.result, with.claude, without.result, without.claude)
			}
			if got := usage.requests.Load(); got != requests {
				t.Errorf("start sent the server %d requests, want none", got-requests)
			}
			usage.checkShown(t)
		})
	}
}

// usageServer is a running server that shows each account's usage.
type usageServer struct {
	// home is the LOADLINE_HOME that holds the server's token, its history and
	// a config that names its port.
	home     string
	requests atomic.Int64
}

// serveUsage puts a history in f's LOADLINE_HOME in which each account, by the
// name of its folder, has used that much of its week, and serves it on the
// port that f's config then names.
func serveUsage(t *testing.T, f *startFixture, week map[string]float64) *usageServer {
	t.Helper()
	u := &usageServer{home: f.loadlineHome}
	t.Setenv("LOADLINE_HOME", u.home)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(t.Context(), paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	labels := map[domain.ConfigDir]string{}
	for folder, used := range week {
		dir := config.ResolveConfigDir(filepath.Join(f.home, folder), f.home)
		labels[dir] = map[string]string{".claude-work": "Work", ".claude-team": "Team"}[folder]
		limits := domain.Limits{SevenDay: &domain.Window{UsedPct: used, ResetsAt: now.Add(72 * time.Hour)}, ObservedAt: now}
		if err := db.UpsertAccount(t.Context(), domain.Account{Dir: dir, Limits: limits}); err != nil {
			t.Fatal(err)
		}
		if err := db.AddLimitSample(t.Context(), dir, limits); err != nil {
			t.Fatal(err)
		}
	}
	// The server shows what it reads back from the history, as after a restart.
	restored, _, err := db.Load(t.Context(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	state := tracker.New(time.Now, tracker.Config{Labels: labels}, nil)
	t.Cleanup(state.Close)
	state.Restore(restored)

	token, err := config.EnsureToken(paths.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewUnstartedServer(nil)
	f.port = portOf(t, listening.Listener.Addr())
	loadline := server.New(server.Deps{State: state, Token: token, Port: f.port}).Handler()
	listening.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.requests.Add(1)
		loadline.ServeHTTP(w, r)
	})
	listening.Start()
	t.Cleanup(listening.Close)
	f.configure(nil)
	return u
}

// checkShown checks that a command that does read usage finds it here: that
// loadline status asks the server and prints Work at its limit and Team far
// from it. Without that, a start that asks nothing would prove nothing.
func (u *usageServer) checkShown(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(u.home, "loadline.db")); err != nil {
		t.Errorf("there is no history to read: %v", err)
	}
	before := u.requests.Load()

	got := run(t, "status")

	for _, row := range []string{`(?m)^Work +100% `, `(?m)^Team +5% `} {
		if !regexp.MustCompile(row).MatchString(got.stdout) {
			t.Errorf("status = %d, stderr %q, stdout\n%s\nwant a row like %s", got.code, got.stderr, got.stdout, row)
		}
	}
	if u.requests.Load() == before {
		t.Error("status sent the server no request, so the count shows nothing")
	}
}
