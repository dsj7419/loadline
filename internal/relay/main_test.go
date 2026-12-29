package relay_test

import (
	"fmt"
	"os"
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// The hook and tap start the server as "<executable> serve". In these tests
// the executable is the test binary, which must then exit at once instead
// of running the tests again.
//
// The run is sealed, as package hermetictest says, so that a test which loses
// its port, as a mutant of the code under test can make it, does not reach the
// user's server.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(0)
	}
	root, err := hermetictest.PrivateTemp("loadline-relay-")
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
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		code = sealed.Finish(code)
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}

// sealedPlatform is the sealed config's port, which nothing listens on, and the
// paths under the seal.
var sealedPlatform config.Platform
