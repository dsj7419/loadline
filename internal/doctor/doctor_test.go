package doctor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// linkFolder makes link a directory link to the folder target, after making
// target and the folder that is to hold link.
func linkFolder(t *testing.T, link, target string) {
	t.Helper()
	for _, dir := range []string{target, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fspermtest.LinkFolder(t, link, target)
}

const (
	token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	notFound      = "not found; install Claude Code, or set claudePath in the Loadline config"
	wrapperDetail = "the PowerShell wrapper starts a PowerShell process on every status refresh, which is slower " +
		"than the Git Bash pipe form; installing Git for Windows and running loadline install again avoids it"
)

var t0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// fakeState is the live state behind a real server: it shows the sessions a
// test gives it and ignores the events the server applies.
type fakeState struct {
	mu       sync.Mutex
	sessions []tracker.SessionView
}

func (s *fakeState) Apply(domain.Event)          {}
func (s *fakeState) RecordAPI(domain.APIRequest) {}

func (s *fakeState) Snapshot() tracker.View {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tracker.View{GeneratedAt: t0, Sessions: slices.Clone(s.sessions)}
}

func (s *fakeState) Subscribe() (<-chan tracker.View, func()) {
	return make(chan tracker.View), func() {}
}

// setSessions gives the state one session in each of states.
func (s *fakeState) setSessions(states ...domain.State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = nil
	for i, state := range states {
		s.sessions = append(s.sessions, tracker.SessionView{ID: domain.SessionID(fmt.Sprintf("s%d", i)), State: state})
	}
}

// world is an installation for the doctor to check: Loadline's token and
// binary, a Claude Code settings file wired to them, a Loadline server on a
// free loopback port with a clock of its own, and a claude of a supported
// version. The doctor reads the server's clock.
type world struct {
	t         *testing.T
	settings  string
	exe       string
	tokenFile string
	dataDir   string
	port      int
	clock     *clocktest.Clock
	state     *fakeState
	server    *server.Server
	listener  *httptest.Server
	http      *http.Client
	deps      doctor.Deps

	// healthDelay holds back the server's answers to /healthz.
	healthDelay atomic.Int64

	// problem and problemErr are what the doctor learns of the data
	// directory, and checked the dirs it asked about.
	problem    string
	problemErr error
	checked    []string

	// holder is the server the doctor learns holds the data directory, nil
	// for none, and holderAsked how often it asked.
	holder      *serverlock.Holder
	holderAsked int

	// replacesBinary says that install would replace the installed binary, and
	// notCompared why that cannot be told.
	replacesBinary bool
	notCompared    error
}

// newWorld returns a world whose server is made as edit says.
func newWorld(t *testing.T, edit ...func(*server.Deps)) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{
		t:         t,
		settings:  filepath.Join(dir, "claude", "settings.json"),
		exe:       filepath.ToSlash(filepath.Join(dir, "bin", "loadline.exe")),
		tokenFile: filepath.Join(dir, "token"),
		dataDir:   dir,
		clock:     clocktest.New(t0),
		state:     &fakeState{},
		http:      &http.Client{Transport: &http.Transport{Proxy: nil}},
	}
	t.Cleanup(w.http.CloseIdleConnections)
	w.write(w.tokenFile, token)
	w.write(filepath.FromSlash(w.exe), "the installed binary")
	// A real installed binary is executable; without the bit the binary check
	// fails on macOS and Linux.
	if err := os.Chmod(filepath.FromSlash(w.exe), 0o700); err != nil {
		t.Fatal(err)
	}

	w.listener = httptest.NewUnstartedServer(nil)
	addr, ok := w.listener.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", w.listener.Listener.Addr())
	}
	w.port = addr.Port
	served := server.Deps{State: w.state, Token: []byte(token), Port: w.port, Clock: w.clock.Now}
	for _, e := range edit {
		e(&served)
	}
	w.server = server.New(served)
	handler := w.server.Handler()
	w.listener.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Duration(w.healthDelay.Load())):
			}
		}
		handler.ServeHTTP(rw, r)
	})
	w.listener.Start()
	t.Cleanup(w.listener.Close)

	w.install(w.settings, `{}`, claudeshell.Bash)
	w.deps = doctor.Deps{
		SettingsFiles: []string{w.settings},
		Exe:           w.exe,
		Port:          w.port,
		Shell:         func([]byte) claudeshell.Shell { return claudeshell.Bash },
		Client:        serverclient.Client{BaseURL: wire.BaseURL(w.port), HTTP: w.http},
		ClaudeVersion: func(context.Context) (string, error) { return "2.1.330 (Claude Code)\n", nil },
		TokenFile:     w.tokenFile,
		DataDir:       w.dataDir,
		CheckDataDir: func(dir string) (string, error) {
			w.checked = append(w.checked, dir)
			return w.problem, w.problemErr
		},
		Holder: func() (serverlock.Holder, bool) {
			w.holderAsked++
			if w.holder == nil {
				return serverlock.Holder{}, false
			}
			return *w.holder, true
		},
		ReplacesBinary: func() (bool, error) { return w.replacesBinary, w.notCompared },
		Getenv:         func(string) string { return "" },
		IsFile:         func(string) bool { return false },
		WorkDir:        dir,
		Now:            w.clock.Now,
	}
	return w
}

func (w *world) write(path, contents string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(path string) []byte {
	w.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return data
}

// install writes settings to path as loadline install leaves them for shell.
func (w *world) install(path, settings string, shell claudeshell.Shell) {
	w.t.Helper()
	w.installWith(path, settings, install.Options{Exe: w.exe, Port: w.port, Token: token, Shell: shell})
}

func (w *world) installWith(path, settings string, o install.Options) {
	w.t.Helper()
	out, _, _, err := install.Plan([]byte(settings), o)
	if err != nil {
		w.t.Fatalf("Plan: %v", err)
	}
	w.write(path, string(out))
}

func (w *world) run() []doctor.Check {
	w.t.Helper()
	return doctor.Run(w.t.Context(), w.deps)
}

// The hear methods deliver one event of a feed to the server, which notes
// it at its clock's time.

func (w *world) hearHook() {
	w.t.Helper()
	w.send(wire.HookPath, protocol.KindHook, `{"session_id":"s0","hook_event_name":"Stop"}`)
}

func (w *world) hearStatus() {
	w.t.Helper()
	w.send(wire.StatusPath, protocol.KindStatus, `{"session_id":"s0"}`)
}

func (w *world) hearOTLP() {
	w.t.Helper()
	req, err := http.NewRequestWithContext(w.t.Context(), http.MethodPost,
		wire.BaseURL(w.port)+"/v1/logs", strings.NewReader(`{}`))
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Loadline-Token", token)
	resp, err := w.http.Do(req)
	if err != nil {
		w.t.Fatalf("post logs: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.t.Fatalf("post logs: %s", resp.Status)
	}
}

func (w *world) hearPoll() { w.server.NotePoll(w.clock.Now()) }

func (w *world) hearAll() {
	w.t.Helper()
	w.hearHook()
	w.hearStatus()
	w.hearOTLP()
	w.hearPoll()
}

func (w *world) send(path string, kind protocol.Kind, payload string) {
	w.t.Helper()
	id, err := protocol.NewEventID()
	if err != nil {
		w.t.Fatal(err)
	}
	env := protocol.Envelope{
		V: protocol.SchemaVersion, ID: id, Kind: kind, At: w.clock.Now(),
		ConfigDir: filepath.Dir(w.settings), Payload: json.RawMessage(payload),
	}
	client := serverclient.Client{BaseURL: wire.BaseURL(w.port), Token: []byte(token), HTTP: w.http}
	if err := client.Send(w.t.Context(), path, env); err != nil {
		w.t.Fatalf("send %s: %v", path, err)
	}
}

func assertChecks(t *testing.T, got, want []doctor.Check) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("checks:\n%swant:\n%s", list(got), list(want))
	}
}

func list(checks []doctor.Check) string {
	var b strings.Builder
	for _, c := range checks {
		fmt.Fprintf(&b, "  %v %s: %s\n", c.Status, c.Name, c.Detail)
	}
	return b.String()
}

// named returns the checks with one of names, in order.
func named(checks []doctor.Check, names ...string) []doctor.Check {
	return slices.DeleteFunc(slices.Clone(checks), func(c doctor.Check) bool { return !slices.Contains(names, c.Name) })
}

// fixed is a detail that does not depend on the world.
func fixed(detail string) func(*world) string { return func(*world) string { return detail } }

