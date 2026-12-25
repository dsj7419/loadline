package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/timer"
)

const (
	loginCodePath = "/api/login-code"
	// serverStartWait bounds the wait for a server that is starting to
	// answer, and serverPollEvery spaces the checks.
	serverStartWait = 3 * time.Second
	serverPollEvery = 50 * time.Millisecond
	// loginCodeTimeout bounds the request for a login code.
	loginCodeTimeout = 5 * time.Second
	// maxLoginCodeAnswer is far more than the server's answer, a code of 32
	// hex digits in a small JSON object.
	maxLoginCodeAnswer = 1 << 10
	// loginCodeLength is the length of a login code a Loadline server mints.
	loginCodeLength = 32
)

// OpenOptions is what OpenDashboard needs.
type OpenOptions struct {
	Paths config.Paths
	// Home is the user's home directory, which an account's configDir in
	// the config may start from.
	Home string
	// Exe is this program's executable, which Spawn runs to start the
	// server.
	Exe string
	// Spawn starts the server. Nil means launch.SpawnDetached.
	Spawn func(exe string, args ...string) error
	// Open opens the dashboard's URL in a browser. Nil means launch.Open.
	Open func(url string, b launch.Browser) error
	// After schedules the wait for a server that is starting. Nil means
	// wall-clock timers.
	After timer.AfterFunc
}

// runOpenCommand runs the open command for this process. It takes no
// arguments.
func runOpenCommand(ctx context.Context, args []string, stdio IO) int {
	if code, ok := parseFlags(newFlagSet("open", stdio), args); !ok {
		return code
	}
	paths, err := config.DefaultPaths()
	if err != nil {
		return fail(stdio, err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(stdio, fmt.Errorf("find this program's executable: %w", err))
	}
	// Without a home directory, Load refuses only a config that names a
	// folder from home, and says so.
	home, _ := os.UserHomeDir()
	return OpenDashboard(ctx, OpenOptions{Paths: paths, Home: home, Exe: exe}, stdio)
}

// OpenDashboard opens the dashboard in the configured browser, signed in by
// a login code the server mints for it, and returns 0, or 1 with the reason
// on stderr. When nothing has the configured port, it starts a server first,
// with --no-open so that the server does not open a window of its own, and
// waits up to 3 s for it to answer. It waits as long for whatever has the
// port but does not answer yet, and when it cannot tell whether anything has
// it, and then starts nothing.
func OpenDashboard(ctx context.Context, o OpenOptions, stdio IO) int {
	cfg, err := loadConfigFile(o.Paths.ConfigFile, o.Home)
	if err != nil {
		return fail(stdio, err)
	}
	client := forward.Client{BaseURL: forward.LoopbackURL(cfg.Port), HTTP: serverHTTP, HealthTimeout: serverHealthTimeout}
	found := client.AskPort(ctx)
	// Interrupted, the question tells nothing of the port.
	if err := ctx.Err(); err != nil {
		return fail(stdio, askInterruptedError(cfg.Port, err))
	}
	switch {
	case found.IsLoadline:
	case found.IsOther:
		return fail(stdio, takenPortError(cfg.Port))
	case found.IsSilent, found.IsUnclear:
		_, answers, err := awaitAnswer(ctx, client, o.After, serverStartWait)
		if err != nil {
			return fail(stdio, err)
		}
		switch {
		case answers:
		case found.IsUnclear:
			return fail(stdio, unclearPortError(cfg.Port, serverHealthTimeout))
		default:
			return fail(stdio, silentPortError(cfg.Port, serverHealthTimeout+serverStartWait))
		}
	default:
		start := serverStart{exe: o.Exe, spawn: o.Spawn, after: o.After, wait: serverStartWait}
		if _, err := startServer(ctx, client, cfg.Port, start); err != nil {
			return fail(stdio, fmt.Errorf("%w; run loadline serve to see why", err))
		}
	}
	if client.Token, err = config.EnsureToken(o.Paths.TokenFile); err != nil {
		return fail(stdio, err)
	}
	// Before the login code is asked for, so that none of the minute it is
	// valid for goes on making the profile ready.
	browser, err := dashboardBrowser(cfg, o.Paths)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline: warning: opening the dashboard in the browser's default profile: %v\n", err)
	}
	code, err := loginCode(ctx, client, cfg.Port)
	if err != nil {
		return fail(stdio, err)
	}

	open := o.Open
	if open == nil {
		open = launch.Open
	}
	loginURL := client.BaseURL + "/login?code=" + url.QueryEscape(code)
	if err := open(loginURL, browser); err != nil {
		return fail(stdio, fmt.Errorf("open the dashboard: %w", err))
	}
	return exitOK
}

