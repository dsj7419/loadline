package config_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/hermetictest"
)

// Without LOADLINE_HOME, DefaultPaths gives the user's own data directory, and
// some tests write where it says.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}
