package accountcmd_test

import (
	"log/slog"
	"net"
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
	"github.com/dsj7419/loadline/internal/token"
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
			connections := usage.countConnections(t)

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
			if got := usage.countConnections(t) - connections; got != 1 {
				t.Errorf("start connected to the server %d times, want never", got-1)
			}
			usage.checkShown(t)
		})
	}
}

// usageServer is a running server that shows each account's usage.
type usageServer struct {
	// home is the LOADLINE_HOME that holds the server's token, its history and
	// a config that names its port.
	home string
	// url is where it listens, and connections how many it has taken there.
	url         string
	connections atomic.Int64
}

// countConnections returns how many connections the server has taken, with the
// one that this makes. It takes them in the order they are made, so when it
// answers that one it has taken every earlier one.
func (u *usageServer) countConnections(t *testing.T) int64 {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Close = true
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return u.connections.Load()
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
	accounts := map[domain.ConfigDir]domain.AccountConfig{}
	history := store.NewAsyncRecorder(db, slog.New(slog.DiscardHandler))
	for folder, used := range week {
		dir := config.ResolveConfigDir(filepath.Join(f.home, folder), f.home)
		accounts[dir] = domain.AccountConfig{Label: map[string]string{".claude-work": "Work", ".claude-team": "Team"}[folder]}
		limits := domain.Limits{SevenDay: &domain.Window{UsedPct: used, ResetsAt: now.Add(72 * time.Hour)}, ObservedAt: now}
		history.AccountChanged(domain.Account{Dir: dir, Limits: limits}, nil)
		history.LimitSampled(dir, limits)
	}
	if err := history.Close(t.Context()); err != nil || history.Errors() > 0 {
		t.Fatalf("write the history: %v, %d writes failed", err, history.Errors())
	}
	// The server shows what it reads back from the history, as after a restart.
	restored, _, err := db.Load(t.Context(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	state := tracker.New(time.Now, tracker.Config{Accounts: accounts}, nil)
	t.Cleanup(state.Close)
	state.Restore(restored)

	token, err := token.Ensure(paths.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewUnstartedServer(nil)
	addr, ok := listening.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("the server listens on %v, want a TCP address", listening.Listener.Addr())
	}
	f.port = addr.Port
	listening.Config.Handler = server.New(server.Deps{State: state, Token: token, Port: f.port}).Handler()
	listening.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			u.connections.Add(1)
		}
	}
	listening.Start()
	u.url = listening.URL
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
	before := u.connections.Load()

	got := run(t, "status")

	for _, row := range []string{`(?m)^Work +100% `, `(?m)^Team +5% `} {
		if !regexp.MustCompile(row).MatchString(got.stdout) {
			t.Errorf("status = %d, stderr %q, stdout\n%s\nwant a row like %s", got.code, got.stderr, got.stdout, row)
		}
	}
	if u.connections.Load() == before {
		t.Error("status did not connect to the server, so the count shows nothing")
	}
}