func feedChecks(checks []doctor.Check) []doctor.Check {
	return named(checks, "hook feed", "status line feed", "OpenTelemetry feed", "poll feed", "feeds")
}

// settingsChecks returns the checks of the settings files, which come
// between the token's and the binary's.
func settingsChecks(t *testing.T, checks []doctor.Check) []doctor.Check {
	t.Helper()
	token := slices.IndexFunc(checks, func(c doctor.Check) bool { return c.Name == "token" })
	binary := slices.IndexFunc(checks, func(c doctor.Check) bool { return c.Name == "binary" })
	if token < 0 || binary < token {
		t.Fatalf("checks:\n%swant the token's, then the settings', then the binary's", list(checks))
	}
	return checks[token+1 : binary]
}

func TestDoctor_AllGreen(t *testing.T) {
	w := newWorld(t)
	w.state.setSessions(domain.StateWorking, domain.StateEnded)
	w.hearAll()
	w.clock.Advance(time.Minute)

	got := w.run()

	assertChecks(t, got, []doctor.Check{
		{Name: "claude", Status: doctor.OK, Detail: "2.1.330"},
		{Name: "data directory", Status: doctor.OK, Detail: w.dataDir},
		{Name: "token", Status: doctor.OK, Detail: w.tokenFile},
		{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"},
		{Name: "binary", Status: doctor.OK, Detail: filepath.FromSlash(w.exe)},
		{Name: "server", Status: doctor.OK, Detail: "running at " + wire.BaseURL(w.port)},
		{Name: "hook feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
		{Name: "status line feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
		{Name: "OpenTelemetry feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
		{Name: "poll feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
	})
}

func TestDoctor_NotWired(t *testing.T) {
	const oldExe = "D:/old/loadline.exe"
	tests := []struct {
		name    string
		prepare func(w *world, path string)
		detail  func(w *world) string
	}{
		{
			name:    "no settings file",
			prepare: func(*world, string) {},
			detail:  fixed("not wired: the file does not exist; run loadline install"),
		},
		{
			// A junction stands in for the linked file on Windows. Install
			// refuses such a link, so it is not the first thing to run.
			name: "a link that leads nowhere",
			prepare: func(w *world, path string) {
				gone := filepath.Join(w.dataDir, "gone")
				linkFolder(w.t, path, gone)
				if err := os.Remove(gone); err != nil {
					w.t.Fatal(err)
				}
			},
			detail: func(w *world) string {
				return "not wired: the file is a link that leads nowhere (it points to " + filepath.Join(w.dataDir, "gone") +
					"); bring that file back or remove the link, then run loadline install"
			},
		},
		{
			name:    "never installed",
			prepare: func(w *world, path string) { w.write(path, `{"model": "opus"}`) },
			detail: fixed("not wired: install would change hooks.SessionStart, hooks.SessionEnd, hooks.UserPromptSubmit " +
				"and 18 more; run loadline install"),
		},
		{
			name:    "never installed, next to the user's own telemetry",
			prepare: func(w *world, path string) { w.write(path, `{"env": {"OTEL_LOGS_EXPORTER": "console"}}`) },
			detail: fixed("not wired: install would change hooks.SessionStart, hooks.SessionEnd, hooks.UserPromptSubmit " +
				"and 11 more; run loadline install; also, env already sets OTEL_LOGS_EXPORTER, so Loadline left " +
				"OpenTelemetry alone and the per-model view will be unavailable"),
		},
		{
			name: "installed for another port",
			prepare: func(w *world, path string) {
				w.installWith(path, `{}`, install.Options{Exe: w.exe, Port: w.port - 1, Token: token, Shell: claudeshell.Bash})
			},
			detail: fixed("not wired: install would change env.OTEL_EXPORTER_OTLP_LOGS_ENDPOINT; run loadline install"),
		},
		{
			name: "installed for another binary",
			prepare: func(w *world, path string) {
				w.installWith(path, `{}`, install.Options{Exe: oldExe, Port: w.port, Token: token, Shell: claudeshell.Bash})
			},
			detail: func(w *world) string {
				return "not wired: its hooks run " + oldExe + " instead of " + w.exe + "; install would change " +
					"hooks.SessionStart, hooks.SessionEnd, hooks.UserPromptSubmit and 11 more; run loadline install"
			},
		},
		{
			name:    "not JSON",
			prepare: func(w *world, path string) { w.write(path, `{"hooks": `) },
			detail:  fixed("unusable settings file: it is not valid JSON"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			other := filepath.Join(t.TempDir(), "settings.json")
			tt.prepare(w, other)
			w.deps.SettingsFiles = []string{w.settings, other}

			got := w.run()

			assertChecks(t, settingsChecks(t, got), []doctor.Check{
				{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"},
				{Name: "settings " + other, Status: doctor.Fail, Detail: tt.detail(w)},
			})
		})
	}
}

func TestDoctor_SkippedTelemetryWarns(t *testing.T) {
	w := newWorld(t)
	w.install(w.settings, `{"env": {"OTEL_LOGS_EXPORTER": "console"}}`, claudeshell.Bash)

	got := w.run()

	assertChecks(t, settingsChecks(t, got), []doctor.Check{{
		Name:   "settings " + w.settings,
		Status: doctor.Warn,
		Detail: "wired, but env already sets OTEL_LOGS_EXPORTER, so Loadline left OpenTelemetry alone " +
			"and the per-model view will be unavailable",
	}})
}

func TestDoctor_PowerShellWrapperWarns(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		want     []doctor.Check
	}{
		{
			name:     "around the user's own status line",
			settings: `{"statusLine": {"type": "command", "command": "my-status"}}`,
			want:     []doctor.Check{{Status: doctor.Warn, Detail: wrapperDetail}},
		},
		{
			name:     "printing its own status line",
			settings: `{}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.install(w.settings, tt.settings, claudeshell.PowerShell)
			w.deps.Shell = func([]byte) claudeshell.Shell { return claudeshell.PowerShell }

			got := w.run()

			want := []doctor.Check{{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"}}
			for _, c := range tt.want {
				c.Name = "status line " + w.settings
				want = append(want, c)
			}
			assertChecks(t, settingsChecks(t, got), want)
		})
	}
}

// Each file's own env can choose the shell, so each file must be judged by
// the shell its own bytes give.
func TestDoctor_DetectsTheShellOfEachFile(t *testing.T) {
	w := newWorld(t)
	own := `"statusLine": {"type": "command", "command": "my-status"}`
	powerShell := filepath.Join(t.TempDir(), "settings.json")
	w.install(powerShell, `{"model": "on-powershell", `+own+`}`, claudeshell.PowerShell)
	w.install(w.settings, `{`+own+`}`, claudeshell.Bash)
	w.deps.SettingsFiles = []string{powerShell, w.settings}
	var mu sync.Mutex
	var seen [][]byte
	w.deps.Shell = func(settings []byte) claudeshell.Shell {
		mu.Lock()
		seen = append(seen, slices.Clone(settings))
		mu.Unlock()
		if strings.Contains(string(settings), `"on-powershell"`) {
			return claudeshell.PowerShell
		}
		return claudeshell.Bash
	}

	got := w.run()

	assertChecks(t, settingsChecks(t, got), []doctor.Check{
		{Name: "settings " + powerShell, Status: doctor.OK, Detail: "wired"},
		{Name: "status line " + powerShell, Status: doctor.Warn, Detail: wrapperDetail},
		{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"},
	})
	mu.Lock()
	defer mu.Unlock()
	if want := [][]byte{w.read(powerShell), w.read(w.settings)}; !slices.EqualFunc(seen, want, bytes.Equal) {
		t.Errorf("Shell saw %q, want each file's contents once, in order: %q", seen, want)
	}
}

// Claude Code looks for git on PATH from each session's own working
// directory, so a relative PATH entry can lead each session to a different
// Git Bash, or to none, whatever install chose.
func TestDoctor_WarnsOfARelativeGitOnPath(t *testing.T) {
	const workDir = `D:\work`
	relativeGit := func(entry string) string {
		return "PATH holds " + entry + ", which may lead to a git (from this folder it does); that means a different " +
			"folder in each session's working directory, so Claude Code's shell may differ from the one install chose; " +
			"set CLAUDE_CODE_GIT_BASH_PATH"
	}
	tests := []struct {
		name     string
		settings string
		env      map[string]string
		files    []string
		// warned are the entries warned of, on Windows.
		warned []string
	}{
		{
			name:   "a root-relative entry that leads to a git",
			env:    map[string]string{"PATH": `C:\Windows;\cmd`},
			files:  []string{`D:\cmd\git.exe`},
			warned: []string{`\cmd`},
		},
		{
			name:   "two entries that lead to a git",
			env:    map[string]string{"PATH": `\cmd;C:\Windows;tools`},
			files:  []string{`D:\cmd\git.exe`, `D:\work\tools\git.exe`},
			warned: []string{`\cmd`, `tools`},
		},
		{
			name:     "an entry set in the settings file's env",
			settings: `{"env": {"PATH": "tools"}}`,
			env:      map[string]string{"PATH": `C:\Windows`},
			files:    []string{`D:\work\tools\git.exe`},
			warned:   []string{`tools`},
		},
		{
			name:  "a relative entry without a git",
			env:   map[string]string{"PATH": `tools`},
			files: []string{`D:\work\tools\bash.exe`},
		},
		{
			name:  "a git in an absolute entry only",
			env:   map[string]string{"PATH": `D:\Tools\Git\cmd`},
			files: []string{`D:\Tools\Git\cmd\git.exe`},
		},
		{
			// Claude Code stops at the first git it finds.
			name:  "a relative entry after the first git on PATH",
			env:   map[string]string{"PATH": `C:\Git\cmd;tools`},
			files: []string{`C:\Git\cmd\git.exe`, `D:\work\tools\git.exe`},
		},
		{
			name:  "CLAUDE_CODE_GIT_BASH_PATH naming an existing bash",
			env:   map[string]string{"PATH": `\cmd`, "CLAUDE_CODE_GIT_BASH_PATH": `E:\git\bin\bash.exe`},
			files: []string{`D:\cmd\git.exe`, `E:\git\bin\bash.exe`},
		},
		{
			name:     "CLAUDE_CODE_GIT_BASH_PATH naming an existing bash in the settings file's env",
			settings: `{"env": {"CLAUDE_CODE_GIT_BASH_PATH": "E:\\git\\bin\\bash.exe"}}`,
			env:      map[string]string{"PATH": `\cmd`},
			files:    []string{`D:\cmd\git.exe`, `E:\git\bin\bash.exe`},
		},
		{
			// Claude Code passes over a value that names no existing bash or
			// sh, and looks further.
			name:   "CLAUDE_CODE_GIT_BASH_PATH naming a missing file",
			env:    map[string]string{"PATH": `\cmd`, "CLAUDE_CODE_GIT_BASH_PATH": `E:\nowhere\bash.exe`},
			files:  []string{`D:\cmd\git.exe`},
			warned: []string{`\cmd`},
		},
		{
			name:   "CLAUDE_CODE_GIT_BASH_PATH naming another shell",
			env:    map[string]string{"PATH": `\cmd`, "CLAUDE_CODE_GIT_BASH_PATH": `E:\tools\zsh.exe`},
			files:  []string{`D:\cmd\git.exe`, `E:\tools\zsh.exe`},
			warned: []string{`\cmd`},
		},
		{
			name:  "Git Bash in Program Files, where Claude Code looks before PATH",
			env:   map[string]string{"PATH": `\cmd`},
			files: []string{`D:\cmd\git.exe`, `C:\Program Files\Git\bin\bash.exe`},
		},
		{
			name:  "Git Bash in Program Files (x86), where Claude Code looks before PATH",
			env:   map[string]string{"PATH": `\cmd`},
			files: []string{`D:\cmd\git.exe`, `C:\Program Files (x86)\Git\bin\bash.exe`},
		},
		{
			// Only the entry that PATH holds outside Git Bash too reaches a
			// Claude Code started from PowerShell, cmd or the Start menu.
			name: "in Git Bash, an entry that .bashrc put in front and one of the Windows PATH",
			env: map[string]string{
				"MSYSTEM": "MINGW64",
				"PATH":    `mine;C:\Git\mingw64\bin;C:\Git\usr\bin;tools;C:\Windows\System32;C:\Git\cmd`,
			},
			files: []string{
				`C:\Git\mingw64\bin\git.exe`, `C:\Git\usr\bin\msys-2.0.dll`, `C:\Git\cmd\git.exe`, `C:\Git\bin\bash.exe`,
				`D:\work\mine\git.exe`, `D:\work\tools\git.exe`,
			},
			warned: []string{`tools`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			settings := tt.settings
			if settings == "" {
				settings = `{}`
			}
			w.install(w.settings, settings, claudeshell.Bash)
			w.deps.Getenv = func(key string) string { return tt.env[key] }
			w.deps.IsFile = func(path string) bool { return slices.Contains(tt.files, path) }
			w.deps.WorkDir = workDir

			got := w.run()

			want := []doctor.Check{{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"}}
			// Claude Code looks for Git Bash on Windows only.
			if runtime.GOOS == "windows" {
				for _, entry := range tt.warned {
					want = append(want, doctor.Check{Name: "status line " + w.settings, Status: doctor.Warn, Detail: relativeGit(entry)})
				}
			}
			assertChecks(t, settingsChecks(t, got), want)
		})
	}
}

func TestDoctor_OldClaudeFails(t *testing.T) {
	tests := []struct {
		name   string
		output string
		err    error
		want   string
	}{
		{name: "an older patch", output: "2.1.326 (Claude Code)\n", want: "2.1.326 is older than 2.1.327; update Claude Code"},
		{name: "an older minor", output: "2.0.999 (Claude Code)\n", want: "2.0.999 is older than 2.1.327; update Claude Code"},
		{name: "an older major", output: "1.99.999\n", want: "1.99.999 is older than 2.1.327; update Claude Code"},
		{
			name:   "a pre-release of the oldest supported",
			output: "2.1.327-rc.1 (Claude Code)\n",
			want:   "2.1.327-rc.1 is older than 2.1.327; update Claude Code",
		},
		{
			name: "not on PATH",
			err:  fmt.Errorf("locate claude: %w", &exec.Error{Name: "claude", Err: exec.ErrNotFound}),
			want: notFound,
		},
		{
			name: "missing at its configured path",
			err:  fmt.Errorf("claude --version: %w", &fs.PathError{Op: "fork/exec", Path: "/opt/claude", Err: fs.ErrNotExist}),
			want: notFound,
		},
		{
			name: "a claudePath that is refused",
			err:  fmt.Errorf("%w: what to correct", claudecli.ErrRelativeClaudePath),
			want: "claudePath is not an absolute path: what to correct",
		},
		{
			name: "a claudePath that is a folder",
			err:  fmt.Errorf("%w: what to correct", claudecli.ErrFolderClaudePath),
			want: "claudePath is a folder: what to correct",
		},
		{
			name: "found through the working folder",
			err:  fmt.Errorf("%w: what to correct", claudecli.ErrClaudeInWorkDir),
			want: "refused to run a claude found through the working folder: what to correct",
		},
		{
			name: "a batch file that cmd.exe would misread",
			err:  fmt.Errorf("%w; what to correct", &batchfile.UnsafeError{Program: `C:\R&D\claude.cmd`, Arg: -1, Char: '&'}),
			want: `C:\R&D\claude.cmd is a batch file, and cmd.exe would act on the '&' in its path; what to correct`,
		},
		{name: "fails to run", err: errors.New("claude --version: exit status 3"), want: "failed: claude --version: exit status 3"},
		{name: "prints no version", output: "Claude Code\r\n", want: `claude --version printed "Claude Code", which holds no version`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.deps.ClaudeVersion = func(context.Context) (string, error) { return tt.output, tt.err }

			got := w.run()

			assertChecks(t, named(got, "claude"), []doctor.Check{{Name: "claude", Status: doctor.Fail, Detail: tt.want}})
		})
	}
}

func TestDoctor_SupportedClaudePasses(t *testing.T) {
	tests := []struct{ output, want string }{
		{output: "2.1.327 (Claude Code)\n", want: "2.1.327"},
		{output: "2.1.1000 (Claude Code)\n", want: "2.1.1000"},
		{output: "2.2.0\n", want: "2.2.0"},
		{output: "10.0.0\n", want: "10.0.0"},
		{output: "  2.1.330-beta.1 (Claude Code)\r\n", want: "2.1.330-beta.1"},
		{output: "2.1.328-rc.1\n", want: "2.1.328-rc.1"},
	}
	for _, tt := range tests {
		t.Run(tt.output, func(t *testing.T) {
			w := newWorld(t)
			w.deps.ClaudeVersion = func(context.Context) (string, error) { return tt.output, nil }

			got := w.run()

			assertChecks(t, named(got, "claude"), []doctor.Check{{Name: "claude", Status: doctor.OK, Detail: tt.want}})
		})
	}
}

func TestDoctor_TokenFileMustHoldAToken(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(w *world)
		want    func(w *world) string
	}{
		{
			name:    "missing",
			prepare: func(w *world) { w.deps.TokenFile = filepath.Join(filepath.Dir(w.tokenFile), "no-token") },
			want:    func(w *world) string { return w.deps.TokenFile + " does not exist; run loadline install" },
		},
		{
			name:    "malformed",
			prepare: func(w *world) { w.write(w.tokenFile, "not a token") },
			want: func(w *world) string {
				return "token file " + w.tokenFile + " does not hold 64 hex characters; delete it to generate a new token"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			tt.prepare(w)

			got := w.run()

			// Without the token, the settings cannot be shown to hold it and
			// the server will not answer the feed checks.
			assertChecks(t, named(got, "token", "settings "+w.settings, "feeds"), []doctor.Check{
				{Name: "token", Status: doctor.Fail, Detail: tt.want(w)},
				{
					Name:   "settings " + w.settings,
					Status: doctor.Fail,
					Detail: "not wired: install would change env.OTEL_EXPORTER_OTLP_LOGS_HEADERS; run loadline install",
				},
				{Name: "feeds", Status: doctor.Fail, Detail: "cannot be checked without the token file"},
			})
		})
	}
}

// A server started before the token file was replaced holds the old token,
// and only a restart makes it read the new one.
func TestDoctor_ServerWithAnotherTokenFails(t *testing.T) {
	w := newWorld(t)
	w.write(w.tokenFile, strings.Repeat("ab", 32))

	got := w.run()

	assertChecks(t, feedChecks(got), []doctor.Check{{
		Name:   "feeds",
		Status: doctor.Fail,
		Detail: "cannot be checked: the server holds a different token than " + w.tokenFile + "; restart it",
	}})
}

func TestDoctor_MissingBinaryFails(t *testing.T) {
	w := newWorld(t)
	if err := os.Remove(filepath.FromSlash(w.exe)); err != nil {
		t.Fatal(err)
	}

	got := w.run()

	assertChecks(t, named(got, "binary"), []doctor.Check{{
		Name:   "binary",
		Status: doctor.Fail,
		Detail: filepath.FromSlash(w.exe) + " does not exist; run loadline install",
	}})
}

// A session runs the installed binary, whatever loadline the user typed.
func TestDoctor_WarnsUnlessTheInstalledBinaryIsThisOne(t *testing.T) {
	for name, tt := range map[string]struct {
		replaces    bool
		notCompared error
		says        string
	}{
		"another one":                 {replaces: true, says: "%s is another version than this loadline; loadline install replaces it with this one, 0.2.0"},
		"one that cannot be compared": {notCompared: errors.New("made-up fault"), says: "cannot be compared with this loadline: made-up fault"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.deps.Version = "0.2.0"
			w.replacesBinary, w.notCompared = tt.replaces, tt.notCompared
			detail := strings.ReplaceAll(tt.says, "%s", filepath.FromSlash(w.exe))

			got := w.run()

			assertChecks(t, named(got, "binary"), []doctor.Check{{Name: "binary", Status: doctor.Warn, Detail: detail}})
		})
	}
}

// The server of a loadline that is not the installed one may refuse to start,
// and says then to run loadline install, as the binary's line does.
func TestDoctor_AdvisesNoServeWhileAnotherBinaryIsInstalled(t *testing.T) {
	const session = "the next Claude Code session starts it"
	for name, tt := range map[string]struct {
		edit func(w *world)
		want string
	}{
		"this one":                    {edit: func(*world) {}, want: session + ", or run loadline serve"},
		"another one":                 {edit: func(w *world) { w.replacesBinary = true }, want: session},
		"one that cannot be compared": {edit: func(w *world) { w.notCompared = errors.New("made-up fault") }, want: session},
		"one in a folder that keeps the user out": {edit: func(w *world) {
			fspermtest.LockOut(w.t, filepath.Dir(filepath.FromSlash(w.exe)))
			w.notCompared = fs.ErrPermission
		}, want: session},
		"none": {edit: func(w *world) {
			filetest.Remove(w.t, filepath.FromSlash(w.exe))
			w.replacesBinary = true
		}, want: session + ", or run loadline serve"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.listener.Close()
			tt.edit(w)

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name: "server", Status: doctor.Fail, Detail: "no Loadline server answers at " + wire.BaseURL(w.port) + "; " + tt.want,
			}})
		})
	}
}

func TestDoctor_FeedStaleWarns(t *testing.T) {
	w := newWorld(t)
	w.state.setSessions(domain.StateIdle, domain.StateWorking)
	w.hearHook()
	w.clock.Advance(time.Minute)
	w.hearPoll()
	w.clock.Advance(9 * time.Minute)
	w.hearStatus()
	w.clock.Advance(time.Minute)

	got := w.run()

	assertChecks(t, feedChecks(got), []doctor.Check{
		{Name: "hook feed", Status: doctor.Warn, Detail: "last seen 11m0s ago, while sessions are active"},
		{Name: "status line feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
		{Name: "OpenTelemetry feed", Status: doctor.Warn, Detail: "not seen since the server started, while sessions are active"},
		{Name: "poll feed", Status: doctor.OK, Detail: "last seen 10m0s ago"},
	})
}

func TestDoctor_StaleFeedsAreFineWithoutActiveSessions(t *testing.T) {
	w := newWorld(t)
	w.state.setSessions(domain.StateIdle, domain.StateNeedsYou, domain.StateError, domain.StateParked, domain.StateEnded)
	w.hearHook()
	w.clock.Advance(11 * time.Minute)
	w.hearPoll()
	w.clock.Advance(time.Minute)

	got := w.run()

	assertChecks(t, feedChecks(got), []doctor.Check{
		{Name: "hook feed", Status: doctor.OK, Detail: "no active sessions"},
		{Name: "status line feed", Status: doctor.OK, Detail: "no active sessions"},
		{Name: "OpenTelemetry feed", Status: doctor.OK, Detail: "no active sessions"},
		{Name: "poll feed", Status: doctor.OK, Detail: "last seen 1m0s ago"},
	})
}

// Only a session that is starting, working or compacting sends events, so
// only such a session makes a quiet feed a warning. One that waits for the
// user may stay quiet for as long as the user is away.
func TestDoctor_OnlyActiveSessionsMakeAQuietFeedStale(t *testing.T) {
	stale := doctor.Check{Name: "hook feed", Status: doctor.Warn, Detail: "last seen 11m0s ago, while sessions are active"}
	quiet := doctor.Check{Name: "hook feed", Status: doctor.OK, Detail: "no active sessions"}
	for state, want := range map[domain.State]doctor.Check{
		domain.StateStarting:   stale,
		domain.StateWorking:    stale,
		domain.StateCompacting: stale,
		domain.StateIdle:       quiet,
		domain.StateNeedsYou:   quiet,
		domain.StateError:      quiet,
		domain.StateParked:     quiet,
		domain.StateEnded:      quiet,
	} {
		t.Run(state.String(), func(t *testing.T) {
			w := newWorld(t)
			w.state.setSessions(state)
			w.hearHook()
			w.clock.Advance(11 * time.Minute)

			got := w.run()

			assertChecks(t, named(got, "hook feed"), []doctor.Check{want})
		})
	}
}

// The doctor is off the hot path, so it gives a busy server longer to answer
// than a hook would.
func TestDoctor_WaitsForASlowServer(t *testing.T) {
	w := newWorld(t)
	w.healthDelay.Store(int64(500 * time.Millisecond))

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{
		{Name: "server", Status: doctor.OK, Detail: "running at " + wire.BaseURL(w.port)},
	})
}

// serving makes a world's server one of version.
func serving(version string) func(*server.Deps) {
	return func(d *server.Deps) { d.Version = version }
}

// A server that an upgrade did not stop runs on from the binary it started
// from. It works, so the doctor warns, and goes on to read its feeds. Install
// hands it over when the lock's file records it as holding the history on
// the configured port, however it got that port.
func TestDoctor_WarnsWhenTheServerRunsAnotherVersion(t *testing.T) {
	for name, given := range map[string]bool{"on the port the config names": false, "given that port with serve --port": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, serving("0.1.1"))
			w.deps.Version = "0.2.0"
			w.holder = &serverlock.Holder{Port: w.port, PID: os.Getpid(), PortGiven: given}

			got := w.run()

			assertChecks(t, named(got, "server", "poll feed"), []doctor.Check{
				{
					Name:   "server",
					Status: doctor.Warn,
					Detail: "running at " + wire.BaseURL(w.port) + ", on 0.1.1, not this loadline's 0.2.0: run loadline install to hand the server over",
				},
				{Name: "poll feed", Status: doctor.OK, Detail: "no active sessions"},
			})
		})
	}
}

// afterStop is what the doctor says happens once the user has stopped what
// has the configured port, in the words of stop, for each holder of the
// history: with none, a session starts the server, named starts. While one on another port holds
// the history, none starts, and the doctor says what makes way.
func afterStop(stop, starts string) map[string]struct {
	holder *serverlock.Holder
	says   func(w *world) string
} {
	return map[string]struct {
		holder *serverlock.Holder
		says   func(w *world) string
	}{
		"nobody holds the history": {says: fixed(stop + ", and a running session starts " + starts)},
		"a serve --port server holds the history": {
			holder: &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true},
			says: func(w *world) string {
				return stop + fmt.Sprintf("; the server on port 4242, started with serve --port, holds the data directory, "+
					"so none starts on port %d while it runs: run loadline stop --port 4242", w.port)
			},
		},
		"a server from before a port change holds the history": {
			holder: &serverlock.Holder{Port: 4242, PID: os.Getpid()},
			says: func(w *world) string {
				return stop + fmt.Sprintf("; the server on port 4242, from before the port changed, holds the data directory: "+
					"run loadline install, which moves it to port %d or says what to do instead", w.port)
			},
		},
	}
}

// stopOrEnd and orAnotherPort are the doctor's words around what a stop of a
// server of another version leads to. A server of 0.1.0 cannot be asked to
// stop, and one of another installation refuses.
const (
	stopOrEnd     = "run loadline stop, which stops it or says how to end it"
	orAnotherPort = "; if stop says that it belongs to another installation, set another port in the config, then run loadline install again"
)

// Without a record on the configured port, install cannot tell a server of
// another version from an old demo or from another installation's, and
// leaves it running. The doctor doesn't send the user there for nothing.
func TestDoctor_SaysWhenInstallLeavesAServerOfAnotherVersionRunning(t *testing.T) {
	for name, tt := range afterStop(stopOrEnd, "the new one") {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, serving("0.1.1"))
			w.deps.Version = "0.2.0"
			w.holder = tt.holder

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Warn,
				Detail: "running at " + wire.BaseURL(w.port) + ", on 0.1.1, not this loadline's 0.2.0: loadline install leaves it running, " +
					"as it may be a demo, or belong to another installation; to replace it, " + tt.says(w) + orAnotherPort,
			}})
		})
	}
}

// Install hands over whatever server is on the configured port once it has
// replaced the installed binary. Until it has, a session would only start the
// old version again, so the doctor sends the user to install, not to stop. A
// server of 0.1.0 cannot be asked to stop, so it promises no hand-over.
func TestDoctor_SendsTheUserToInstallWhenItWouldReplaceTheBinary(t *testing.T) {
	for _, version := range []string{"0.1.0", "0.1.1\x1b[2K"} {
		t.Run(serverclient.ShownVersion(version), func(t *testing.T) {
			w := newWorld(t, serving(version))
			w.deps.Version = "0.2.0"
			w.replacesBinary = true

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Warn,
				Detail: fmt.Sprintf("running at %s, on %s, not this loadline's 0.2.0: "+
					"run loadline install, which hands the server over or says what to do instead",
					wire.BaseURL(w.port), serverclient.ShownVersion(version)),
			}})
		})
	}
}

// While a server on another port holds the history, install leaves the one on
// the configured port alone, whether or not it replaces the binary.
func TestDoctor_SaysThatInstallLeavesAServerRunningThoughItWouldReplaceTheBinary(t *testing.T) {
	w := newWorld(t, serving("0.1.1"))
	w.deps.Version = "0.2.0"
	w.replacesBinary = true
	w.holder = &serverlock.Holder{Port: 4242, PID: os.Getpid()}

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{{
		Name:   "server",
		Status: doctor.Warn,
		Detail: fmt.Sprintf("running at %s, on 0.1.1, not this loadline's 0.2.0: loadline install leaves it running, "+
			"as it may be a demo, or belong to another installation; to replace it, "+stopOrEnd+"; the server on port 4242, "+
			"from before the port changed, holds the data directory: run loadline install, which moves it to port %d or says what to do instead"+orAnotherPort,
			wire.BaseURL(w.port), w.port),
	}})
}

// servePortHolds is what the doctor says of a server that was started with
// serve --port 4242 and holds the history.
func servePortHolds(w *world) string {
	return fmt.Sprintf("the server on port 4242, started with serve --port, holds the data directory, "+
		"so none starts on port %d while it runs: run loadline stop --port 4242", w.port)
}

// A server with another token refuses install and stop alike. The doctor
// learns it as it reads the feeds, and one run doesn't say in one line that
// install hands the server over, and in the next that it holds another token.
func TestDoctor_SaysThatAServerWithAnotherTokenIsLeftRunning(t *testing.T) {
	const left = "loadline install and loadline stop leave it running, as it holds a different token than this installation's: end its process if it is yours, "
	const orAnotherPort = "or set another port in the config, then run loadline install again"
	for name, tt := range map[string]struct {
		demo, replaces bool
		holder         func(w *world) *serverlock.Holder
		found          string
		// way is the way out. No other port makes way for a server while this
		// one holds the history.
		way func(w *world) string
	}{
		"a server that holds the history": {
			holder: func(w *world) *serverlock.Holder { return &serverlock.Holder{Port: w.port, PID: os.Getpid()} },
			found:  "running at %s, on 0.1.1, not this loadline's 0.2.0: ",
			way:    fixed("then run loadline install again"),
		},
		"with a new binary to install": {
			replaces: true,
			found:    "running at %s, on 0.1.1, not this loadline's 0.2.0: ",
			way:      fixed(orAnotherPort),
		},
		"beside a server from before a port change": {
			holder: func(*world) *serverlock.Holder { return &serverlock.Holder{Port: 4242, PID: os.Getpid()} },
			found:  "running at %s, on 0.1.1, not this loadline's 0.2.0: ",
			way:    fixed(orAnotherPort),
		},
		"beside a serve --port server": {
			holder: func(*world) *serverlock.Holder {
				return &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true}
			},
			found: "running at %s, on 0.1.1, not this loadline's 0.2.0: ",
			way:   func(w *world) string { return orAnotherPort + "; " + servePortHolds(w) },
		},
		"a demo": {demo: true, found: "a demo answers at %s, so no server can start there: ", way: fixed(orAnotherPort)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, serving("0.1.1"), func(d *server.Deps) { d.Demo = tt.demo })
			w.deps.Version = "0.2.0"
			w.replacesBinary = tt.replaces
			if tt.holder != nil {
				w.holder = tt.holder(w)
			}
			w.write(w.tokenFile, strings.Repeat("ab", 32))

			got := w.run()

			assertChecks(t, named(got, "server", "feeds"), []doctor.Check{
				{Name: "server", Status: doctor.Warn, Detail: fmt.Sprintf(tt.found, wire.BaseURL(w.port)) + left + tt.way(w)},
				{
					Name:   "feeds",
					Status: doctor.Fail,
					Detail: "cannot be checked: the server holds a different token than " + w.tokenFile + "; restart it",
				},
			})
		})
	}
}

// Without the token file, or a clear answer, the doctor cannot learn whether
// the server takes the installation's token, and promises no hand-over.
func TestDoctor_PromisesNoHandOverWithoutKnowingThatTheTokenIsTaken(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, w *world){
		"no token file": func(t *testing.T, w *world) {
			t.Helper()
			if err := os.Remove(w.tokenFile); err != nil {
				t.Fatal(err)
			}
		},
		"no clear answer": func(t *testing.T, w *world) {
			t.Helper()
			failing := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/healthz" {
					http.Error(rw, "failed", http.StatusInternalServerError)
					return
				}
				_, _ = rw.Write([]byte(`{"app":"loadline","version":"0.1.1"}`))
			}))
			t.Cleanup(failing.Close)
			w.deps.Client.BaseURL = failing.URL
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, serving("0.1.1"))
			w.deps.Version = "0.2.0"
			w.holder = &serverlock.Holder{Port: w.port, PID: os.Getpid()}
			edit(t, w)

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Warn,
				Detail: "running at " + w.deps.Client.BaseURL + ", on 0.1.1, not this loadline's 0.2.0: " +
					"run loadline install, which hands the server over or says what to do instead",
			}})
		})
	}
}

// Install puts right a data directory that lets others in, and may hand the
// server over then. Whether it will is in a record that the doctor doesn't
// read there.
func TestDoctor_DoesNotSayWhatInstallDoesWhileTheDataDirectoryFailsItsCheck(t *testing.T) {
	w := newWorld(t, serving("0.1.1"))
	w.deps.Version = "0.2.0"
	w.problem = w.dataDir + " is not private; run loadline install"
	w.holder = &serverlock.Holder{Port: w.port, PID: os.Getpid()}

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{{
		Name:   "server",
		Status: doctor.Warn,
		Detail: "running at " + wire.BaseURL(w.port) + ", on 0.1.1, not this loadline's 0.2.0: fix the data directory first, then run loadline doctor again",
	}})
	if w.holderAsked != 0 {
		t.Errorf("the doctor asked %d times who holds the data directory, want never", w.holderAsked)
	}
}

func TestDoctor_PassesAServerOfItsOwnVersion(t *testing.T) {
	w := newWorld(t, serving("0.2.0"))
	w.deps.Version = "0.2.0"

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{
		{Name: "server", Status: doctor.OK, Detail: "running at " + wire.BaseURL(w.port)},
	})
}

// Whatever answers on the port names its version, and could put words or
// terminal sequences of its own in the doctor's line. Install leaves a server
// alone whose version Loadline could not have, whatever the lock's file says.
func TestDoctor_ShowsAnOddVersionAsAnotherVersion(t *testing.T) {
	w := newWorld(t, serving("0.1.1\x1b[2K"))
	w.deps.Version = "0.2.0"
	w.holder = &serverlock.Holder{Port: w.port, PID: os.Getpid()}

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{{
		Name:   "server",
		Status: doctor.Warn,
		Detail: "running at " + wire.BaseURL(w.port) + ", on another version, not this loadline's 0.2.0: loadline install leaves it running, " +
			"as it may be a demo, or belong to another installation; to replace it, " + stopOrEnd + ", and a running session starts the new one" + orAnotherPort,
	}})
}

// No session shows up in a demo, and none can start the server while the
// demo has its port.
func TestDoctor_WarnsOfADemoOnTheConfiguredPort(t *testing.T) {
	for _, version := range []string{"0.2.0", "0.1.9"} {
		for name, tt := range afterStop("run loadline stop", "the server") {
			t.Run(version+", "+name, func(t *testing.T) {
				w := newWorld(t, serving(version), func(d *server.Deps) { d.Demo = true })
				w.deps.Version = "0.2.0"
				w.holder = tt.holder

				got := w.run()

				assertChecks(t, named(got, "server"), []doctor.Check{{
					Name:   "server",
					Status: doctor.Warn,
					Detail: "a demo answers at " + wire.BaseURL(w.port) + ", so no server can start there: " + tt.says(w),
				}})
			})
		}
	}
}

func TestDoctor_ServerDownFailsButOtherChecksRun(t *testing.T) {
	w := newWorld(t)
	w.listener.Close()

	got := w.run()

	url := wire.BaseURL(w.port)
	assertChecks(t, got, []doctor.Check{
		{Name: "claude", Status: doctor.OK, Detail: "2.1.330"},
		{Name: "data directory", Status: doctor.OK, Detail: w.dataDir},
		{Name: "token", Status: doctor.OK, Detail: w.tokenFile},
		{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"},
		{Name: "binary", Status: doctor.OK, Detail: filepath.FromSlash(w.exe)},
		{
			Name:   "server",
			Status: doctor.Fail,
			Detail: "no Loadline server answers at " + url + "; the next Claude Code session starts it, or run loadline serve",
		},
		{Name: "feeds", Status: doctor.Fail, Detail: "cannot be checked while the server is down"},
	})
}

// One server at a time holds the data directory. While one on another port
// does, neither a session nor loadline serve starts one on the configured
// port, so the doctor names that one, and what makes way for the configured
// port: install moves a server a port change left behind, and leaves alone
// one started with serve --port.
func TestDoctor_NamesTheHolderOfTheDataDirectoryOnAnotherPort(t *testing.T) {
	const elsewhere = 4242
	tests := []struct {
		name   string
		holder func(w *world) *serverlock.Holder
		want   func(w *world) string
	}{
		{
			name: "started with serve --port",
			holder: func(*world) *serverlock.Holder {
				return &serverlock.Holder{Port: elsewhere, PID: os.Getpid(), PortGiven: true}
			},
			want: func(w *world) string {
				return fmt.Sprintf("the server on port 4242, started with serve --port, holds the data directory, "+
					"so none starts on port %d while it runs: run loadline stop --port 4242", w.port)
			},
		},
		{
			name:   "from before a port change",
			holder: func(*world) *serverlock.Holder { return &serverlock.Holder{Port: elsewhere, PID: os.Getpid()} },
			want: func(w *world) string {
				return fmt.Sprintf("the server on port 4242, from before the port changed, holds the data directory: "+
					"run loadline install, which moves it to port %d or says what to do instead", w.port)
			},
		},
		{
			// It is starting, stopping or too busy to answer.
			name:   "on the configured port",
			holder: func(w *world) *serverlock.Holder { return &serverlock.Holder{Port: w.port, PID: os.Getpid()} },
			want:   fixed("the next Claude Code session starts it, or run loadline serve"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.listener.Close()
			w.holder = tt.holder(w)

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Fail,
				Detail: "no Loadline server answers at " + wire.BaseURL(w.port) + "; " + tt.want(w),
			}})
		})
	}
}

// While another program answers on the configured port, no session starts a
// server there and install moves none, so the doctor names that program.
func TestDoctor_NamesAnotherProgramOnTheConfiguredPort(t *testing.T) {
	const makeWay = ": stop that program or set another port in the config, then run loadline install again"
	for name, tt := range map[string]struct {
		holder *serverlock.Holder
		// held names the holder, and ends says what ends it where install
		// leaves it running.
		held string
		ends func(w *world) string
	}{
		"nobody holds the history": {},
		"a serve --port server holds the history": {
			holder: &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true},
			ends:   servePortHolds,
		},
		"a server from before a port change holds the history": {
			holder: &serverlock.Holder{Port: 4242, PID: os.Getpid()},
			held:   ", and the server on port 4242, from before the port changed, holds the data directory",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.holder = tt.holder
			other := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(other.Close)
			w.deps.Client.BaseURL = other.URL
			ends := ""
			if tt.ends != nil {
				ends = "; " + tt.ends(w)
			}

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Fail,
				Detail: fmt.Sprintf("no Loadline server answers at %s; another program has the configured port %d, so no server can start there", other.URL, w.port) +
					tt.held + makeWay + ends,
			}})
		})
	}
}

// When no port could be read from the config, Port is the default, and the
// config may name another. The doctor calls it neither the configured port nor
// one that no server can start on.
func TestDoctor_CallsAGuessedPortTheDefault(t *testing.T) {
	w := newWorld(t)
	w.deps.ConfigBroken, w.deps.PortGuessed = true, true
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	w.deps.Client.BaseURL = other.URL

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{{
		Name:   "server",
		Status: doctor.Fail,
		Detail: fmt.Sprintf("no Loadline server answers at %s; another program has the default port %d, and the config, which cannot be read, may name another: "+
			"fix the config first, then run loadline doctor again", other.URL, w.port),
	}})
}

// Neither the server nor install runs with a config that does not load, so the
// doctor sends nobody to one. A server started with serve --port is still
// loadline stop --port's to end.
func TestDoctor_PromisesNoServerWhileTheConfigDoesNotLoad(t *testing.T) {
	const untilThen = "no server starts until the config is put right"
	moved := &serverlock.Holder{Port: 4242, PID: os.Getpid()}
	chosen := &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true}
	for name, tt := range map[string]struct {
		otherProgram bool
		holder       *serverlock.Holder
		want         func(w *world) string
	}{
		"nothing on the port":                {want: fixed(untilThen)},
		"a server from before a port change": {holder: moved, want: fixed(untilThen)},
		"a serve --port server":              {holder: chosen, want: func(w *world) string { return untilThen + "; " + servePortHolds(w) }},
		"another program":                    {otherProgram: true, want: programThen(untilThen)},
		"another program and a moved server": {otherProgram: true, holder: moved, want: programThen(untilThen)},
		"another program and serve --port": {otherProgram: true, holder: chosen, want: func(w *world) string {
			return programThen(untilThen)(w) + "; " + servePortHolds(w)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.listener.Close()
			w.deps.ConfigBroken, w.holder = true, tt.holder
			if tt.otherProgram {
				other := httptest.NewServer(http.NotFoundHandler())
				t.Cleanup(other.Close)
				w.deps.Client.BaseURL = other.URL
			}

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Fail,
				Detail: "no Loadline server answers at " + w.deps.Client.BaseURL + "; " + tt.want(w),
			}})
		})
	}
}

// programThen says that another program has the configured port, and then rest.
func programThen(rest string) func(w *world) string {
	return func(w *world) string {
		return fmt.Sprintf("another program has the configured port %d, and %s", w.port, rest)
	}
}

// Install refuses a config that does not load, whatever server runs and
// whatever is wrong with the data directory.
func TestDoctor_PutsTheConfigBeforeARunningServer(t *testing.T) {
	const configFirst = "fix the config first, then run loadline doctor again"
	for name, tt := range map[string]struct {
		edit func(w *world)
		demo bool
		want string
	}{
		"another version": {want: "running at %s, on 0.1.1, not this loadline's 0.2.0: " + configFirst},
		"a demo":          {demo: true, want: "a demo answers at %s, so no server can start there: " + configFirst},
		"another token": {
			edit: func(w *world) { w.write(w.tokenFile, strings.Repeat("cd", 32)) },
			want: "running at %s, on 0.1.1, not this loadline's 0.2.0: " + configFirst,
		},
		"a data directory that lets others in": {
			edit: func(w *world) { w.problem = w.dataDir + " is not private; run loadline install" },
			want: "running at %s, on 0.1.1, not this loadline's 0.2.0: " + configFirst,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, serving("0.1.1"), func(d *server.Deps) { d.Demo = tt.demo })
			w.deps.Version, w.deps.ConfigBroken = "0.2.0", true
			if tt.edit != nil {
				tt.edit(w)
			}

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name: "server", Status: doctor.Warn, Detail: fmt.Sprintf(tt.want, wire.BaseURL(w.port)),
			}})
		})
	}
}

// The configured port's server answers, so the doctor has nothing to say of
// who holds the data directory.
func TestDoctor_NamesNoHolderWhileTheConfiguredPortsServerAnswers(t *testing.T) {
	w := newWorld(t)
	w.holder = &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true}

	got := w.run()

	assertChecks(t, named(got, "server"), []doctor.Check{
		{Name: "server", Status: doctor.OK, Detail: "running at " + wire.BaseURL(w.port)},
	})
}

// A data directory that lets others in may hold a record they wrote, and the
// port it names would be one the user is told to send the token to. The
// doctor doesn't ask who holds one that fails its check.
func TestDoctor_AsksForNoHolderOfADataDirectoryThatFailsItsCheck(t *testing.T) {
	for name, fails := range map[string]func(w *world){
		"it admits others": func(w *world) { w.problem = w.dataDir + " is not private; run loadline install" },
		"it is missing":    func(w *world) { w.problemErr = fs.ErrNotExist },
		"it is unreadable": func(w *world) { w.problemErr = errors.New("access is denied") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.listener.Close()
			w.holder = &serverlock.Holder{Port: 4242, PID: os.Getpid(), PortGiven: true}
			fails(w)

			got := w.run()

			assertChecks(t, named(got, "server"), []doctor.Check{{
				Name:   "server",
				Status: doctor.Fail,
				Detail: "no Loadline server answers at " + wire.BaseURL(w.port) +
					"; the next Claude Code session starts it, or run loadline serve",
			}})
			if w.holderAsked != 0 {
				t.Errorf("the doctor asked %d times who holds the data directory, want never", w.holderAsked)
			}
		})
	}
}

// Another program on the port is no Loadline server, so it must never see the
// token.
func TestDoctor_NeverSendsTheTokenToAnotherProgram(t *testing.T) {
	w := newWorld(t)
	var mu sync.Mutex
	var sawToken bool
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawToken = sawToken || r.Header.Get("X-Loadline-Token") != ""
		mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"app":"something-else","feeds":{},"sessions":[]}`))
	}))
	t.Cleanup(other.Close)
	w.deps.Client.BaseURL = other.URL

	got := w.run()

	mu.Lock()
	defer mu.Unlock()
	if sawToken {
		t.Error("the doctor sent the token to a server that is not Loadline")
	}
	if feeds := feedChecks(got); len(feeds) != 1 || feeds[0].Status != doctor.Fail {
		t.Errorf("feed checks:\n%swant one failure", list(feeds))
	}
}

// The data directory holds the token and the binary every hook runs, so
// anyone else it admits can read the one and replace the other.
func TestDoctor_DataDirThatAdmitsOthersFails(t *testing.T) {
	w := newWorld(t)
	w.problem = w.dataDir + ` is not private: its access list also admits BUILTIN\Users; run loadline install, ` +
		`then loadline token rotate with the same --config-dir flags as install, since whoever it let in may have read the token`

	got := w.run()

	assertChecks(t, named(got, "data directory"), []doctor.Check{{Name: "data directory", Status: doctor.Fail, Detail: w.problem}})
	if want := []string{w.dataDir}; !slices.Equal(w.checked, want) {
		t.Errorf("checked %q, want %q", w.checked, want)
	}
}

func TestDoctor_DataDirThatCannotBeReadFails(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want func(w *world) string
	}{
		{
			name: "missing",
			err:  fmt.Errorf("read the access list: %w", fs.ErrNotExist),
			want: func(w *world) string { return w.dataDir + " does not exist; run loadline install" },
		},
		{
			name: "unreadable",
			err:  errors.New("read the access list: access is denied"),
			want: fixed("read the access list: access is denied"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.problemErr = tt.err

			got := w.run()

			assertChecks(t, named(got, "data directory"), []doctor.Check{
				{Name: "data directory", Status: doctor.Fail, Detail: tt.want(w)},
			})
		})
	}
}

// install writes the token into the file a symlinked settings.json points
// to, which may sit in a dotfiles repository that its owner publishes.
func TestDoctor_SymlinkedSettingsWarn(t *testing.T) {
	w := newWorld(t)
	target := filepath.Join(t.TempDir(), "dotfiles", "settings.json")
	w.install(target, `{}`, claudeshell.Bash)
	link := filepath.Join(t.TempDir(), "settings.json")
	fspermtest.Symlink(t, link, target)
	w.deps.SettingsFiles = []string{link}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}

	got := w.run()

	assertChecks(t, settingsChecks(t, got), []doctor.Check{
		{Name: "settings " + link, Status: doctor.OK, Detail: "wired"},
		{
			Name:   "token in " + link,
			Status: doctor.Warn,
			Detail: "the file is a symlink to " + resolved + ", so install writes the ingest token there; " +
				"keep that file out of any repository you share",
		},
	})
}

