package procwatch_test

import (
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
)

func TestMain(m *testing.M) {
	exetest.Hold()
	goleak.VerifyTestMain(m)
}
