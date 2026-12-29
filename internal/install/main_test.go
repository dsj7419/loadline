package install_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// helperEnv, set to "loadline", makes the test binary run as loadline's tap
// instead of running the tests.
const helperEnv = "LOADLINE_INSTALL_HELPER"

// parts are what a process of this test binary can play for exetest.As.
var parts = map[string]func() (exitCode int){askWhetherInstalled: tellWhetherInstalled}

// The tests run loadline's own tap, which reads Loadline's config and may
// start a server. The run is sealed, so that one that lost the config a test
// gave it would find a port nothing listens on, and a stand-in for claude,
// rather than the user's own.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Play(parts)
	exetest.Hold()
	if os.Getenv(helperEnv) == "loadline" {
		// Anything but the tap, such as the server a tap may start, exits at
		// once.
		if len(os.Args) > 1 && os.Args[1] == "tap" {
			// The parent's seal wrote the config this tap reads, under the home
			// it set, naming the port nothing listens on; the platform only
			// supplies a fallback, never the default one.
			platform := config.Platform{Paths: config.DefaultPaths}
			os.Exit(cli.Run(context.Background(), os.Args[1:], console.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, platform))
		}
		os.Exit(0)
	}
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}