// The folders above the config folder hold the settings file as much as the
// config folder does, all but those straight under the root of the volume:
// they are the system's own layout, such as macOS's /var or Fedora
// Silverblue's /home, which are links.
func TestAncestorsToCheck(t *testing.T) {
	tests := []struct {
		name string
		// windows marks a Windows path, checked on Windows alone; the others
		// are checked everywhere else.
		windows  bool
		settings string
		want     []string
	}{
		{
			name:     "a profile on a drive",
			windows:  true,
			settings: `C:\Users\x\.claude\settings.json`,
			want:     []string{`C:\Users\x`},
		},
		{
			name:     "a config folder deeper in a profile",
			windows:  true,
			settings: `C:\Users\x\dots\.claude\settings.json`,
			want:     []string{`C:\Users\x\dots`, `C:\Users\x`},
		},
		{name: "a config folder in a folder at the root of a drive", windows: true, settings: `D:\dots\.claude\settings.json`},
		{name: "a config folder at the root of a drive", windows: true, settings: `D:\.claude\settings.json`},
		{name: "a settings file at the root of a drive", windows: true, settings: `D:\settings.json`},
		{
			name:     "a profile on a share",
			windows:  true,
			settings: `\\server\share\home\x\.claude\settings.json`,
			want:     []string{`\\server\share\home\x`},
		},
		{name: "a config folder in a folder at the root of a share", windows: true, settings: `\\server\share\x\.claude\settings.json`},
		{
			name:     "a profile on a drive named in full",
			windows:  true,
			settings: `\\?\C:\Users\x\.claude\settings.json`,
			want:     []string{`\\?\C:\Users\x`},
		},
		{name: "a home folder", settings: "/home/x/.claude/settings.json", want: []string{"/home/x"}},
		{
			name:     "a config folder deeper in a home folder",
			settings: "/home/x/dots/.claude/settings.json",
			want:     []string{"/home/x/dots", "/home/x"},
		},
		{
			name:     "a temporary folder on macOS",
			settings: "/var/folders/ab/T/.claude/settings.json",
			want:     []string{"/var/folders/ab/T", "/var/folders/ab", "/var/folders"},
		},
		{name: "a config folder in a folder at the root", settings: "/home/.claude/settings.json"},
		{name: "a config folder at the root", settings: "/.claude/settings.json"},
		{name: "a settings file at the root", settings: "/settings.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.windows {
				skiptest.OnlyOn(t, "windows", "it is a path of Windows")
			} else {
				skiptest.NotOn(t, "windows", "it is a path of another system")
			}
			if got := doctor.AncestorsToCheck(tt.settings); !slices.Equal(got, tt.want) {
				t.Errorf("AncestorsToCheck(%s) = %q, want %q", tt.settings, got, tt.want)
			}
		})
	}
}

