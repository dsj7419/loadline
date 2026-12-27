// Package skiptest skips the tests that a computer cannot run.
package skiptest

import (
	"os"
	"testing"
)

// OutsideCI skips the test for something this computer lacks, which the
// message says. The runners of CI, which sets CI=true, have it, and there a
// skip would pass unseen, so there the test fails.
func OutsideCI(tb testing.TB, format string, args ...any) {
	tb.Helper()
	if os.Getenv("CI") == "true" {
		tb.Fatalf("CI has to run this test: "+format, args...)
	} else {
		tb.Skipf(format, args...)
	}
}
