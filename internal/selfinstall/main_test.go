package selfinstall_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// parts are what a process of this test binary can play for exetest.As.
var parts = map[string]func() (exitCode int){askWhetherInstalled: tellWhetherInstalled}

func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Play(parts)
	exetest.Hold()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}