// A folder further above the settings file, such as a home folder linked
// into a dotfiles repository, puts the file, and the token install writes
// into it, wherever the link leads, just as a linked config folder does. The
// doctor names the nearest such link.
func TestSymlinked_WarnsOfALinkFurtherAboveTheSettings(t *testing.T) {
	tests := []struct {
		name string
		// links are made in order, each at its first path to the folder at
		// its second.
		links [][2]string
		// settings is the settings file, and link, target and file are what
		// the warning names: the link, where it leads, and so the file install
		// writes the token into. Every path is below the test's own folder.
		settings, link, target, file string
	}{
		{
			name:     "the folder that holds the config folder",
			links:    [][2]string{{"home", "dotfiles/home"}},
			settings: "home/.claude/settings.json",
			link:     "home",
			target:   "dotfiles/home",
			file:     "dotfiles/home/.claude/settings.json",
		},
		{
			name:     "a folder two levels above the config folder",
			links:    [][2]string{{"home", "dotfiles/home"}},
			settings: "home/work/.claude/settings.json",
			link:     "home",
			target:   "dotfiles/home",
			file:     "dotfiles/home/work/.claude/settings.json",
		},
		{
			name:     "the nearer of two linked folders",
			links:    [][2]string{{"home", "dotfiles/home"}, {"home/work", "projects/work"}},
			settings: "home/work/.claude/settings.json",
			link:     "home/work",
			target:   "projects/work",
			file:     "projects/work/.claude/settings.json",
		},
		{
			name:     "a link that leads to another link",
			links:    [][2]string{{"moved", "dotfiles/home"}, {"home", "moved"}},
			settings: "home/.claude/settings.json",
			link:     "home",
			target:   "dotfiles/home",
			file:     "dotfiles/home/.claude/settings.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			root := t.TempDir()
			below := func(path string) string { return filepath.Join(root, filepath.FromSlash(path)) }
			resolved := func(path string) string { return filepath.Join(pathtest.RealDir(t, root), filepath.FromSlash(path)) }
			for _, l := range tt.links {
				linkFolder(t, below(l[0]), below(l[1]))
			}
			settings := below(tt.settings)
			w.install(settings, `{}`, claudeshell.Bash)
			w.deps.SettingsFiles = []string{settings}

			got := w.run()

			assertChecks(t, settingsChecks(t, got), []doctor.Check{
				{Name: "settings " + settings, Status: doctor.OK, Detail: "wired"},
				{
					Name:   "token in " + settings,
					Status: doctor.Warn,
					Detail: "the folder " + below(tt.link) + " above it is a link to " + resolved(tt.target) +
						", so install writes the ingest token into " + resolved(tt.file) +
						"; keep that folder out of any repository you share",
				},
			})
		})
	}
}

