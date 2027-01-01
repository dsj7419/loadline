package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// serverStartWait bounds the wait for a server that is starting to
	// answer.
	serverStartWait = 3 * time.Second
	// loginCodeTimeout bounds the request for a login code.
	loginCodeTimeout = 5 * time.Second
	// maxLoginCodeAnswer is far more than the server's answer, a login code in
	// a small JSON object.
	maxLoginCodeAnswer = 1 << 10
)

// OpenOptions is what OpenDashboard needs.
type OpenOptions struct {
	Paths config.Paths
	// Platform gives the port when the config names none.
	Platform config.Platform
	// Home is the user's home directory, which an account's configDir in
	// the config may start from.
	Home string
	// Exe is this program's executable, which Spawn runs to start the
	// server.
	Exe string
	// Spawn starts the server. Nil means launch.SpawnDetached.
	Spawn func(exe string, args ...string) error
	// Open opens the dashboard's URL in a browser. Nil means browser.Open.
	Open func(url string, b browser.Browser) error
	// After schedules the wait for a server that is starting. Nil means
	// wall-clock timers.
	After timer.AfterFunc
}

// runOpenCommand runs the open command for this process. It takes no
// arguments.
func runOpenCommand(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if code, ok := console.ParseFlags(console.NewFlagSet("open", stdio), args, stdio); !ok {
		return code
	}
	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	exe, err := os.Executable()
	if err != nil {
		return console.Fail(stdio, fmt.Errorf("find this program's executable: %w", err))
	}
	return OpenDashboard(ctx, OpenOptions{Paths: paths, Platform: platform, Home: configHome(), Exe: exe}, stdio)
}

// OpenDashboard opens the dashboard in the configured browser, signed in by
// a login code the server mints for it, and returns 0, or 1 with the reason
// on stderr. When nothing has the configured port, it starts a server first,
// with --no-open so that the server does not open a window of its own, and
// waits up to 3 s for it to answer, unless another version has to be replaced
// before a server may start (daemon.MayStart). It waits as long for whatever
// has the port but does not answer yet, and when it cannot tell whether
// anything has it, and then starts nothing.
func OpenDashboard(ctx context.Context, o OpenOptions, stdio console.IO) int {
	cfg, err := o.Platform.Load(o.Paths.ConfigFile, o.Home)
	if err != nil {
		return console.Fail(stdio, err)
	}
	client := serverclient.Client{BaseURL: wire.BaseURL(cfg.Port), HTTP: serverHTTP, HealthTimeout: serverHealthTimeout}
	found := client.AskPort(ctx)
	// Interrupted, the question tells nothing of the port.
	if err := ctx.Err(); err != nil {
		return console.Fail(stdio, askInterruptedError(cfg.Port, err))
	}
	switch {
	case found.IsLoadline:
	case found.IsOther:
		return console.Fail(stdio, takenPortError(cfg.Port))
	case found.IsSilent, found.IsUnclear:
		_, answers, err := serverctl.AwaitAnswer(ctx, client, o.After, serverStartWait)
		switch {
		case err != nil:
			return console.Fail(stdio, fmt.Errorf("loadline open was interrupted while it waited for an answer on port %d, and started nothing; run loadline open again", cfg.Port))
		case answers:
		case found.IsUnclear:
			return console.Fail(stdio, unclearPortError(cfg.Port, serverHealthTimeout))
		default:
			return console.Fail(stdio, silentPortError(cfg.Port, serverHealthTimeout+serverStartWait))
		}
	default:
		// Why a server does not start goes to its log alone, where the user of
		// open does not look. In a data directory that keeps the user out, only
		// the server can tell, once it has let them back in.
		if err := daemon.MayStart(ctx, o.Paths, Version); err != nil && !selfinstall.SecureLetsCompare(o.Paths.DataDir, err) {
			return console.Fail(stdio, err)
		}
		start := serverctl.StartOptions{Exe: o.Exe, Spawn: o.Spawn, After: o.After, Wait: serverStartWait}
		_, err := startServer(ctx, client, cfg.Port, start)
		switch {
		case errors.Is(err, context.Canceled):
			return console.Fail(stdio, fmt.Errorf("a server was started on port %d, but loadline open was interrupted before it answered; run loadline open again", cfg.Port))
		case err != nil:
			return console.Fail(stdio, fmt.Errorf("%w; run loadline serve to see why", err))
		}
	}
	if client.Token, err = clientToken(ctx, client, o.Paths.TokenFile, cfg.Port); err != nil {
		return console.Fail(stdio, err)
	}
	// Before the login code is asked for, so that none of the minute it is
	// valid for goes on making the profile ready.
	chosen, err := browser.Prepare(cfg, o.Paths)
	if err != nil {
		console.Warn(stdio, fmt.Errorf("opening the dashboard in the browser's default profile: %w", err))
	}
	code, err := loginCode(ctx, client, cfg.Port)
	if err != nil {
		return console.Fail(stdio, err)
	}

	open := o.Open
	if open == nil {
		open = browser.Open
	}
	if err := open(wire.LoginURL(cfg.Port, code), chosen); err != nil {
		return console.Fail(stdio, fmt.Errorf("open the dashboard: %w", err))
	}
	return console.ExitOK
}

// loginCode asks the server on port for a login code, and takes only one of
// the form a Loadline server mints. Whatever answers on the port chooses the
// code, so one of another form did not come from Loadline. Refusing it here
// opens nothing in any browser and names the server as the cause. browser.Open
// would refuse some of these URLs too, but only for a batch file, and blame the
// browser setting.
func loginCode(ctx context.Context, client serverclient.Client, port int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, loginCodeTimeout)
	defer cancel()
	body, err := client.Post(ctx, wire.LoginCodePath, maxLoginCodeAnswer)
	if err != nil {
		return "", fmt.Errorf("get a login code: %w", err)
	}
	var answer struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("get a login code: read the server's answer: %w", err)
	}
	if !wire.IsLoginCode(answer.Code) {
		return "", fmt.Errorf("get a login code: the server on port %d did not answer as Loadline does, "+
			"so the dashboard was not opened; run loadline doctor to check the server", port)
	}
	return answer.Code, nil
}
