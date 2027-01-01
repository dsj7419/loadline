package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/daemon"
)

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
	if err != nil {
		return console.Fail(stdio, err)
	}
	return console.ExitOK
}
