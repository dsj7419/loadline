package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon"
)

// alreadyServingNotice ends a serve that found Loadline running already. Whoever
// typed the command reads it; a session's hook starts the server this way too,
// and reads nothing of what it says.
const alreadyServingNotice = "Loadline is already running. Run loadline open to open the dashboard.\n"

// alreadyServingGivenPort ends the same serve after --port, which may be another
// port than the one loadline open uses, so the notice stops at naming it.
const alreadyServingGivenPort = "Loadline is already running on port %d.\n"

// RunServe runs the server for this machine until ctx ends or no session
// has been live for the configured idle time. Its flags are --port,
// --no-open and --demo.
func RunServe(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := console.NewFlagSet("serve", stdio)
	port := flags.Int("port", 0, "listen on `port` (default from the Loadline config)")
	noOpen := flags.Bool("no-open", false, "do not open the dashboard as the server starts")
	demoMode := flags.Bool("demo", false, "serve a made-up machine instead of this one")
	if code, ok := console.ParseFlags(flags, args, stdio); !ok {
		return code
	}
	if code, ok := checkPortFlag(flags, *port, stdio); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return console.Fail(stdio, fmt.Errorf("find the home directory: %w", err))
	}
	err = daemon.Serve(ctx, daemon.Options{
		Paths: paths, Version: Version, Home: home, Platform: platform,
		Port: *port, NoOpen: *noOpen, Demo: *demoMode,
	})
	switch {
	case errors.Is(err, daemon.ErrAlreadyServing):
		if console.IsSet(flags, "port") {
			return console.PrintStdout(stdio, fmt.Sprintf(alreadyServingGivenPort, *port))
		}
		return console.PrintStdout(stdio, alreadyServingNotice)
	case err != nil:
		return console.Fail(stdio, err)
	}
	return console.ExitOK
}
