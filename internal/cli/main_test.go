package cli_test

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// The hook and tap start the server as "<executable> serve". In these tests
// the executable is the test binary, which must then exit at once instead
// of running the tests again, and a copy of it standing in for a running
// loadline waits until its test ends it. Otherwise every server a test
// starts must be gone, goroutines and all, by the end of the run.
//
// The run is sealed: claude on PATH is a stand-in that fails the run, and
// the home directory, Claude Code's config dir and Loadline's files are
// temporary, with a config naming a port nothing listens on. Every command
// takes that port where it would take the default one, as with a config that is
// missing or cannot be loaded. A test that loses its fake claude or its port, as
// a mutant of the code under test can make it, then reaches neither the user's
// claude nor the user's server.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Play(parts)
	exetest.Hold()
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(0)
	}
	root, err := hermetictest.PrivateTemp("loadline-cli-")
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
	if err := loadlineOnPath(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code := sealed.Finish(1)
		_ = os.RemoveAll(root)
		os.Exit(code)
	}
	cli.SealedPlatform = sealed.Platform()
	restore := cli.TrustFoldersFrom(root)
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		code = sealed.Finish(code)
		restore()
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}

// loadlineOnPath puts a loadline into a folder of its own below root, first on
// PATH. What install says does not depend on the computer's own PATH then.
func loadlineOnPath(root string) error {
	folder, err := os.MkdirTemp(root, "loadline-on-path-")
	if err != nil {
		return fmt.Errorf("make a folder on PATH: %w", err)
	}
	if err := putLoadline(folder); err != nil {
		return err
	}
	return os.Setenv("PATH", folder+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// parts are what a process of this test binary can play for exetest.As.
var parts = map[string]func() (exitCode int){}

var t0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// probeWindow replaces the client's 150 ms bound on its check that a server
// answers, in tests that need the check to find a running server but are
// not about that bound.
const probeWindow = 30 * time.Second

// spawner records the processes the command under test starts.
type spawner struct {
	mu    sync.Mutex
	calls []string
}

func (s *spawner) spawn(exe string, args ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, strings.Join(append([]string{exe}, args...), " "))
	return nil
}

func (s *spawner) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

const testExe = "loadline-under-test"