// A link at the settings file, or at the config folder that holds it, says
// most closely where the token goes, so the doctor names that one, and not
// a link further above.
func TestSymlinked_StillWarnsFirstOfTheFileAndItsFolder(t *testing.T) {
	t.Run("the file", func(t *testing.T) {
		w := newWorld(t)
		root := t.TempDir()
		linkFolder(t, filepath.Join(root, "home"), filepath.Join(root, "dotfiles", "home"))
		target := filepath.Join(root, "elsewhere", "settings.json")
		w.install(target, `{}`, claudeshell.Bash)
		settings := filepath.Join(root, "home", ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
			t.Fatal(err)
		}
		fspermtest.Symlink(t, settings, target)
		w.deps.SettingsFiles = []string{settings}
		resolved, err := filepath.EvalSymlinks(target)
		if err != nil {
			t.Fatal(err)
		}

		got := w.run()

		assertChecks(t, settingsChecks(t, got), []doctor.Check{
			{Name: "settings " + settings, Status: doctor.OK, Detail: "wired"},
			{
				Name:   "token in " + settings,
				Status: doctor.Warn,
				Detail: "the file is a symlink to " + resolved + ", so install writes the ingest token there; " +
					"keep that file out of any repository you share",
			},
		})
	})
	t.Run("its folder", func(t *testing.T) {
		w := newWorld(t)
		root := t.TempDir()
		linkFolder(t, filepath.Join(root, "home"), filepath.Join(root, "dotfiles", "home"))
		configDir := filepath.Join(root, "home", ".claude")
		claude := filepath.Join(root, "elsewhere", "claude")
		linkFolder(t, configDir, claude)
		settings := filepath.Join(configDir, "settings.json")
		w.install(settings, `{}`, claudeshell.Bash)
		w.deps.SettingsFiles = []string{settings}
		resolved := pathtest.RealDir(t, claude)

		got := w.run()

		assertChecks(t, settingsChecks(t, got), []doctor.Check{
			{Name: "settings " + settings, Status: doctor.OK, Detail: "wired"},
			{
				Name:   "token in " + settings,
				Status: doctor.Warn,
				Detail: "its folder " + configDir + " is a link to " + resolved + ", so install writes the ingest token into " +
					filepath.Join(resolved, "settings.json") + "; keep that folder out of any repository you share",
			},
		})
	})
}