// serverStart is what starting a server takes.
type serverStart struct {
	// exe is the binary the server runs.
	exe string
	// spawn starts it. Nil means launch.SpawnDetached.
	spawn func(exe string, args ...string) error
	// after schedules the wait for it to answer. Nil means wall-clock timers.
	after timer.AfterFunc
	// wait bounds that wait.
	wait time.Duration
}

// startServer starts the server, with --no-open so that it does not open a
// window of its own, and waits until client finds it answering on port, for
// up to start.wait. It returns what answered says of itself, which need not be
// the server it started: another, or a demo, may have taken the port first.
// What to run when it fails is the caller's to say.
func startServer(ctx context.Context, client forward.Client, port int, start serverStart) (forward.Info, error) {
	spawn := start.spawn
	if spawn == nil {
		spawn = launch.SpawnDetached
	}
	if err := spawn(start.exe, "serve", "--no-open"); err != nil {
		return forward.Info{}, fmt.Errorf("start the server: %w", err)
	}
	server, answers, err := awaitAnswer(ctx, client, start.after, start.wait)
	if err == nil && !answers {
		err = fmt.Errorf("the server started on port %d did not answer within %v", port, start.wait)
	}
	return server, err
}

// awaitAnswer waits, up to wait on after, until client finds a server
// answering. It returns what that server says of itself, and whether one
// answered. It fails only when ctx ends first.
func awaitAnswer(ctx context.Context, client forward.Client, after timer.AfterFunc, wait time.Duration) (server forward.Info, answers bool, err error) {
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := after.Start(wait, cancel)
	defer stop()
	for {
		if server, answers := client.ServerInfo(waiting); answers {
			return server, true, nil
		}
		if after.Sleep(waiting, serverPollEvery) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return forward.Info{}, false, fmt.Errorf("wait for the server: %w", err)
		}
		return forward.Info{}, false, nil
	}
}

// loginCode asks the server on port for a login code, and takes only one of
// the form a Loadline server mints (isLoginCode).
func loginCode(ctx context.Context, client forward.Client, port int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, loginCodeTimeout)
	defer cancel()
	body, err := client.Post(ctx, loginCodePath, maxLoginCodeAnswer)
	if err != nil {
		return "", fmt.Errorf("get a login code: %w", err)
	}
	var answer struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("get a login code: read the server's answer: %w", err)
	}
	if !isLoginCode(answer.Code) {
		return "", fmt.Errorf("get a login code: the server on port %d did not answer as Loadline does, "+
			"so the dashboard was not opened; run loadline doctor to check the server", port)
	}
	return answer.Code, nil
}

// isLoginCode reports whether code has the form a Loadline server mints its
// login codes in: 16 random bytes in lower-case hex, which a URL holds as
// they are. Whatever answers on the port chooses the code, so one of another
// form did not come from Loadline. Refusing it here opens nothing in any
// browser and names the server as the cause. Launch would refuse some of
// these URLs too, but only for a batch file, and blame the browser setting.
func isLoginCode(code string) bool {
	if len(code) != loginCodeLength {
		return false
	}
	for _, c := range []byte(code) {
		digit, letter := '0' <= c && c <= '9', 'a' <= c && c <= 'f'
		if !digit && !letter {
			return false
		}
	}
	return true
}
