package daemon_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// The run is sealed, so that a test that loses its stand-in for claude or its
// port, as a mutant of the code under test can make it, reaches neither the
// user's claude nor the user's server. Every server a test starts must be gone,
// goroutines and all, by the end of the run.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Play(parts)
	exetest.Hold()
	root, err := hermetictest.PrivateTemp("loadline-daemon-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}
	sealedPlatform = sealed.Platform()
	sealedPlatform.TrustFrom = root
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		code = sealed.Finish(code)
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}

// parts are what a process of this test binary can play for exetest.As.
var parts = map[string]func() (exitCode int){}

// sealedPlatform is the sealed config's port, which nothing listens on, the
// paths under the seal, and the tests' own temporary folder as one that only
// the user can move.
var sealedPlatform config.Platform

// version is that of the servers under test.
const version = "0.2.0-test"

var t0 = daemontest.T0

// hangBound is how long a wait in these tests lasts before the run is taken to
// have hung. It decides nothing: each wait ends as soon as what it waits for
// holds.
const hangBound = 30 * time.Second