// Windows has no path for what is on a volume without a drive letter, and
// names a folder that a volume is mounted in by that folder's own path, as it
// is spelled on disk. What the link holds is then all there is to say where
// the token goes. A junction stands in for the linked file on Windows.
func TestSymlinked_NamesWhatALinkHoldsWhereWindowsHasNoOtherPath(t *testing.T) {
	noDriveLetter := func(path string) (string, error) {
		return "", fmt.Errorf("resolve %s: %w", path, fspath.ErrNoDriveLetter)
	}
	mounted := func(path string) (string, error) {
		if runtime.GOOS == "windows" {
			path = strings.ToUpper(path)
		}
		return path, nil
	}
	aFile := func(_, held string) string {
		return "the file is a symlink to " + held + ", so install writes the ingest token there; " +
			"keep that file out of any repository you share"
	}
	itsFolder := func(link, held string) string {
		return "its folder " + link + " is a link to " + held + ", so install writes the ingest token into " +
			filepath.Join(held, "settings.json") + "; keep that folder out of any repository you share"
	}
	tests := []struct {
		name string
		// link is the path of the link, below the test's own folder.
		link      string
		relative  bool
		finalPath func(path string) (string, error)
		want      func(link, held string) string
	}{
		{name: "a folder on a volume without a drive letter", link: ".claude", finalPath: noDriveLetter, want: itsFolder},
		{name: "a relative link to a folder there", link: ".claude", relative: true, finalPath: noDriveLetter, want: itsFolder},
		{name: "a file on a volume without a drive letter", link: ".claude/settings.json", finalPath: noDriveLetter, want: aFile},
		{name: "a folder a volume is mounted in", link: ".claude", finalPath: mounted, want: itsFolder},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			link, held := filepath.Join(root, filepath.FromSlash(tt.link)), filepath.Join(root, "claude-config")
			for _, dir := range []string{filepath.Dir(link), held} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tt.relative {
				held = filepath.Base(held)
				fspermtest.Symlink(t, link, held)
			} else {
				fspermtest.LinkFolder(t, link, held)
			}
			settings := filepath.Join(root, ".claude", "settings.json")
			doctor.SetFinalPath(t, tt.finalPath)

			got := doctor.Symlinked(settings)

			assertChecks(t, got, []doctor.Check{{Name: "token in " + settings, Status: doctor.Warn, Detail: tt.want(link, held)}})
		})
	}
}
