package accountcmd_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// The run is sealed, as package hermetictest says, so that a test which loses
// its fake claude or its port, as a mutant of the code under test can make it,
// reaches neither the user's claude nor the user's server.
//
// The tests of loadline start do run a claude, a stand-in that reports what it
// was given. They run start itself in a process of its own, which claude takes
// the place of on Unix.
func TestMain(m *testing.M) {
	if fakeclaude.Invoked() {
		fakeclaude.Main()
	}
	playMCPClaude()
	hermetictest.StandIn()
	exetest.Play(startParts)
	root, err := hermetictest.PrivateTemp("loadline-accountcmd-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	unsealedEnv = os.Environ()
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

// unsealedEnv is the test binary's environment as it was before TestMain
// sealed it, with the user's own home, where the go command has its caches.
var unsealedEnv []string

// sealedPlatform is the sealed config's port, which nothing listens on, the
// paths under the seal, and the run's private temporary folder as the one that
// the check of the data directory trusts.
var sealedPlatform config.Platform

type result struct {
	code   int
	stdout string
	stderr string
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	return runIn(context.Background(), args...)
}

// runIn is run in ctx.
func runIn(ctx context.Context, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := cli.Run(ctx, args, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, sealedPlatform)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
