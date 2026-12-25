package procwatch_test

import (
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
)

// A copy of the test binary that a test starts waits to be ended, instead of
// running the tests.
func TestMain(m *testing.M) {
	exetest.Hold()
	goleak.VerifyTestMain(m)
}
